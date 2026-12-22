package journal

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// parse decodes one line of "journalctl -o json".
func parse(line []byte) (model.Entry, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return model.Entry{}, fmt.Errorf("parse journal line: %w", err)
	}
	get := func(key string) string { return field(raw[key]) }
	e := model.Entry{
		Priority: 6, // journalctl's default for lines without one
		Unit:     get("_SYSTEMD_UNIT"),
		Source:   get("SYSLOG_IDENTIFIER"),
		PID:      get("_PID"),
		Message:  get("MESSAGE"),
	}
	// Messages from PID 1 about a unit name it in UNIT.
	if u := get("UNIT"); u != "" {
		e.Unit = u
	}
	if e.Source == "" {
		e.Source = get("_COMM")
	}
	if p, err := strconv.Atoi(get("PRIORITY")); err == nil && p >= 0 && p <= 7 {
		e.Priority = p
	}
	if us, err := strconv.ParseInt(get("__REALTIME_TIMESTAMP"), 10, 64); err == nil {
		e.Time = time.UnixMicro(us)
	}
	return e, nil
}

// field reads a journal value: a string, an array of bytes for non-printable
// data, an array of strings for repeated fields, or null when too large.
func field(v json.RawMessage) string {
	if len(v) == 0 {
		return ""
	}
	if string(v) == "null" {
		return "(too long to show)"
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var numbers []int
	if json.Unmarshal(v, &numbers) == nil {
		b := make([]byte, len(numbers))
		for i, n := range numbers {
			b[i] = byte(n)
		}
		return string(b)
	}
	var values []json.RawMessage
	if json.Unmarshal(v, &values) == nil && len(values) > 0 {
		return field(values[0])
	}
	return ""
}
