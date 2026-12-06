package home

import (
	"log/slog"
	"os"
	"time"
)

// markerGap is how soon after the marker's last write it says the VM holds
// no lock, so the marker is written at most twice per markerGap. That it
// holds one is written at once.
const markerGap = time.Second

// marker is the file through which the host learns, without asking the
// service, whether the VM holds a lock: "1" or "0", replaced by a rename,
// so a reader sees one or the other even of a service frozen mid-write.
// It changes only between none and some. s.mu guards it.
type marker struct {
	path    string
	says    bool
	at      time.Time
	pending *time.Timer
	failing bool
}

// mark keeps the marker at path, starting with no lock held.
func (s *server) mark(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marker.path = path
	s.writeMarker(false)
}

// noteLocks brings the marker to whether the VM holds a lock: at once to
// held, and to none no sooner than markerGap after its last write. A
// marker that says held while none is held only puts the VM first in the
// memory guard's order. While a write fails, only the lease's tick writes
// it. s.mu is held.
func (s *server) noteLocks() {
	m := &s.marker
	holds := len(s.locks.records)+len(s.locks.flocks) > 0
	switch wait := s.markerGap - time.Since(m.at); {
	case m.path == "", m.failing, holds == m.says, !holds && m.pending != nil:
	case !holds && wait > 0:
		m.pending = time.AfterFunc(wait, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			m.pending = nil
			s.noteLocks()
		})
	default:
		s.writeMarker(holds)
	}
}

// writeMarker writes what the marker says. A failed write is logged once
// until one succeeds; each tick of the lease tries again. s.mu is held.
func (s *server) writeMarker(holds bool) {
	m := &s.marker
	data := []byte("0")
	if holds {
		data = []byte("1")
	}
	next := m.path + ".next"
	err := os.WriteFile(next, data, 0o600)
	if err == nil {
		err = os.Rename(next, m.path)
	}
	m.at = time.Now()
	if err != nil {
		if !m.failing {
			slog.Warn("home: write whether the VM holds a lock", "error", err)
		}
		m.failing = true
		return
	}
	m.says, m.failing = holds, false
}

// unmark removes the marker as the service ends. s.mu is held.
func (s *server) unmark() {
	m := &s.marker
	if m.pending != nil {
		m.pending.Stop()
	}
	if m.path != "" {
		_ = os.Remove(m.path)
	}
	*m = marker{}
}
