package systemd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

const (
	overrideName = "override.conf"
	maxFileSize  = 256 << 10
)

var unitName = regexp.MustCompile(`^[A-Za-z0-9:_.@\\-]+\.(service|socket|timer|target|mount|automount|swap|path|slice|scope|device)$`)

// validName keeps a unit name from being anything but one path element.
func validName(name string) error {
	if len(name) > 255 || !unitName.MatchString(name) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("%q is not a valid unit name", name)
	}
	return nil
}

// Effective reports whether content sets anything. A drop-in without a single
// assignment is the same as none.
func Effective(content string) bool {
	for _, l := range strings.Split(content, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, ";") && !strings.HasPrefix(l, "[") {
			return true
		}
	}
	return false
}

// Normalize gives content the form it is saved in.
func Normalize(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.TrimRight(content, " \t\n")
	if content == "" {
		return ""
	}
	return content + "\n"
}

// CheckSyntax finds mistakes that systemd-analyze might let through.
func CheckSyntax(content string) []string {
	var problems []string
	section, continued := false, false
	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		comment := strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";")
		switch {
		case comment:
			continue
		case continued:
		case line == "":
		case strings.HasPrefix(line, "["):
			if len(line) < 3 || !strings.HasSuffix(line, "]") {
				problems = append(problems, fmt.Sprintf("line %d: broken section header %q", i+1, line))
			}
			section = true
		case !strings.Contains(line, "=") || strings.HasPrefix(line, "="):
			problems = append(problems, fmt.Sprintf("line %d: expected Key=Value, found %q", i+1, line))
		case !section:
			problems = append(problems, fmt.Sprintf("line %d: %q comes before any [Section]", i+1, line))
		}
		continued = strings.HasSuffix(line, `\`)
	}
	return problems
}

func readRegular(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("%s is not a regular file; edit it by hand", path)
	}
	text, err := readLimited(path)
	return text, err == nil, err
}

func readLimited(path string) (text string, err error) {
	f, err := os.Open(path) //nolint:gosec // unit files named by systemd
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxFileSize {
		return "", fmt.Errorf("%s is too large to show", path)
	}
	return string(data), nil
}

func (d *DBus) overridePath(name string) string {
	return filepath.Join(d.unitDir, name+".d", overrideName)
}

// Override implements Controller.
func (d *DBus) Override(ctx context.Context, name string) (model.Override, error) {
	if err := validName(name); err != nil {
		return model.Override{}, err
	}
	props, err := d.properties(ctx, name)
	if err != nil {
		return model.Override{}, err
	}
	o := model.Override{Unit: name, Path: d.overridePath(name), UnitFile: text(props["FragmentPath"])}
	o.Content, o.Exists, err = readRegular(o.Path)
	if err != nil {
		return model.Override{}, fmt.Errorf("read override: %w", err)
	}
	for _, p := range list(props["DropInPaths"]) {
		if p != o.Path {
			o.Others = append(o.Others, p)
		}
	}
	if o.UnitFile != "" {
		if o.Original, err = readLimited(o.UnitFile); err != nil {
			o.Original = fmt.Sprintf("(cannot read: %v)", err)
		}
	}
	return o, nil
}

// Verify implements Controller. It runs systemd-analyze on a private copy of
// the unit, once as it is and once with the new drop-in, and reports only what
// the drop-in adds: verify also complains about unrelated units.
func (d *DBus) Verify(ctx context.Context, current model.Override, content string) (model.Check, error) {
	if err := validName(current.Unit); err != nil {
		return model.Check{}, err
	}
	content = Normalize(content)
	if problems := CheckSyntax(content); len(problems) > 0 {
		return model.Check{Problems: problems, Fatal: true}, nil
	}
	if !Effective(content) {
		return model.Check{}, nil // removing the drop-in
	}
	if current.UnitFile == "" {
		return model.Check{Problems: []string{"There is no unit file, so systemd-analyze cannot check this."}}, nil
	}
	before, _, err := d.verifyCopy(ctx, current, current.Content)
	if err != nil {
		return model.Check{}, err
	}
	after, failed, err := d.verifyCopy(ctx, current, content)
	if err != nil {
		return model.Check{}, err
	}
	for _, line := range before {
		if i := slices.Index(after, line); i >= 0 {
			after = slices.Delete(after, i, i+1)
		}
	}
	return model.Check{Problems: after, Fatal: failed && len(after) > 0}, nil
}

func (d *DBus) verifyCopy(ctx context.Context, o model.Override, content string) (lines []string, failed bool, err error) {
	dir, err := os.MkdirTemp("", "systemd-explorer-verify-")
	if err != nil {
		return nil, false, fmt.Errorf("verify: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	unit := filepath.Join(dir, o.Unit)
	original, err := readLimited(o.UnitFile)
	if err != nil {
		return nil, false, fmt.Errorf("verify: %w", err)
	}
	if err := os.WriteFile(unit, []byte(original), 0o600); err != nil {
		return nil, false, fmt.Errorf("verify: %w", err)
	}
	if Effective(content) {
		if err := os.Mkdir(unit+".d", 0o700); err != nil {
			return nil, false, fmt.Errorf("verify: %w", err)
		}
		if err := os.WriteFile(filepath.Join(unit+".d", overrideName), []byte(content), 0o600); err != nil {
			return nil, false, fmt.Errorf("verify: %w", err)
		}
	}
	cmd := exec.CommandContext(ctx, d.analyze, "verify", "--man=no", unit) //nolint:gosec // fixed command, checked name
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, false, fmt.Errorf("verify: %w", ctx.Err())
	case errors.As(err, &exit):
		failed = true
	case err != nil:
		return nil, false, fmt.Errorf("cannot run systemd-analyze: %w", err)
	}
	for _, l := range strings.Split(strings.ReplaceAll(string(out), dir+"/", ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, failed, nil
}

// SaveOverride implements Controller. Only the drop-in path is ever written.
func (d *DBus) SaveOverride(ctx context.Context, current model.Override, content string) error {
	if err := validName(current.Unit); err != nil {
		return err
	}
	content = Normalize(content)
	if problems := CheckSyntax(content); len(problems) > 0 {
		return errors.New("not saved: " + problems[0])
	}
	// Connect first, so that a file is not written that cannot be loaded.
	c, err := d.connect(ctx)
	if err != nil {
		return err
	}
	path := d.overridePath(current.Unit)
	now, exists, err := readRegular(path)
	if err != nil {
		return fmt.Errorf("not saved: %w", err)
	}
	if exists != current.Exists || now != current.Content {
		return fmt.Errorf("not saved: %s changed since it was opened", path)
	}

	switch {
	case Effective(content):
		if err := writeFile(path, content); err != nil {
			return fmt.Errorf("not saved: %w", err)
		}
	case exists:
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("not removed: %w", err)
		}
		// The directory goes too, unless other drop-ins are in it.
		if err := os.Remove(filepath.Dir(path)); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return fmt.Errorf("override removed, but not its directory: %w", err)
		}
	default:
		return nil
	}
	if err := c.ReloadContext(ctx); err != nil {
		return fmt.Errorf("the file was changed, but daemon-reload failed: %w", err)
	}
	return nil
}

// writeFile replaces path atomically with a world-readable file.
func writeFile(path, content string) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // unit directories are public
		return err
	}
	// systemd ignores names that do not end in .conf.
	f, err := os.CreateTemp(dir, ".override-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	_, werr := f.WriteString(content)
	if err := errors.Join(werr, f.Chmod(0o644), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
