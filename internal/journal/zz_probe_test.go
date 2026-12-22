package journal

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLive reads this machine's journal; it changes nothing.
func TestLive(t *testing.T) {
	if os.Getenv("SYSTEMD_EXPLORER_LIVE") != "1" {
		t.Skip("set SYSTEMD_EXPLORER_LIVE=1 to read the live journal")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	ch, err := Journalctl{}.Follow(ctx, Query{Priority: 6, Lines: 20})
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for b := range ch {
		if b.Err != nil {
			t.Error(b.Err)
		}
		lines += len(b.Entries)
		if b.Notice != "" {
			t.Log(b.Notice)
		}
	}
	if lines == 0 {
		t.Error("no journal lines")
	}
}
