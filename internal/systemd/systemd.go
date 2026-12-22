// Package systemd is the only access to the service manager. The UI depends on
// the Manager interface, implemented over D-Bus and by a fake.
package systemd

import (
	"context"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Manager reads unit state. Phase 1 is read-only.
type Manager interface {
	// Units lists loaded units and installed unit files. Warnings describe
	// data that could not be read.
	Units(ctx context.Context) (units []model.Unit, warnings []string, err error)
	Details(ctx context.Context, name string) (model.Details, error)
	Dependencies(ctx context.Context, name string) (model.Dependencies, error)
}
