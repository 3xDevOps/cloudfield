package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// helperLimits bound the guest calls that end a helper. No call is made
// without one: CopyHelperHome has no size cap of its own, and a guest that
// stops answering must not hold the end of a session for ever. Reach is
// for finding the guest, and Commit for the commit made in the helper.
type helperLimits struct {
	Reach, Commit, Quiesce, Thaw, Park, Copy, Remove time.Duration
	// Tries is how often a call that its limit cut short, or that did not
	// reach the guest, is made before the end gives up.
	Tries int
}

var defaultHelperLimits = helperLimits{
	Reach: 30 * time.Second, Commit: finalCommitTimeout,
	Quiesce: 30 * time.Second, Thaw: 30 * time.Second, Park: 2 * time.Minute, Copy: 5 * time.Minute, Remove: 2 * time.Minute,
	Tries: 3,
}

// helperSlots is what the end of a helper writes of its slot.
type helperSlots interface {
	MoveHelperSlot(ctx context.Context, run domain.RunID, incarnation, to string, now time.Time, from ...string) error
	SetHelperSlotParked(ctx context.Context, run domain.RunID, incarnation, head, keptRef string, leftBehind bool, now time.Time) error
}

// helperEnder ends the helpers of one VM.
type helperEnder struct {
	guest  HelperGuest
	git    HelperGit
	slots  helperSlots
	limits helperLimits
	now    func() time.Time
	// removed drops what the host keeps of a helper its guest removed,
	// before the slot says so: an end that stops at the slot's write is
	// made again, and drops it again. Its error leaves the slot ending.
	removed func(ports []uint32) error
	// parked, when set, is asked with the commit the first tree's park
	// left before anything of the helper is removed. Its error ends the
	// call with the helper held still.
	parked func(ctx context.Context, head string) error
	// keep, when set, is given the quiesced helper before it is removed,
	// to read what the caller keeps of it. It cannot stop the end.
	keep func(ctx context.Context, g HelperGuest, ref guest.HelperRef)
}

// helperEnded is what the end of a helper left.
type helperEnded struct {
	// Head is the commit of the helper's first tree. KeptRef, when set, is
	// the ref of the checkout that holds it: the session had moved or
	// removed the helper's branch, which was left as it is.
	Head, KeptRef string
	// Dropped names the trees whose work the checkout could not take.
	Dropped []string
	// Kept are files of the helper's conversations the home already held
	// from someone else, and Refused those that were not copied, each with
	// the guest's reason: the helper's version of none of them reached the
	// home.
	Kept    []string
	Refused map[string]string
	// NoRecord is a helper the guest held no record of: nothing of it was
	// parked or removed.
	NoRecord bool
	// Uncommitted is a saving end that left behind what a tree held
	// beyond its branch.
	Uncommitted bool
	// Unpublished is why Head did not reach the workspace's repository.
	Unpublished error
	// Discarded is an end that parked a tree with discard after the guest
	// refused to park it without: the guest then leaves behind the files
	// no commit holds and the commits the tree's branch does not, and
	// says so only when the branch is lost too.
	Discarded bool
	// NoVM is an end on a server that reaches no VM: the place was closed
	// and the guest was not asked.
	NoVM bool
}

// errUnsaved is an end that stopped because the helper's work could not
// be saved and no repeat of the same call would save it: git ended the
// commit with an error, the guest refused to park a tree as it is, or the
// VM starts no process for the commit (runtime.ErrValuesChanged), which
// the runtime says before it asks the guest. Any other call that did not
// reach the guest, or that its limit cut short, is not one: nothing says
// what the guest holds.
var errUnsaved = errors.New("the subsession's work is not saved")

// errQuiesce is an end that stopped before anything of the helper was
// parked, copied or removed: its helper runs on, thawed.
var errQuiesce = errors.New("the helper did not hold still")

// end ends slot's helper in the one order the guest allows: QuiesceHelper,
// Park of every tree, CopyHelperHome, RemoveHelper. Nothing is parked or
// copied before a quiesce succeeded. A quiesce that fails is repeated and
// then followed by a thaw, after which the slot is placed again, or stays
// ending when it never was placed; the error then is errQuiesce.
//
// discard ends a helper whose work may be left behind: a tree the
// checkout cannot take does not keep the helper. Without it such a tree
// ends the call with the slot ending and the helper quiesced, for a later
// call to go on from: every step repeats. A file of the helper's
// conversations the home refuses never keeps the helper: it is left
// behind and named in what the end returns.
func (e helperEnder) end(ctx context.Context, slot *store.HelperSlot, trees []string, ports []uint32, discard bool) (helperEnded, error) {
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	placed := slot.State == store.HelperPlaced
	if err := e.slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperEnding, e.now(), store.HelperStarting, store.HelperPlaced, store.HelperEnding); err != nil {
		return helperEnded{}, err
	}
	if err := e.call(ctx, e.limits.Quiesce, func(ctx context.Context) error { return e.guest.QuiesceHelper(ctx, ref) }); err != nil {
		err = fmt.Errorf("%w: %w", errQuiesce, err)
		thawErr, rowErr := e.thaw(ctx, slot, ref)
		if thawErr == nil && placed {
			thawErr = e.slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperPlaced, e.now(), store.HelperEnding)
		}
		return helperEnded{}, errors.Join(err, thawErr, rowErr)
	}
	var ended helperEnded
	for i, key := range trees {
		parked, discarded, err := e.park(ctx, ref, key, discard)
		// Until a thaw, the row records whether an earlier park of this
		// helper left work behind.
		discarded = discarded || slot.LeftBehind
		if parkRefused(err) {
			err = fmt.Errorf("%w: %w", errUnsaved, err)
		}
		if err != nil {
			return ended, err
		}
		ended.Discarded = ended.Discarded || discarded
		if parked.Dropped {
			ended.Dropped = append(ended.Dropped, key)
		}
		if i == 0 {
			ended.Head, ended.KeptRef = parked.Head, parked.Kept
			if err = e.slots.SetHelperSlotParked(ctx, slot.Run, slot.Incarnation, parked.Head, parked.Kept, discarded, e.now()); err != nil {
				return ended, err
			}
			if e.parked != nil && parked.Head != "" {
				if err = e.parked(ctx, parked.Head); err != nil {
					return ended, err
				}
			}
		}
	}
	copied, err := e.copyHome(ctx, ref, discard)
	ended.Kept, ended.Refused = copied.Kept, copied.Refused
	if err != nil {
		return ended, err
	}
	if e.keep != nil {
		e.keep(ctx, e.guest, ref)
	}
	if err = e.call(ctx, e.limits.Remove, func(ctx context.Context) error { return e.guest.RemoveHelper(ctx, ref) }); err != nil {
		return ended, err
	}
	if err = e.removed(ports); err != nil {
		return ended, err
	}
	return ended, e.slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, e.now(), store.HelperEnding)
}

// thaw thaws slot's helper. A thawed helper's tree still holds what a park
// left behind, and the guest answers the next park anew, so the row stops
// saying so, also for a later try. rowErr is that write's: the helper runs
// again whatever it is.
func (e helperEnder) thaw(ctx context.Context, slot *store.HelperSlot, ref guest.HelperRef) (thawErr, rowErr error) {
	thawErr = e.call(ctx, e.limits.Thaw, func(ctx context.Context) error { return e.guest.FreezeHelper(ctx, ref, false) })
	if thawErr != nil || !slot.LeftBehind {
		return thawErr, nil
	}
	if rowErr = e.slots.SetHelperSlotParked(ctx, slot.Run, slot.Incarnation, slot.Head, slot.KeptRef, false, e.now()); rowErr == nil {
		slot.LeftBehind = false
	}
	return nil, rowErr
}

// parkRefused reports the guest's answer that it does not park a tree as
// it is.
func parkRefused(err error) bool {
	return status.Code(err) == codes.FailedPrecondition || checkoutNotTaken(err)
}

func checkoutNotTaken(err error) bool {
	var failure *guest.GitError
	return errors.As(err, &failure) && failure.Reason == guest.ReasonCheckoutNotTaken
}

// park parks one tree, first without discard so that the checkout takes
// the work wherever it can. It reports a park that needed discard, which
// is made only after the guest refused the first.
func (e helperEnder) park(ctx context.Context, ref guest.HelperRef, key string, discard bool) (guest.Parked, bool, error) {
	var parked guest.Parked
	err := e.call(ctx, e.limits.Park, func(ctx context.Context) (err error) {
		parked, err = e.git.Park(ctx, ref, key, false)
		return err
	})
	if !discard || !parkRefused(err) || ctx.Err() != nil {
		return parked, false, err
	}
	leftBehind := !checkoutNotTaken(err)
	err = e.call(ctx, e.limits.Park, func(ctx context.Context) (err error) {
		parked, err = e.git.Park(ctx, ref, key, true)
		return err
	})
	return parked, leftBehind && err == nil, err
}

// copyHome copies the helper's conversations into the home. A copy that
// refused a file does not stand for the quiesce, so RemoveHelper would
// refuse: it is made again to leave those files behind. A copy that failed
// is made again that way only with discard.
func (e helperEnder) copyHome(ctx context.Context, ref guest.HelperRef, discard bool) (guest.HelperCopy, error) {
	var copied guest.HelperCopy
	err := e.call(ctx, e.limits.Copy, func(ctx context.Context) (err error) {
		copied, err = e.guest.CopyHelperHome(ctx, ref, false)
		return err
	})
	if err == nil && len(copied.Refused) == 0 {
		return copied, nil
	}
	if err != nil && !discard || ctx.Err() != nil {
		return copied, err
	}
	first := copied
	err = e.call(ctx, e.limits.Copy, func(ctx context.Context) (err error) {
		copied, err = e.guest.CopyHelperHome(ctx, ref, true)
		return err
	})
	if err != nil {
		return first, err
	}
	return copied, nil
}

// call makes one guest call under limit. A call its limit cut short, or
// that did not reach the guest, is made again, up to the ender's tries:
// every call of the end order repeats without harm. Any other failure is
// the guest's answer and is returned as it is.
func (e helperEnder) call(ctx context.Context, limit time.Duration, do func(context.Context) error) error {
	var err error
	for try := 0; try < e.limits.Tries; try++ {
		bounded, cancel := context.WithTimeout(ctx, limit)
		err = do(bounded)
		cancel()
		if err == nil || ctx.Err() != nil || !cutShort(err) {
			return err
		}
	}
	return err
}

// cutShort reports a call that ended at its deadline or never reached the
// guest, so nothing says whether the guest did what it asked.
func cutShort(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	switch status.Code(err) {
	case codes.DeadlineExceeded, codes.Unavailable:
		return true
	}
	return false
}
