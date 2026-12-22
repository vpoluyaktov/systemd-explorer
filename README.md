# systemd-explorer

A terminal systemd manager for headless Linux servers, in the Turbo Vision style.
A hobby project.

- Unit list with state, enabled at boot and uptime; failed units in red and first
- Details: CPU, memory and the process tree of a unit
- Live journal with a priority filter and colors
- Dependency tree: what a unit needs and what needs it
- As root: start, stop, restart, reload, enable, disable, and a drop-in override
  editor with validation and diff
- Timers: last run, next run and result
- Boot analysis: a chart of the units that took longest to start
- Menu bar, F-keys, dialogs and mouse support; works over SSH
- One static binary for linux/amd64 and linux/arm64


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
systemd-explorer --demo   # made-up data; actions change only that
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
| F7, Enter in the list | Actions on the selected unit (also the Unit menu) |
| t | Timers |
| b | Boot analysis |
| F8 | Journal priority (default: info and worse) |
| F9 | Menu |
| F10, Ctrl+C | Quit (inside a dialog, F10 only closes it) |
| Tab, Shift+Tab | Move between list, details and journal |

In the dependency tree, Left and Right collapse and expand, and Enter selects
that unit. `!!` marks a failed unit, `-` one that is not active, and `^` one that
is expanded elsewhere in the tree. The tree goes three levels deep.

## Managing units

Root only. A regular user gets no way to change anything.

**Actions.** Each one first lists the other units it is expected to stop, restart,
start or reload, and notes such as a socket that can start a stopped service
again. Enter picks Cancel. For SSH, networking, firewall and D-Bus units, or an
action that reaches one of them, you also have to type the unit name.

The list is worked out from dependency properties, because systemd has no dry
run. Treat it as a good estimate, not a guarantee.

**Edit override.** Writes `/etc/systemd/system/<unit>.d/override.conf` and never
the unit file, which you can view from the editor. Review runs
`systemd-analyze verify` on a temporary copy, shows what the change adds to its
output, and shows a diff. Content that systemd would reject cannot be saved.
Saving reloads systemd but does not restart the unit. Removing every setting
removes the file. Text you did not save is kept until you quit.

In dialogs, Tab moves between buttons and Alt+letter presses one.

## Timers and boot analysis

Both work without root and are also in the View menu. In either one, `Show unit`
(or Enter) selects the unit behind the row.

**Timers** lists loaded timers, failed ones first, then by next run. Result and
exit code belong to the latest run of the unit the timer starts, however it was
started.

**Boot analysis** shows up to 100 units, slowest first. It uses the timestamps
behind `systemd-analyze blame`, but leaves out units that were started or
restarted after boot had finished, because their boot time is gone. `blame` can
report weeks for such a unit. Units start in parallel, so times do not add up.
In a container only userspace time is shown.

## What is listed

By default the list holds services, plus failed units of any type. F4 shows other
types. Units that are inactive, or disabled at boot, are gray. That includes a
running service that will not start at the next boot. Unit templates (`name@.service`) and units that are mentioned but not
installed are left out. The list reloads every 6 seconds and the details every 2.

## Without sudo

- Units, their properties and process trees are readable by any user.
- The journal shows only your own lines unless you are in the `adm` or
  `systemd-journal` group. The journal panel says when that is so.
- If a system hides other users' processes (`hidepid`), the details say how many.

## Limits

- Not run on arm64, on a systemd older or newer than 255, or over a real
  SSH session other than through tmux.
- Actions and the editor were tested as root in an LXD container (systemd 255),
  not on a physical server, and not against networking units.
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
