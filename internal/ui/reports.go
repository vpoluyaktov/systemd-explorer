package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// query reads something for a dialog off the UI goroutine. One at a time, so
// that pressing a key twice does not open two dialogs.
func (a *app) query(label string, job func(context.Context) func()) {
	if a.reading != "" {
		return
	}
	a.reading = label
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.guardWorker()
		ctx, cancel := context.WithTimeout(a.ctx, requestTimeout)
		defer cancel()
		apply := job(ctx)
		vtui.FrameManager.PostTask(a.safe(func() {
			a.reading = ""
			apply()
		}))
	}()
}

// cells is a table row with an optional color.
type cells struct {
	text  []string
	style lineStyle
}

func (c cells) GetCellText(col int) string { return c.text[col] }

func (c cells) GetCellAttr(_ int, attr uint64) uint64 {
	if c.style == styleText || attr == vtui.Palette[vtui.ColTableSelectedText] {
		return attr
	}
	return color(c.style)
}

// report is a dialog with a summary and a table whose rows lead to units.
type report struct {
	title   string
	summary []line
	columns []vtui.TableColumn
	rows    []vtui.TableRow
	units   []string // the unit of each row
	empty   string
	reload  func()
}

func (a *app) showReport(r report) {
	width, height := min(a.frame.width-4, 110), a.frame.height-3
	dlg := vtui.NewCenteredDialog(width, height, " "+r.title+" ")
	dlg.ShowClose = true

	summary := newTextPane(dialogColor)
	summary.SetCanFocus(false)
	if len(r.rows) == 0 {
		r.summary = append(r.summary, line{text: r.empty})
	}
	// Room for the summary as wrapped, but the table keeps most of the dialog.
	summary.SetPosition(dlg.X1+2, dlg.Y1+1, dlg.X2-2, dlg.Y1+height/3)
	summary.setDocument(r.summary, false)
	rows := max(1, min(len(summary.rows), height/3))
	summary.SetPosition(dlg.X1+2, dlg.Y1+1, dlg.X2-2, dlg.Y1+rows)

	table := vtui.NewTable(dlg.X1+2, dlg.Y1+rows+2, width-4, height-rows-5, r.columns)
	table.ShowScrollBar = true
	table.AlwaysShowCursor = true
	table.SetRows(r.rows)
	dlg.AddItem(table)
	dlg.AddItem(summary)

	a.buttonRow(dlg, []string{"&Show unit", "&Reload", "&Close"}, func(i int) {
		pos := table.SelectPos
		dlg.SetExitCode(i + 1)
		switch {
		case i == 0 && pos >= 0 && pos < len(r.units) && r.units[pos] != "":
			a.jump(r.units[pos])
		case i == 1:
			r.reload()
		}
	})
	push(dlg)
}

// when is a compact local time, or "-" when there is none.
func when(t, now time.Time) string {
	switch {
	case t.IsZero():
		return "-"
	case t.Year() != now.Year():
		return t.Format("2006-01-02")
	}
	return t.Format("Jan 02 15:04")
}

// until is how far t is from now.
func until(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	if t.Before(now) {
		return "due"
	}
	return duration(t.Sub(now))
}

func result(t model.Timer) (string, lineStyle) {
	switch {
	case t.Running:
		return "running", styleOK
	case t.Result == "":
		return "-", styleDormant
	case t.Failed():
		if t.ExitCode != 0 {
			return fmt.Sprintf("%s %d", t.Result, t.ExitCode), styleError
		}
		return t.Result, styleError
	case !t.Active:
		return t.Result, styleDormant
	}
	return t.Result, styleText
}

// showTimers lists timers: failed ones first, then by their next run.
func (a *app) showTimers() {
	a.query("timers", func(ctx context.Context) func() {
		timers, warnings, err := a.opts.Manager.Timers(ctx)
		return func() {
			if err != nil {
				a.message("Timers", "Cannot read timers: "+err.Error())
				return
			}
			a.openTimers(timers, warnings, time.Now())
		}
	})
}

func (a *app) openTimers(timers []model.Timer, warnings []string, now time.Time) {
	slices.SortStableFunc(timers, func(x, y model.Timer) int {
		rank := func(t model.Timer) int {
			switch {
			case t.Failed():
				return 0
			case !t.Next.IsZero():
				return 1
			}
			return 2
		}
		if d := rank(x) - rank(y); d != 0 {
			return d
		}
		if d := x.Next.Compare(y.Next); d != 0 {
			return d
		}
		return strings.Compare(x.Name, y.Name)
	})
	var summary document
	summary.add(styleText, 0, "Result is that of the latest run of the unit the timer starts.")
	for _, w := range warnings {
		summary.add(styleError, 0, "%s", w)
	}
	r := report{
		title: "Timers", summary: summary, empty: "No timers are loaded.", reload: a.showTimers,
		columns: []vtui.TableColumn{
			{Title: "Timer", MinWidth: 10},
			{Title: "Last run", Width: 12},
			{Title: "Next run", Width: 12},
			{Title: "In", Width: 7, Alignment: vtui.AlignRight},
			{Title: "Result", Width: 12},
		},
	}
	for _, t := range timers {
		outcome, style := result(t)
		r.rows = append(r.rows, cells{style: style, text: []string{
			sanitize(t.Name), when(t.Last, now), when(t.Next, now), until(t.Next, now), sanitize(outcome),
		}})
		r.units = append(r.units, t.Activates)
	}
	a.showReport(r)
}

const (
	barWidth = 20
	bootRows = 100
)

// seconds keeps one unit for the whole chart so that lines compare at a glance.
func seconds(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return duration(d)
}

// bar draws d relative to the longest, with at least a sliver.
func bar(d, longest time.Duration) string {
	if longest <= 0 || d <= 0 {
		return ""
	}
	eighths := max(1, int(float64(d)/float64(longest)*barWidth*8+0.5))
	full, rest := eighths/8, eighths%8
	s := strings.Repeat("█", full)
	if rest > 0 {
		s += string([]rune("▏▎▍▌▋▊▉")[rest-1])
	}
	return s
}

// showBoot charts the units that took longest to start at boot.
func (a *app) showBoot() {
	a.query("boot times", func(ctx context.Context) func() {
		boot, err := a.opts.Manager.Boot(ctx)
		return func() {
			if err != nil {
				a.message("Boot analysis", "Cannot read boot times: "+err.Error())
				return
			}
			a.openBoot(boot)
		}
	})
}

func (a *app) openBoot(boot model.Boot) {
	var summary document
	switch {
	case boot.Finished && boot.Container:
		summary.add(styleHeading, 0, "Boot took %s (a container has no kernel boot)", seconds(boot.Userspace))
	case boot.Finished:
		summary.add(styleHeading, 0, "Boot took %s: kernel %s, userspace %s",
			seconds(boot.Kernel+boot.Userspace), seconds(boot.Kernel), seconds(boot.Userspace))
	default:
		summary.add(styleWarning, 0, "Boot has not finished yet; these times are incomplete.")
	}
	summary.add(styleText, 0, "Units start in parallel, so the times do not add up.")
	if boot.Later > 0 {
		summary.add(styleText, 0, "Left out: %d started or restarted after boot.", boot.Later)
	}
	r := report{
		title: "Boot analysis", summary: summary, empty: "No start times are recorded.", reload: a.showBoot,
		columns: []vtui.TableColumn{
			{Title: "Took", Width: 7, Alignment: vtui.AlignRight},
			{Title: "", Width: barWidth},
			{Title: "Unit", MinWidth: 10},
		},
	}
	for i, u := range boot.Units[:min(len(boot.Units), bootRows)] {
		style := styleText
		if i < 3 {
			style = styleHeading
		}
		r.rows = append(r.rows, cells{style: style, text: []string{
			seconds(u.Took), bar(u.Took, boot.Units[0].Took), sanitize(u.Name),
		}})
		r.units = append(r.units, u.Name)
	}
	a.showReport(r)
}
