package vm

import (
	"context"
	"time"
)

// Pause identifies one uninterrupted pause on this host.
type Pause struct {
	host          *Host
	key, instance string
	generation    int64
	timing        pauseTiming
}

func (p Pause) Since() time.Time {
	if p.host == nil {
		return time.Time{}
	}
	return time.Unix(0, p.timing.Since).UTC()
}

func (h *Host) ObservePause(ctx context.Context, key string, generation int64) (Pause, error) {
	var p Pause
	_, err := h.withPause(ctx, key, generation, func(rec *record, _ time.Time) (bool, error) {
		var err error
		p, err = h.pauseIdentity(key, rec)
		return p.host != nil, err
	})
	return p, err
}

// held distinguishes a stored wake count from the default for older VMs.
func (h *Host) pauseIdentity(key string, rec *record) (Pause, error) {
	if rec.Key != key || rec.Instance == "" || h.e.quarantining(key) {
		return Pause{}, nil
	}
	_, held, err := h.e.held(key)
	if err != nil {
		return Pause{}, err
	}
	if held.State != nil {
		if err = held.State.Close(); err != nil {
			return Pause{}, err
		}
	}
	if held.Wake != rec.WakeCount {
		return Pause{}, nil
	}
	return Pause{h, key, held.Instance, rec.WorkerGeneration, *rec.PauseTiming}, nil
}

// StopPaused holds the VM lock while acquire checks policy and pins the
// owner. A nil release declines the stop. Neither callback may reenter.
func (h *Host) StopPaused(ctx context.Context, key string, p Pause, acquire func() (release func(), err error)) (bool, error) {
	if p.host != h || p.key != key || acquire == nil {
		return false, nil
	}
	return h.withPause(ctx, key, p.generation, func(rec *record, _ time.Time) (bool, error) {
		current, err := h.pauseIdentity(key, rec)
		if err != nil || current != p {
			return false, err
		}
		release, err := acquire()
		if release != nil {
			defer release()
		}
		if err != nil || release == nil {
			return false, err
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		if h.e.rebooted(key) || h.e.frozen(key) || h.e.groupFrozen(key) {
			return false, nil
		}
		if len(rec.CheckoutDisks) == 0 && !h.e.halted(ctx, key) {
			return false, nil
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		if err = h.e.clearPause(rec); err != nil {
			return false, err
		}
		if err = h.e.stopRunning(ctx, key, rec, -1); err != nil {
			return false, err
		}
		return true, nil
	})
}
