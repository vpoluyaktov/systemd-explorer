package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

// actionTimeout outlasts systemd's default job timeout of 90 seconds.
const actionTimeout = 100 * time.Second

const readOnlyMessage = "Read-only. Run with sudo to manage units."

var actionLabels = []struct {
	action model.Action
	label  string
}{
	{model.Start, "&Start"}, {model.Stop, "S&top"}, {model.Restart, "&Restart"},
	{model.Reload, "Re&load"}, {model.Enable, "E&nable at boot"}, {model.Disable, "&Disable at boot"},
}

// work runs a job off the UI goroutine, with its result applied on it, and
// shows what is being done meanwhile. Only one change is in flight at a time.
func (a *app) work(label string, limit time.Duration, job func(context.Context) func()) {
	if a.busy != "" {
		a.message("Busy", "Still working: "+a.busy)
		return
	}
	a.busy = label
	a.updateMenu()
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.guardWorker()
		ctx, cancel := context.WithTimeout(a.ctx, limit)
		defer cancel()
		apply := job(ctx)
		vtui.FrameManager.PostTask(a.safe(func() {
			a.busy = ""
			a.updateMenu()
			apply()
		}))
	}()
}

// canChange explains why nothing can be changed, when that is so.
func (a *app) canChange() bool {
	switch {
	case a.opts.Controller == nil:
		a.message("Read-only", readOnlyMessage)
	case a.selected == "":
		a.message("Unit", "Select a unit first.")
	case a.busy != "":
		a.message("Busy", "Still working: "+a.busy)
	default:
		return true
	}
	return false
}

// openActions drops down the Unit menu.
func (a *app) openActions() {
	if !a.canChange() {
		return
	}
	a.updateMenu()
	i := slices.IndexFunc(a.menu.Items, func(m vtui.MenuBarItem) bool { return m.Label == unitMenu })
	a.menu.Active = true
	a.menu.ActivateSubMenu(i)
}

// act shows what an action would affect and performs it once confirmed.
func (a *app) act(action model.Action) {
	if !a.canChange() {
		return
	}
	name, units := a.selected, slices.Clone(a.units)
	verb := string(action)
	a.work("checking what "+verb+" affects", requestTimeout, func(ctx context.Context) func() {
		impact, err := systemd.Plan(ctx, a.opts.Manager, units, action, name)
		return func() {
			if err != nil {
				a.message("Cannot "+verb, "Cannot tell what this would affect, so nothing was done: "+err.Error())
				return
			}
			title := strings.ToUpper(verb[:1]) + verb[1:]
			var d document
			d.add(styleHeading, 0, "%s %s?", title, name)
			impactDocument(&d, impact)
			a.choice(title, d, []string{"&Cancel", "&" + title}, func(picked int) {
				if picked == 1 {
					a.confirmCritical(name, impact.Critical, func() { a.perform(action, name) })
				}
			})
		}
	})
}

func impactDocument(d *document, impact model.Impact) {
	if len(impact.Critical) > 0 {
		d.add(styleError, 0, "WARNING: involves remote access or networking: %s", strings.Join(impact.Critical, ", "))
	}
	for _, group := range []struct {
		title string
		units []string
	}{
		{"Will also stop", impact.Stops}, {"Will also restart", impact.Restarts},
		{"Will also start", impact.Starts}, {"Will also reload", impact.Reloads},
	} {
		if len(group.units) > 0 {
			d.heading(group.title)
			for _, u := range group.units {
				d.add(styleText, 1, "%s", u)
			}
		}
	}
	if len(impact.Stops)+len(impact.Restarts)+len(impact.Starts)+len(impact.Reloads) == 0 {
		d.add(styleText, 0, "No other unit is expected to change state.")
	}
	for _, n := range impact.Notes {
		d.add(styleText, 0, "%s", n)
	}
}

// confirmCritical asks for the unit's name when losing it could lock the
// user out; otherwise it goes straight on.
func (a *app) confirmCritical(name string, critical []string, then func()) {
	if len(critical) == 0 {
		then()
		return
	}
	prompt := "Type " + name + " to confirm:"
	width := min(a.frame.width-4, max(50, len(prompt)+6))
	dlg := vtui.NewCenteredDialog(width, 9, " You could lose access ")
	dlg.ShowClose = true
	edit := vtui.NewEdit(dlg.X1+3, dlg.Y1+4, width-6, "")
	dlg.AddItem(vtui.NewLabel(dlg.X1+3, dlg.Y1+2, escapeHotkey(prompt), edit))
	dlg.AddItem(edit)
	ok := vtui.NewButton(dlg.X1+width/2-12, dlg.Y2-1, "C&onfirm")
	ok.OnClick = a.safe(func() {
		typed := strings.TrimSpace(edit.GetText())
		dlg.SetExitCode(1)
		if typed != name {
			a.message("Not confirmed", "The name did not match. Nothing was done.")
			return
		}
		then()
	})
	cancel := vtui.NewButton(dlg.X1+width/2+2, dlg.Y2-1, "&Cancel")
	cancel.OnClick = a.safe(func() { dlg.SetExitCode(-1) })
	dlg.AddItem(ok)
	dlg.AddItem(cancel)
	push(dlg)
}

func (a *app) perform(action model.Action, name string) {
	a.work(string(action)+" "+name, actionTimeout, func(ctx context.Context) func() {
		note, err := a.opts.Controller.Do(ctx, action, name)
		return func() {
			if err != nil {
				a.message("Failed", err.Error())
			} else {
				a.message("Done", note)
			}
			a.refresh()
		}
	})
}

// choice shows scrollable text with buttons. The first button has the focus
// of Enter, so it should be the harmless one.
func (a *app) choice(title string, doc document, buttons []string, done func(int)) *vtui.Window {
	width := min(a.frame.width-4, 74)
	height := min(a.frame.height-4, max(9, len(doc)+6))
	dlg := vtui.NewCenteredDialog(width, height, " "+title+" ")
	dlg.ShowClose = true
	pane := newTextPane(dialogColor)
	pane.SetPosition(dlg.X1+2, dlg.Y1+1, dlg.X2-2, dlg.Y2-3)
	pane.setDocument(doc, false)
	dlg.AddItem(pane)
	a.buttonRow(dlg, buttons, func(i int) {
		dlg.SetExitCode(i + 1)
		done(i)
	})
	push(dlg)
	return dlg
}

// buttonRow centres buttons on the second to last row of a dialog.
func (a *app) buttonRow(dlg *vtui.Window, labels []string, click func(int)) {
	total := 0
	for _, l := range labels {
		total += len(l) + 6
	}
	x := dlg.X1 + max(1, (dlg.X2-dlg.X1+1-total)/2)
	for i, l := range labels {
		b := vtui.NewButton(x, dlg.Y2-1, l)
		b.OnClick = a.safe(func() { click(i) })
		dlg.AddItem(b)
		x += len(l) + 6
	}
}
