// Package model holds the types shared by the data sources and the UI.
package model

import (
	"strings"
	"time"
)

// Unit is one row of the unit list.
type Unit struct {
	Name        string // "ssh.service"
	Description string
	Load        string    // "loaded", "not-found", "masked", ...
	Active      string    // "active", "inactive", "failed", "activating", ...
	Sub         string    // "running", "exited", "dead", ...
	Enabled     string    // unit file state: "enabled", "disabled", "static", ...; "" if none
	Since       time.Time // when it became active; zero unless active
}

// Failed reports whether systemd considers the unit failed.
func (u Unit) Failed() bool { return u.Active == "failed" }

// Type is the unit name suffix: "service", "timer", ...
func (u Unit) Type() string { return u.Name[strings.LastIndexByte(u.Name, '.')+1:] }

// Process is one process of a unit's control group.
type Process struct {
	PID, PPID int
	Command   string
	Depth     int // nesting below the unit's top processes
}

// Details is everything shown about one unit.
type Details struct {
	Unit         Unit
	FragmentPath string
	DropIns      []string
	Result       string // service result: "success", "exit-code", ...
	MainPID      uint32
	TriggeredBy  []string

	CPUTime   time.Duration
	HasCPU    bool
	Memory    uint64
	HasMemory bool
	Tasks     uint64
	HasTasks  bool

	Processes   []Process // depth-first order
	ProcessNote string    // why Processes may be incomplete

	Taken time.Time
}

// Relation is one dependency edge, seen from the unit that was asked about.
type Relation struct {
	Name string
	Kind string // "requires", "wants", "required by", ...
}

// Dependencies are the direct neighbours of a unit.
type Dependencies struct {
	Needs    []Relation
	NeededBy []Relation

	Conflicts   []string // stopped when this unit starts, and the reverse
	ReloadsTo   []string // reloaded together with this unit
	TriggeredBy []string // sockets, timers and paths that can start it
}

// Entry is one journal line.
type Entry struct {
	Time     time.Time
	Priority int // syslog 0-7
	Unit     string
	Source   string // syslog identifier or command
	PID      string
	Message  string
}
