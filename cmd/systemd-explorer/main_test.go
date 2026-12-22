package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/vpoluyaktov/systemd-explorer/internal/ui"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		uiErr  error
		status int
		out    string
		demo   bool
		shown  bool
	}{
		{name: "version", args: []string{"--version"}, out: "systemd-explorer dev"},
		{name: "help", args: []string{"--help"}, out: "-demo"},
		{name: "bad flag", args: []string{"--nope"}, status: 2},
		{name: "argument", args: []string{"x"}, status: 2, out: "unexpected argument"},
		{name: "demo", args: []string{"--demo"}, demo: true, shown: true},
		{name: "live", shown: true},
		{name: "ui failure", args: []string{"--demo"}, uiErr: errors.New("no terminal"), status: 1, out: "no terminal", demo: true, shown: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			shown := false
			status := run(t.Context(), tt.args, &out, &out, func(_ context.Context, o ui.Options) error {
				shown = true
				if o.Demo != tt.demo || (o.Demo && o.Root) || o.Manager == nil || o.Journal == nil ||
					(o.Controller != nil) != (o.Demo || os.Geteuid() == 0) {
					t.Errorf("options = %+v", o)
				}
				return tt.uiErr
			})
			if status != tt.status || shown != tt.shown || !strings.Contains(out.String(), tt.out) {
				t.Errorf("status %d, shown %v, output %q", status, shown, out.String())
			}
		})
	}
}
