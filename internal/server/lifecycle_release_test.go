package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// releaseClock stands in for the scheduler's NextRelease: one unused
// sandbox due for release at deadline, none with a zero deadline.
type releaseClock struct {
	mu       sync.Mutex
	deadline time.Time
}

func (c *releaseClock) set(deadline time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = deadline
}

func (c *releaseClock) next(now time.Time) (int, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.deadline.IsZero():
		return 0, time.Time{}
	case !now.Before(c.deadline):
		return 1, time.Time{}
	}
	return 0, c.deadline
}

// closingClients has before run just before the server closes to clients,
// as time that passes while a sleep request is answered.
type closingClients struct {
	lifecycleClients
	before func()
}

func (c *closingClients) CloseToClients() bool {
	c.before()
	return c.lifecycleClients.CloseToClients()
}

// A server stops only with its next sandbox release at least two minutes
// away, and names it. A release that is nearer, at the first look or by
// the time the request is answered, refuses the sleep: the server serves
// on, leaves no quiet clock, and sleeps once no release is near.
func TestLifecycleSleepKeepsTheNextRelease(t *testing.T) {
	tests := []struct {
		name string
		// first is how far away the release is at first, zero for none,
		// and during what it is once the server closes to clients.
		first, during time.Duration
		refused       bool
	}{
		{name: "no release", refused: false},
		{name: "a release far away", first: 10 * time.Minute, during: 10 * time.Minute},
		{name: "a release in a minute", first: time.Minute, during: time.Minute, refused: true},
		{name: "a release that comes due while the request is answered", first: 10 * time.Minute, during: -time.Millisecond, refused: true},
		{name: "a release that comes near while the request is answered", first: 10 * time.Minute, during: time.Minute, refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := lifecycleRoot(t)
			l := serveLifecycle(t, root, 100*time.Millisecond)
			clock := &releaseClock{}
			var want *time.Time
			if tt.first != 0 {
				at := time.Now().Add(tt.first).UTC().Truncate(time.Second)
				clock.set(at)
				want = &at
			}
			real := l.s.lifecycle.clients
			l.s.lifecycle.turn.Lock()
			l.s.lifecycle.releases = clock.next
			l.s.lifecycle.clients = &closingClients{lifecycleClients: real, before: func() {
				if tt.first != tt.during {
					clock.set(time.Now().Add(tt.during))
				}
			}}
			l.s.lifecycle.turn.Unlock()

			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				got := l.idle(t)
				if (got.NextWakeAt == nil) != (want == nil) || want != nil && !got.NextWakeAt.Equal(*want) {
					t.Fatalf("next_wake_at before the request: %v, want %v", got.NextWakeAt, want)
				}
				if got.QuietSeconds >= 1 || got.Sleepable || tt.first == time.Minute && len(got.Busy) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the server was never quiet: %+v", got)
				}
			}
			status, out := l.sleep(t)
			if !tt.refused {
				if status != http.StatusOK || (out.NextWakeAt == nil) != (want == nil) || want != nil && !out.NextWakeAt.Equal(*want) {
					t.Fatalf("a sleep: %d %+v, want 200 and next_wake_at %v", status, out, want)
				}
				l.stops(t)
				return
			}
			if status != http.StatusConflict || !strings.Contains(strings.Join(out.Busy, "; "), "due for release") {
				t.Fatalf("a sleep with a release near: %d %+v", status, out)
			}
			select {
			case <-l.stopped:
				t.Fatal("the server was told to stop")
			default:
			}
			if _, err := os.Stat(filepath.Join(root, sleepClockFile)); !os.IsNotExist(err) {
				t.Fatalf("the quiet clock after the refused sleep: %v", err)
			}
			clock.set(time.Time{})
			l.s.lifecycle.turn.Lock()
			l.s.lifecycle.clients = real
			l.s.lifecycle.turn.Unlock()
			l.quiet(t)
			if status, out = l.sleep(t); status != http.StatusOK || out.NextWakeAt != nil {
				t.Fatalf("a sleep once no release is near: %d %+v", status, out)
			}
			l.stops(t)
		})
	}
}
