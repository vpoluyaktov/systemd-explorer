package systemd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Fake is an in-memory Manager for tests and --demo.
type Fake struct {
	UnitList  []model.Unit
	Detail    map[string]model.Details // optional per unit
	Deps      map[string]model.Dependencies
	Warnings  []string
	TimerList []model.Timer
	BootData  model.Boot
	Err       error // returned by every call when set
	DoErr     error // returned by changes when set

	mu        sync.Mutex
	overrides map[string]string
	calls     []string
}

// Units implements Manager.
func (f *Fake) Units(context.Context) ([]model.Unit, []string, error) {
	if f.Err != nil {
		return nil, nil, f.Err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.UnitList), slices.Clone(f.Warnings), nil
}

func (f *Fake) unit(name string) (model.Unit, error) {
	if f.Err != nil {
		return model.Unit{}, f.Err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.UnitList {
		if u.Name == name {
			return u, nil
		}
	}
	return model.Unit{}, fmt.Errorf("unit %s not found", name)
}

// Details implements Manager.
func (f *Fake) Details(_ context.Context, name string) (model.Details, error) {
	u, err := f.unit(name)
	if err != nil {
		return model.Details{}, err
	}
	d := f.Detail[name]
	d.Unit = u
	d.Taken = time.Now()
	if d.HasCPU && u.Active == "active" {
		// Grow steadily so that the CPU percentage is visible.
		d.CPUTime += time.Duration(d.Taken.UnixNano()%int64(time.Hour)) / 50
	}
	return d, nil
}

// Dependencies implements Manager.
func (f *Fake) Dependencies(_ context.Context, name string) (model.Dependencies, error) {
	if _, err := f.unit(name); err != nil {
		return model.Dependencies{}, err
	}
	return f.Deps[name], nil
}

// Timers implements Manager.
func (f *Fake) Timers(context.Context) ([]model.Timer, []string, error) {
	if f.Err != nil {
		return nil, nil, f.Err
	}
	return slices.Clone(f.TimerList), nil, nil
}

// Boot implements Manager.
func (f *Fake) Boot(context.Context) (model.Boot, error) {
	if f.Err != nil {
		return model.Boot{}, f.Err
	}
	b := f.BootData
	b.Units = slices.Clone(b.Units)
	return b, nil
}

// Calls lists the changes made, such as "stop ssh.service".
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Do implements Controller by changing the states in memory.
func (f *Fake) Do(_ context.Context, action model.Action, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.DoErr != nil {
		return "", f.DoErr
	}
	i := slices.IndexFunc(f.UnitList, func(u model.Unit) bool { return u.Name == name })
	if i < 0 {
		return "", fmt.Errorf("unit %s not found", name)
	}
	f.calls = append(f.calls, string(action)+" "+name)
	u := &f.UnitList[i]
	switch action {
	case model.Start, model.Restart:
		u.Active, u.Sub, u.Since = "active", "running", time.Now()
	case model.Stop:
		u.Active, u.Sub, u.Since = "inactive", "dead", time.Time{}
	case model.Enable:
		u.Enabled = "enabled"
	case model.Disable:
		u.Enabled = "disabled"
	}
	return fmt.Sprintf("%s %s: done.", action, name), nil
}

// Override implements Controller.
func (f *Fake) Override(_ context.Context, name string) (model.Override, error) {
	if _, err := f.unit(name); err != nil {
		return model.Override{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	content, exists := f.overrides[name]
	return model.Override{
		Unit: name, Path: "/etc/systemd/system/" + name + ".d/override.conf",
		Content: content, Exists: exists, UnitFile: "/usr/lib/systemd/system/" + name,
		Original: "[Unit]\nDescription=Made-up unit file of " + name + "\n\n[Service]\nExecStart=/usr/bin/true\n",
	}, nil
}

// Verify implements Controller. Keys starting with Bogus stand for mistakes.
func (f *Fake) Verify(_ context.Context, _ model.Override, content string) (model.Check, error) {
	if problems := CheckSyntax(content); len(problems) > 0 {
		return model.Check{Problems: problems, Fatal: true}, nil
	}
	if strings.Contains(content, "\nBogus") {
		return model.Check{Problems: []string{"Unknown key name 'Bogus', ignoring."}}, nil
	}
	return model.Check{}, nil
}

// SaveOverride implements Controller.
func (f *Fake) SaveOverride(_ context.Context, current model.Override, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.DoErr != nil {
		return f.DoErr
	}
	f.calls = append(f.calls, "override "+current.Unit)
	if f.overrides == nil {
		f.overrides = map[string]string{}
	}
	if content = Normalize(content); Effective(content) {
		f.overrides[current.Unit] = content
	} else {
		delete(f.overrides, current.Unit)
	}
	return nil
}

// NewDemo returns a small made-up server with two failed units.
func NewDemo(now time.Time) *Fake {
	f := &Fake{Detail: map[string]model.Details{}, Deps: map[string]model.Dependencies{}}
	add := func(name, desc, active, sub, enabled string, up time.Duration) {
		u := model.Unit{Name: name, Description: desc, Load: "loaded", Active: active, Sub: sub, Enabled: enabled}
		if up > 0 {
			u.Since = now.Add(-up)
		}
		f.UnitList = append(f.UnitList, u)
		d := model.Details{FragmentPath: "/usr/lib/systemd/system/" + name, Result: "success"}
		if active == "failed" {
			d.Result = "exit-code"
		}
		f.Detail[name] = d
	}
	const day = 24 * time.Hour
	add("backup.service", "Nightly backup to the NAS", "failed", "failed", "static", 0)
	add("certbot-renew.service", "Renew TLS certificates", "failed", "failed", "static", 0)
	add("cron.service", "Regular background program processing daemon", "active", "running", "enabled", 12*day)
	add("docker.service", "Docker Application Container Engine", "active", "running", "enabled", 3*day+5*time.Hour)
	add("nginx.service", "A high performance web server", "active", "running", "enabled", 5*time.Hour)
	add("postgresql.service", "PostgreSQL RDBMS", "active", "exited", "enabled", 12*day)
	add("ssh.service", "OpenBSD Secure Shell server", "active", "running", "enabled", 12*day)
	add("systemd-networkd.service", "Network Configuration", "active", "running", "enabled", 12*day)
	add("bluetooth.service", "Bluetooth service", "inactive", "dead", "disabled", 0)
	add("apport.service", "Crash report service", "inactive", "dead", "masked", 0)
	add("fstrim.service", "Discard unused filesystem blocks", "inactive", "dead", "static", 0)
	add("man-db.service", "Daily man-db regeneration", "inactive", "dead", "static", 0)
	add("backup.timer", "Run the nightly backup", "active", "waiting", "enabled", 12*day)
	add("docker.socket", "Docker Socket for the API", "active", "listening", "enabled", 12*day)
	add("network.target", "Network", "active", "active", "static", 12*day)
	add("basic.target", "Basic System", "active", "active", "static", 12*day)
	add("-.mount", "Root Mount", "active", "mounted", "generated", 12*day)

	nginx := f.Detail["nginx.service"]
	nginx.MainPID, nginx.CPUTime, nginx.HasCPU = 812, 42*time.Second, true
	nginx.Memory, nginx.HasMemory, nginx.Tasks, nginx.HasTasks = 23<<20, true, 5, true
	nginx.DropIns = []string{"/etc/systemd/system/nginx.service.d/override.conf"}
	nginx.Processes = []model.Process{
		{PID: 812, PPID: 1, Command: "nginx: master process /usr/sbin/nginx"},
		{PID: 813, PPID: 812, Command: "nginx: worker process", Depth: 1},
		{PID: 814, PPID: 812, Command: "nginx: worker process", Depth: 1},
	}
	f.Detail["nginx.service"] = nginx

	f.TimerList = []model.Timer{
		{Name: "backup.timer", Activates: "backup.service", Active: true, Last: now.Add(-4 * time.Hour), Next: now.Add(20 * time.Hour), Result: "exit-code", ExitCode: 32},
		{Name: "certbot-renew.timer", Activates: "certbot-renew.service", Active: true, Last: now.Add(-time.Hour), Next: now.Add(11 * time.Hour), Result: "exit-code", ExitCode: 1},
		{Name: "fstrim.timer", Activates: "fstrim.service", Active: true, Last: now.Add(-36 * time.Hour), Next: now.Add(5 * 24 * time.Hour), Result: "success"},
		{Name: "man-db.timer", Activates: "man-db.service", Active: true, Next: now.Add(3 * time.Hour)},
	}
	f.BootData = model.Boot{Finished: true, Kernel: 2100 * time.Millisecond, Userspace: 21 * time.Second, Later: 1, Units: []model.BootUnit{
		{Name: "docker.service", Took: 9400 * time.Millisecond, Began: 6 * time.Second},
		{Name: "postgresql.service", Took: 4200 * time.Millisecond, Began: 7 * time.Second},
		{Name: "systemd-networkd.service", Took: 1800 * time.Millisecond, Began: 2 * time.Second},
		{Name: "nginx.service", Took: 600 * time.Millisecond, Began: 9 * time.Second},
		{Name: "ssh.service", Took: 140 * time.Millisecond, Began: 8 * time.Second},
		{Name: "cron.service", Took: 12 * time.Millisecond, Began: 8 * time.Second},
	}}

	link := func(from, kind, to, reverse string) {
		d := f.Deps[from]
		d.Needs = append(d.Needs, model.Relation{Name: to, Kind: kind})
		f.Deps[from] = d
		r := f.Deps[to]
		r.NeededBy = append(r.NeededBy, model.Relation{Name: from, Kind: reverse})
		f.Deps[to] = r
	}
	link("nginx.service", "requires", "basic.target", "required by")
	link("nginx.service", "wants", "network.target", "wanted by")
	link("ssh.service", "requires", "basic.target", "required by")
	link("docker.service", "requires", "docker.socket", "required by")
	link("docker.service", "wants", "network.target", "wanted by")
	link("basic.target", "requires", "-.mount", "required by")
	link("backup.service", "requires", "-.mount", "required by")
	link("network.target", "wants", "systemd-networkd.service", "wanted by")
	return f
}
