// Command systemd-explorer is a terminal systemd manager for headless servers.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/journal"
	"github.com/vpoluyaktov/systemd-explorer/internal/systemd"
	"github.com/vpoluyaktov/systemd-explorer/internal/ui"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	status := run(ctx, os.Args[1:], os.Stdout, os.Stderr, ui.Run)
	stop()
	os.Exit(status)
}

// run parses args, wires the data sources to the UI and returns the exit status.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, show func(context.Context, ui.Options) error) int {
	flags := flag.NewFlagSet("systemd-explorer", flag.ContinueOnError)
	flags.SetOutput(stderr)
	demo := flags.Bool("demo", false, "show made-up data; nothing on this system is read or changed")
	showVersion := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		return report(stderr, 2, "unexpected argument %q", flags.Arg(0))
	}
	if *showVersion {
		if _, err := fmt.Fprintln(stdout, "systemd-explorer", version); err != nil {
			return report(stderr, 1, "%v", err)
		}
		return 0
	}

	opts := ui.Options{Version: version, Demo: *demo}
	if *demo {
		now := time.Now()
		fake := systemd.NewDemo(now)
		opts.Manager, opts.Controller, opts.Journal = fake, fake, journal.NewDemo(now)
	} else {
		bus := systemd.NewDBus()
		defer bus.Close()
		opts.Manager, opts.Journal = bus, journal.Journalctl{}
		if opts.Root = os.Geteuid() == 0; opts.Root {
			opts.Controller = bus // only root may change anything
		}
	}
	if err := show(ctx, opts); err != nil {
		return report(stderr, 1, "%v", err)
	}
	return 0
}

// report prints an error line and returns status; a failure to print changes nothing.
func report(stderr io.Writer, status int, format string, args ...any) int {
	_, _ = fmt.Fprintf(stderr, "systemd-explorer: "+format+"\n", args...)
	return status
}
