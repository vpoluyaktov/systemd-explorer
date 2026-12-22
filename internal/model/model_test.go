package model

import (
	"slices"
	"strings"
	"testing"
)

func TestSelect(t *testing.T) {
	units := []Unit{
		{Name: "ssh.service", Description: "Secure Shell", Active: "active"},
		{Name: "apt.timer", Active: "active"},
		{Name: "data.mount", Active: "failed"},
		{Name: "Zed.service", Active: "failed"},
		{Name: "cron.service", Active: "inactive"},
	}
	tests := []struct {
		name   string
		filter Filter
		want   []string
	}{
		{"default: services and any failed, failed first", Filter{}, []string{"data.mount", "Zed.service", "cron.service", "ssh.service"}},
		{"all types", Filter{Type: TypeAll}, []string{"data.mount", "Zed.service", "apt.timer", "cron.service", "ssh.service"}},
		{"one type hides other failures", Filter{Type: "timer"}, []string{"apt.timer"}},
		{"state", Filter{State: "failed"}, []string{"data.mount", "Zed.service"}},
		{"search name", Filter{Search: "CRON"}, []string{"cron.service"}},
		{"search description", Filter{Search: "shell"}, []string{"ssh.service"}},
		{"no match", Filter{Search: "nothing"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, u := range Select(units, tt.filter) {
				got = append(got, u.Name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(tt.want, " "))
			}
		})
	}
	if Select(nil, Filter{}) != nil {
		t.Error("empty input must give no rows")
	}
}

func TestUnitType(t *testing.T) {
	for name, want := range map[string]string{"a.b.service": "service", "-.mount": "mount", "odd": "odd"} {
		if got := (Unit{Name: name}).Type(); got != want {
			t.Errorf("Type(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestClean(t *testing.T) {
	if got := Clean("a\x1b[31mb\tc\u202e"); got != "a[31mb c" {
		t.Errorf("Clean = %q", got)
	}
}
