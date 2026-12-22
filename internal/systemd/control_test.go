package systemd

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

func TestCritical(t *testing.T) {
	for _, p := range criticalPatterns {
		if _, err := path.Match(p, "x"); err != nil {
			t.Errorf("bad pattern %q: %v", p, err)
		}
	}
	for name, want := range map[string]bool{
		"ssh.service": true, "sshd.service": true, "ssh.socket": true, "ssh@1-2.service": true,
		"systemd-networkd.service": true, "NetworkManager.service": true, "wpa_supplicant@wlan0.service": true,
		"nginx.service": false, "ssh-agent.service": false, "network-helper.service": false,
	} {
		if Critical(name) != want {
			t.Errorf("Critical(%q) = %v", name, !want)
		}
	}
}

// graph builds a Fake from "unit" -> relations, with reverses filled in by hand.
func graph() (*Fake, []model.Unit) {
	rel := func(kind string, names ...string) (out []model.Relation) {
		for _, n := range names {
			out = append(out, model.Relation{Name: n, Kind: kind})
		}
		return out
	}
	f := &Fake{Deps: map[string]model.Dependencies{
		"db.service": {
			NeededBy:    slices.Concat(rel("required by", "app.service", "off.service"), rel("wanted by", "multi.target"), rel("upheld by", "keeper.service")),
			TriggeredBy: []string{"db.socket"},
			ReloadsTo:   []string{"app.service"},
		},
		"app.service":  {NeededBy: rel("stops with it", "ssh.service")},
		"web.service":  {Needs: slices.Concat(rel("requires", "lib.service"), rel("wants", "on.service"), rel("part of", "multi.target")), Conflicts: []string{"old.service"}},
		"lib.service":  {Needs: rel("requires", "base.service")},
		"old.service":  {NeededBy: rel("bound by", "older.service")},
		"ssh.service":  {},
		"base.service": {},
	}}
	var units []model.Unit
	for _, n := range []string{"db.service", "app.service", "ssh.service", "db.socket", "keeper.service", "multi.target", "on.service", "old.service", "older.service"} {
		units = append(units, model.Unit{Name: n, Active: "active"})
	}
	for _, n := range []string{"off.service", "web.service", "lib.service", "base.service"} {
		units = append(units, model.Unit{Name: n, Active: "inactive"})
	}
	return f, units
}

func TestPlan(t *testing.T) {
	f, units := graph()
	f.UnitList = units
	tests := []struct {
		action                                     model.Action
		unit                                       string
		starts, stops, restarts, reloads, critical []string
	}{
		{action: model.Stop, unit: "db.service", stops: []string{"app.service", "ssh.service"}, critical: []string{"ssh.service"}},
		{action: model.Restart, unit: "db.service", restarts: []string{"app.service", "ssh.service"}, critical: []string{"ssh.service"}},
		{action: model.Reload, unit: "db.service", reloads: []string{"app.service"}},
		{action: model.Start, unit: "web.service", starts: []string{"base.service", "lib.service"}, stops: []string{"old.service", "older.service"}},
		{action: model.Stop, unit: "ssh.service", critical: []string{"ssh.service"}},
		{action: model.Disable, unit: "db.service"},
	}
	for _, tt := range tests {
		t.Run(string(tt.action)+" "+tt.unit, func(t *testing.T) {
			got, err := Plan(t.Context(), f, units, tt.action, tt.unit)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []struct {
				name      string
				got, want []string
			}{{"starts", got.Starts, tt.starts}, {"stops", got.Stops, tt.stops}, {"restarts", got.Restarts, tt.restarts},
				{"reloads", got.Reloads, tt.reloads}, {"critical", got.Critical, tt.critical}} {
				if !slices.Equal(c.got, c.want) {
					t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
				}
			}
		})
	}
	got, _ := Plan(t.Context(), f, units, model.Stop, "db.service")
	if notes := strings.Join(got.Notes, " "); !strings.Contains(notes, "db.socket") || !strings.Contains(notes, "keeper.service") {
		t.Errorf("notes = %q", got.Notes)
	}
	if _, err := Plan(t.Context(), f, units, model.Stop, "missing.service"); err == nil {
		t.Error("an unknown unit must fail, not report no effect")
	}
}

func TestDo(t *testing.T) {
	tests := []struct {
		name   string
		action model.Action
		conn   fakeConn
		note   string
		err    string
		calls  []string
	}{
		{name: "start", action: model.Start, conn: fakeConn{jobResult: "done"}, note: "done", calls: []string{"start a.service"}},
		{name: "job fails", action: model.Restart, conn: fakeConn{jobResult: "failed"}, err: "job failed", calls: []string{"restart a.service"}},
		{name: "refused", action: model.Stop, conn: fakeConn{jobErr: errors.New("denied")}, err: "denied", calls: []string{"stop a.service"}},
		{name: "still running", action: model.Reload, conn: fakeConn{}, err: "not finished", calls: []string{"reload a.service"}},
		{name: "enable", action: model.Enable, conn: fakeConn{installable: true, changes: 1}, note: "Enabled", calls: []string{"enable a.service", "daemon-reload"}},
		{name: "enable without install", action: model.Enable, conn: fakeConn{}, err: "no [Install]", calls: []string{"enable a.service"}},
		{name: "already enabled", action: model.Enable, conn: fakeConn{installable: true}, note: "already", calls: []string{"enable a.service"}},
		{name: "disable", action: model.Disable, conn: fakeConn{changes: 2}, note: "removed: 2", calls: []string{"disable a.service", "daemon-reload"}},
		{name: "reload fails", action: model.Disable, conn: fakeConn{changes: 1, reloadErr: errors.New("boom")}, err: "boom", calls: []string{"disable a.service", "daemon-reload"}},
		{name: "unknown", action: "mask", err: "unknown action"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.conn
			c.connected = true
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			note, err := newTestDBus(&c).Do(ctx, tt.action, "a.service")
			if tt.err == "" && (err != nil || !strings.Contains(note, tt.note)) {
				t.Errorf("note %q, err %v", note, err)
			}
			if tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)) {
				t.Errorf("err %v, want %q", err, tt.err)
			}
			if !slices.Equal(c.calls, tt.calls) {
				t.Errorf("calls %q, want %q", c.calls, tt.calls)
			}
		})
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"a.service", "-.mount", `dev-disk-by\x2did.device`, "getty@tty1.service"} {
		if err := validName(ok); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{"", "../x.service", "a/b.service", ".service", "..service", "a.conf", "a b.service"} {
		if validName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckSyntax(t *testing.T) {
	good := "# c\n\n[Service]\nNice=5\nEnvironment=A=1 \\\n  B=2\nExecStart=\n"
	if p := CheckSyntax(good); len(p) != 0 {
		t.Errorf("good content: %v", p)
	}
	for _, bad := range []string{"Nice=5\n", "[Service\nNice=5\n", "[Service]\nnonsense\n", "[Service]\n=5\n"} {
		if len(CheckSyntax(bad)) == 0 {
			t.Errorf("%q accepted", bad)
		}
	}
	if Effective("# x\n[Service]\n\n") || !Effective("[Service]\nNice=1") {
		t.Error("Effective is wrong")
	}
}

// overrideSetup returns a DBus whose files all live in a temporary directory.
func overrideSetup(t *testing.T) (*DBus, *fakeConn, string) {
	t.Helper()
	dir := t.TempDir()
	original := filepath.Join(dir, "a.service")
	if err := os.WriteFile(original, []byte("[Service]\nExecStart=/bin/true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &fakeConn{connected: true, props: map[string]map[string]any{"a.service": {
		"FragmentPath": original, "DropInPaths": []string{"/other.conf"},
	}}}
	d := newTestDBus(c)
	d.unitDir = filepath.Join(dir, "etc")
	return d, c, original
}

func TestSaveOverride(t *testing.T) {
	d, c, original := overrideSetup(t)
	before, _ := os.ReadFile(original)
	o, err := d.Override(t.Context(), "a.service")
	if err != nil || o.Exists || o.Original != string(before) || len(o.Others) != 1 {
		t.Fatalf("override = %+v, %v", o, err)
	}

	if err := d.SaveOverride(t.Context(), o, "[Service]\r\nNice=5\n\n\n"); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(o.Path)
	if err != nil || string(saved) != "[Service]\nNice=5\n" {
		t.Fatalf("saved %q, %v", saved, err)
	}
	if info, _ := os.Stat(o.Path); info.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", info.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(o.Path)); len(entries) != 1 {
		t.Errorf("temporary files left: %v", entries)
	}

	// The stale o says there is no file, so it must not be overwritten.
	if err := d.SaveOverride(t.Context(), o, "[Service]\nNice=9\n"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("stale save: %v", err)
	}
	o, _ = d.Override(t.Context(), "a.service")
	if err := d.SaveOverride(t.Context(), o, "nonsense"); err == nil {
		t.Error("broken content saved")
	}
	if err := d.SaveOverride(t.Context(), o, "# nothing\n[Service]\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(o.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("override not removed: %v", err)
	}
	if after, _ := os.ReadFile(original); string(after) != string(before) {
		t.Error("the original unit file changed")
	}
	if !slices.Equal(c.calls, []string{"daemon-reload", "daemon-reload"}) {
		t.Errorf("calls = %q", c.calls)
	}
}

func TestSaveOverrideRefusesSymlink(t *testing.T) {
	d, _, original := overrideSetup(t)
	path := d.overridePath("a.service")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, path); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Override(t.Context(), "a.service"); err == nil {
		t.Error("a symlink must be refused")
	}
	if err := d.SaveOverride(t.Context(), model.Override{Unit: "a.service"}, "[Service]\nNice=1\n"); err == nil {
		t.Error("a symlink must not be written through")
	}
}

func TestVerify(t *testing.T) {
	d, _, _ := overrideSetup(t)
	// Stands in for systemd-analyze: it always prints noise, and complains
	// about, or rejects, what it finds in the drop-in.
	d.analyze = filepath.Join(t.TempDir(), "analyze")
	script := `#!/bin/sh
unit="$3"
echo "unrelated noise"
[ -f "$unit.d/override.conf" ] || exit 0
grep -q Bogus "$unit.d/override.conf" && echo "$unit.d/override.conf:2: Unknown key"
grep -q Fatal "$unit.d/override.conf" && { echo "bad unit file setting"; exit 1; }
exit 0
`
	if err := os.WriteFile(d.analyze, []byte(script), 0o700); err != nil { //nolint:gosec // executable test script
		t.Fatal(err)
	}
	o, err := d.Override(t.Context(), "a.service")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, content string
		problems      []string
		fatal         bool
	}{
		{name: "clean", content: "[Service]\nNice=1\n"},
		{name: "warning", content: "[Service]\nBogus=1\n", problems: []string{"a.service.d/override.conf:2: Unknown key"}},
		{name: "rejected", content: "[Service]\nFatal=1\n", problems: []string{"bad unit file setting"}, fatal: true},
		{name: "syntax", content: "Nice=1\n", problems: []string{`line 1: "Nice=1" comes before any [Section]`}, fatal: true},
		{name: "removal", content: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := d.Verify(t.Context(), o, tt.content)
			if err != nil || got.Fatal != tt.fatal || !slices.Equal(got.Problems, tt.problems) {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
	d.analyze = "/does/not/exist"
	if _, err := d.Verify(t.Context(), o, "[Service]\nNice=1\n"); err == nil {
		t.Error("a missing systemd-analyze must be an error, not a pass")
	}
}
