package vm

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

const (
	// silentProbe is how long a guest has to answer one probe, and the
	// pause after one it answered.
	silentProbe = 30 * time.Second
	// silentNMI and silentEnd are the silent probes in a row after which
	// the VM gets an NMI, which wakes a vCPU halted for good, and ends.
	silentNMI = 5
	silentEnd = 10
)

// fallsSilent returns true once silentEnd probes in a row found key's guest
// silent and its VM neither read or wrote a disk nor sent a packet between
// them, and false when ctx ends.
func (e *engine) fallsSilent(ctx context.Context, key string) bool {
	var last uint64
	for n := 0; n < silentEnd; {
		if n == 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(e.silentProbe):
			}
		}
		moved, silent := e.silent(ctx, key)
		if !silent || moved != last {
			n = 0
		}
		last = moved
		if silent {
			n++
		}
		if n == silentNMI {
			err := newCHAPI(e.path(key, apiSocket)).call(ctx, http.MethodPut, "vm.nmi", nil, nil)
			slog.Warn("vm runtime: the guest stopped answering; sent it an NMI", "vm", key, "error", err)
		}
	}
	return true
}

// silent reports whether key's VM runs and its guest let one probe time out,
// with the bytes the VM has moved on its disks and sent so far. Any doubt is
// false. A guest that is frozen or paused is not asked: the calls would wait
// in its socket until it runs again.
func (e *engine) silent(ctx context.Context, key string) (uint64, bool) {
	ch := newCHAPI(e.path(key, apiSocket))
	runs := func() bool {
		if e.frozen(key) {
			return false
		}
		state, err := ch.state(ctx)
		return err == nil && state == "Running"
	}
	if !runs() {
		return 0, false
	}
	h, err := e.helper(key)
	if err != nil {
		return 0, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, e.silentProbe)
	defer cancel()
	// The client can return another error at its deadline, so the context
	// says whether the time ran out.
	if _, err = h.Stats(probeCtx); err == nil || !errors.Is(probeCtx.Err(), context.DeadlineExceeded) || !runs() {
		return 0, false
	}
	counters, err := ch.counters(ctx)
	if err != nil {
		return 0, false
	}
	var moved uint64
	for _, c := range counters {
		moved += c.ReadBytes + c.WriteBytes + c.TxBytes
	}
	return moved, true
}
