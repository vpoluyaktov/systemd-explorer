package systemd

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-systemd/v22/dbus"
	godbus "github.com/godbus/dbus/v5"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

type fakeConn struct {
	units     []dbus.UnitStatus
	files     []dbus.UnitFile
	filesErr  error
	props     map[string]map[string]any
	connected bool
	closed    int

	manager     map[string]string
	calls       []string
	jobResult   string // sent on the job channel; "" leaves the job pending
	jobErr      error
	reloadErr   error
	installable bool
	changes     int
}

func (c *fakeConn) ListUnitsContext(context.Context) ([]dbus.UnitStatus, error) { return c.units, nil }

func (c *fakeConn) ListUnitFilesContext(context.Context) ([]dbus.UnitFile, error) {
	return c.files, c.filesErr
}

func (c *fakeConn) GetUnitPropertyContext(_ context.Context, unit, key string) (*dbus.Property, error) {
	v, ok := c.props[unit][key]
	if !ok {
		return nil, errors.New("access denied")
	}
	return &dbus.Property{Name: key, Value: godbus.MakeVariant(v)}, nil
}

func (c *fakeConn) GetAllPropertiesContext(_ context.Context, unit string) (map[string]any, error) {
	p, ok := c.props[unit]
	if !ok {
		return nil, errors.New("no such unit")
	}
	return p, nil
}

func (c *fakeConn) job(verb, name string, ch chan<- string) (int, error) {
	c.calls = append(c.calls, verb+" "+name)
	if c.jobResult != "" {
		ch <- c.jobResult
	}
	return 1, c.jobErr
}

func (c *fakeConn) StartUnitContext(_ context.Context, n, _ string, ch chan<- string) (int, error) {
	return c.job("start", n, ch)
}

func (c *fakeConn) StopUnitContext(_ context.Context, n, _ string, ch chan<- string) (int, error) {
	return c.job("stop", n, ch)
}

func (c *fakeConn) RestartUnitContext(_ context.Context, n, _ string, ch chan<- string) (int, error) {
	return c.job("restart", n, ch)
}

func (c *fakeConn) ReloadUnitContext(_ context.Context, n, _ string, ch chan<- string) (int, error) {
	return c.job("reload", n, ch)
}

func (c *fakeConn) EnableUnitFilesContext(_ context.Context, f []string, _, _ bool) (bool, []dbus.EnableUnitFileChange, error) {
	c.calls = append(c.calls, "enable "+f[0])
	return c.installable, make([]dbus.EnableUnitFileChange, c.changes), c.jobErr
}

func (c *fakeConn) DisableUnitFilesContext(_ context.Context, f []string, _ bool) ([]dbus.DisableUnitFileChange, error) {
	c.calls = append(c.calls, "disable "+f[0])
	return make([]dbus.DisableUnitFileChange, c.changes), c.jobErr
}

func (c *fakeConn) ReloadContext(context.Context) error {
	c.calls = append(c.calls, "daemon-reload")
	return c.reloadErr
}

func (c *fakeConn) GetManagerPropertyContext(_ context.Context, name string) (string, error) {
	v, ok := c.manager[name]
	if !ok {
		return "", errors.New("no such property")
	}
	return v, nil
}

func (c *fakeConn) Connected() bool { return c.connected }
func (c *fakeConn) Close()          { c.closed++ }

func newTestDBus(c *fakeConn) *DBus {
	return &DBus{dial: func(context.Context) (conn, error) { return c, nil }}
}

func TestUnits(t *testing.T) {
	c := &fakeConn{
		connected: true,
		units: []dbus.UnitStatus{
			{Name: "ssh.service", LoadState: "loaded", ActiveState: "active", SubState: "running"},
			{Name: "getty@tty1.service", LoadState: "loaded", ActiveState: "active"},
			{Name: "gone.service", LoadState: "loaded", ActiveState: "active"},
			{Name: "absent.service", LoadState: "not-found", ActiveState: "inactive"},
		},
		files: []dbus.UnitFile{
			{Path: "/lib/systemd/system/ssh.service", Type: "enabled"},
			{Path: "/lib/systemd/system/getty@.service", Type: "enabled"},
			{Path: "/lib/systemd/system/idle.service", Type: "disabled"},
			{Path: "/lib/systemd/system/syslog.service", Type: "alias"},
		},
		props: map[string]map[string]any{
			"ssh.service":        {"ActiveEnterTimestamp": uint64(1_000_000)},
			"getty@tty1.service": {"ActiveEnterTimestamp": uint64(0), "UnitFileState": "enabled-runtime"},
		},
	}
	units, warnings, err := newTestDBus(c).Units(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.Unit{}
	var names []string
	for _, u := range units {
		got[u.Name], names = u, append(names, u.Name)
	}
	want := []string{"getty@tty1.service", "gone.service", "idle.service", "ssh.service"}
	if !slices.Equal(names, want) {
		t.Fatalf("units = %v, want %v", names, want)
	}
	if u := got["ssh.service"]; u.Enabled != "enabled" || !u.Since.Equal(time.Unix(1, 0)) {
		t.Errorf("ssh = %+v", u)
	}
	if u := got["getty@tty1.service"]; u.Enabled != "enabled-runtime" || !u.Since.IsZero() {
		t.Errorf("instance = %+v", u)
	}
	if u := got["idle.service"]; u.Active != "inactive" || u.Enabled != "disabled" {
		t.Errorf("unloaded = %+v", u)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "access denied") {
		t.Errorf("unreadable property not reported: %q", warnings)
	}

	c.filesErr = errors.New("boom")
	if _, warnings, _ = newTestDBus(c).Units(t.Context()); len(warnings) == 0 || !strings.Contains(warnings[0], "boom") {
		t.Errorf("unit file failure not reported: %q", warnings)
	}
}

func TestReconnect(t *testing.T) {
	c := &fakeConn{}
	d := newTestDBus(c)
	for range 2 {
		if _, _, err := d.Units(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	if c.closed != 2 {
		t.Errorf("closed %d times, want the stale connection and Close", c.closed)
	}
	d.dial = func(context.Context) (conn, error) { return nil, errors.New("no bus") }
	if _, _, err := d.Units(t.Context()); err == nil || !strings.Contains(err.Error(), "no bus") {
		t.Errorf("err = %v", err)
	}
}

func TestParseDetails(t *testing.T) {
	d := parseDetails("a.service", map[string]any{
		"ActiveState": "active", "ActiveEnterTimestamp": uint64(2_000_000), "MainPID": uint32(7),
		"CPUUsageNSec": uint64(3 * time.Second), "MemoryCurrent": uint64(math.MaxUint64),
		"TasksCurrent": uint64(4), "DropInPaths": []string{"/x.conf"},
	})
	if !d.HasCPU || d.CPUTime != 3*time.Second || d.HasMemory || !d.HasTasks || d.Tasks != 4 {
		t.Errorf("resources = %+v", d)
	}
	if d.MainPID != 7 || len(d.DropIns) != 1 || !d.Unit.Since.Equal(time.Unix(2, 0)) {
		t.Errorf("details = %+v", d)
	}
	if empty := parseDetails("b.target", nil); empty.HasCPU || empty.HasMemory || !empty.Unit.Since.IsZero() {
		t.Errorf("missing properties = %+v", empty)
	}
}

func TestDependencies(t *testing.T) {
	c := &fakeConn{connected: true, props: map[string]map[string]any{"a.service": {
		"Requires": []string{"z.target", "b.socket"}, "Wants": []string{"b.socket", "c.service"},
		"RequiredBy": []string{"d.target"},
	}}}
	got, err := newTestDBus(c).Dependencies(t.Context(), "a.service")
	if err != nil {
		t.Fatal(err)
	}
	needs := []model.Relation{{Name: "b.socket", Kind: "requires"}, {Name: "z.target", Kind: "requires"}, {Name: "c.service", Kind: "wants"}}
	neededBy := []model.Relation{{Name: "d.target", Kind: "required by"}}
	if !slices.Equal(got.Needs, needs) || !slices.Equal(got.NeededBy, neededBy) {
		t.Errorf("got %+v", got)
	}
	if _, err := newTestDBus(c).Dependencies(t.Context(), "nope"); err == nil {
		t.Error("unknown unit must fail")
	}
}

func TestProcessTree(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("cg/system.slice/a.service/cgroup.procs", "20\n10\n999\n")
	write("cg/system.slice/a.service/sub/cgroup.procs", "30\n")
	for pid, ppid := range map[int]int{10: 1, 20: 10, 30: 20} {
		dir := filepath.Join("proc", strconv.Itoa(pid))
		write(filepath.Join(dir, "stat"), strconv.Itoa(pid)+" (a) b) S "+strconv.Itoa(ppid)+" 0\n")
		write(filepath.Join(dir, "cmdline"), "daemon\x00--id\x00"+strconv.Itoa(pid)+"\x00")
	}
	write("proc/10/cmdline", "") // a kernel-style process without arguments

	r := procReader{cgroup: filepath.Join(root, "cg"), proc: filepath.Join(root, "proc")}
	got, note := r.tree("/system.slice/a.service")
	want := []model.Process{
		{PID: 10, PPID: 1, Command: "[a) b]"},
		{PID: 20, PPID: 10, Command: "daemon --id 20", Depth: 1},
		{PID: 30, PPID: 20, Command: "daemon --id 30", Depth: 2},
	}
	if !slices.Equal(got, want) || note != "" {
		t.Errorf("tree = %+v, note %q", got, note)
	}
	if got, note := r.tree("/system.slice/gone.service"); len(got) != 0 || note != "" {
		t.Errorf("missing group = %+v, %q", got, note)
	}
}

func TestDemoIsConsistent(t *testing.T) {
	f := NewDemo(time.Now())
	units, _, err := f.Units(t.Context())
	if err != nil || len(units) == 0 {
		t.Fatal(err)
	}
	for _, u := range units {
		deps, err := f.Dependencies(t.Context(), u.Name)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range append(deps.Needs, deps.NeededBy...) {
			if _, err := f.Details(t.Context(), r.Name); err != nil {
				t.Errorf("%s points to a missing unit: %v", u.Name, err)
			}
		}
	}
}
