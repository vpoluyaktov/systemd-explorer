package ui

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/unxed/vtui"

	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const (
	requestTimeout  = 20 * time.Second
	journalLines    = 200
	journalKept     = 1000
	listEveryNTicks = 3
)

// app is the UI state. All fields are owned by the UI goroutine.
type app struct {
	ctx  context.Context
	opts Options
	wg   sync.WaitGroup

	frame *mainFrame
	menu  *vtui.MenuBar
	fatal error

	units      []model.Unit // everything, unfiltered
	shown      []model.Unit // the rows of the list
	states     map[string]model.Unit
	filter     model.Filter
	selected   string // unit name, kept across refreshes
	listed     bool   // a list has arrived
	unitsErr   error
	warnings   []string
	listLoad   loader
	detailLoad loader
	depsLoad   loader
	details    model.Details
	detailsErr error
	cpuPercent float64
	hasPercent bool
	showDeps   bool
	depsFor    string
	ticks      int
	busy       string            // the change in flight
	reading    string            // the report being read
	drafts     map[string]string // unsaved override text by unit

	logAll     bool // whole system instead of the selected unit
	logLevel   int
	logQuery   journal.Query
	logCancel  context.CancelFunc
	logTimer   *time.Timer
	logEntries []model.Entry
	logNotice  string
	logErr     error
}

func newApp(ctx context.Context, opts Options) *app {
	return &app{ctx: ctx, opts: opts, logLevel: 6, states: map[string]model.Unit{}, drafts: map[string]string{}}
}

func (a *app) start() {
	a.refreshList()
	if a.opts.refreshEvery <= 0 {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.guardWorker()
		ticker := time.NewTicker(a.opts.refreshEvery)
		defer ticker.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-ticker.C:
				vtui.FrameManager.PostTask(a.safe(a.tick))
			}
		}
	}()
}

func (a *app) tick() {
	a.ticks++
	if a.ticks%listEveryNTicks == 0 {
		a.refreshList()
	}
	a.loadDetails()
}

// refresh reloads everything on request.
func (a *app) refresh() {
	a.refreshList()
	a.loadDetails()
	a.depsFor = ""
	a.loadDeps()
	a.restartJournal()
}

// loader runs at most one request of a kind at a time.
type loader struct{ busy, again bool }

// load runs a job off the UI goroutine and its result on it. A request made
// meanwhile is prepared afresh and run once afterwards.
func (a *app) load(l *loader, prepare func() func(context.Context) func()) {
	if l.busy {
		l.again = true
		return
	}
	job := prepare()
	if job == nil {
		return
	}
	l.busy = true
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.guardWorker()
		ctx, cancel := context.WithTimeout(a.ctx, requestTimeout)
		defer cancel()
		apply := job(ctx)
		vtui.FrameManager.PostTask(a.safe(func() {
			l.busy = false
			apply()
			if l.again {
				l.again = false
				a.load(l, prepare)
			}
		}))
	}()
}

func (a *app) refreshList() {
	a.load(&a.listLoad, func() func(context.Context) func() {
		return func(ctx context.Context) func() {
			units, warnings, err := a.opts.Manager.Units(ctx)
			return func() {
				a.unitsErr = err
				if err != nil {
					if a.selected == "" {
						a.showDetails(false)
					}
					return
				}
				a.units, a.warnings, a.listed = units, warnings, true
				clear(a.states)
				for _, u := range units {
					a.states[u.Name] = u
				}
				a.applyFilter()
			}
		}
	})
}

// applyFilter rebuilds the list, keeping the selected unit where possible.
func (a *app) applyFilter() {
	table := a.frame.table
	old := table.SelectPos
	a.shown = model.Select(a.units, a.filter)
	rows := make([]vtui.TableRow, len(a.shown))
	now := time.Now()
	for i, u := range a.shown {
		rows[i] = unitRow{unit: u, now: now}
	}
	table.SetRows(rows)

	pos := slices.IndexFunc(a.shown, func(u model.Unit) bool { return u.Name == a.selected })
	if pos < 0 {
		pos = max(0, min(old, len(a.shown)-1))
		if a.selected == "" {
			pos = 0
		}
	}
	if len(a.shown) > 0 {
		table.SetSelectPos(pos)
	}
	a.syncSelection()
	if a.selected == "" {
		a.showDetails(false)
	}
	a.updateMenu()
}

// syncSelection follows the list cursor after input or a new list.
func (a *app) syncSelection() {
	name := ""
	if pos := a.frame.table.SelectPos; pos >= 0 && pos < len(a.shown) {
		name = a.shown[pos].Name
	}
	if name == a.selected {
		return
	}
	a.selected = name
	a.details, a.detailsErr, a.hasPercent = model.Details{}, nil, false
	a.showDetails(false)
	a.loadDetails()
	a.loadDeps()
	if !a.logAll {
		a.restartJournal()
	}
	a.updateMenu()
}

// jump selects a unit, dropping filters that hide it.
func (a *app) jump(name string) {
	index := func() int {
		return slices.IndexFunc(a.shown, func(u model.Unit) bool { return u.Name == name })
	}
	if index() < 0 {
		if _, ok := a.states[name]; !ok {
			a.message("Not found", name+" is not loaded or installed.")
			return
		}
		a.filter = model.Filter{Type: model.TypeAll}
		a.applyFilter()
	}
	a.frame.table.SetSelectPos(index())
	a.syncSelection()
}

func (a *app) loadDetails() {
	a.load(&a.detailLoad, func() func(context.Context) func() {
		name := a.selected
		if name == "" {
			return nil
		}
		return func(ctx context.Context) func() {
			d, err := a.opts.Manager.Details(ctx, name)
			return func() {
				if name != a.selected {
					return
				}
				a.setDetails(d, err)
			}
		}
	})
}

func (a *app) setDetails(d model.Details, err error) {
	previous := a.details
	sameUnit := previous.Unit.Name == d.Unit.Name
	a.details, a.detailsErr = d, err
	elapsed := d.Taken.Sub(previous.Taken)
	a.hasPercent = false
	if err == nil && sameUnit && d.HasCPU && previous.HasCPU && elapsed > 0 && d.CPUTime >= previous.CPUTime {
		a.cpuPercent = 100 * float64(d.CPUTime-previous.CPUTime) / float64(elapsed)
		a.hasPercent = true
	}
	a.showDetails(sameUnit)
}

func (a *app) showDetails(keepScroll bool) {
	a.frame.details.setDocument(a.detailsDocument(), keepScroll)
}

func (a *app) toggleDeps() {
	a.showDeps = !a.showDeps
	a.loadDeps()
}

func (a *app) loadDeps() {
	if !a.showDeps || a.depsFor == a.selected {
		return
	}
	a.frame.setDeps(nil)
	a.load(&a.depsLoad, func() func(context.Context) func() {
		name := a.selected
		if name == "" {
			return nil
		}
		return func(ctx context.Context) func() {
			tree := dependencyTree(ctx, a.opts.Manager, name)
			return func() {
				if name == a.selected {
					a.depsFor = name
					a.frame.setDeps(a.treeNodes(tree))
				}
			}
		}
	})
}

// restartJournal follows the journal for the current scope, after a short
// pause so that scrolling the list does not start a process per row.
func (a *app) restartJournal() {
	a.stopJournal()
	a.logEntries, a.logNotice, a.logErr = nil, "", nil
	a.showJournal(false)
	q := journal.Query{Priority: a.logLevel, Lines: journalLines}
	if !a.logAll {
		if a.selected == "" {
			return
		}
		q.Unit = a.selected
	}
	a.logQuery = q
	ctx, cancel := context.WithCancel(a.ctx)
	a.logCancel = cancel
	a.wg.Add(1)
	a.logTimer = time.AfterFunc(a.opts.journalDelay, func() {
		defer a.wg.Done()
		defer a.guardWorker()
		a.follow(ctx, q)
	})
}

func (a *app) stopJournal() {
	if a.logTimer != nil && a.logTimer.Stop() {
		a.wg.Done() // it will never run
	}
	a.logTimer = nil
	if a.logCancel != nil {
		a.logCancel()
		a.logCancel = nil
	}
}

// follow runs off the UI goroutine until ctx ends.
func (a *app) follow(ctx context.Context, q journal.Query) {
	// Checked on the UI goroutine, so a replaced stream cannot add lines.
	post := func(f func()) {
		vtui.FrameManager.PostTask(a.safe(func() {
			if ctx.Err() == nil {
				f()
			}
		}))
	}
	if ctx.Err() != nil {
		return
	}
	batches, err := a.opts.Journal.Follow(ctx, q)
	if err != nil {
		post(func() { a.logErr = err; a.showJournal(true) })
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case b, ok := <-batches:
			if !ok {
				return
			}
			post(func() { a.addJournal(b) })
		}
	}
}

func (a *app) addJournal(b journal.Batch) {
	if b.Notice != "" {
		a.logNotice = b.Notice
	}
	if b.Err != nil {
		a.logErr = b.Err
	}
	a.logEntries = append(a.logEntries, b.Entries...)
	if extra := len(a.logEntries) - journalKept; extra > 0 {
		a.logEntries = slices.Delete(a.logEntries, 0, extra)
	}
	a.showJournal(true)
}

func (a *app) showJournal(follow bool) {
	doc := journalDocument(a.logEntries, a.logNotice, a.logErr)
	if follow {
		a.frame.log.follow(doc)
		return
	}
	a.frame.log.setDocument(doc, false)
}

func (a *app) toggleScope() {
	a.logAll = !a.logAll
	a.restartJournal()
}

func (a *app) setLevel(level int) {
	if level != a.logLevel {
		a.logLevel = level
		a.restartJournal()
	}
}
