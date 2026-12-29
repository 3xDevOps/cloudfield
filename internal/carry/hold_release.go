package carry

import (
	"context"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Need names held needs: Member's need Key, or every held need of Member
// when Key is empty; with no Member, every held need.
type Need struct {
	Member domain.MemberID
	Key    string
}

// Release is why a held push goes.
type Release string

const (
	// ReleaseClaimTimeout: the claim time passed with no wake sent.
	ReleaseClaimTimeout Release = "claim_timeout"
	// ReleaseCap: the cap passed.
	ReleaseCap Release = "cap"
	// ReleaseWakeCode: a wake's call on the need returned a code.
	ReleaseWakeCode Release = "wake_code"
	// The wake ended and the need still waits.
	ReleaseWakeEnded      Release = "wake_ended"
	ReleaseWakeFailed     Release = "wake_failed"
	ReleaseWakeStopped    Release = "wake_stopped"
	ReleaseWakeCancelled  Release = "wake_cancelled"
	ReleaseWakeOverBudget Release = "wake_over_budget"
	ReleaseWakeSkipped    Release = "wake_skipped"
	// ReleaseCarryChanged: Take over, or Ask me first on this one.
	ReleaseCarryChanged Release = "carry_changed"
	// ReleaseAuthorityChanged: a level, rule, grant, limit, bound or
	// ceiling changed.
	ReleaseAuthorityChanged Release = "authority_changed"
	// ReleaseController: another member took control of the session.
	ReleaseController Release = "controller"
	// ReleaseReplaced: the question's version moved past the held one.
	ReleaseReplaced Release = "replaced"
	// ReleaseRestart: the server started.
	ReleaseRestart Release = "restart"
)

// sweepLimit bounds the due holds one Sweep releases.
const sweepLimit = 100

// RedactError is text with every known credential shape replaced: the
// error a person is shown as is.
func RedactError(text string) string { return secretscreen.Text(text) }

// ReleaseHeld releases the holding needs need names, keeping errText after
// RedactError, and has the push path read each of their sessions again.
func (h *Holder) ReleaseHeld(ctx context.Context, need Need, why Release, errText string) error {
	return h.release(ctx, store.CarryHoldRelease{Member: need.Member, NeedKey: need.Key, Why: string(why), Error: RedactError(errText)})
}

// ReleaseHeldTree releases every holding need of member in the session
// tree rooted at tree.
func (h *Holder) ReleaseHeldTree(ctx context.Context, member domain.MemberID, tree domain.RunID, why Release) error {
	return h.release(ctx, store.CarryHoldRelease{Member: member, Tree: tree, Why: string(why)})
}

// Sweep releases every hold whose until passed, with its code.
func (h *Holder) Sweep(ctx context.Context) error {
	due, err := h.Store.DueCarryHolds(ctx, h.now(), sweepLimit)
	if err != nil {
		return err
	}
	for _, row := range due {
		if err = h.release(ctx, store.CarryHoldRelease{Member: row.MemberID, NeedKey: row.NeedKey, Why: string(dueRelease(row))}); err != nil {
			return err
		}
	}
	return nil
}

func (h *Holder) release(ctx context.Context, r store.CarryHoldRelease) error {
	r.At = h.now()
	released, err := h.Store.ReleaseCarryHolds(ctx, r)
	if err != nil {
		return fmt.Errorf("carry: release held pushes (%s): %w", r.Why, err)
	}
	var runs []domain.RunID
	for _, row := range released {
		if !slices.Contains(runs, row.RunID) {
			runs = append(runs, row.RunID)
		}
	}
	if h.Recheck != nil {
		for _, run := range runs {
			h.Recheck(run)
		}
	}
	return nil
}
