package ui

import (
	"testing"
	"time"

	"github.com/unxed/vtinput"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

func TestTimersDialog(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("Units (12 of 17)")
	h.press(0, 't')
	h.see("Timers", "Next run", "backup.timer", "exit-code 32", "man-db.timer", "success")
	// Failed timers come first, the sooner one on top; Enter shows its unit.
	h.key(vtinput.VK_RETURN)
	h.see("Journal: certbot-renew.service")
	if h.a.selected != "certbot-renew.service" {
		t.Fatalf("selected %q", h.a.selected)
	}
}

func TestBootDialog(t *testing.T) {
	h := start(t, 80, 24, demo())
	h.see("Units (12 of 17)")
	h.press(0, 'b')
	h.see("Boot analysis", "Boot took 23.1s", "9.4s", "████████████████████", "docker.service", "Left out: 1")
	h.key(vtinput.VK_DOWN)
	h.key(vtinput.VK_RETURN)
	h.see("Journal: postgresql.service")
}

func TestBarAndTimes(t *testing.T) {
	if bar(0, time.Second) != "" || bar(time.Second, 0) != "" || bar(time.Millisecond, time.Hour) != "▏" {
		t.Error("bar edges")
	}
	if got := len([]rune(bar(time.Second, time.Second))); got != barWidth {
		t.Errorf("full bar = %d cells", got)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.Local)
	if when(time.Time{}, now) != "-" || until(time.Time{}, now) != "-" || until(now.Add(-time.Second), now) != "due" {
		t.Error("missing and past times")
	}
	if when(now.AddDate(-1, 0, 0), now) != "2025-06-01" {
		t.Error("another year must be shown")
	}
	if _, style := result(model.Timer{Result: "exit-code", Running: true}); style != styleOK {
		t.Error("a running unit is not failed")
	}
}
