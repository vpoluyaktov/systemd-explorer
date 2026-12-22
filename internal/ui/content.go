package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

type lineStyle int

const (
	styleText lineStyle = iota
	styleHeading
	styleError
	styleWarning
	styleOK
	styleLogError
	styleLogWarning
	styleLogNotice
	styleLogDebug
	styleDormant
)

// line is one logical line of a text pane, wrapped at draw time.
type line struct {
	text   string
	indent int
	style  lineStyle
}

type document []line

func (d *document) add(style lineStyle, indent int, format string, args ...any) {
	text := format
	if len(args) > 0 {
		text = fmt.Sprintf(format, args...)
	}
	*d = append(*d, line{text: sanitize(text), indent: indent, style: style})
}

func (d *document) heading(title string) {
	*d = append(*d, line{})
	d.add(styleHeading, 0, "%s", title)
}

func (d *document) field(name, value string) {
	if value != "" {
		d.add(styleText, 1, "%s: %s", name, value)
	}
}

// duration is a compact "3d 4h", "5h 12m" or "40s".
func duration(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", d/(24*time.Hour), d%(24*time.Hour)/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", d/time.Hour, d%time.Hour/time.Minute)
	case d >= time.Minute:
		return fmt.Sprintf("%dm %ds", d/time.Minute, d%time.Minute/time.Second)
	}
	return fmt.Sprintf("%ds", d/time.Second)
}

func size(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v, exp := float64(n)/unit, 0
	for v >= unit && exp < 3 {
		v /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", v, "KMGT"[exp])
}

func activeStyle(active string) lineStyle {
	switch active {
	case "failed":
		return styleError
	case "active":
		return styleOK
	}
	return styleText
}

func (a *app) detailsDocument() document {
	var d document
	switch {
	case a.selected == "":
		if a.unitsErr != nil {
			d.add(styleError, 0, "Cannot list units: %v", a.unitsErr)
		} else if a.listed {
			d.add(styleText, 0, "No unit matches the filter. Esc clears the search, F4 changes the filter.")
		} else {
			d.add(styleText, 0, "Loading...")
		}
		return d
	case a.detailsErr != nil:
		d.add(styleHeading, 0, "%s", a.selected)
		d.add(styleError, 0, "Cannot read details: %v", a.detailsErr)
		return d
	case a.details.Unit.Name != a.selected:
		d.add(styleHeading, 0, "%s", a.selected)
		d.add(styleText, 0, "Loading...")
		return d
	}

	det := a.details
	u := det.Unit
	d.add(styleHeading, 0, "%s", u.Name)
	if u.Description != "" {
		d.add(styleText, 0, "%s", u.Description)
	}
	d.add(activeStyle(u.Active), 0, "State: %s (%s)", u.Active, u.Sub)
	if det.Result != "" && det.Result != "success" {
		d.add(styleWarning, 0, "Result: %s", det.Result)
	}
	if !u.Since.IsZero() {
		d.add(styleText, 1, "Up: %s, since %s", duration(det.Taken.Sub(u.Since)), u.Since.Format("Jan 02 15:04:05"))
	}
	d.field("At boot", u.Enabled)
	if u.Load != "loaded" {
		d.field("Load", u.Load)
	}

	d.heading("Resources")
	if det.HasCPU {
		percent := ""
		if a.hasPercent {
			percent = fmt.Sprintf("%.1f%%, ", a.cpuPercent)
		}
		d.add(styleText, 1, "CPU: %s%s total", percent, det.CPUTime.Round(time.Millisecond))
	} else {
		d.add(styleText, 1, "CPU: not measured")
	}
	if det.HasMemory {
		d.add(styleText, 1, "Memory: %s", size(det.Memory))
	} else {
		d.add(styleText, 1, "Memory: not measured")
	}
	if det.HasTasks {
		d.add(styleText, 1, "Tasks: %d", det.Tasks)
	}
	if det.MainPID != 0 {
		d.add(styleText, 1, "Main PID: %d", det.MainPID)
	}

	d.heading("Processes")
	for _, p := range det.Processes {
		d.add(styleText, 1+2*min(p.Depth, 6), "%d %s", p.PID, p.Command)
	}
	if len(det.Processes) == 0 && det.ProcessNote == "" {
		d.add(styleText, 1, "None.")
	}
	if det.ProcessNote != "" {
		d.add(styleWarning, 1, "%s", det.ProcessNote)
	}

	d.heading("Files")
	d.field("Unit file", det.FragmentPath)
	for _, p := range det.DropIns {
		d.field("Drop-in", p)
	}
	d.field("Triggered by", strings.Join(det.TriggeredBy, ", "))
	return d
}

func priorityStyle(p int) lineStyle {
	switch {
	case p <= 3:
		return styleLogError
	case p == 4:
		return styleLogWarning
	case p == 5:
		return styleLogNotice
	case p == 7:
		return styleLogDebug
	}
	return styleText
}

func journalDocument(entries []model.Entry, notice string, err error) document {
	var d document
	if notice != "" {
		d.add(styleWarning, 0, "%s", notice)
	}
	for _, e := range entries {
		source := e.Source
		if e.PID != "" {
			source += "[" + e.PID + "]"
		}
		stamp := ""
		if !e.Time.IsZero() {
			stamp = e.Time.Format("Jan 02 15:04:05") + " "
		}
		d.add(priorityStyle(e.Priority), 0, "%s%s: %s", stamp, source, e.Message)
	}
	switch {
	case err != nil:
		d.add(styleError, 0, "Journal unavailable: %v", err)
	case len(entries) == 0:
		d.add(styleLogDebug, 0, "No lines yet. A large journal can take a while to read.")
	}
	return d
}

// journalTitle says what the panel shows.
func (a *app) journalTitle() string {
	scope := "all units"
	if !a.logAll {
		scope = a.selected
	}
	if scope == "" {
		scope = "no unit selected"
	}
	level := journal.PriorityNames[a.logLevel]
	return sanitize(fmt.Sprintf("Journal: %s (%s and worse)", scope, level))
}
