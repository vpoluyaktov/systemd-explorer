package journal

import (
	"context"
	"slices"
	"time"

	"github.com/vpoluyaktov/systemd-explorer/internal/model"
)

// Fake is an in-memory Reader for tests and --demo.
type Fake struct {
	Entries []model.Entry
	Notice  string
}

// Follow implements Reader. It sends the matching history and then waits.
func (f *Fake) Follow(ctx context.Context, q Query) (<-chan Batch, error) {
	var found []model.Entry
	for _, e := range f.Entries {
		if e.Priority <= q.Priority && (q.Unit == "" || e.Unit == q.Unit) {
			found = append(found, e)
		}
	}
	if q.Lines > 0 && len(found) > q.Lines {
		found = found[len(found)-q.Lines:]
	}
	out := make(chan Batch, 1)
	out <- Batch{Entries: slices.Clone(found), Notice: f.Notice}
	go func() {
		<-ctx.Done()
		close(out)
	}()
	return out, nil
}

// NewDemo returns a made-up journal matching systemd.NewDemo.
func NewDemo(now time.Time) *Fake {
	f := &Fake{}
	add := func(ago time.Duration, priority int, unit, source, message string) {
		f.Entries = append(f.Entries, model.Entry{
			Time: now.Add(-ago), Priority: priority, Unit: unit, Source: source, PID: "812", Message: message,
		})
	}
	add(9*time.Hour, 6, "ssh.service", "sshd", "Server listening on 0.0.0.0 port 22.")
	add(5*time.Hour, 6, "nginx.service", "systemd", "Started nginx.service - A high performance web server.")
	add(4*time.Hour, 3, "backup.service", "backup.sh", "mount.nfs: Connection timed out")
	add(4*time.Hour, 3, "backup.service", "systemd", "backup.service: Main process exited, code=exited, status=32")
	add(4*time.Hour, 3, "backup.service", "systemd", "backup.service: Failed with result 'exit-code'.")
	add(2*time.Hour, 4, "nginx.service", "nginx", "could not build optimal types_hash")
	add(time.Hour, 3, "certbot-renew.service", "certbot", "Challenge failed for domain example.org")
	add(30*time.Minute, 5, "cron.service", "CRON", "(root) CMD (run-parts /etc/cron.hourly)")
	add(5*time.Minute, 6, "ssh.service", "sshd", "Accepted publickey for admin from 192.0.2.10 port 50522 ssh2")
	add(time.Minute, 7, "docker.service", "dockerd", "health check for container web succeeded")
	return f
}
