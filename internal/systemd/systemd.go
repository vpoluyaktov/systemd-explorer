// Package systemd is the only access to the service manager. The UI depends on
// the Manager interface, implemented over D-Bus and by a fake.
package systemd

import (
	"context"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Manager reads unit state.
type Manager interface {
	// Units lists loaded units and installed unit files. Warnings describe
	// data that could not be read.
	Units(ctx context.Context) (units []model.Unit, warnings []string, err error)
	Details(ctx context.Context, name string) (model.Details, error)
	Dependencies(ctx context.Context, name string) (model.Dependencies, error)
	// Timers lists loaded timers with the outcome of their latest run.
	Timers(ctx context.Context) (timers []model.Timer, warnings []string, err error)
	Boot(ctx context.Context) (model.Boot, error)
}

// Controller changes units. It is handed to the UI only when changes are
// allowed: as root, or against the fake.
type Controller interface {
	// Do performs the action and waits for it; the note says what happened.
	Do(ctx context.Context, action model.Action, name string) (note string, err error)
	// Override reads the unit's drop-in, which need not exist yet.
	Override(ctx context.Context, name string) (model.Override, error)
	// Verify validates new drop-in content without installing it.
	Verify(ctx context.Context, current model.Override, content string) (model.Check, error)
	// SaveOverride writes or removes the drop-in and reloads systemd. It
	// refuses if the file no longer matches current.
	SaveOverride(ctx context.Context, current model.Override, content string) error
}
