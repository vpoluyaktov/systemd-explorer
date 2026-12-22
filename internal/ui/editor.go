package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/diff"
	"github.com/vpoluyaktov/systemd-explorer/internal/model"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

// template is what a new drop-in starts with.
func template(name string) string {
	section := "Unit"
	switch (model.Unit{Name: name}).Type() {
	case "service":
		section = "Service"
	case "socket":
		section = "Socket"
	case "timer":
		section = "Timer"
	case "mount":
		section = "Mount"
	}
	return "# Drop-in for " + name + ". Set only what you want to change.\n" +
		"# Lists such as ExecStart= need an empty assignment first.\n\n[" + section + "]\n"
}

// editOverride opens the editor for the selected unit's drop-in.
func (a *app) editOverride() {
	if !a.canChange() {
		return
	}
	name := a.selected
	a.work("reading the override of "+name, requestTimeout, func(ctx context.Context) func() {
		override, err := a.opts.Controller.Override(ctx, name)
		return func() {
			if err != nil {
				a.message("Cannot edit", err.Error())
				return
			}
			a.openEditor(override)
		}
	})
}

func (a *app) openEditor(o model.Override) {
	width, height := a.frame.width-4, a.frame.height-3
	dlg := vtui.NewCenteredDialog(width, height, " "+sanitize("Override of "+o.Unit)+" ")
	dlg.ShowClose = true

	start := o.Content
	if !o.Exists {
		start = template(o.Unit)
	}
	text := start
	note := o.Path
	if draft, ok := a.drafts[o.Unit]; ok {
		text, note = draft, "Unsaved draft restored. "+note
	}
	edit := vtui.NewMultiLineEdit(dlg.X1+2, dlg.Y1+2, width-4, height-5, strings.TrimSuffix(text, "\n"))
	dlg.AddItem(vtui.NewLabel(dlg.X1+2, dlg.Y1+1,
		escapeHotkey(vtui.TruncateString(note, width-4, "...")), edit))
	dlg.AddItem(edit)

	// The draft outlives the dialog, so that Esc does not lose work.
	keep := func() {
		if current := edit.GetText(); systemd.Normalize(current) != systemd.Normalize(start) {
			a.drafts[o.Unit] = current
		} else {
			delete(a.drafts, o.Unit)
		}
	}
	dlg.OnResult = func(int) { keep() }
	a.buttonRow(dlg, []string{"Re&view", "&Unit file", "C&lose"}, func(i int) {
		// Back to the text once a child dialog closes; typing on a button
		// would trigger hotkeys instead.
		dlg.SetFocusedItem(edit)
		switch i {
		case 0:
			a.review(o, edit.GetText(), func() {
				delete(a.drafts, o.Unit)
				dlg.OnResult = nil
				dlg.SetExitCode(1)
			})
		case 1:
			a.showOriginal(o)
		default:
			keep()
			dlg.SetExitCode(-1)
		}
	})
	push(dlg)
}

func (a *app) showOriginal(o model.Override) {
	var d document
	d.add(styleHeading, 0, "%s (read-only)", o.UnitFile)
	for _, l := range strings.Split(o.Original, "\n") {
		d.add(styleText, 0, "%s", l)
	}
	for _, p := range o.Others {
		d.add(styleWarning, 0, "Also applied: %s", p)
	}
	a.showText("Unit file", d)
}

// review validates the new content and shows the change before saving it.
func (a *app) review(o model.Override, content string, saved func()) {
	content = systemd.Normalize(content)
	changes := diff.Lines(o.Content, content)
	switch {
	case changes == nil:
		a.message("Review", "Nothing has changed.")
		return
	case !o.Exists && !systemd.Effective(content):
		a.message("Review", "The override sets nothing, so there is nothing to save.")
		return
	}
	units := slices.Clone(a.units)
	a.work("validating the override of "+o.Unit, requestTimeout, func(ctx context.Context) func() {
		check, err := a.opts.Controller.Verify(ctx, o, content)
		var impact model.Impact
		var impactErr error
		if err == nil {
			impact, impactErr = systemd.Plan(ctx, a.opts.Manager, units, model.Restart, o.Unit)
		}
		return func() {
			if err != nil {
				a.message("Cannot validate", "Nothing was saved: "+err.Error())
				return
			}
			a.showReview(o, content, changes, check, impact, impactErr, saved)
		}
	})
}

func (a *app) showReview(o model.Override, content string, changes []string, check model.Check,
	impact model.Impact, impactErr error, saved func()) {
	var d document
	d.add(styleHeading, 0, "%s", o.Path)
	if !systemd.Effective(content) {
		d.add(styleWarning, 0, "Nothing is set, so the file will be removed.")
	}
	for _, l := range changes {
		style := styleText
		switch l[0] {
		case '+':
			style = styleOK
		case '-':
			style = styleLogError
		}
		// Added as a line of its own, to keep the diff's leading space.
		d = append(d, line{text: sanitizeKeepingIndent(l), style: style})
	}

	d.heading("Validation")
	style := styleWarning
	if check.Fatal {
		style = styleError
	}
	for _, p := range check.Problems {
		d.add(style, 1, "%s", p)
	}
	if len(check.Problems) == 0 {
		d.add(styleText, 1, "No problems found.")
	}

	d.heading("After saving")
	d.add(styleText, 0, "systemd reloads its configuration. The running unit keeps its old settings until restarted.")
	critical := impact.Critical
	if impactErr != nil {
		d.add(styleWarning, 0, "Cannot tell what a restart would affect: %v", impactErr)
		// Unknown effects get the same care as known dangerous ones.
		critical = []string{o.Unit}
	} else {
		d.add(styleText, 0, "A later restart would affect:")
		impactDocument(&d, impact)
	}

	buttons := []string{"&Back", "&Save"}
	if check.Fatal {
		d.add(styleError, 0, "systemd would reject this, so it cannot be saved.")
		buttons = buttons[:1]
	}
	if systemd.Critical(o.Unit) && len(critical) == 0 {
		critical = []string{o.Unit}
	}
	a.choice("Review", d, buttons, func(picked int) {
		if picked == 1 {
			a.confirmCritical(o.Unit, critical, func() { a.save(o, content, saved) })
		}
	})
}

func (a *app) save(o model.Override, content string, saved func()) {
	a.work("saving the override of "+o.Unit, requestTimeout, func(ctx context.Context) func() {
		err := a.opts.Controller.SaveOverride(ctx, o, content)
		return func() {
			a.refresh()
			if err != nil {
				a.message("Save failed", err.Error())
				return
			}
			saved()
			a.message("Saved", fmt.Sprintf("Saved and reloaded. Restart %s to apply it.", o.Unit))
		}
	})
}
