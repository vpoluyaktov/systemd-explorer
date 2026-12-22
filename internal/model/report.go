package model

import "time"

// Timer is a timer unit and the latest run of what it activates.
type Timer struct {
	Name      string
	Activates string
	Active    bool      // the timer itself is waiting or elapsing
	Last      time.Time // zero: not triggered since it was tracked
	Next      time.Time // zero: nothing scheduled
	Result    string    // of the activated unit: "success", "exit-code", ...; "" if it has not run
	ExitCode  int
	Running   bool // the activated unit is running now
}

// Failed reports whether the latest run went wrong.
func (t Timer) Failed() bool { return !t.Running && t.Result != "" && t.Result != "success" }

// BootUnit is how long one unit took to start during boot.
type BootUnit struct {
	Name  string
	Took  time.Duration
	Began time.Duration // after userspace started
}

// Boot is what is known about the last boot.
type Boot struct {
	Finished  bool
	Kernel    time.Duration // including the initrd; zero in a container
	Container bool
	Userspace time.Duration
	Units     []BootUnit // slowest first
	Later     int        // units (re)started after boot, whose boot time is gone
}
