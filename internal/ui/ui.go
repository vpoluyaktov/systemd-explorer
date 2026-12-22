// Package ui is the vtui front end of systemd-explorer.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/unxed/vtinput"
	"github.com/unxed/vtui"
	"golang.org/x/term"

	"github.com/vpoluyaktov/systemd-explorer/internal/explain"
	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
)

// Options configures Run.
type Options struct {
	Manager    systemd.Manager
	Controller systemd.Controller // nil: read-only
	Journal    journal.Reader
	Explainer  explain.Explainer // nil: no AI menu item
	Root       bool              // running as root: read-write
	Demo       bool              // simulated data, shown as such
	Version    string

	refreshEvery time.Duration // 0: no periodic refresh
	journalDelay time.Duration // waits out fast scrolling before reading logs
}

// Run shows the UI until the user quits or ctx is cancelled. The terminal is
// restored before it returns.
func Run(ctx context.Context, opts Options) (err error) {
	if opts.Manager == nil || opts.Journal == nil {
		return errors.New("ui: no systemd access")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("ui: standard input and output must be a terminal")
	}
	opts.refreshEvery, opts.journalDelay = 2*time.Second, 200*time.Millisecond

	cleanup, crashErr := setupVTUI()
	defer cleanup()
	if crashErr != nil {
		// Shown once the terminal is restored as well as before it is taken.
		defer func() { err = errors.Join(err, crashErr) }()
	}

	restore, err := vtui.PrepareTerminal()
	if err != nil {
		return fmt.Errorf("ui: prepare terminal: %w", err)
	}
	defer restore()

	width, height, err := vtui.GetTerminalSize()
	if err != nil || width <= 0 || height <= 0 {
		width, height = 80, 24
	}
	scr := vtui.NewScreenBuf()
	scr.AllocBuf(width, height)
	vtui.FrameManager.Init(scr)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	a := newApp(ctx, opts)
	defer func() {
		cancel()
		a.waitWorkers(time.Second)
		if a.fatal != nil {
			err = a.fatal
		}
	}()
	a.mount(width, height)

	stop := context.AfterFunc(ctx, func() {
		vtui.FrameManager.PostTask(a.quit)
	})
	defer stop()

	a.start()
	vtui.FrameManager.Run(vtinput.NewReader(os.Stdin, false))
	return nil
}

// waitWorkers gives background goroutines a bounded time to stop: a hung
// D-Bus call must not stop the program from exiting.
func (a *app) waitWorkers(limit time.Duration) {
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func (a *app) quit() { vtui.FrameManager.Shutdown() }

// fail records the first fatal error and stops the UI.
func (a *app) fail(err error) {
	if a.fatal == nil {
		a.fatal = err
	}
	a.quit()
}

// guard turns a panic in UI code into an error returned by Run, after the
// terminal is restored. It must be deferred directly.
func (a *app) guard() {
	if r := recover(); r != nil {
		a.fail(fmt.Errorf("ui: panic: %v\n%s", r, debug.Stack()))
	}
}

// guardWorker forwards a panic of a background goroutine to the UI goroutine.
func (a *app) guardWorker() {
	if r := recover(); r != nil {
		err := fmt.Errorf("ui: panic: %v\n%s", r, debug.Stack())
		vtui.FrameManager.PostTask(func() { a.fail(err) })
	}
}

func (a *app) safe(f func()) func() {
	return func() {
		defer a.guard()
		f()
	}
}
