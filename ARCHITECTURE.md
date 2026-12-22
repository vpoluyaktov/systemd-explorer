# systemd-explorer architecture

Terminal systemd manager for headless Linux servers. Conventions follow
[pci-explorer](https://github.com/vpoluyaktov/pci-explorer).

## Constraints

- Single static binary, no cgo, linux/amd64 and linux/arm64.
- UI: vtui v0.1.447 with its three `replace` directives (see `go.mod`).
- systemd over D-Bus (`go-systemd/v22/dbus`); logs from `journalctl -o json`,
  because the sdjournal package needs cgo.
- No polkit and no permission system of its own: a regular user is read-only,
  root is read-write.

## Packages

| Package | Role |
|---------|------|
| `cmd/systemd-explorer` | flags (`--demo`, `--version`), wiring, signals |
| `internal/model` | shared types, unit filter and order, text cleaning |
| `internal/systemd` | `Manager` interface, D-Bus implementation, fake and demo data |
| `internal/journal` | `Reader` interface, `journalctl` follower, fake and demo data |
| `internal/explain` | `Explainer` interface only |
| `internal/ui` | vtui front end; with `cmd`, the only importer of vtui |

## Interfaces

```go
type Manager interface {
	Units(ctx) ([]model.Unit, warnings []string, error)
	Details(ctx, name) (model.Details, error)
	Dependencies(ctx, name) (model.Dependencies, error) // direct neighbours
}

type Reader interface {
	Follow(ctx, journal.Query) (<-chan journal.Batch, error)
}

type Explainer interface {
	Explain(ctx, explain.Facts) (string, error)
}
```

`Explainer` gets copies of data and returns text, so it cannot change the system.
A later feature that proposes a change must use the same preview and confirmation
as a manual change. With no Explainer there is no menu item.

## Data

| Shown | Source |
|-------|--------|
| Units, states | `ListUnits` merged with `ListUnitFiles` |
| Uptime | `ActiveEnterTimestamp` |
| Resources | `CPUUsageNSec`, `MemoryCurrent`, `TasksCurrent` |
| Processes | `cgroup.procs` under `/sys/fs/cgroup`, then `/proc/<pid>` |
| Dependencies | `Requires`, `Wants`, ... and their reverses |
| Journal | `journalctl --follow`, restarted when the unit or priority changes |
| Journal access | `journalctl --lines=0`: JSON output prints no access hint |

Process trees assume the unified cgroup hierarchy (cgroup v2).

## UI rules

- vtui state is touched only on its goroutine; work returns through `PostTask`.
- One request of each kind at a time; a newer one replaces the waiting one.
- A replaced journal stream is cancelled and cannot add lines.
- Unit names, command lines and log text are untrusted: control characters are
  stripped before drawing.

## Quality

`go test ./...`, `go vet ./...`, golangci-lint v2.15.0. UI tests run headless on
vtui's silent screen. CI: lint, vet, test, static builds for both architectures.
