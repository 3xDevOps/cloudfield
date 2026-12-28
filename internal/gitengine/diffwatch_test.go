package gitengine

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestDiffWatchErrorBurstKeepsOverflow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &diffWatch{
			watcher:    &fsnotify.Watcher{Errors: make(chan error)},
			refresh:    make(chan bool),
			stopErrors: make(chan struct{}),
		}
		go w.readWatchErrors()
		defer close(w.stopErrors)

		// No receiver is available while the loop is removing watches.
		w.watcher.Errors <- fsnotify.ErrNonExistentWatch
		w.watcher.Errors <- fsnotify.ErrEventOverflow
		w.watcher.Errors <- fsnotify.ErrNonExistentWatch
		if !<-w.refresh {
			t.Fatal("watcher lost an overflow during an error burst")
		}
		w.watcher.Errors <- fsnotify.ErrNonExistentWatch
		if overflow, ok := <-w.refresh; !ok || overflow {
			t.Fatal("next error should refresh without rebuilding all watches")
		}
		close(w.watcher.Errors)
		if _, ok := <-w.refresh; ok {
			t.Fatal("refresh still pending after watcher closed")
		}
	})
}

func TestDiffWatchRefreshDoesNotSpinWhenTreeIdle(t *testing.T) {
	now := time.Now()
	w := &diffWatch{
		e: &Engine{cfg: Config{
			QuietPeriod: time.Hour,
			MinInterval: time.Hour,
			MaxInterval: 2 * time.Hour,
		}},
		lastEvent:            now.Add(-4 * time.Hour),
		lastSnap:             now.Add(-4 * time.Hour),
		ignoreRefreshPending: true,
		ignoreRefreshAt:      now.Add(time.Hour),
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	w.arm(timer, now)
	select {
	case <-timer.C:
		t.Fatal("idle tree scheduled immediate work before the pending ignore refresh")
	default:
	}
}

// A file save stages its content beside the target. The watch skips that
// file, and the one a crash under an earlier release left, but not a
// person's own file that starts with a dot and the product's name.
func TestDiffWatchSkipsTheFilesASaveStages(t *testing.T) {
	w := &diffWatch{checkout: "/checkout"}
	for path, want := range map[string]bool{
		"/checkout/src/.cloudfield-file-ABC": true,
		"/checkout/.cloudfield-file-ABC":         true,
		"/checkout/src/main.go":              false,
		"/checkout/.cloudfield-notes":        false,
	} {
		if got := w.ignored(path); got != want {
			t.Errorf("ignored(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestVMDiffCannotSayNotCurrent(t *testing.T) {
	p, reported, refused, err := decodeVMDiff([]byte(`{"files":null,"not_current":{"since":"2026-12-06T14:02:00Z","error":"made up"}}`))
	if err != nil || p.NotCurrent != nil || reported != "made up" || refused {
		t.Fatalf("decoded = %+v, %q, %v, %v; want no not_current and only its error as the session's text", p, reported, refused, err)
	}
	p, _, refused, err = decodeVMDiff([]byte(`{"files":null,"not_current":{"since":"2026-12-06T14:02:00Z","error":"made up","refused":true}}`))
	if err != nil || p.NotCurrent != nil || !refused {
		t.Fatalf("decoded a refusal = %+v, %v, %v; want no not_current and the refusal's mark", p, refused, err)
	}
}

func TestDiffWatchTreeDeadlineIsNotDelayedByHeadEvents(t *testing.T) {
	now := time.Now()
	w := &diffWatch{
		e: &Engine{cfg: Config{
			QuietPeriod: time.Hour,
			MinInterval: time.Hour,
			MaxInterval: 2 * time.Hour,
		}},
		dirty:     true,
		headDirty: true,
		lastEvent: now.Add(-4 * time.Hour),
		lastSnap:  now.Add(-4 * time.Hour),
		headEvent: now,
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	w.arm(timer, now)
	select {
	case <-timer.C:
	case <-time.After(time.Second):
		t.Fatal("future HEAD deadline delayed an overdue tree snapshot")
	}
}
