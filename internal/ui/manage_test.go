package ui

import (
	"errors"
	"slices"
	"testing"

	"github.com/unxed/vtinput"
	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

// managed starts the demo with a unit selected and returns its fake.
func managed(t *testing.T, unit string) (*harness, *systemd.Fake) {
	t.Helper()
	opts := demo()
	h := start(t, 100, 30, opts)
	h.see("Units (10 of 15)")
	h.a.jump(unit)
	h.see("Journal: " + unit)
	fake, _ := opts.Manager.(*systemd.Fake)
	return h, fake
}

// hotkey presses Alt+letter, which reaches a dialog button from anywhere.
func (h *harness) hotkey(letter rune) {
	vtui.FrameManager.InjectEvents([]*vtinput.InputEvent{{
		Type: vtinput.KeyEventType, KeyDown: true, Char: letter,
		VirtualKeyCode: uint16(letter - 'a' + 'A'), ControlKeyState: vtinput.LeftAltPressed,
	}})
	h.step()
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		h.press(0, r)
	}
}

func (h *harness) called(f *systemd.Fake, want ...string) {
	h.t.Helper()
	h.step()
	if got := f.Calls(); !slices.Equal(got, want) {
		h.t.Fatalf("calls = %q, want %q\n%s", got, want, h.screen())
	}
}

func TestActionNeedsConfirmation(t *testing.T) {
	h, fake := managed(t, "nginx.service")
	h.a.act(model.Stop)
	h.see("Stop nginx.service?", "No other unit is expected to change state.")
	h.key(vtinput.VK_RETURN) // Enter alone takes the harmless button
	h.called(fake)

	h.a.act(model.Stop)
	h.see("Stop nginx.service?")
	h.hotkey('s')
	h.see("stop nginx.service: done.")
	h.called(fake, "stop nginx.service")
	h.key(vtinput.VK_RETURN)
	h.see("State: inactive")
}

func TestCriticalUnitNeedsItsName(t *testing.T) {
	h, fake := managed(t, "ssh.service")
	h.a.act(model.Restart)
	h.see("WARNING: involves remote access", "ssh.service")
	h.hotkey('r')
	h.see("Type ssh.service to confirm:")
	h.typeText("nope")
	h.hotkey('o')
	h.see("The name did not match")
	h.called(fake)
	h.key(vtinput.VK_RETURN)

	h.a.act(model.Restart)
	h.see("Restart ssh.service?")
	h.hotkey('r')
	h.see("Type ssh.service to confirm:")
	h.typeText("ssh.service")
	h.hotkey('o')
	h.see("restart ssh.service: done.")
	h.called(fake, "restart ssh.service")
}

func TestActionsMenuAndFailure(t *testing.T) {
	h, fake := managed(t, "nginx.service")
	h.key(vtinput.VK_F7)
	h.see("Restart", "Disable at boot", "Edit override...")
	h.press(vtinput.VK_ESCAPE, 0)
	fake.DoErr = errors.New("job failed; the journal says why")
	h.a.perform(model.Start, "nginx.service")
	h.see("Failed", "the journal says why")
}

func TestReadOnly(t *testing.T) {
	opts := demo()
	opts.Controller, opts.Demo = nil, false
	h := start(t, 100, 30, opts)
	h.see("Units (10 of 15)", "READ-ONLY")
	for _, try := range []func(){
		func() { h.key(vtinput.VK_F7) },
		func() { h.a.act(model.Stop) },
		func() { h.a.editOverride() },
	} {
		try()
		h.see("Run with sudo to manage units")
		h.key(vtinput.VK_RETURN)
	}
	fake, _ := opts.Manager.(*systemd.Fake)
	h.called(fake)
}

func TestEditOverride(t *testing.T) {
	h, fake := managed(t, "nginx.service")
	h.a.editOverride()
	h.see("Override of nginx.service", "[Service]", "/etc/systemd/system/nginx.service.d/override.conf")

	// Ctrl+End is not needed: walk to the line below the section header.
	for range 4 {
		h.key(vtinput.VK_DOWN)
	}
	h.key(vtinput.VK_END)
	h.key(vtinput.VK_RETURN)
	h.typeText("Nice=5")
	h.hotkey('v')
	h.see("Review", "+Nice=5", "No problems found.", "restarted")
	h.called(fake)
	h.hotkey('s')
	h.see("Saved and reloaded")
	h.called(fake, "override nginx.service")
	h.key(vtinput.VK_RETURN)

	h.a.editOverride()
	h.see("Nice=5")
}

func TestEditorKeepsDraftAndRefusesFatal(t *testing.T) {
	h, fake := managed(t, "nginx.service")
	h.a.editOverride()
	h.see("Override of nginx.service")
	h.typeText("Broken")
	h.hotkey('v')
	h.see("expected Key=Value", "cannot be saved")
	h.hotkey('b')       // back to the editor
	h.typeText("Again") // the editor has the focus, not the Review button
	h.see("BrokenAgain")
	h.press(vtinput.VK_ESCAPE, 0)
	h.called(fake)
	h.a.editOverride()
	h.see("Unsaved draft restored", "BrokenAgain")
}

func TestGrayRows(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("bluetooth.service", "cron.service")
	gray := color(styleDormant)
	for _, tt := range []struct {
		unit model.Unit
		gray bool
	}{
		{model.Unit{Active: "inactive", Enabled: "enabled"}, true},
		{model.Unit{Active: "active", Enabled: "disabled"}, true},
		{model.Unit{Active: "active", Enabled: "enabled"}, false},
		{model.Unit{Active: "failed", Enabled: "disabled"}, false},
	} {
		if got := (unitRow{unit: tt.unit}).GetCellAttr(0, color(styleText)) == gray; got != tt.gray {
			t.Errorf("%+v gray = %v", tt.unit, got)
		}
	}
}
