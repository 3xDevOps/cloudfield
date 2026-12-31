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

// workCapturer reads the Git work of a VM's checkouts through its guest,
// while the session's processes are frozen, and publishes what it read.
type workCapturer interface {
	CaptureWork(ctx context.Context, run *domain.Run, c artifact.Capture) ([]artifact.Receipt, error)
	PublishCaptured(ctx context.Context, run *domain.Run, receipts []artifact.Receipt, message string, author domain.GitIdentity, signingKey []byte) (string, error)
}

type frozenWake interface {
	FrozenWake(context.Context, runtime.ID) (uint64, error)
}

type captureStore interface {
	RecordCapture(ctx context.Context, run domain.RunID, generation int64, wake uint64, keys []domain.RunID, disk artifact.Digest, receipts []artifact.Receipt) error
	CapturedWork(context.Context, domain.RunID) ([]artifact.Receipt, error)
	ReleaseCapture(ctx context.Context, run domain.RunID, generation int64, wake uint64, keys []domain.RunID) error
	ForgetCapture(ctx context.Context, run domain.RunID, released bool) error
}

// capturedRelease marks a release that commits and removes a sleeping
// sandbox from the work captured when it last stopped, without booting
// it. At is the captured state point's, so the state disk read
// again at removal gives the same manifest.
type capturedRelease struct {
	Generation int64     `json:"generation"`
	Wake       uint64    `json:"wake"`
	At         time.Time `json:"at,omitzero"`
}

func (s *Scheduler) capturing() bool {
	return s.capture != nil && s.captures != nil && s.images != nil
}

// stagedWork is the Git work of a session read while its processes were
// frozen, before its save. It is only a candidate until the stopped VM is
// read at the same wake.
type stagedWork struct {
	run        domain.RunID
	generation int64
	wake       uint64
	receipts   []artifact.Receipt
}

// stageWork freezes the session in entry's VM cid, which runs and is not
// frozen, and reads its Git work, which the caller saves frozen. On any
// failure the session runs on as it did: nil means nothing is staged and
// nothing is left frozen.
func (s *Scheduler) stageWork(ctx context.Context, entry *supervised, cid runtime.ID) *stagedWork {
	fw, ok := s.cfg.Runtime.(frozenWake)
	if !s.capturing() || !ok {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil || r.Spare || elsewhere(r) || !s.cfg.Git.IsVMCheckout(r.ID) {
		return nil
	}
	// A session something else froze stays as it is.
	if _, err = fw.FrozenWake(ctx, cid); err == nil {
		return nil
	}
	if err = s.cfg.Runtime.Pause(ctx, cid); err != nil {
		slog.Info("scheduler: the session's work was not captured before its save", "run", r.ID, "error", err)
		return nil
	}
	staged := &stagedWork{run: r.ID, generation: r.VMGeneration}
	if staged.wake, err = fw.FrozenWake(ctx, cid); err == nil {
		c := artifact.Capture{Run: r.ID, Generation: r.VMGeneration, Wake: staged.wake, At: time.Now().UTC()}
		staged.receipts, err = s.capture.CaptureWork(ctx, r, c)
	}
	if err != nil {
		slog.Info("scheduler: the session's work was not captured before its save", "run", r.ID, "error", err)
		s.thawStaged(context.WithoutCancel(ctx), r.ID, cid)
		return nil
	}
	return staged
}

// thawStaged lets the session stageWork froze run again.
func (s *Scheduler) thawStaged(ctx context.Context, run domain.RunID, cid runtime.ID) {
	if err := s.cfg.Runtime.Resume(ctx, cid); err != nil {
		slog.Warn("scheduler: let a session frozen for its capture run again", "run", run, "error", err)
	}
}

// acceptStaged records staged as r's captured work once r's VM is read
// stopped at wake, with state, the point just saved of its state disk,
// zero when it has none. The caller holds the runtime's lock on the VM.
// Work of another wake or generation is dropped: a release then boots the
// VM, as without this.
func (s *Scheduler) acceptStaged(ctx context.Context, r *domain.Run, staged *stagedWork, state artifact.Point, wake uint64) error {
	if staged == nil || !s.capturing() {
		return nil
	}
	var err error
	switch {
	case staged.run != r.ID || staged.generation != r.VMGeneration || staged.wake != wake:
		err = errors.New("the sandbox changed between the capture and the save")
	default:
		receipts := slices.Clone(staged.receipts)
		if state.Manifest != (artifact.Digest{}) {
			receipts = append(receipts, artifact.Receipt{
				Run: r.ID, Generation: state.Generation, Wake: state.Wake, Kind: "state",
				Manifest: state.Manifest, Size: state.Size, At: state.At, Clean: state.Clean, Disk: state.Disk,
			})
		}
		err = s.captures.RecordCapture(ctx, r.ID, r.VMGeneration, wake, checkoutKeys(r), state.Disk, receipts)
	}
	return err
}

// capturedFor returns r's captured work when it proves every checkout of
// r at wake and the state disk whose digest is disk.
func (s *Scheduler) capturedFor(ctx context.Context, r *domain.Run, wake uint64, disk artifact.Digest) ([]artifact.Receipt, error) {
	if r.Spare || elsewhere(r) {
		return nil, errors.New("scheduler: this server holds no captured work of the sandbox")
	}
	receipts, err := s.captures.CapturedWork(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if err = artifact.VerifyDelete(r.ID, r.VMGeneration, wake, disk, checkoutKeys(r), receipts); err != nil {
		return nil, fmt.Errorf("scheduler: captured work: %w", err)
	}
	return receipts, nil
}

// storedCapture is r's captured work checked against itself: the wake
// and the state receipt it was recorded with, and head, r's newest
// recovery point, zero when the capture holds no state disk.
func (s *Scheduler) storedCapture(ctx context.Context, r *domain.Run) ([]artifact.Receipt, capturedRelease, artifact.Point, error) {
	receipts, err := s.captures.CapturedWork(ctx, r.ID)
	if err != nil || len(receipts) == 0 {
		return nil, capturedRelease{}, artifact.Point{}, errors.Join(errors.New("scheduler: no captured work"), err)
	}
	c := capturedRelease{Generation: r.VMGeneration, Wake: receipts[0].Wake}
	var disk artifact.Digest
	for _, receipt := range receipts {
		if receipt.Kind == "state" {
			disk, c.At = receipt.Disk, receipt.At
		}
	}
	if receipts, err = s.capturedFor(ctx, r, c.Wake, disk); err != nil {
		return nil, c, artifact.Point{}, err
	}
	var head artifact.Point
	if disk != (artifact.Digest{}) {
		head, err = s.capturedHead(ctx, r, c, disk)
	}
	return receipts, c, head, err
}

// capturedHead returns r's newest recovery point, which must be of the
// stopped VM whose state disk, with digest disk, c captured. A later
// point of the same wake and disk, as a reclaim that stops the saved VM
// records, stands for the same VM; one of another wake or disk makes the
// capture stale.
func (s *Scheduler) capturedHead(ctx context.Context, r *domain.Run, c capturedRelease, disk artifact.Digest) (artifact.Point, error) {
	if s.cfg.StatePoints == nil {
		return artifact.Point{}, errors.New("scheduler: recovery points are unavailable")
	}
	points, err := s.cfg.StatePoints.StatePoints(ctx, r.ID)
	if err != nil {
		return artifact.Point{}, err
	}
	if len(points) == 0 || points[0].Generation != c.Generation || points[0].Wake != c.Wake || points[0].Disk != disk || points[0].At.Before(c.At) {
		return artifact.Point{}, errors.New("scheduler: the state disk was recorded again since its work was captured")
	}
	return points[0], nil
}

// checkCaptured returns r's stored captured work and newest recovery
// point when the work is still the one c recorded.
func (s *Scheduler) checkCaptured(ctx context.Context, r *domain.Run, c capturedRelease) ([]artifact.Receipt, artifact.Point, error) {
	receipts, stored, head, err := s.storedCapture(ctx, r)
	if err == nil && (stored.Generation != c.Generation || stored.Wake != c.Wake || !stored.At.Equal(c.At)) {
		err = errors.New("scheduler: the captured work changed during the release")
	}
	return receipts, head, err
}

// releaseCaptured chooses, at the save step of the release of entry's
// sleeping sandbox cid, to release it from its captured work instead of
// booting it, and records that in intent. Nothing is published here:
// publishCaptured commits the work once the removal is recorded. Work
// that is missing or stale leaves the release to boot the VM, as without
// a capture.
func (s *Scheduler) releaseCaptured(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID) bool {
	err := errors.New("scheduler: no release from captured work")
	var c capturedRelease
	if s.capturing() && intent.Kind == endKindReleasing && cid != "" {
		var r *domain.Run
		if r, err = s.cfg.Store.GetRun(ctx, entry.runID); err == nil {
			_, c, _, err = s.storedCapture(ctx, r)
		}
		if err == nil {
			err = s.stoppedAtWake(ctx, cid, c.Wake)
		}
		if err != nil {
			slog.Info("scheduler: the release boots the sandbox: its captured work is not usable", "run", entry.runID, "error", err)
		}
	}
	if err != nil {
		if intent.Captured != nil {
			intent.Captured = nil
			s.updateEnd(entry, func(i *endIntent) { i.Captured = nil })
		}
		return false
	}
	intent.Captured = &c
	s.updateEnd(entry, func(i *endIntent) { i.Captured = &c })
	return true
}

// publishCaptured makes the final commit of the release of entry's
// sandbox cid from the work intent.Captured names, once its removal is
// recorded, and then, on every try, retires each earlier parked image of
// its checkouts, which a start would restore over that commit. It
// reports whether the release goes on to removal. A failure keeps the VM
// asleep and the release recorded, to try again: a publish may have
// moved some branches already, so this release never boots the VM.
// PublishCaptured makes the same commit however often it runs. Work the
// workspace refuses for good is parked whole instead (parkCaptured).
func (s *Scheduler) publishCaptured(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID) bool {
	if intent.Park != nil {
		return true
	}
	err := errors.New("scheduler: captured work is unavailable")
	var r *domain.Run
	if s.capturing() {
		r, err = s.cfg.Store.GetRun(ctx, entry.runID)
	}
	if err == nil && intent.Published == "" {
		err = s.commitCaptured(ctx, entry, intent, r, cid)
		if errors.Is(err, gitengine.ErrCapturePublishBound) || gitengine.Refused(err) {
			return s.parkCaptured(entry, intent, r, err)
		}
	}
	if err == nil && s.parks != nil {
		err = s.parks.SupersedeParks(ctx, entry.runID, checkoutKeys(r))
	}
	if err != nil {
		s.retryEnd(entry, fmt.Errorf("release the captured work: %w", err))
		return false
	}
	return true
}

// commitCaptured publishes the work intent.Captured names, still the
// stored capture of r and of its VM cid stopped at that wake, and
// records the commit.
func (s *Scheduler) commitCaptured(ctx context.Context, entry *supervised, intent *endIntent, r *domain.Run, cid runtime.ID) error {
	c := *intent.Captured
	receipts, _, err := s.checkCaptured(ctx, r, c)
	if err != nil {
		return err
	}
	// A VM gone since the removal was recorded can no longer run.
	if cid != "" {
		if err = s.stoppedAtWake(ctx, cid, c.Wake); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
	}
	var git []artifact.Receipt
	for _, receipt := range receipts {
		if receipt.Kind != "state" {
			git = append(git, receipt)
		}
	}
	return s.commitCapturedGit(ctx, entry, intent, r, git)
}

func (s *Scheduler) commitCapturedGit(ctx context.Context, entry *supervised, intent *endIntent, r *domain.Run, git []artifact.Receipt) error {
	var res finalResult
	message, author, key := s.commitIdentity(ctx, r, intent.Prefix+taskLine(entry.task))
	publishCtx, cancel := context.WithTimeout(ctx, finalCommitTimeout+finalPublishTimeout)
	commit, err := s.capture.PublishCaptured(publishCtx, r, git, message, author, key)
	cancel()
	if err == nil && commit == "" {
		err = errors.New("scheduler: no commit was made of the captured work")
	}
	if err != nil {
		return err
	}
	res.published, res.committed = commit, commit
	recordCtx, cancel := context.WithTimeout(ctx, finalizeTimeout)
	s.recordFinal(recordCtx, r.ID, res)
	cancel()
	s.mu.Lock()
	if s.runs[r.ID] == entry {
		entry.evidenceIdentity = finishCaptureIdentity(entry.evidenceIdentity, res.published, res.committed, entry.exitCode)
	}
	s.mu.Unlock()
	intent.Published = res.published
	s.updateEnd(entry, func(i *endIntent) { i.Published = res.published })
	return nil
}

// parkCaptured parks every checkout of r whole, as a release whose work
// proof fails does, when the workspace refuses for good the publish of
// its captured work, cause, even after some checkouts were published.
// The decision is on disk before the removal, which parks the checkouts
// under the capture's wake and state checks; the new park replaces any
// earlier one, and nothing retires it.
func (s *Scheduler) parkCaptured(entry *supervised, intent *endIntent, r *domain.Run, cause error) bool {
	if s.images == nil || s.parks == nil || s.cfg.StateObjects == nil {
		s.retryEnd(entry, fmt.Errorf("release the captured work: %w", cause))
		return false
	}
	req := &parkRequest{
		Generation: r.VMGeneration, At: s.cfg.Now().UTC(),
		Reason: publicRunStatusReason(gitengine.ReasonText(cause)),
	}
	if err := s.persistEnd(entry, func(i *endIntent) { i.Park = req }); err != nil {
		s.retryEnd(entry, fmt.Errorf("record the park of the captured work: %w", errors.Join(cause, err)))
		return false
	}
	slog.Info("scheduler: the captured work cannot be published; parking the checkouts", "run", r.ID, "error", cause)
	intent.Park = req
	return true
}

// stoppedAtWake checks under the runtime's lock that cid is stopped at
// wake.
func (s *Scheduler) stoppedAtWake(ctx context.Context, cid runtime.ID, wake uint64) error {
	vm, ok := s.cfg.Runtime.(stoppedState)
	if !ok {
		return errors.New("scheduler: runtime cannot read a stopped sandbox")
	}
	visited := false
	err := vm.WithStoppedState(ctx, cid, func(_ *os.File, at uint64, _ bool) error {
		visited = true
		if at != wake {
			return errors.New("scheduler: the sandbox ran since its work was captured")
		}
		return nil
	})
	if err == nil && !visited {
		err = errors.New("scheduler: the sandbox is not stopped")
	}
	return err
}

// proveCaptured is the work proof of a timed release chosen by
// releaseCaptured: the captured work is still the one it chose.
func (s *Scheduler) proveCaptured(ctx context.Context, run domain.RunID, c capturedRelease) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err == nil {
		_, _, err = s.checkCaptured(ctx, r, c)
	}
	return err
}

// capturedRemoval checks, under the runtime's lock through the VM's
// removal, that the VM is at the wake c captured and its state disk, whose
// digest is disk, is the one captured.
func (s *Scheduler) capturedRemoval(ctx context.Context, r *domain.Run, c capturedRelease, wake uint64, disk artifact.Digest) error {
	if wake != c.Wake || r.VMGeneration != c.Generation {
		return errors.New("scheduler: the sandbox ran since its work was captured")
	}
	if _, _, err := s.checkCaptured(ctx, r, c); err != nil {
		return err
	}
	_, err := s.capturedFor(ctx, r, wake, disk)
	return err
}
