// Package explain defines the optional "why did this unit fail?" hook.
package explain

import (
	"context"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Facts is what an Explainer is told about a unit.
type Facts struct {
	Details model.Details
	Journal []model.Entry
}

// Explainer describes a failure in words. It receives copies of data and
// returns only text, so it has no way to change the system. Anything that
// later proposes a change must go through the same preview and confirmation
// as a change made by hand.
type Explainer interface {
	Explain(ctx context.Context, facts Facts) (string, error)
}
