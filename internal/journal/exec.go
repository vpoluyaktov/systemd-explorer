package journal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const (
	flushEvery = 100 * time.Millisecond
	maxBatch   = 500
	maxLine    = 1 << 20
)

// Restricted is the notice shown when other users' lines are hidden.
const Restricted = "Only your own journal lines are visible. Run with sudo to see all."

// Journalctl follows the journal by running journalctl.
type Journalctl struct {
	Path string // "" for journalctl from PATH
}

func arguments(q Query) []string {
	args := []string{
		"--output=json", "--follow", "--no-pager",
		"--lines=" + strconv.Itoa(q.Lines),
		"--priority=" + strconv.Itoa(q.Priority),
	}
	if q.Unit != "" {
		// The = form keeps a name such as -.mount from reading as a flag.
		args = append(args, "--unit="+q.Unit)
	}
	return args
}

// Follow implements Reader.
func (j Journalctl) Follow(ctx context.Context, q Query) (<-chan Batch, error) {
	path := j.Path
	if path == "" {
		path = "journalctl"
	}
	cmd := command(ctx, path, arguments(q)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("journalctl: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("journalctl: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start journalctl: %w", err)
	}

	out := make(chan Batch)
	send := func(b Batch) {
		select {
		case out <- b:
		case <-ctx.Done():
		}
	}

	var errText strings.Builder
	var side sync.WaitGroup
	side.Add(2)
	go func() {
		defer side.Done()
		lines := bufio.NewScanner(stderr)
		for lines.Scan() {
			if errText.Len() < 2000 {
				errText.WriteString(lines.Text() + " ")
			}
		}
		// Keep draining so that the process cannot block on a full pipe.
		_, _ = io.Copy(io.Discard, stderr)
	}()
	go func() {
		defer side.Done()
		switch limited, err := restricted(ctx, path); {
		case ctx.Err() != nil:
		case err != nil:
			send(Batch{Notice: fmt.Sprintf("Cannot tell whether journal lines are hidden: %v", err)})
		case limited:
			send(Batch{Notice: Restricted})
		}
	}()

	lines := make(chan model.Entry)
	var readErr error
	go func() {
		defer close(lines)
		s := bufio.NewScanner(stdout)
		s.Buffer(make([]byte, 64<<10), maxLine)
		for s.Scan() {
			e, err := parse(s.Bytes())
			if err != nil {
				e = model.Entry{Priority: 4, Source: "systemd-explorer", Message: err.Error()}
			}
			select {
			case lines <- e:
			case <-ctx.Done():
				return
			}
		}
		readErr = s.Err()
		if readErr != nil {
			_ = cmd.Process.Kill() // nothing reads it any more
		}
	}()

	go func() {
		defer close(out)
		batch(ctx, lines, send)
		side.Wait()
		err := cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		if readErr != nil {
			send(Batch{Err: fmt.Errorf("read journalctl: %w", readErr)})
		} else if err != nil {
			send(Batch{Err: fmt.Errorf("journalctl: %w: %s", err, strings.TrimSpace(errText.String()))})
		} else {
			send(Batch{Err: errors.New("journalctl stopped")})
		}
	}()
	return out, nil
}

func command(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // fixed flags, unit passed as one argument
	// The access hint is recognised by its English text.
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	cmd.WaitDelay = time.Second
	return cmd
}

// restricted asks whether this user is shown only part of the journal. It needs
// a call of its own: with --output=json journalctl prints no hint.
func restricted(ctx context.Context, path string) (bool, error) {
	var stderr strings.Builder
	cmd := command(ctx, path, "--lines=0", "--no-pager")
	cmd.Stderr = &stderr
	err := cmd.Run()
	text := stderr.String()
	if strings.Contains(text, "not seeing messages from other users") || strings.Contains(text, "insufficient permissions") {
		return true, nil
	}
	return false, err
}

// batch groups lines so that a busy journal does not flood the UI. It returns
// when lines is closed.
func batch(ctx context.Context, lines <-chan model.Entry, send func(Batch)) {
	var pending []model.Entry
	flush := func() {
		if len(pending) > 0 {
			send(Batch{Entries: pending})
			pending = nil
		}
	}
	ticker := time.NewTicker(flushEvery)
	defer ticker.Stop()
	for {
		select {
		case e, ok := <-lines:
			if !ok {
				flush()
				return
			}
			if pending = append(pending, e); len(pending) >= maxBatch {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			return // the reader closes lines on its own
		}
	}
}
