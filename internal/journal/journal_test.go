package journal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name, line string
		want       model.Entry
	}{
		{"plain", `{"MESSAGE":"hi","PRIORITY":"3","_SYSTEMD_UNIT":"a.service","SYSLOG_IDENTIFIER":"a","_PID":"5","__REALTIME_TIMESTAMP":"1000000"}`,
			model.Entry{Message: "hi", Priority: 3, Unit: "a.service", Source: "a", PID: "5", Time: time.Unix(1, 0)}},
		{"bytes, no priority, comm", `{"MESSAGE":[104,105],"_COMM":"c"}`, model.Entry{Message: "hi", Priority: 6, Source: "c"}},
		{"too large", `{"MESSAGE":null,"PRIORITY":"9"}`, model.Entry{Message: "(too long to show)", Priority: 6}},
		{"repeated field, from PID 1", `{"MESSAGE":["one","two"],"_SYSTEMD_UNIT":"init.scope","UNIT":"b.service"}`,
			model.Entry{Message: "one", Priority: 6, Unit: "b.service"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parse([]byte(tt.line))
			if err != nil || got != tt.want {
				t.Errorf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
	if _, err := parse([]byte("not json")); err == nil {
		t.Error("garbage must fail")
	}
}

func TestArguments(t *testing.T) {
	got := arguments(Query{Unit: "-.mount", Priority: 4, Lines: 10})
	for _, want := range []string{"--unit=-.mount", "--priority=4", "--lines=10", "--follow", "--output=json"} {
		if !slices.Contains(got, want) {
			t.Errorf("%v lacks %s", got, want)
		}
	}
	if strings.Contains(strings.Join(arguments(Query{}), " "), "--unit") {
		t.Error("whole system must not filter by unit")
	}
}

const hint = "Hint: You are currently not seeing messages from other users and the system."

// script stands in for journalctl. Like the real one it prints the access hint
// only without JSON output; probe is what it does then.
func script(t *testing.T, probe, body string) Journalctl {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journalctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncase \"$*\" in *--output=json*) ;; *) "+probe+"; exit ;; esac\n"+body), 0o700); err != nil { //nolint:gosec // executable test script
		t.Fatal(err)
	}
	return Journalctl{Path: path}
}

func collect(t *testing.T, ch <-chan Batch) (entries []model.Entry, notices []string, errs []error) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case b, ok := <-ch:
			if !ok {
				return
			}
			entries = append(entries, b.Entries...)
			if b.Notice != "" {
				notices = append(notices, b.Notice)
			}
			if b.Err != nil {
				errs = append(errs, b.Err)
			}
		case <-timeout:
			t.Fatal("stream did not end")
		}
	}
}

func TestFollow(t *testing.T) {
	j := script(t, "echo '"+hint+"' >&2", `echo '{"MESSAGE":"one"}'
echo 'broken'
echo '{"MESSAGE":"two"}'
exit 0
`)
	ch, err := j.Follow(t.Context(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	entries, notices, errs := collect(t, ch)
	if len(entries) != 3 || entries[0].Message != "one" || entries[2].Message != "two" {
		t.Errorf("entries = %+v", entries)
	}
	if !slices.Equal(notices, []string{Restricted}) {
		t.Errorf("notices = %v", notices)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "stopped") {
		t.Errorf("errs = %v", errs)
	}
}

func TestFollowFailure(t *testing.T) {
	refuse := "echo 'No journal files were opened due to insufficient permissions.' >&2"
	ch, err := script(t, refuse, refuse+"\nexit 1\n").Follow(t.Context(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	_, notices, errs := collect(t, ch)
	if len(notices) != 1 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "insufficient permissions") {
		t.Errorf("notices %v, errs %v", notices, errs)
	}
	if _, err := (Journalctl{Path: "/does/not/exist"}).Follow(t.Context(), Query{}); err == nil {
		t.Error("missing journalctl must fail")
	}
}

func TestFollowCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ch, err := script(t, "true", "echo '{\"MESSAGE\":\"one\"}'\nexec sleep 60\n").Follow(ctx, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if b := <-ch; len(b.Entries) != 1 {
		t.Fatalf("batch = %+v", b)
	}
	cancel()
	if _, _, errs := collect(t, ch); len(errs) != 0 {
		t.Errorf("cancelling is not an error: %v", errs)
	}
}

func TestRestricted(t *testing.T) {
	tests := []struct {
		name, probe string
		limited     bool
		fails       bool
	}{
		{name: "full access", probe: "true"},
		{name: "own lines only", probe: "echo '" + hint + "' >&2", limited: true},
		{name: "probe fails", probe: "exit 3", fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limited, err := restricted(t.Context(), script(t, tt.probe, "").Path)
			if limited != tt.limited || (err != nil) != tt.fails {
				t.Errorf("limited %v, err %v", limited, err)
			}
		})
	}
}

func TestFakeFilters(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ch, err := NewDemo(time.Now()).Follow(ctx, Query{Unit: "backup.service", Priority: 3, Lines: 2})
	if err != nil {
		t.Fatal(err)
	}
	b := <-ch
	cancel()
	if len(b.Entries) != 2 || b.Entries[1].Unit != "backup.service" {
		t.Errorf("batch = %+v", b)
	}
	if _, ok := <-ch; ok {
		t.Error("channel must close")
	}
}
