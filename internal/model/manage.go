package model

// Action is a change the user can ask for.
type Action string

// The supported actions.
const (
	Start   Action = "start"
	Stop    Action = "stop"
	Restart Action = "restart"
	Reload  Action = "reload"
	Enable  Action = "enable"
	Disable Action = "disable"
)

// Impact is what an action on a unit is expected to do to other units.
type Impact struct {
	Starts, Stops, Restarts, Reloads []string
	Notes                            []string
	Critical                         []string // remote access or networking units involved
}

// Override is the drop-in file of a unit that this program edits.
type Override struct {
	Unit     string
	Path     string // /etc/systemd/system/<unit>.d/override.conf
	Content  string
	Exists   bool
	UnitFile string   // path of the original unit file, never written
	Original string   // its content, for reference
	Others   []string // other drop-ins applied to the unit
}

// Check is the result of validating an override.
type Check struct {
	Problems []string
	Fatal    bool // systemd would reject the unit
}
