package fleetsession

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

// WakeEnd is the team's explicit decision to end a wait. A worker
// finding that a VM has gone cannot supply that decision or its time.
type WakeEnd string

const (
	WakeCancelled WakeEnd = "cancelled"
	WakeDropped   WakeEnd = "dropped"
)

// WakeReceipt survives replacement of the session's latest attempt.
// Order identifies the observation on this machine across redelivery.
type WakeReceipt struct {
	Hold      wakepool.Hold `json:"hold"`
	Key       string        `json:"key"`
	Order     uint64        `json:"order"`
	Reason    WakeEnd       `json:"reason"`
	Requested time.Time     `json:"requested"`
	Ended     time.Time     `json:"ended"`
}

func (r WakeReceipt) Abandoned() wakepool.Abandoned {
	return r.Hold.Abandoned(r.Requested, r.Ended)
}

// AbandonWake commits the receipt and the end of the wait together.
// The key must match the original Ask. Only the call that ends a wait
// returns true. After a lost answer, WakeReceipts returns the same
// observation until it is acknowledged.
func (a *Accounts) AbandonWake(h wakepool.Hold, key string, reason WakeEnd, now time.Time) (WakeReceipt, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.open(h)
	if e == nil || e.Key != key || e.Kind != wakepool.Wake || e.State != stateWaiting {
		return WakeReceipt{}, false, nil
	}
	if reason != WakeCancelled && reason != WakeDropped || e.Requested.IsZero() || now.IsZero() {
		return WakeReceipt{}, false, errors.New("fleet sessions: ending a wake wait needs a queue decision and both times")
	}
	r := WakeReceipt{Hold: h, Key: e.Key, Order: e.Order, Reason: reason, Requested: e.Requested, Ended: now.UTC()}
	e.State = stateEnded
	a.receipts = append(a.receipts, r)
	if err := a.save(); err != nil {
		a.receipts = a.receipts[:len(a.receipts)-1]
		e.State = stateWaiting
		return WakeReceipt{}, false, err
	}
	if _, ok := a.pool.CancelWake(h); !ok {
		return WakeReceipt{}, false, wakepool.ErrStale
	}
	return r, true, nil
}

// WakeReceipts lists pending observations in the order the team asked,
// even when later waits ended first.
func (a *Accounts) WakeReceipts(team teamkey.Key) []WakeReceipt {
	a.mu.Lock()
	defer a.mu.Unlock()
	var pending []WakeReceipt
	for _, r := range a.receipts {
		if r.Hold.ID.Team == team {
			pending = append(pending, r)
		}
	}
	slices.SortFunc(pending, func(x, y WakeReceipt) int {
		return cmp.Compare(x.Order, y.Order)
	})
	return pending
}

// AcknowledgeWake forgets one recorded observation. The same session
// can have another receipt even when the earlier one is still pending.
func (a *Accounts) AcknowledgeWake(h wakepool.Hold, key string, order uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.receipts, func(p WakeReceipt) bool {
		return p.Order == order && p.Hold == h && p.Key == key
	})
	if i < 0 {
		return nil
	}
	before := a.receipts
	a.receipts = slices.Concat(before[:i], before[i+1:])
	if err := a.save(); err != nil {
		a.receipts = before
		return err
	}
	return nil
}
