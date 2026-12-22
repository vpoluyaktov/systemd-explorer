package systemd

import (
	"context"
	"errors"
	"fmt"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Do implements Controller.
func (d *DBus) Do(ctx context.Context, action model.Action, name string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	c, err := d.connect(ctx)
	if err != nil {
		return "", err
	}
	var job func(context.Context, string, string, chan<- string) (int, error)
	switch action {
	case model.Start:
		job = c.StartUnitContext
	case model.Stop:
		job = c.StopUnitContext
	case model.Restart:
		job = c.RestartUnitContext
	case model.Reload:
		job = c.ReloadUnitContext
	case model.Enable:
		return enable(ctx, c, name)
	case model.Disable:
		return disable(ctx, c, name)
	default:
		return "", fmt.Errorf("unknown action %q", action)
	}

	result := make(chan string, 1) // buffered: the sender must never block
	if _, err := job(ctx, name, "replace", result); err != nil {
		return "", fmt.Errorf("%s %s: %w", action, name, err)
	}
	select {
	case r := <-result:
		if r != "done" {
			return "", fmt.Errorf("%s %s: job %s; the journal says why", action, name, r)
		}
		return fmt.Sprintf("%s %s: done.", action, name), nil
	case <-ctx.Done():
		return "", fmt.Errorf("%s %s: still not finished, systemd carries on: %w", action, name, ctx.Err())
	}
}

func enable(ctx context.Context, c conn, name string) (string, error) {
	installable, changes, err := c.EnableUnitFilesContext(ctx, []string{name}, false, false)
	if err != nil {
		return "", fmt.Errorf("enable %s: %w", name, err)
	}
	if len(changes) == 0 {
		if !installable {
			return "", errors.New(name + " has no [Install] section, so it cannot be enabled; nothing was changed")
		}
		return name + " was already enabled; nothing was changed.", nil
	}
	return reloaded(ctx, c, fmt.Sprintf("Enabled %s (links changed: %d).", name, len(changes)))
}

func disable(ctx context.Context, c conn, name string) (string, error) {
	changes, err := c.DisableUnitFilesContext(ctx, []string{name}, false)
	if err != nil {
		return "", fmt.Errorf("disable %s: %w", name, err)
	}
	if len(changes) == 0 {
		return name + " had nothing to disable; nothing was changed.", nil
	}
	return reloaded(ctx, c, fmt.Sprintf("Disabled %s (links removed: %d).", name, len(changes)))
}

// reloaded runs daemon-reload after unit files changed, as systemctl does.
func reloaded(ctx context.Context, c conn, note string) (string, error) {
	if err := c.ReloadContext(ctx); err != nil {
		return "", fmt.Errorf("%s But daemon-reload failed: %w", note, err)
	}
	return note, nil
}
