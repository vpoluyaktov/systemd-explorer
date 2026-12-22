package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/unxed/vtinput"
	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const (
	minWidth  = 60
	minHeight = 16
)

type focus int

const (
	focusList focus = iota
	focusRight
	focusLog
	focusCount
)

func color(s lineStyle) uint64 {
	background := vtui.Palette[vtui.ColTableText]
	on := func(rgb uint32) uint64 { return vtui.SetRGBBoth(0, rgb, vtui.GetRGBBack(background)) }
	switch s {
	case styleHeading:
		return vtui.Palette[vtui.ColTableColumnTitle]
	case styleError:
		return vtui.SetRGBBoth(0, 0xFFFFFF, 0xAA0000)
	case styleWarning:
		return vtui.SetRGBBoth(0, 0x000000, 0xFFCC00)
	case styleOK:
		return on(0x55FF55)
	case styleLogError:
		return on(0xFF7777)
	case styleLogWarning:
		return on(0xFFFF55)
	case styleLogNotice:
		return on(0xFFFFFF)
	case styleLogDebug:
		return on(0x8899AA)
	case styleDormant:
		return on(0x808080)
	}
	return background
}

// unitRow is one line of the unit list.
type unitRow struct {
	unit model.Unit
	now  time.Time
}

func (r unitRow) GetCellText(col int) string {
	switch col {
	case 0:
		return sanitize(r.unit.Name)
	case 1:
		return sanitize(r.unit.Active)
	case 2:
		return sanitize(r.unit.Enabled)
	}
	if r.unit.Since.IsZero() {
		return ""
	}
	return duration(r.now.Sub(r.unit.Since))
}

// dormant reports a unit that is not running or will not start at boot.
func (r unitRow) dormant() bool {
	return r.unit.Active == "inactive" || r.unit.Enabled == "disabled"
}

// GetCellAttr paints failed units red, brighter under the cursor, and dormant
// ones gray. The cursor keeps its own colors on gray rows.
func (r unitRow) GetCellAttr(_ int, attr uint64) uint64 {
	cursor := attr == vtui.Palette[vtui.ColTableSelectedText]
	switch {
	case r.unit.Failed() && cursor:
		return vtui.SetRGBBoth(0, 0xFFFF55, 0xDD0000)
	case r.unit.Failed():
		return color(styleError)
	case r.dormant() && !cursor:
		return color(styleDormant)
	}
	return attr
}

// mainFrame is the screen: unit list and details on top, journal below.
type mainFrame struct {
	vtui.BaseFrame
	app     *app
	table   *vtui.Table
	details *textPane
	deps    *vtui.TreeView
	log     *textPane
	focus   focus
	width   int
	height  int
	split   int // first column of the right pane
	logTop  int // first row of the journal pane
	capture func(*vtinput.InputEvent) bool
}

func newMainFrame(a *app) *mainFrame {
	table := vtui.NewTable(0, 0, 40, 10, []vtui.TableColumn{
		{Title: "Unit", MinWidth: 10},
		{Title: "State", Width: 8},
		{Title: "Boot", Width: 9},
		{Title: "Uptime", Width: 7, Alignment: vtui.AlignRight},
	})
	table.AlwaysShowCursor = true
	table.ShowScrollBar = true
	f := &mainFrame{app: a, table: table, details: newTextPane(color), log: newTextPane(color)}
	f.setDeps(nil)
	return f
}

// setDeps replaces the dependency tree; nil shows that it is loading.
func (f *mainFrame) setDeps(root *vtui.TreeNode) {
	if root == nil {
		root = &vtui.TreeNode{Expanded: true}
		root.AddChild(&vtui.TreeNode{Text: "Loading..."})
	}
	f.deps = vtui.NewTreeView(0, 0, 10, 5, root)
	f.deps.ShowRoot = false
	f.deps.Flatten()
	f.placeDeps()
}

func (f *mainFrame) placeDeps() {
	if f.width >= minWidth && f.height >= minHeight {
		f.deps.SetPosition(f.split+1, 3, f.width-2, f.logTop-2)
	}
}

func (f *mainFrame) tooSmall() bool { return f.width < minWidth || f.height < minHeight }

// ResizeConsole lays out the panes: row 0 menu, row 1 status, last row keys.
func (f *mainFrame) ResizeConsole(w, h int) {
	defer f.app.guard()
	f.width, f.height = w, h
	f.SetPosition(0, 0, w-1, h-1)
	if f.tooSmall() {
		return
	}
	// The list needs about 46 columns to keep names readable.
	f.split = max(min(w*60/100, 84), min(48, w-24))
	f.logTop = h - 1 - max(6, h*3/10)
	f.table.SetPosition(1, 3, f.split-2, f.logTop-2)
	f.table.TopPos = max(0, min(f.table.TopPos, f.table.ItemCount-f.table.ViewHeight))
	f.table.EnsureVisible()
	f.details.SetPosition(f.split+2, 3, w-2, f.logTop-2)
	f.placeDeps()
	f.log.SetPosition(2, f.logTop+1, w-2, h-3)
	f.log.scrollTo(f.log.maxTop())
}

func (f *mainFrame) box(scr *vtui.ScreenBuf, x1, y1, x2, y2 int, title string, focused bool) {
	p := vtui.NewPainter(scr)
	border, boxType := vtui.Palette[vtui.ColTableBox], vtui.SingleBox
	titleColor := vtui.Palette[vtui.ColTableTitle]
	if focused {
		boxType, titleColor = vtui.DoubleBox, vtui.Palette[vtui.ColTableSelectedText]
	}
	p.Fill(x1, y1, x2, y2, ' ', vtui.Palette[vtui.ColTableText])
	p.DrawBox(x1, y1, x2, y2, border, boxType)
	p.DrawTitle(x1, y1, x2, vtui.TruncateString(" "+title+" ", max(1, x2-x1-3), "..."), titleColor)
}

func (f *mainFrame) Show(scr *vtui.ScreenBuf) {
	defer f.app.guard()
	f.ScreenObject.Show(scr)
	if f.tooSmall() {
		scr.FillRect(0, 0, f.width-1, f.height-1, ' ', color(styleText))
		message := fmt.Sprintf("Terminal too small. Enlarge it to %dx%d, or press F10 to quit.", minWidth, minHeight)
		for i, s := range vtui.WrapText(message, max(1, f.width)) {
			scr.Write(0, i, vtui.StringToCharInfo(s, color(styleWarning)))
		}
		return
	}
	f.statusBar(scr)

	listTitle := fmt.Sprintf("Units (%d of %d)", len(f.app.shown), len(f.app.units))
	right := "[Details] Dependencies"
	if f.app.showDeps {
		right = "Details [Dependencies]"
	}
	bottom := f.logTop - 1
	f.box(scr, 0, 2, f.split-1, bottom, listTitle, f.focus == focusList)
	f.box(scr, f.split, 2, f.width-1, bottom, right, f.focus == focusRight)
	f.box(scr, 0, f.logTop, f.width-1, f.height-2, f.app.journalTitle(), f.focus == focusLog)

	f.table.SetFocus(f.focus == focusList)
	f.table.Show(scr)
	if f.app.showDeps {
		f.deps.SetFocus(f.focus == focusRight)
		f.deps.Show(scr)
	} else {
		f.details.Show(scr)
	}
	f.log.Show(scr)
	f.app.menu.Show(scr)
}

// statusBar is row 1: the mode first, so that it is never cut off.
func (f *mainFrame) statusBar(scr *vtui.ScreenBuf) {
	mode, style := f.app.mode()
	rest, restStyle := f.app.status()
	scr.FillRect(0, 1, f.width-1, 1, ' ', color(restStyle))
	label := " " + mode + " "
	scr.Write(0, 1, vtui.StringToCharInfo(label, color(style)))
	room := f.width - len(label) - 2
	scr.Write(len(label)+1, 1, vtui.StringToCharInfo(vtui.TruncateString(rest, room, "..."), color(restStyle)))
}

func (a *app) mode() (string, lineStyle) {
	switch {
	case a.opts.Demo:
		return "DEMO: READ-WRITE", styleWarning
	case a.opts.Root:
		return "ROOT: READ-WRITE", styleError
	}
	return "READ-ONLY (sudo to manage)", styleWarning
}

func (a *app) status() (string, lineStyle) {
	var parts []string
	style := styleText
	if a.unitsErr != nil {
		parts, style = append(parts, "LIST FAILED: "+a.unitsErr.Error()), styleError
	} else if !a.listed {
		parts = append(parts, "Loading units...")
	} else {
		failed := 0
		for _, u := range a.units {
			if u.Failed() {
				failed++
			}
		}
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if a.busy != "" {
		parts, style = append(parts, "WORKING: "+a.busy), styleWarning
	}
	if a.reading != "" {
		parts = append(parts, "Reading "+a.reading+"...")
	}
	if a.filter.Search != "" {
		parts = append(parts, "search: "+a.filter.Search)
	}
	switch a.filter.Type {
	case model.TypeDefault:
		parts = append(parts, "type: services")
	default:
		parts = append(parts, "type: "+a.filter.Type)
	}
	if a.filter.State != model.StateAll {
		parts = append(parts, "state: "+a.filter.State)
	}
	if n := len(a.warnings); n > 0 {
		parts = append(parts, fmt.Sprintf("%d warnings (Help menu)", n))
	}
	return sanitize(strings.Join(parts, " | ")), style
}

func (f *mainFrame) switchPane()   { f.focus = (f.focus + 1) % focusCount }
func (f *mainFrame) previousPane() { f.focus = (f.focus + focusCount - 1) % focusCount }

func ctrlPressed(e *vtinput.InputEvent) bool {
	return e.ControlKeyState&(vtinput.LeftCtrlPressed|vtinput.RightCtrlPressed) != 0
}

func altPressed(e *vtinput.InputEvent) bool {
	return e.ControlKeyState&(vtinput.LeftAltPressed|vtinput.RightAltPressed) != 0
}

// libraryShortcut reports vtui's built-in global shortcuts that make no sense
// here: close or clone workspace, window list, screen dump to the home directory.
func libraryShortcut(e *vtinput.InputEvent) bool {
	if e.Type == vtinput.MouseEventType {
		return e.ButtonState == vtinput.RightmostButtonPressed && ctrlPressed(e) && altPressed(e)
	}
	if e.Type != vtinput.KeyEventType {
		return false
	}
	if e.VirtualKeyCode == vtinput.VK_F12 {
		return true
	}
	if !ctrlPressed(e) {
		return false
	}
	switch e.VirtualKeyCode {
	case vtinput.VK_W, vtinput.VK_N, vtinput.VK_TAB:
		return true
	case vtinput.VK_P:
		return e.ControlKeyState&vtinput.ShiftPressed != 0
	}
	return false
}

func (f *mainFrame) ProcessKey(e *vtinput.InputEvent) (handled bool) {
	defer f.app.guard()
	if e.Type != vtinput.KeyEventType || !e.KeyDown {
		return false
	}
	if libraryShortcut(e) {
		return true
	}
	if ctrlPressed(e) && e.VirtualKeyCode == vtinput.VK_C {
		f.app.quit()
		return true
	}
	// Leave F9 and Alt+letter to vtui, which opens the menu bar with them.
	if altPressed(e) {
		return false
	}
	switch e.VirtualKeyCode {
	case vtinput.VK_F1:
		f.app.showHelp()
	case vtinput.VK_F2:
		f.app.toggleScope()
	case vtinput.VK_F3:
		f.app.search()
	case vtinput.VK_F4:
		f.app.chooseFilter()
	case vtinput.VK_F5:
		f.app.refresh()
	case vtinput.VK_F6:
		f.app.toggleDeps()
	case vtinput.VK_F7:
		f.app.openActions()
	case vtinput.VK_F8:
		f.app.chooseLevel()
	case vtinput.VK_F9:
		return false
	case vtinput.VK_F10:
		f.app.quit()
	case vtinput.VK_TAB:
		if e.ControlKeyState&vtinput.ShiftPressed != 0 {
			f.previousPane()
		} else {
			f.switchPane()
		}
	case vtinput.VK_ESCAPE:
		f.app.setSearch("")
	default:
		switch e.Char {
		case '/':
			f.app.search()
			return true
		case 't':
			f.app.showTimers()
			return true
		case 'b':
			f.app.showBoot()
			return true
		}
		return f.paneKey(e)
	}
	return true
}

func (f *mainFrame) paneKey(e *vtinput.InputEvent) bool {
	if f.tooSmall() {
		return false
	}
	switch {
	case f.focus == focusLog:
		return f.log.ProcessKey(e)
	case f.focus == focusRight && !f.app.showDeps:
		return f.details.ProcessKey(e)
	case f.focus == focusRight:
		if e.VirtualKeyCode == vtinput.VK_RETURN {
			f.jumpToDependency()
			return true
		}
		return f.deps.ProcessKey(e)
	}
	if e.VirtualKeyCode == vtinput.VK_RETURN {
		f.app.openActions()
		return true
	}
	handled := f.table.ProcessKey(e)
	f.app.syncSelection()
	return handled
}

func (f *mainFrame) jumpToDependency() {
	nodes := visibleNodes(f.deps.Root)
	if pos := f.deps.SelectPos; pos >= 0 && pos < len(nodes) {
		if name, ok := nodes[pos].Data.(string); ok {
			f.app.jump(name)
		}
	}
}

func (f *mainFrame) ProcessMouse(e *vtinput.InputEvent) (handled bool) {
	defer f.app.guard()
	if f.tooSmall() {
		return false
	}
	if f.capture != nil {
		f.capture(e)
		if vtui.IsMouseRelease(e) {
			f.capture = nil
		}
		f.app.syncSelection()
		return true
	}
	x, y := int(e.MouseX), int(e.MouseY)
	if y < 2 || y > f.height-2 {
		return false
	}
	press := vtui.IsMousePress(e)
	area, target := focusList, f.table.ProcessMouse
	switch {
	case y >= f.logTop:
		area, target = focusLog, f.log.ProcessMouse
	case x >= f.split:
		if press && y == 2 {
			f.app.toggleDeps()
			return true
		}
		area, target = focusRight, f.details.ProcessMouse
		if f.app.showDeps {
			target = f.deps.ProcessMouse
		}
	}
	if press {
		f.focus = area
	}
	handled = target(e)
	if handled && press {
		f.capture = target
	}
	f.app.syncSelection()
	return handled || press
}

func (f *mainFrame) GetType() vtui.FrameType { return vtui.TypeUser }

func (f *mainFrame) HandleCommand(cmd int, _ any) bool {
	if cmd == vtui.CmQuit {
		f.app.quit()
		return true
	}
	return false
}

func (f *mainFrame) HandleBroadcast(int, any) bool { return false }

func (f *mainFrame) Valid(int) bool { return true }

func (f *mainFrame) GetKeyLabels() *vtui.KeySet {
	// Slots are width/12 cells, so at 80 columns a label has four.
	return &vtui.KeySet{Normal: vtui.KeyBarLabels{
		0: "Help", 1: "Scop", 2: "Find", 3: "Filt", 4: "Scan", 5: "Deps", 6: "Act", 7: "Prio", 8: "Menu", 9: "Quit",
	}}
}

// mount builds the frames and global bars on an initialised FrameManager.
func (a *app) mount(width, height int) {
	fm := vtui.FrameManager
	a.frame = newMainFrame(a)

	a.menu = vtui.NewMenuBar(nil)
	a.menu.SetOwner(a.frame)
	a.menu.SetPosition(0, 0, width-1, 0)
	a.menu.SetVisible(true)
	fm.MenuBar = a.menu
	a.updateMenu()

	keys := vtui.NewKeyBar()
	keys.SetPosition(0, height-1, width-1, height-1)
	keys.SetVisible(true)
	fm.KeyBar = keys

	fm.OnRender = fixQuitLabel
	fm.EventFilter = libraryShortcut

	help := vtui.NewHelpEngine(nil)
	help.AddTopic(&vtui.HelpTopic{Name: "Contents", Lines: helpText})
	vtui.GlobalHelpEngine = help

	fm.Push(vtui.NewDesktop())
	a.frame.ResizeConsole(width, height)
	a.showDetails(false)
	fm.Push(a.frame)
}

// fixQuitLabel widens the F10 hint: at 72-83 columns vtui's equal-width key
// bar slots leave only three cells for it ("10Qui").
func fixQuitLabel(scr *vtui.ScreenBuf) {
	const slot = 6
	bar := vtui.FrameManager.KeyBar
	if bar == nil || scr.Width()/12 != slot || scr.Height() == 0 {
		return
	}
	scr.Write(9*slot+2, scr.Height()-1, vtui.StringToCharInfo("Quit", vtui.Palette[vtui.ColKeyBarText]))
}
