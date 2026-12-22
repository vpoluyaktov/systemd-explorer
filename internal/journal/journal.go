// Package journal reads the systemd journal through journalctl; the sdjournal
// library would need cgo.
package journal

import (
	"context"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Query selects journal lines.
type Query struct {
	Unit     string // "" for the whole system
	Priority int    // highest syslog level shown, 0-7
	Lines    int    // how much history to start with
}

// Batch is a group of new lines, or news about the stream.
type Batch struct {
	Entries []model.Entry
	Notice  string // why lines may be missing
	Err     error  // the stream failed
}

// Reader follows the journal. The channel is closed when the stream ends or
// ctx is cancelled.
type Reader interface {
	Follow(ctx context.Context, q Query) (<-chan Batch, error)
}

// PriorityNames are the syslog levels in order.
var PriorityNames = []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}
