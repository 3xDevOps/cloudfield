package ompbroker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// fetchGrace is how long a request waits for a download. omp gives a request
	// ten seconds, and the broker has yet to start in them.
	fetchGrace   = 5 * time.Second
	fetchTimeout = 30 * time.Minute
)

var errNoUser = errors.New("omp broker: refusing to run as root; the server could not find or add the broker's own user, see its log")

// download is one attempt to put the pinned omp at Config.Binary.
type download struct {
	// done closes once err is final.
	done chan struct{}
	err  error
	// last is why the attempt before this one failed.
	last     error
	progress atomic.Pointer[string]
}

// Write keeps the newest progress line of Config.Fetch.
func (d *download) Write(line []byte) (int, error) {
	text := strings.TrimSpace(string(line))
	d.progress.Store(&text)
	return len(line), nil
}

// Prefetch starts the download of the pinned omp unless it is under way.
// Once this server process has checked the omp in place, whatever release
// it is serves until the next start.
func (m *Manager) Prefetch() { m.fetch() }

// Refresh brings the omp of a server whose members have used omp to this
// release's pin. A server nobody has used omp on downloads nothing.
func (m *Manager) Refresh() {
	if used, _ := os.ReadDir(m.cfg.Dir); len(used) > 0 {
		m.fetch()
	}
}

// fetch returns the download under way, starting one when needed, or nil
// when the omp in place serves.
func (m *Manager) fetch() *download {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &download{done: make(chan struct{})}
	if m.download != nil {
		if m.installed() {
			return nil
		}
		select {
		case <-m.download.done:
			d.last = m.download.err
		default:
			return m.download
		}
	}
	m.download = d
	go func() {
		defer close(d.done)
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		if d.err = m.cfg.Fetch(ctx, d); d.err != nil {
			slog.Warn("omp broker: download "+m.cfg.Release, "path", m.cfg.Binary, "error", d.err)
		}
	}()
	return d
}

func (m *Manager) installed() bool {
	_, err := os.Stat(m.cfg.Binary)
	return err == nil
}

// Check returns nil when a broker can start, and otherwise starts the
// download, which every caller shares, and says at once how far it is.
func (m *Manager) Check() error {
	if m.cfg.UID == 0 {
		return errNoUser
	}
	d := m.fetch()
	if d == nil || m.installed() {
		return nil
	}
	return m.said(d)
}

// ready is Check for a request, which first gives the check of the omp in
// place, or a fast download, Grace to finish.
func (m *Manager) ready(ctx context.Context) error {
	d := m.fetch()
	if d == nil {
		return nil
	}
	grace := time.NewTimer(m.cfg.Grace)
	defer grace.Stop()
	select {
	case <-d.done:
	case <-ctx.Done():
		return ctx.Err()
	case <-grace.C:
	}
	if m.installed() {
		return nil
	}
	return m.said(d)
}

// said is why d has not put omp in place.
func (m *Manager) said(d *download) error {
	select {
	case <-d.done:
		if d.err != nil {
			return fmt.Errorf("the server could not download %s, which holds omp's logins; start omp again to retry: %w", m.cfg.Release, d.err)
		}
		return nil
	default:
	}
	said := "the server is downloading " + m.cfg.Release + ", which holds omp's logins"
	if at := d.progress.Load(); at != nil {
		said += ", " + *at
	}
	said += "; start omp again when it finishes"
	if d.last != nil {
		return fmt.Errorf("%s (the last download failed: %w)", said, d.last)
	}
	return errors.New(said)
}
