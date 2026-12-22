package systemd

import (
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

func TestNextElapse(t *testing.T) {
	now := time.Unix(1000, 0)
	mono := 100 * time.Second
	at := func(real, monotonic uint64) time.Time {
		return nextElapse(map[string]any{"NextElapseUSecRealtime": real, "NextElapseUSecMonotonic": monotonic}, now, mono)
	}
	if got := at(2_000_000_000, 0); !got.Equal(time.Unix(2000, 0)) {
		t.Errorf("calendar = %v", got)
	}
	if got := at(0, 160_000_000); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("monotonic = %v", got)
	}
	if got := at(2_000_000_000, 160_000_000); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("the earlier one must win: %v", got)
	}
	if got := at(math.MaxUint64, math.MaxUint64); !got.IsZero() {
		t.Errorf("never = %v", got)
	}
}

func TestTimers(t *testing.T) {
	c := &fakeConn{
		connected: true,
		units: []dbus.UnitStatus{
			{Name: "ok.timer", LoadState: "loaded", ActiveState: "active"},
			{Name: "new.timer", LoadState: "loaded", ActiveState: "inactive"},
			{Name: "broken.timer", LoadState: "loaded", ActiveState: "active"},
			{Name: "ghost.timer", LoadState: "not-found"},
			{Name: "a.service", LoadState: "loaded"},
		},
		props: map[string]map[string]any{
			"ok.timer":    {"Unit": "ok.service", "LastTriggerUSec": uint64(5_000_000)},
			"ok.service":  {"Result": "exit-code", "ExecMainStatus": int32(3), "ActiveState": "failed"},
			"new.timer":   {"Unit": "new.service"},
			"new.service": {"Result": "success", "ActiveState": "inactive"},
		},
	}
	timers, warnings, err := newTestDBus(c).Timers(t.Context())
	if err != nil || len(timers) != 2 {
		t.Fatalf("timers %+v, %v", timers, err)
	}
	if ok := timers[0]; !ok.Failed() || ok.ExitCode != 3 || !ok.Last.Equal(time.Unix(5, 0)) || !ok.Active {
		t.Errorf("ok.timer = %+v", ok)
	}
	// "success" of a service that never ran says nothing.
	if n := timers[1]; n.Result != "" || n.Failed() || !n.Last.IsZero() {
		t.Errorf("new.timer = %+v", n)
	}
	if len(warnings) != 1 {
		t.Errorf("unreadable timer not reported: %q", warnings)
	}
}

func TestBoot(t *testing.T) {
	stamps := func(began, up, down uint64) map[string]any {
		return map[string]any{
			"InactiveExitTimestampMonotonic": began, "ActiveEnterTimestampMonotonic": up,
			"InactiveEnterTimestampMonotonic": down,
		}
	}
	c := &fakeConn{
		connected: true,
		manager:   map[string]string{"Virtualization": `"kvm"`, "UserspaceTimestampMonotonic": "@t 1000000", "FinishTimestampMonotonic": "@t 21000000"},
		props: map[string]map[string]any{
			"slow.service":    stamps(2_000_000, 12_000_000, 0),
			"oneshot.service": stamps(3_000_000, 0, 4_000_000),
			"later.service":   stamps(90_000_000, 91_000_000, 0),
			"never.service":   stamps(0, 0, 0),
			"crashed.service": stamps(2_000_000, 500_000_000, 0), // auto-restarted
		},
	}
	for name := range c.props {
		c.units = append(c.units, dbus.UnitStatus{Name: name})
	}
	boot, err := newTestDBus(c).Boot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.BootUnit{
		{Name: "slow.service", Took: 10 * time.Second, Began: time.Second},
		{Name: "oneshot.service", Took: time.Second, Began: 2 * time.Second},
	}
	if !slices.Equal(boot.Units, want) || boot.Later != 2 || !boot.Finished ||
		boot.Kernel != time.Second || boot.Userspace != 20*time.Second {
		t.Errorf("boot = %+v", boot)
	}

	c.manager["Virtualization"] = `"lxc"`
	if boot, err = newTestDBus(c).Boot(t.Context()); err != nil || !boot.Container || boot.Kernel != 0 || boot.Userspace != 20*time.Second {
		t.Errorf("container boot = %+v, %v", boot, err)
	}

	c.manager["FinishTimestampMonotonic"] = "@t 0"
	if boot, err = newTestDBus(c).Boot(t.Context()); err != nil || boot.Finished || boot.Later != 0 {
		t.Errorf("unfinished boot = %+v, %v", boot, err)
	}
	c.manager["FinishTimestampMonotonic"] = "garbage"
	if _, err = newTestDBus(c).Boot(t.Context()); err == nil {
		t.Error("an unreadable timestamp must be an error")
	}
}

// TestLive prints this machine's timers and boot times; it changes nothing.
func TestLive(t *testing.T) {
	if os.Getenv("SYSTEMD_EXPLORER_LIVE") != "1" {
		t.Skip("set SYSTEMD_EXPLORER_LIVE=1 to read the live system")
	}
	d := NewDBus()
	defer d.Close()
	timers, warnings, err := d.Timers(t.Context())
	if err != nil || len(timers) == 0 {
		t.Fatalf("timers: %d, %v", len(timers), err)
	}
	for _, v := range timers {
		t.Logf("%-32s last %-20s next %-20s %s", v.Name, v.Last.Format(time.DateTime), v.Next.Format(time.DateTime), v.Result)
	}
	start := time.Now()
	boot, err := d.Boot(t.Context())
	if err != nil || len(boot.Units) == 0 {
		t.Fatalf("boot: %v", err)
	}
	t.Logf("read in %v: kernel %v, userspace %v, later %d %v", time.Since(start), boot.Kernel, boot.Userspace, boot.Later, warnings)
	for _, u := range boot.Units[:min(10, len(boot.Units))] {
		t.Logf("%12v %s", u.Took, u.Name)
	}
}
