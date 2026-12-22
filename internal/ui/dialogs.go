package ui

import (
	"context"
	"slices"
	"strings"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/explain"
	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const unitMenu = "&Unit"

var helpText = []string{
	"systemd units, their logs and what depends on them.",
	"",
	"The list shows services first by default, and failed units of every type in red at the top.",
	"Gray units are inactive, or disabled at boot.",
	"",
	"Keys:",
	"  Up/Down      select a unit, or scroll",
	"  Tab          list, details, journal",
	"  F2           journal of the selected unit, or of all units",
	"  F3, /        search name and description",
	"  Esc          clear the search",
	"  F4           filter by type and state",
	"  F5           reload",
	"  F6           details or dependencies",
	"  F7, Enter    actions on the selected unit (root)",
	"  F8           journal priority",
	"  t            timers: last run, next run, result",
	"  b            boot analysis: the slowest units",
	"  F9, Alt+key  menu",
	"  F10, Ctrl+C  quit",
	"",
	"Dependencies:",
	"  Left/Right   collapse or expand",
	"  Enter        select that unit",
	"  !!           failed",
	"  -            not active",
	"  ^            shown in full elsewhere",
	"",
	"Changing units (root only):",
	"  Every action first shows which other units it affects.",
	"  Units for SSH and networking also ask you to type the name.",
	"  Edit override writes a drop-in, never the unit file. It is",
	"  validated and shown as a diff before saving.",
	"",
	"Without sudo the program is read-only, and the journal may hold only your own lines.",
}

func (a *app) updateMenu() {
	item := func(text, shortcut string, action func()) vtui.MenuItem {
		return vtui.MenuItem{Text: text, Shortcut: shortcut, OnClick: a.safe(action)}
	}
	menus := []vtui.MenuBarItem{
		{Label: "&File", SubItems: []vtui.MenuItem{item("E&xit", "F10", a.quit)}},
		{Label: "&View", SubItems: []vtui.MenuItem{
			item("&Search...", "F3", a.search),
			item("&Filter...", "F4", a.chooseFilter),
			item("&Reload", "F5", a.refresh),
			item("&Details or dependencies", "F6", a.toggleDeps),
			item("&Next pane", "Tab", a.frame.switchPane),
			{Separator: true},
			item("&Timers...", "t", a.showTimers),
			item("&Boot analysis...", "b", a.showBoot),
		}},
		{Label: "&Journal", SubItems: []vtui.MenuItem{
			item("Selected unit or &all", "F2", a.toggleScope),
			item("&Priority...", "F8", a.chooseLevel),
		}},
	}
	unavailable := a.opts.Controller == nil || a.selected == "" || a.busy != ""
	var actions []vtui.MenuItem
	for _, l := range actionLabels {
		action := l.action
		i := item(l.label, "", func() { a.act(action) })
		i.Disabled = unavailable
		actions = append(actions, i)
	}
	edit := item("Edit &override...", "", a.editOverride)
	edit.Disabled = unavailable
	actions = append(actions, vtui.MenuItem{Separator: true}, edit)
	if a.opts.Explainer != nil {
		explainItem := item("&Why did it fail?", "", a.explain)
		explainItem.Disabled = a.details.Unit.Name != a.selected || !a.details.Unit.Failed()
		actions = append(actions, explainItem)
	}
	menus = append(menus, vtui.MenuBarItem{Label: unitMenu, SubItems: actions})
	menus = append(menus, vtui.MenuBarItem{Label: "&Help", SubItems: []vtui.MenuItem{
		item("&Keys", "F1", a.showHelp),
		item("&Warnings", "", a.showWarnings),
		item("&About", "", a.showAbout),
	}})
	a.menu.Items = menus
}

func (a *app) showHelp() {
	push(vtui.NewHelpView(vtui.GlobalHelpEngine, "Contents"))
}

// showText opens a dialog with scrollable, wrapped text and returns its pane.
func (a *app) showText(title string, doc document) *textPane {
	width := min(a.frame.width-4, 74)
	height := min(a.frame.height-4, 18)
	dlg := vtui.NewCenteredDialog(width, height, " "+title+" ")
	dlg.ShowClose = true
	pane := newTextPane(dialogColor)
	pane.SetPosition(dlg.X1+2, dlg.Y1+1, dlg.X2-2, dlg.Y2-3)
	pane.setDocument(doc, false)
	closeButton := vtui.NewButton(dlg.X1+(width-9)/2, dlg.Y2-1, "&Close")
	closeButton.OnClick = a.safe(func() { dlg.SetExitCode(0) })
	dlg.AddItem(pane)
	dlg.AddItem(closeButton)
	push(dlg)
	return pane
}

func dialogColor(s lineStyle) uint64 {
	base := vtui.Palette[vtui.ColDialogText]
	on := func(rgb uint32) uint64 { return vtui.SetRGBBoth(0, rgb, vtui.GetRGBBack(base)) }
	switch s {
	case styleOK:
		return on(0x006000)
	case styleLogError, styleError:
		return on(0xAA0000)
	}
	return base
}

func (a *app) showWarnings() {
	var d document
	for _, w := range a.warnings {
		d.add(styleWarning, 0, "%s", w)
	}
	if a.logNotice != "" {
		d.add(styleWarning, 0, "%s", a.logNotice)
	}
	if a.unitsErr != nil {
		d.add(styleError, 0, "Listing failed: %v", a.unitsErr)
	}
	if len(d) == 0 {
		d.add(styleText, 0, "No warnings.")
	}
	a.showText("Warnings", d)
}

func (a *app) showAbout() {
	var d document
	d.add(styleText, 0, "systemd-explorer %s", a.opts.Version)
	mode, _ := a.mode()
	d.add(styleText, 0, "Mode: %s", mode)
	if a.opts.Demo {
		d.add(styleText, 0, "All data is made up.")
	}
	a.showText("About", d)
}

func (a *app) message(title, text string) {
	vtui.ShowMessage(" "+title+" ", escapeHotkey(text), []string{"&Ok"})
	vtui.FrameManager.Redraw()
}

// push opens a frame and asks for a redraw: vtui does not draw one that is
// opened from outside input handling or a task until something else happens.
func push(f vtui.Frame) {
	vtui.FrameManager.Push(f)
	vtui.FrameManager.Redraw()
}

func (a *app) search() {
	vtui.InputBox(" Search ", "Name or description:", a.filter.Search, func(text string) {
		defer a.guard()
		a.setSearch(strings.TrimSpace(text))
	})
	vtui.FrameManager.Redraw()
}

func (a *app) setSearch(text string) {
	if text != a.filter.Search {
		a.filter.Search = text
		a.applyFilter()
	}
}

// choose opens a dialog with radio button groups and reports the picks.
func (a *app) choose(title string, width, columns int, labels []string, groups [][]string, picked []int, done func([]int)) {
	height := 5
	for _, items := range groups {
		height += (len(items)+columns-1)/columns + 1
	}
	dlg := vtui.NewCenteredDialog(width, height, " "+title+" ")
	dlg.ShowClose = true
	y := dlg.Y1 + 1
	radios := make([]*vtui.RadioGroup, len(groups))
	for i, items := range groups {
		radios[i] = vtui.NewRadioGroup(dlg.X1+3, y+1, columns, items)
		radios[i].Selected = picked[i]
		dlg.AddItem(vtui.NewLabel(dlg.X1+2, y, labels[i], radios[i]))
		dlg.AddItem(radios[i])
		y += (len(items)+columns-1)/columns + 1
	}
	ok := vtui.NewButton(dlg.X1+width/2-10, dlg.Y2-1, "&Ok")
	ok.OnClick = a.safe(func() {
		result := make([]int, len(radios))
		for i, r := range radios {
			result[i] = r.Selected
		}
		dlg.SetExitCode(1)
		done(result)
	})
	cancel := vtui.NewButton(dlg.X1+width/2+1, dlg.Y2-1, "&Cancel")
	cancel.OnClick = a.safe(func() { dlg.SetExitCode(-1) })
	dlg.AddItem(ok)
	dlg.AddItem(cancel)
	push(dlg)
}

func (a *app) chooseFilter() {
	types := slices.Clone(model.Types)
	types[0], types[1] = "services", "all types"
	states := slices.Clone(model.States)
	states[0] = "any state"
	picked := []int{max(0, slices.Index(model.Types, a.filter.Type)), max(0, slices.Index(model.States, a.filter.State))}
	a.choose("Filter", 56, 3, []string{"Type:", "State:"}, [][]string{types, states}, picked, func(p []int) {
		a.filter.Type, a.filter.State = model.Types[p[0]], model.States[p[1]]
		a.applyFilter()
	})
}

func (a *app) chooseLevel() {
	items := slices.Clone(journal.PriorityNames)
	a.choose("Journal priority", 40, 2, []string{"Show this level and worse:"}, [][]string{items},
		[]int{a.logLevel}, func(p []int) { a.setLevel(p[0]) })
}

func (a *app) explain() {
	if a.opts.Explainer == nil || a.details.Unit.Name != a.selected {
		return
	}
	facts := explain.Facts{Details: a.details, Journal: slices.Clone(a.logEntries)}
	var waiting document
	waiting.add(styleText, 0, "Waiting for the explanation...")
	pane := a.showText("Why did it fail?", waiting)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.guardWorker()
		ctx, cancel := context.WithCancel(a.ctx)
		defer cancel()
		text, err := a.opts.Explainer.Explain(ctx, facts)
		vtui.FrameManager.PostTask(a.safe(func() {
			var d document
			if err != nil {
				d.add(styleError, 0, "No explanation: %v", err)
			} else {
				for _, l := range strings.Split(text, "\n") {
					d.add(styleText, 0, "%s", l)
				}
			}
			pane.setDocument(d, false)
		}))
	}()
}
