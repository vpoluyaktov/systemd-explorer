package ui

import (
	"strings"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// sanitize makes one line of untrusted unit or log text safe to draw.
func sanitize(s string) string { return model.Clean(s) }

// escapeHotkey protects text shown by vtui widgets that treat '&' as a hotkey marker.
func escapeHotkey(s string) string {
	return strings.ReplaceAll(sanitize(s), "&", "&&")
}
