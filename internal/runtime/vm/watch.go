package vm

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// watchPoll is how often WatchExits looks for VMs that booted.
const watchPoll = 2 * time.Second

// WatchExits records the end of the main process of every session VM here
// until ctx ends, as Wait does for the one VM it is asked about. The
// controller of a VM on another machine calls no Wait there: it reads the
// machine's list, which says what is recorded.
func (h *Host) WatchExits(ctx context.Context) {
	var (
		waits   sync.WaitGroup
		mu      sync.Mutex
		watched = map[string]bool{}
	)
	defer waits.Wait()
	for {
		keys, err := h.e.folders()
		if err != nil {
			slog.Warn("vm runtime: list the VMs whose agents may exit", "error", err)
		}
		for _, key := range keys {
			rec, loadErr := h.e.load(key)
			if loadErr != nil || !rec.session() || !rec.Booted || rec.Exited {
				continue
			}
			mu.Lock()
			seen := watched[key]
			watched[key] = true
			mu.Unlock()
			if seen {
				continue
			}
			waits.Go(func() {
				if _, waitErr := h.e.wait(ctx, key); waitErr != nil && ctx.Err() == nil && !errors.Is(waitErr, runtime.ErrNotFound) {
					slog.Warn("vm runtime: wait for a VM's agent to exit; trying again", "vm", key, "error", waitErr)
				}
				mu.Lock()
				delete(watched, key)
				mu.Unlock()
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(watchPoll):
		}
	}
}
