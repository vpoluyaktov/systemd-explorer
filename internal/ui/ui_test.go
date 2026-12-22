package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/unxed/vtinput"
	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/explain"
	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/model"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

type fakeExplainer struct{}

func (fakeExplainer) Explain(_ context.Context, f explain.Facts) (string, error) {
	return "Because of " + f.Details.Unit.Name, nil
}

func demo() Options {
	now := time.Now()
	fake := systemd.NewDemo(now)
	return Options{Manager: fake, Controller: fake, Journal: journal.NewDemo(now), Demo: true, Version: "test"}
}

type harness struct {
	t *testing.T
	a *app
}

// start drives the app on a silent screen. vtui's FrameManager is a process
// global, so tests must not run in parallel.
func start(t *testing.T, w, h int, opts Options) *harness {
	t.Helper()
	vtui.AppName = appName
	vtui.ConfigDiskLogging(false)
	vtui.CrashDirFull = t.TempDir()
	scr := vtui.NewSilentScreenBuf()
	scr.AllocBuf(w, h)
	vtui.FrameManager.Init(scr)
	ctx, cancel := context.WithCancel(context.Background())
	a := newApp(ctx, opts)
	a.mount(w, h)
	hs := &harness{t: t, a: a}
	t.Cleanup(func() {
		cancel()
		a.stopJournal()
		vtui.FrameManager.Shutdown()
		a.wg.Wait()
	})
	a.start()
	return hs
}

func (h *harness) step() {
	for range 20 {
		vtui.FrameManager.Step(time.Millisecond)
	}
}

func (h *harness) screen() string {
	scr := vtui.FrameManager.Screen()
	var b strings.Builder
	for y := range scr.Height() {
		for x := range scr.Width() {
			b.WriteString(vtui.CellString(scr.GetCell(x, y).Char))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// see waits until every text is on screen.
func (h *harness) see(texts ...string) {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h.step()
		screen, missing := h.screen(), ""
		for _, s := range texts {
			if !strings.Contains(screen, s) {
				missing = s
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%q not on screen:\n%s", missing, screen)
		}
	}
}

func (h *harness) key(code uint16) { h.press(code, 0) }

func (h *harness) press(code uint16, char rune) {
	vtui.FrameManager.InjectEvents([]*vtinput.InputEvent{
		{Type: vtinput.KeyEventType, KeyDown: true, VirtualKeyCode: code, Char: char},
	})
	h.step()
}

func (h *harness) click(x, y int) {
	for _, down := range []bool{true, false} {
		e := &vtinput.InputEvent{Type: vtinput.MouseEventType, KeyDown: down, MouseX: int16(x), MouseY: int16(y)}
		if down {
			e.ButtonState = vtinput.FromLeft1stButtonPressed
		}
		vtui.FrameManager.InjectEvents([]*vtinput.InputEvent{e})
		h.step()
	}
}

func TestListDetailsAndJournal(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("DEMO: READ-WRITE", "2 failed", "Units (10 of 15)", "State: failed", "mount.nfs: Connection timed out")
	if h.a.selected != "backup.service" || h.a.shown[1].Name != "certbot-renew.service" {
		t.Fatalf("failed units must come first: %v", h.a.shown)
	}
	h.key(vtinput.VK_DOWN)
	h.see("Challenge failed", "Journal: certbot-renew.service (info and worse)")

	h.a.jump("nginx.service")
	h.see("Memory: 23.0 MiB", "812 nginx: master process", "Up: 5h 0m")

	h.key(vtinput.VK_F2)
	h.see("Journal: all units", "Accepted publickey")
}

func TestSearchAndFilter(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("Units (10 of 15)")
	h.a.setSearch("docker")
	h.see("Units (1 of 15)", "search: docker")
	h.key(vtinput.VK_ESCAPE)
	h.see("Units (10 of 15)")
	h.press(0, '/')
	h.see("Name or description:")
	h.press(0, '#')
	h.key(vtinput.VK_RETURN)
	h.see("No unit matches")
	h.a.setSearch("")

	h.key(vtinput.VK_F4)
	h.see("Filter", "all types", "State:")
	h.press(vtinput.VK_ESCAPE, 0)
	h.a.filter = model.Filter{Type: "timer"}
	h.a.applyFilter()
	h.see("backup.timer", "type: timer", "Units (1 of 15)")
}

func TestDependenciesAndJump(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("Units (10 of 15)")
	h.a.jump("docker.service")
	h.key(vtinput.VK_F6)
	h.see("Details [Dependencies]", "Needs", "docker.socket (requires)", "network.target (wants)", "Needed by: nothing")

	h.key(vtinput.VK_TAB)
	h.key(vtinput.VK_DOWN)
	h.key(vtinput.VK_RETURN)
	h.see("docker.service (required by)", "type: all")
	if h.a.selected != "docker.socket" {
		t.Fatalf("selected %q", h.a.selected)
	}
}

func TestDependencyTreeStopsAtCycles(t *testing.T) {
	m := &systemd.Fake{
		UnitList: []model.Unit{{Name: "a.service"}, {Name: "b.service"}},
		Deps: map[string]model.Dependencies{
			"a.service": {Needs: []model.Relation{{Name: "b.service", Kind: "requires"}}},
			"b.service": {Needs: []model.Relation{{Name: "a.service", Kind: "requires"}}},
		},
	}
	tree := dependencyTree(t.Context(), m, "a.service")
	b := tree.needs[0]
	if len(b.children) != 1 || !b.children[0].repeated || len(b.children[0].children) != 0 {
		t.Fatalf("cycle not cut: %+v", b.children)
	}
	if got := dependencyTree(t.Context(), m, "missing"); got.err == nil {
		t.Fatal("missing unit must report an error")
	}
}

func TestMouse(t *testing.T) {
	h := start(t, 100, 30, demo())
	h.see("State: failed")
	h.click(5, 5) // second row of the list
	h.see("Journal: certbot-renew.service")
	h.click(h.a.frame.split+3, 2) // right pane title
	h.see("Details [Dependencies]")
	h.click(5, h.a.frame.logTop+2)
	if h.a.frame.focus != focusLog {
		t.Fatalf("focus = %d", h.a.frame.focus)
	}
}

func TestProblemsAreShown(t *testing.T) {
	opts := demo()
	opts.Demo = false
	opts.Manager.(*systemd.Fake).Warnings = []string{"3 unit properties could not be read"}
	opts.Journal.(*journal.Fake).Notice = journal.Restricted
	h := start(t, 100, 30, opts)
	h.see("READ-ONLY (sudo to manage)", "Only your own journal lines", "1 warnings")

	h = start(t, 100, 30, Options{Manager: &systemd.Fake{Err: errors.New("no bus")}, Journal: &journal.Fake{}, Root: true})
	h.see("ROOT: READ-WRITE", "LIST FAILED: no bus", "Cannot list units")
}

func TestExplainer(t *testing.T) {
	opts := demo()
	opts.Explainer = fakeExplainer{}
	h := start(t, 100, 30, opts)
	h.see("State: failed", "Unit")
	h.a.explain()
	h.see("Because of backup.service")
}

func TestSizes(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {60, 16}, {200, 60}, {40, 10}} {
		h := start(t, size[0], size[1], demo())
		if size[0] < minWidth {
			h.see("Terminal too small")
			continue
		}
		h.see("READ-WRITE", "backup.service", "failed", "Journal:")
	}
}

func TestPeriodicRefresh(t *testing.T) {
	opts := demo()
	opts.refreshEvery = 20 * time.Millisecond
	h := start(t, 100, 30, opts)
	h.a.filter.Search = "nginx"
	h.see("Units (1 of 15)", "%, ")
}
