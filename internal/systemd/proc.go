package systemd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const (
	maxProcesses  = 500
	maxCommandLen = 200
)

// procReader reads a control group's processes. go-systemd has no call for it.
type procReader struct{ cgroup, proc string }

// tree returns the processes of the control group and its subgroups in
// depth-first order, and a note when some could not be read.
func (r procReader) tree(group string) ([]model.Process, string) {
	root := filepath.Join(r.cgroup, filepath.Clean("/"+group))
	var pids []int
	var problem error
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				problem = err
			}
			return nil
		}
		if e.IsDir() || e.Name() != "cgroup.procs" {
			return nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // path is under the cgroup root
		if err != nil {
			problem = err
			return nil
		}
		for _, f := range strings.Fields(string(data)) {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
		return nil
	})
	if err != nil {
		problem = err
	}

	slices.Sort(pids)
	total := len(pids)
	pids = pids[:min(total, maxProcesses)]
	procs := make(map[int]model.Process, len(pids))
	unreadable := 0
	for _, pid := range pids {
		p, err := r.process(pid)
		switch {
		case err == nil:
			procs[pid] = p
		case !errors.Is(err, fs.ErrNotExist): // gone processes are expected
			unreadable++
		}
	}

	var notes []string
	if problem != nil {
		notes = append(notes, fmt.Sprintf("control group not fully readable: %v", problem))
	}
	if unreadable > 0 {
		notes = append(notes, fmt.Sprintf("%d processes hidden; run with sudo to see them", unreadable))
	}
	if total > maxProcesses {
		notes = append(notes, fmt.Sprintf("showing %d of %d processes", maxProcesses, total))
	}
	return arrange(pids, procs), strings.Join(notes, "; ")
}

func (r procReader) process(pid int) (model.Process, error) {
	dir := filepath.Join(r.proc, strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(dir, "stat")) //nolint:gosec // path is under /proc
	if err != nil {
		return model.Process{}, err
	}
	// "pid (comm) state ppid ...": comm may itself hold spaces and parentheses.
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return model.Process{}, fmt.Errorf("malformed stat of process %d", pid)
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 2 {
		return model.Process{}, fmt.Errorf("malformed stat of process %d", pid)
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return model.Process{}, fmt.Errorf("malformed stat of process %d: %w", pid, err)
	}
	command := "[" + string(stat[open+1:end]) + "]"
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline")) //nolint:gosec // path is under /proc
	if err == nil {
		if s := strings.TrimSpace(string(bytes.ReplaceAll(cmdline, []byte{0}, []byte{' '}))); s != "" {
			command = s
		}
	}
	if len(command) > maxCommandLen {
		command = strings.ToValidUTF8(command[:maxCommandLen], "") + "..."
	}
	return model.Process{PID: pid, PPID: ppid, Command: command}, nil
}

// arrange orders processes depth-first under their parents within the group.
func arrange(pids []int, procs map[int]model.Process) []model.Process {
	children := map[int][]int{}
	var roots []int
	for _, pid := range pids {
		p, ok := procs[pid]
		if !ok {
			continue
		}
		if _, ok := procs[p.PPID]; ok && p.PPID != pid {
			children[p.PPID] = append(children[p.PPID], pid)
		} else {
			roots = append(roots, pid)
		}
	}
	var out []model.Process
	seen := map[int]bool{}
	var walk func(pid, depth int)
	walk = func(pid, depth int) {
		if seen[pid] {
			return
		}
		seen[pid] = true
		p := procs[pid]
		p.Depth = depth
		out = append(out, p)
		for _, c := range children[pid] {
			walk(c, depth+1)
		}
	}
	for _, pid := range roots {
		walk(pid, 0)
	}
	return out
}
