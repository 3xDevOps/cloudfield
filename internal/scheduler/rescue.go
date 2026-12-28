package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// checkoutRescue optionally reads the checkout disks of a stopped VM
// whose own guest does not answer. WithCheckoutRescue copies them into an
// offline scratch VM of image, which runs no session process, and calls
// visit with a context whose guest Git is that VM's, for this run only,
// and the stopped VM's wake, which the rescue leaves as it is and holds
// stopped. It answers nil, or visit's own error, only once the scratch VM
// is gone; any other error says nothing of what visit read.
type checkoutRescue interface {
	CheckReleaseGuest(context.Context, runtime.ID) error
	WithCheckoutRescue(ctx context.Context, id runtime.ID, image string, visit func(context.Context, uint64) error) error
}

func (s *Scheduler) checkoutRescuer() checkoutRescue {
	if !s.capturing() || s.cfg.DefaultStandardImage == "" {
		return nil
	}
	r, _ := s.cfg.Runtime.(checkoutRescue)
	return r
}

// Only a direct result proves the rescue lane is clear and identifies
// the stopped wake. A joined teardown error leaves the outcome unknown.
type missingRescueBase interface {
	RescueImageMissing() (image string, wake uint64)
}

type unreadableCheckouts interface {
	UnreadableCheckoutWake() uint64
	UnreadableCheckoutKeys() []string
}

// rescueReadError is the failure of a rescue VM to read the checkouts.
// Each rescue makes its own, which only that rescue's answer can wrap.
type rescueReadError struct{ error }

func (e *rescueReadError) Unwrap() error { return e.error }

// rescueRelease is the save of the release intent of entry's stopped VM
// cid when the VM failed to boot for it: a rescue VM of the stock image
// reads its checkouts. Work it reads in full is recorded as the VM's
// captured work, and the release goes on from it as from any capture: it
// reports captured. Checkouts the rescue VM could not read are parked
// whole: it returns the park. A failed attempt requires a retry. A
// release without rescue support or with a legacy checkout disk follows
// the ordinary failed boot path.
func (s *Scheduler) rescueRelease(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID) (captured bool, park *needsPark, failure error) {
	rescuer := s.checkoutRescuer()
	if rescuer == nil || intent.Kind != endKindReleasing || cid == "" {
		return false, nil, nil
	}
	s.mu.Lock()
	releasing := s.runs[entry.runID] == entry && entry.releasingLocked()
	s.mu.Unlock()
	if !releasing {
		return false, nil, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return false, nil, err
	}
	if r.Spare || elsewhere(r) || !s.cfg.Git.IsVMCheckout(r.ID) {
		return false, nil, nil
	}
	if err = s.checkOperatorHold(ctx, r.ID); err != nil {
		return false, nil, err
	}
	if err = s.superCtx.Err(); err != nil {
		return false, nil, err
	}
	rescueCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.superCtx, cancel)()
	var staged *stagedWork
	var at time.Time
	var read uint64
	var readErr *rescueReadError
	visit := func(vctx context.Context, wake uint64) error {
		if wake == 0 {
			return errors.New("scheduler: the rescue named no wake of the stopped sandbox")
		}
		read, at = wake, s.cfg.Now().UTC()
		c := artifact.Capture{Run: r.ID, Generation: r.VMGeneration, Wake: wake, At: at}
		receipts, captureErr := s.capture.CaptureWork(vctx, r, c)
		if captureErr != nil {
			readErr = &rescueReadError{captureErr}
			return readErr
		}
		staged = &stagedWork{run: r.ID, generation: r.VMGeneration, wake: wake, receipts: receipts}
		return nil
	}
	// Admission already leaves room for the rescue VM. Check that it
	// still fits and hold the start through teardown without charging twice.
	err = func() error {
		admitted, admitErr := s.reserveCaptureBoot(rescueCtx, &memoryClaim{op: opBoot, run: r.ID})
		if admitErr != nil {
			return admitErr
		}
		defer admitted()
		return rescuer.WithCheckoutRescue(rescueCtx, cid, s.cfg.DefaultStandardImage, visit)
	}()
	var parkWake uint64
	var unmounted []string
	unread, unreadable := err.(unreadableCheckouts)
	missing, noImage := err.(missingRescueBase)
	switch {
	case noImage && read == 0 && rescueCtx.Err() == nil:
		image, wake := missing.RescueImageMissing()
		if image == s.cfg.DefaultStandardImage {
			parkWake = wake
		}
	case unreadable && rescueCtx.Err() == nil:
		wake, failed := unread.UnreadableCheckoutWake(), unread.UnreadableCheckoutKeys()
		// Only the rescue's own deadline can turn an interrupted visit
		// into a park, and only for the wake that visit saw.
		if read == 0 || read == wake && len(failed) == 0 && errors.Is(err, context.DeadlineExceeded) {
			parkWake, unmounted = wake, failed
		}
	case err == nil && staged != nil && rescueCtx.Err() == nil:
		if err = s.adoptRescued(rescueCtx, entry, intent, cid, r, staged, at); err == nil {
			slog.Info("scheduler: a rescue VM read the sandbox's checkouts", "run", r.ID, "wake", staged.wake)
			return true, nil, nil
		}
	case readErr != nil && wrapsOnly(err, readErr) && rescueCtx.Err() == nil &&
		!errors.Is(readErr, context.Canceled) && !errors.Is(readErr, context.DeadlineExceeded):
		parkWake, err = read, readErr.error
	case err == nil:
		err = errors.New("scheduler: the rescue did not finish")
	}
	if parkWake != 0 {
		need, legacy := s.rescuePark(r, err, parkWake, unmounted)
		if need != nil {
			return false, need, nil
		}
		// A disk made before base recording cannot be parked on retry.
		// Only a requested release can take the no-boot exit and keep
		// the checkouts in place. A timed release still needs a receipt.
		if legacy && intent.Timed == nil && rescueCtx.Err() == nil {
			return false, nil, s.stoppedAtWake(rescueCtx, cid, parkWake)
		}
	}
	slog.Warn("scheduler: the rescue of the sandbox's checkouts did not finish; keeping the sandbox", "run", r.ID, "error", err)
	return false, nil, err
}

// adoptRescued records staged, the work a rescue VM read of r's stopped
// VM cid, as r's captured work with the state point of the same
// wake, and makes the release intent one from it. Only the capture just
// recorded is taken: an earlier one, or a record that failed, keeps the
// VM.
func (s *Scheduler) adoptRescued(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID, r *domain.Run, staged *stagedWork, at time.Time) error {
	vm, ok := s.cfg.Runtime.(stoppedState)
	if !ok {
		return errors.New("scheduler: runtime cannot read a stopped sandbox")
	}
	visited := false
	err := vm.WithStoppedState(ctx, cid, func(disk *os.File, wake uint64, clean bool) error {
		visited = true
		if wake != staged.wake {
			return errors.New("scheduler: the sandbox ran since the rescue read it")
		}
		var point artifact.Point
		if disk != nil {
			var pointErr error
			if point, pointErr = s.saveStatePoint(ctx, r, s.cfg.Now().UTC(), disk, wake, clean); pointErr != nil {
				return pointErr
			}
		}
		return s.acceptStaged(ctx, r, staged, point, wake)
	})
	if err == nil && !visited {
		err = errors.New("scheduler: the sandbox is not stopped")
	}
	if err != nil {
		return fmt.Errorf("record the rescued work: %w", err)
	}
	if !s.releaseCaptured(ctx, entry, intent, cid) {
		return errors.New("scheduler: the rescued work is not usable")
	}
	receipts, err := s.captures.CapturedWork(ctx, r.ID)
	fresh := err == nil && intent.Captured.Wake == staged.wake && intent.Captured.Generation == staged.generation
	git := 0
	for _, receipt := range receipts {
		if receipt.Kind == "state" {
			continue
		}
		git++
		fresh = fresh && receipt.Wake == staged.wake && receipt.At.Equal(at)
	}
	if fresh && git == len(staged.receipts) && git > 0 {
		return nil
	}
	intent.Captured = nil
	s.updateEnd(entry, func(i *endIntent) { i.Captured = nil })
	return errors.Join(errors.New("scheduler: the stored capture is not the one the rescue read"), err)
}

// rescuePark is the park of every checkout of r's VM stopped at wake,
// whose work no guest could read for cause, when each checkout can be
// kept as an image. The second result reports that only missing
// creation-time base records prevented the park.
func (s *Scheduler) rescuePark(r *domain.Run, cause error, wake uint64, unmounted []string) (*needsPark, bool) {
	check, ok := s.images.(parkPreflight)
	if !ok || s.parks == nil {
		return nil, false
	}
	keys := checkoutKeys(r)
	need := &needsPark{error: cause, generation: r.VMGeneration, wake: wake}
	for _, name := range unmounted {
		key := domain.RunID(name)
		if !slices.Contains(keys, key) || slices.Contains(need.unreadable, key) {
			return nil, false
		}
		need.unreadable = append(need.unreadable, key)
	}
	legacy := false
	for _, key := range keys {
		err := check.CanFlattenVMCheckout(key)
		if errors.Is(err, gitengine.ErrDiskBaseUnrecorded) {
			legacy = true
		} else if err != nil {
			slog.Info("scheduler: the rescued checkouts cannot be kept as images", "run", r.ID, "checkout", key, "error", err)
			return nil, false
		}
	}
	if legacy {
		return nil, true
	}
	return need, false
}

// wrapsOnly reports whether err is target, wrapped by nothing but single
// errors: a joined error says more went wrong than target.
func wrapsOnly(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		if _, joined := err.(interface{ Unwrap() []error }); joined {
			return false
		}
		err = errors.Unwrap(err)
	}
	return false
}
