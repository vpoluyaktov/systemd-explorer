package systemd

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// monotonicNow is the clock systemd's monotonic timestamps use.
func monotonicNow() (time.Duration, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0, fmt.Errorf("read the monotonic clock: %w", err)
	}
	return time.Duration(ts.Nano()), nil
}

// Timers implements Manager.
func (d *DBus) Timers(ctx context.Context) ([]model.Timer, []string, error) {
	c, err := d.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	loaded, err := c.ListUnitsContext(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list units: %w", err)
	}
	mono, err := monotonicNow()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	var timers []model.Timer
	var warnings []string
	for _, u := range loaded {
		if !strings.HasSuffix(u.Name, ".timer") || u.LoadState == "not-found" {
			continue
		}
		p, err := c.GetAllPropertiesContext(ctx, u.Name)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", u.Name, err))
			continue
		}
		t := model.Timer{
			Name: u.Name, Activates: text(p["Unit"]), Active: u.ActiveState == "active",
			Last: timestamp(p["LastTriggerUSec"]), Next: nextElapse(p, now, mono),
		}
		if t.Activates != "" {
			run, err := c.GetAllPropertiesContext(ctx, t.Activates)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %v", t.Activates, err))
			} else {
				lastRun(&t, run)
			}
		}
		timers = append(timers, t)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("read timers: %w", err)
	}
	return timers, warnings, nil
}

// nextElapse is the earlier of the calendar and monotonic schedules.
func nextElapse(p map[string]any, now time.Time, mono time.Duration) time.Time {
	next := timestamp(p["NextElapseUSecRealtime"])
	if us, ok := measured(p["NextElapseUSecMonotonic"]); ok && us > 0 && us <= math.MaxInt64/1000 {
		at := now.Add(time.Duration(us)*time.Microsecond - mono)
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next
}

// lastRun fills in the outcome from the activated unit's properties.
func lastRun(t *model.Timer, p map[string]any) {
	state := text(p["ActiveState"])
	t.Running = state == "activating" || text(p["SubState"]) == "running"
	// systemd says "success" for units that never ran.
	if timestamp(p["ExecMainStartTimestamp"]).IsZero() && t.Last.IsZero() && state != "failed" {
		return
	}
	t.Result = text(p["Result"])
	code, _ := p["ExecMainStatus"].(int32)
	t.ExitCode = int(code)
}

// Boot implements Manager. It reads the same timestamps as
// "systemd-analyze blame", but leaves out units started again since boot.
func (d *DBus) Boot(ctx context.Context) (model.Boot, error) {
	c, err := d.connect(ctx)
	if err != nil {
		return model.Boot{}, err
	}
	var firstErr error
	manager := func(name string) time.Duration {
		// The value comes formatted, such as "@t 3856409".
		s, err := c.GetManagerPropertyContext(ctx, name)
		var us uint64
		if err == nil {
			fields := strings.Fields(s)
			if len(fields) == 0 {
				err = fmt.Errorf("empty value")
			} else {
				us, err = strconv.ParseUint(fields[len(fields)-1], 10, 63)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("read %s: %w", name, err)
		}
		return time.Duration(min(us, math.MaxInt64/1000)) * time.Microsecond
	}
	userspace := manager("UserspaceTimestampMonotonic")
	finish := manager("FinishTimestampMonotonic")
	if firstErr != nil {
		return model.Boot{}, firstErr
	}
	// In a container the monotonic clock is the host's, so the time before
	// userspace is the host's uptime and not part of this boot.
	virt, err := c.GetManagerPropertyContext(ctx, "Virtualization")
	if err != nil {
		return model.Boot{}, fmt.Errorf("read Virtualization: %w", err)
	}
	boot := model.Boot{Finished: finish > 0, Container: isContainer(strings.Trim(virt, `"`))}
	if !boot.Container {
		boot.Kernel = userspace
	}
	if boot.Finished {
		boot.Userspace = finish - userspace
	}

	loaded, err := c.ListUnitsContext(ctx)
	if err != nil {
		return model.Boot{}, fmt.Errorf("list units: %w", err)
	}
	stamp := func(unit, key string) time.Duration {
		p, err := c.GetUnitPropertyContext(ctx, unit, key)
		if err != nil {
			return 0 // the unit went away, or never had one
		}
		us, _ := p.Value.Value().(uint64)
		return time.Duration(min(us, math.MaxInt64/1000)) * time.Microsecond
	}
	for _, u := range loaded {
		began := stamp(u.Name, "InactiveExitTimestampMonotonic")
		if began == 0 {
			continue
		}
		if boot.Finished && began > finish {
			boot.Later++
			continue
		}
		// A unit that finished without staying active left again instead.
		done := stamp(u.Name, "ActiveEnterTimestampMonotonic")
		if done < began {
			done = stamp(u.Name, "InactiveEnterTimestampMonotonic")
		}
		// Boot finishes only when its jobs are done, so a later time comes from
		// an automatic restart, which does not reset when the start began.
		if boot.Finished && done > finish {
			boot.Later++
			continue
		}
		if done > began {
			boot.Units = append(boot.Units, model.BootUnit{Name: u.Name, Took: done - began, Began: max(0, began-userspace)})
		}
	}
	if err := ctx.Err(); err != nil {
		return model.Boot{}, fmt.Errorf("read boot times: %w", err)
	}
	slowestFirst(boot.Units)
	return boot, nil
}

// isContainer matches the container names of systemd-detect-virt.
func isContainer(virt string) bool {
	switch virt {
	case "openvz", "lxc", "lxc-libvirt", "systemd-nspawn", "docker", "podman", "rkt", "wsl", "proot", "pouch", "container-other":
		return true
	}
	return false
}

func slowestFirst(units []model.BootUnit) {
	slices.SortFunc(units, func(a, b model.BootUnit) int {
		return cmp.Or(cmp.Compare(b.Took, a.Took), cmp.Compare(a.Name, b.Name))
	})
}
