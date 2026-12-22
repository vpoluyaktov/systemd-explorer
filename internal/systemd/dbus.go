package systemd

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// conn is the part of *dbus.Conn used here.
type conn interface {
	ListUnitsContext(ctx context.Context) ([]dbus.UnitStatus, error)
	ListUnitFilesContext(ctx context.Context) ([]dbus.UnitFile, error)
	GetUnitPropertyContext(ctx context.Context, unit, property string) (*dbus.Property, error)
	GetAllPropertiesContext(ctx context.Context, unit string) (map[string]any, error)
	StartUnitContext(ctx context.Context, name, mode string, ch chan<- string) (int, error)
	StopUnitContext(ctx context.Context, name, mode string, ch chan<- string) (int, error)
	RestartUnitContext(ctx context.Context, name, mode string, ch chan<- string) (int, error)
	ReloadUnitContext(ctx context.Context, name, mode string, ch chan<- string) (int, error)
	EnableUnitFilesContext(ctx context.Context, files []string, runtime, force bool) (bool, []dbus.EnableUnitFileChange, error)
	DisableUnitFilesContext(ctx context.Context, files []string, runtime bool) ([]dbus.DisableUnitFileChange, error)
	ReloadContext(ctx context.Context) error
	GetManagerPropertyContext(ctx context.Context, name string) (string, error)
	Connected() bool
	Close()
}

// DBus reaches the system service manager over D-Bus.
type DBus struct {
	mu    sync.Mutex
	conn  conn
	dial  func(context.Context) (conn, error)
	procs procReader

	unitDir string // where overrides are written
	analyze string // the systemd-analyze command
}

// NewDBus returns a Manager for the running system. It connects on first use.
func NewDBus() *DBus {
	return &DBus{
		dial: func(ctx context.Context) (conn, error) {
			// The connection outlives the request that opened it.
			c, err := dbus.NewWithContext(context.WithoutCancel(ctx))
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		procs:   procReader{cgroup: "/sys/fs/cgroup", proc: "/proc"},
		unitDir: "/etc/systemd/system",
		analyze: "systemd-analyze",
	}
}

// Close releases the connection.
func (d *DBus) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		d.conn.Close()
		d.conn = nil
	}
}

func (d *DBus) connect(ctx context.Context) (conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil && d.conn.Connected() {
		return d.conn, nil
	}
	if d.conn != nil {
		d.conn.Close()
		d.conn = nil
	}
	c, err := d.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect to systemd: %w", err)
	}
	d.conn = c
	return c, nil
}

// Units implements Manager.
func (d *DBus) Units(ctx context.Context) ([]model.Unit, []string, error) {
	c, err := d.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	loaded, err := c.ListUnitsContext(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list units: %w", err)
	}
	var warnings []string
	files, err := c.ListUnitFilesContext(ctx)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("Enabled-at-boot states unavailable: %v", err))
	}
	units := merge(loaded, files)

	var failed int
	var firstErr error
	property := func(name, key string) any {
		p, err := c.GetUnitPropertyContext(ctx, name, key)
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		return p.Value.Value()
	}
	for i := range units {
		u := &units[i]
		if u.Active == "active" || u.Active == "reloading" {
			u.Since = timestamp(property(u.Name, "ActiveEnterTimestamp"))
		}
		// Instances have no unit file of their own in the list.
		if u.Enabled == "" && u.Load == "loaded" && strings.Contains(u.Name, "@") {
			u.Enabled = text(property(u.Name, "UnitFileState"))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("list units: %w", err)
	}
	// A unit can vanish between listing and reading it; report only the count.
	if failed > 0 {
		warnings = append(warnings, fmt.Sprintf("%d unit properties could not be read: %v", failed, firstErr))
	}
	return units, warnings, nil
}

// merge combines loaded units with installed but unloaded unit files.
// Templates (name@.service) are not units and are left out.
func merge(loaded []dbus.UnitStatus, files []dbus.UnitFile) []model.Unit {
	states := make(map[string]string, len(files))
	for _, f := range files {
		states[filepath.Base(f.Path)] = f.Type
	}
	seen := make(map[string]bool, len(loaded))
	units := make([]model.Unit, 0, len(loaded)+len(files))
	for _, s := range loaded {
		seen[s.Name] = true
		// Units that others mention but nobody installed are noise.
		if s.LoadState == "not-found" && s.ActiveState == "inactive" {
			continue
		}
		units = append(units, model.Unit{
			Name: s.Name, Description: s.Description, Load: s.LoadState,
			Active: s.ActiveState, Sub: s.SubState, Enabled: states[s.Name],
		})
	}
	for name, state := range states {
		// An alias is another name for a unit already listed.
		if seen[name] || state == "alias" || strings.Contains(name, "@.") {
			continue
		}
		units = append(units, model.Unit{Name: name, Load: "not loaded", Active: "inactive", Sub: "dead", Enabled: state})
	}
	slices.SortFunc(units, func(a, b model.Unit) int { return strings.Compare(a.Name, b.Name) })
	return units
}

func (d *DBus) properties(ctx context.Context, name string) (map[string]any, error) {
	c, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	props, err := c.GetAllPropertiesContext(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return props, nil
}

// Details implements Manager.
func (d *DBus) Details(ctx context.Context, name string) (model.Details, error) {
	props, err := d.properties(ctx, name)
	if err != nil {
		return model.Details{}, err
	}
	det := parseDetails(name, props)
	det.Taken = time.Now()
	if group := text(props["ControlGroup"]); group != "" {
		det.Processes, det.ProcessNote = d.procs.tree(group)
	}
	return det, nil
}

func parseDetails(name string, p map[string]any) model.Details {
	det := model.Details{
		Unit: model.Unit{
			Name:        name,
			Description: text(p["Description"]),
			Load:        text(p["LoadState"]),
			Active:      text(p["ActiveState"]),
			Sub:         text(p["SubState"]),
			Enabled:     text(p["UnitFileState"]),
		},
		FragmentPath: text(p["FragmentPath"]),
		DropIns:      list(p["DropInPaths"]),
		Result:       text(p["Result"]),
		TriggeredBy:  list(p["TriggeredBy"]),
	}
	if det.Unit.Active == "active" || det.Unit.Active == "reloading" {
		det.Unit.Since = timestamp(p["ActiveEnterTimestamp"])
	}
	det.MainPID, _ = p["MainPID"].(uint32)
	// systemd reports "not measured" as the largest uint64.
	if v, ok := measured(p["CPUUsageNSec"]); ok && v <= math.MaxInt64 {
		det.CPUTime, det.HasCPU = time.Duration(v), true
	}
	det.Memory, det.HasMemory = measured(p["MemoryCurrent"])
	det.Tasks, det.HasTasks = measured(p["TasksCurrent"])
	return det
}

// Dependencies implements Manager.
func (d *DBus) Dependencies(ctx context.Context, name string) (model.Dependencies, error) {
	props, err := d.properties(ctx, name)
	if err != nil {
		return model.Dependencies{}, err
	}
	return parseDependencies(props), nil
}

var (
	needsKeys = []struct{ property, kind string }{
		{"Requires", "requires"}, {"Requisite", "requisite"}, {"BindsTo", "binds to"},
		{"PartOf", "part of"}, {"Upholds", "upholds"}, {"Wants", "wants"},
	}
	neededByKeys = []struct{ property, kind string }{
		{"RequiredBy", "required by"}, {"RequisiteOf", "requisite of"}, {"BoundBy", "bound by"},
		{"ConsistsOf", "stops with it"}, {"UpheldBy", "upheld by"}, {"WantedBy", "wanted by"},
	}
)

func parseDependencies(p map[string]any) model.Dependencies {
	collect := func(keys []struct{ property, kind string }) []model.Relation {
		var out []model.Relation
		seen := map[string]bool{}
		for _, k := range keys {
			names := slices.Clone(list(p[k.property]))
			slices.Sort(names)
			for _, n := range names {
				// Keys are ordered strongest first; list each unit once.
				if !seen[n] {
					seen[n] = true
					out = append(out, model.Relation{Name: n, Kind: k.kind})
				}
			}
		}
		return out
	}
	return model.Dependencies{
		Needs: collect(needsKeys), NeededBy: collect(neededByKeys),
		Conflicts:   slices.Concat(list(p["Conflicts"]), list(p["ConflictedBy"])),
		ReloadsTo:   list(p["PropagatesReloadTo"]),
		TriggeredBy: list(p["TriggeredBy"]),
	}
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func list(v any) []string {
	s, _ := v.([]string)
	return s
}

func measured(v any) (uint64, bool) {
	n, ok := v.(uint64)
	return n, ok && n != math.MaxUint64
}

// timestamp converts systemd's microseconds since the epoch; 0 means never.
func timestamp(v any) time.Time {
	n, ok := measured(v)
	if !ok || n == 0 || n > math.MaxInt64 {
		return time.Time{}
	}
	return time.UnixMicro(int64(n))
}
