package systemd

import (
	"context"
	"path"
	"slices"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// criticalPatterns are units whose loss can cut remote access to a server.
var criticalPatterns = []string{
	"ssh.service", "ssh.socket", "ssh@*.service", "sshd.service", "sshd.socket", "sshd@*.service",
	"systemd-networkd.service", "systemd-networkd.socket", "NetworkManager.service",
	"networking.service", "network.target", "network-online.target", "network-pre.target",
	"systemd-resolved.service", "wpa_supplicant*.service", "ifup@*.service", "netplan-*.service",
	"dhcpcd*.service", "isc-dhcp-client*.service",
	"ufw.service", "firewalld.service", "nftables.service", "iptables.service", "netfilter-persistent.service",
	"dbus.service", "dbus.socket", "dbus-broker.service",
}

// Critical reports whether the unit is needed for networking or remote login.
func Critical(name string) bool {
	return slices.ContainsFunc(criticalPatterns, func(p string) bool {
		ok, err := path.Match(p, name)
		return ok && err == nil // the patterns are constants and tested
	})
}

const impactLimit = 500

var (
	// Stopping or restarting a unit carries over to units related these ways.
	stopKinds = []string{"required by", "requisite of", "bound by", "stops with it"}
	// Starting a unit also starts units it needs in these ways.
	startKinds = []string{"requires", "binds to", "upholds", "wants"}
)

type planner struct {
	ctx    context.Context
	m      Manager
	active map[string]bool
	cut    bool
}

// closure follows relations of the given kinds from the seeds and returns the
// units reached that pass keep, without the seeds.
func (p *planner) closure(seeds []string, kinds []string, side func(model.Dependencies) []model.Relation, keep func(string) bool) ([]string, error) {
	seen := map[string]bool{}
	for _, s := range seeds {
		seen[s] = true
	}
	var found []string
	for queue := slices.Clone(seeds); len(queue) > 0; queue = queue[1:] {
		deps, err := p.m.Dependencies(p.ctx, queue[0])
		if err != nil {
			return nil, err
		}
		for _, r := range side(deps) {
			if seen[r.Name] || !slices.Contains(kinds, r.Kind) || !keep(r.Name) {
				continue
			}
			if len(found) >= impactLimit {
				p.cut = true
				break
			}
			seen[r.Name] = true
			found = append(found, r.Name)
			queue = append(queue, r.Name)
		}
	}
	slices.Sort(found)
	return found, nil
}

// Plan estimates from the dependency properties what an action would do to
// other units. systemd has no dry run, so it is an estimate.
func Plan(ctx context.Context, m Manager, units []model.Unit, action model.Action, name string) (model.Impact, error) {
	p := &planner{ctx: ctx, m: m, active: map[string]bool{}}
	for _, u := range units {
		p.active[u.Name] = u.Active == "active" || u.Active == "activating" || u.Active == "reloading"
	}
	var out model.Impact
	deps, err := m.Dependencies(ctx, name)
	if err != nil {
		return out, err
	}
	isActive := func(n string) bool { return p.active[n] }
	inactive := func(n string) bool { return !p.active[n] }
	needs := func(d model.Dependencies) []model.Relation { return d.Needs }
	neededBy := func(d model.Dependencies) []model.Relation { return d.NeededBy }

	// starts fills Starts, and Stops with what conflicts with the started.
	starts := func() error {
		if out.Starts, err = p.closure([]string{name}, startKinds, needs, inactive); err != nil {
			return err
		}
		var conflicts []string
		for _, n := range append([]string{name}, out.Starts...) {
			d, err := m.Dependencies(ctx, n)
			if err != nil {
				return err
			}
			for _, c := range d.Conflicts {
				if c != name && isActive(c) && !slices.Contains(conflicts, c) {
					conflicts = append(conflicts, c)
				}
			}
		}
		also, err := p.closure(conflicts, stopKinds, neededBy, isActive)
		if err != nil {
			return err
		}
		out.Stops = slices.Concat(conflicts, also)
		slices.Sort(out.Stops)
		out.Stops = slices.Compact(out.Stops)
		return nil
	}

	switch action {
	case model.Start:
		err = starts()
	case model.Stop:
		out.Stops, err = p.closure([]string{name}, stopKinds, neededBy, isActive)
		for _, t := range deps.TriggeredBy {
			if isActive(t) {
				out.Notes = append(out.Notes, t+" stays active and can start it again.")
			}
		}
		for _, r := range deps.NeededBy {
			if r.Kind == "upheld by" && isActive(r.Name) {
				out.Notes = append(out.Notes, r.Name+" upholds it and will start it again.")
			}
		}
	case model.Restart:
		if out.Restarts, err = p.closure([]string{name}, stopKinds, neededBy, isActive); err == nil {
			err = starts()
		}
	case model.Reload:
		for _, n := range deps.ReloadsTo {
			if isActive(n) {
				out.Reloads = append(out.Reloads, n)
			}
		}
	case model.Enable, model.Disable:
		out.Notes = append(out.Notes, "Takes effect at the next boot. Nothing is started or stopped now.",
			"Units named by Also= in its [Install] section change with it.")
		for _, r := range deps.NeededBy {
			out.Notes = append(out.Notes, "Currently "+r.Kind+" "+r.Name+".")
		}
	}
	if err != nil {
		return model.Impact{}, err
	}
	if p.cut {
		out.Notes = append(out.Notes, "Too many units to list; the list is cut short.")
	}
	for _, n := range slices.Concat([]string{name}, out.Starts, out.Stops, out.Restarts, out.Reloads) {
		if Critical(n) && !slices.Contains(out.Critical, n) {
			out.Critical = append(out.Critical, n)
		}
	}
	return out, nil
}
