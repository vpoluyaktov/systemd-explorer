package systemd

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Fake is an in-memory Manager for tests and --demo.
type Fake struct {
	UnitList []model.Unit
	Detail   map[string]model.Details // optional per unit
	Deps     map[string]model.Dependencies
	Warnings []string
	Err      error // returned by every call when set
}

// Units implements Manager.
func (f *Fake) Units(context.Context) ([]model.Unit, []string, error) {
	if f.Err != nil {
		return nil, nil, f.Err
	}
	return slices.Clone(f.UnitList), slices.Clone(f.Warnings), nil
}

func (f *Fake) unit(name string) (model.Unit, error) {
	if f.Err != nil {
		return model.Unit{}, f.Err
	}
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
