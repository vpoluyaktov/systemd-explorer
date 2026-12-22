# systemd-explorer

A terminal systemd manager for headless Linux servers, in the Turbo Vision style.
A hobby project.

- Unit list with state, enabled at boot and uptime; failed units in red and first
- Details: CPU, memory and the process tree of a unit
- Live journal with a priority filter and colors
- Dependency tree: what a unit needs and what needs it
- Menu bar, F-keys, dialogs and mouse support; works over SSH
- One static binary for linux/amd64 and linux/arm64

This version is **view only**. Managing units (start, stop, enable, drop-in
overrides) is Phase 2; timers and boot analysis are Phase 3.

## Build

Go 1.26.6 or newer (older Go downloads it automatically):

```
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' \
  -tags goffi_static,vtui_nogogpu,vtui_noebiten,vtui_nococoa ./cmd/systemd-explorer
```

All the tags matter: without `goffi_static` the binary is dynamically linked even
with `CGO_ENABLED=0`.

## Use

```
systemd-explorer          # this machine, read-only
sudo systemd-explorer     # root: read-write
systemd-explorer --demo   # made-up data, nothing is read or changed
systemd-explorer --version
```

The second row of the screen always shows the mode.

| Key | Action |
|-----|--------|
| F1 | Help |
| F2 | Journal of the selected unit, or of all units |
| F3, `/` | Search name and description |
| Esc | Clear the search |
| F4 | Filter by type and state |
| F5 | Reload |
| F6 | Details or dependencies |
| F8 | Journal priority (default: info and worse) |
| F9 | Menu |
| F10, Ctrl+C | Quit (inside a dialog, F10 only closes it) |
| Tab, Shift+Tab | Move between list, details and journal |

In the dependency tree, Left and Right collapse and expand, and Enter selects
that unit. `!!` marks a failed unit, `-` one that is not active, and `^` one that
is expanded elsewhere in the tree. The tree goes three levels deep.

## What is listed

By default the list holds services, plus failed units of any type. F4 shows other
types. Unit templates (`name@.service`) and units that are mentioned but not
installed are left out. The list reloads every 6 seconds and the details every 2.

## Without sudo

- Units, their properties and process trees are readable by any user.
- The journal shows only your own lines unless you are in the `adm` or
  `systemd-journal` group. The journal panel says when that is so.
- If a system hides other users' processes (`hidepid`), the details say how many.

## Limits

- Not run as root, on arm64, on a systemd older or newer than 255, or over a real
  SSH session other than through tmux.
- The first read of a large journal can take several seconds.
- CPU percentage needs two samples, so it appears after about 2 seconds. Over
  100% means more than one core.
- If the UI library panics, a report with stack traces, recent keystrokes and UI
  text is written to `<user cache>/systemd-explorer/crashes`.

## Development

```
go test ./...
go vet ./...
golangci-lint run ./...                            # v2.15.0 or newer
SYSTEMD_EXPLORER_LIVE=1 go test ./internal/journal # read-only, real journal
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for the layout and
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for licences.
