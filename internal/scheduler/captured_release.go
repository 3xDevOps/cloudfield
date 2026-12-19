package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
func (s *Scheduler) acceptStaged(ctx context.Context, r *domain.Run, staged *stagedWork, state artifact.Point, wake uint64) {
	if staged == nil || !s.capturing() {
		return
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
	if err != nil {
		slog.Info("scheduler: the stopped sandbox's work was not captured; a release boots it", "run", r.ID, "wake", wake, "error", err)
	}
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
// and the state receipt it was recorded with.
func (s *Scheduler) storedCapture(ctx context.Context, r *domain.Run) ([]artifact.Receipt, capturedRelease, error) {
	receipts, err := s.captures.CapturedWork(ctx, r.ID)
	if err != nil || len(receipts) == 0 {
		return nil, capturedRelease{}, errors.Join(errors.New("scheduler: no captured work"), err)
	}
	c := capturedRelease{Generation: r.VMGeneration, Wake: receipts[0].Wake}
	var disk artifact.Digest
	for _, receipt := range receipts {
		if receipt.Kind == "state" {
			disk, c.At = receipt.Disk, receipt.At
		}
	}
	receipts, err = s.capturedFor(ctx, r, c.Wake, disk)
	return receipts, c, err
}

// checkCaptured checks that r's stored captured work is still the one c
// recorded.
func (s *Scheduler) checkCaptured(ctx context.Context, r *domain.Run, c capturedRelease) error {
	_, stored, err := s.storedCapture(ctx, r)
	if err == nil && (stored.Generation != c.Generation || stored.Wake != c.Wake || !stored.At.Equal(c.At)) {
		err = errors.New("scheduler: the captured work changed during the release")
	}
	return err
}

// releaseCaptured makes the final commit of the release of entry's
// sleeping sandbox cid from its captured work, and records it in intent.
// It reports whether it did. One that did not, including a publish of any
// checkout that failed, leaves the release to boot the VM, whose own
// commit and checks decide what is kept: no checkout goes on the strength
// of an incomplete publish.
func (s *Scheduler) releaseCaptured(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID) bool {
	if !s.capturing() || intent.Kind != endKindReleasing || cid == "" {
		return false
	}
	run := entry.runID
	r, err := s.cfg.Store.GetRun(ctx, run)
	var receipts []artifact.Receipt
	var c capturedRelease
	if err == nil {
		receipts, c, err = s.storedCapture(ctx, r)
	}
	if err == nil {
		err = s.stoppedAtWake(ctx, cid, c.Wake)
	}
	var res finalResult
	if err == nil {
		var git []artifact.Receipt
		for _, receipt := range receipts {
			if receipt.Kind != "state" {
				git = append(git, receipt)
			}
		}
		message, author, key := s.commitIdentity(ctx, r, intent.Prefix+taskLine(entry.task))
		publishCtx, cancel := context.WithTimeout(ctx, finalCommitTimeout+finalPublishTimeout)
		res.committed, err = s.capture.PublishCaptured(publishCtx, r, git, message, author, key)
		cancel()
		if err == nil && res.committed == "" {
			err = errors.New("scheduler: no commit was made of the captured work")
		}
	}
	if err != nil {
		slog.Info("scheduler: the release boots the sandbox: its captured work is not usable", "run", run, "error", err)
		if intent.Captured != nil {
			intent.Captured = nil
			s.updateEnd(entry, func(i *endIntent) { i.Captured = nil })
		}
		return false
	}
	res.published = res.committed
	recordCtx, cancel := context.WithTimeout(ctx, finalizeTimeout)
	s.recordFinal(recordCtx, run, res)
	cancel()
	s.mu.Lock()
	if s.runs[run] == entry {
		entry.evidenceIdentity = finishCaptureIdentity(entry.evidenceIdentity, res.published, res.committed, entry.exitCode)
	}
	s.mu.Unlock()
	intent.Published, intent.Captured = res.published, &c
	s.updateEnd(entry, func(i *endIntent) { i.Published, i.Captured = res.published, &c })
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

// proveCaptured is the work proof of a timed release recorded by
// releaseCaptured: the captured work is still the one it published from.
// It drops the checkout images that work replaces, as the work proof of a
// release that booted does.
func (s *Scheduler) proveCaptured(ctx context.Context, run domain.RunID, c capturedRelease) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if err = s.checkCaptured(ctx, r, c); err != nil {
		return err
	}
	if s.parks == nil {
		return nil
	}
	return s.parks.SupersedeParks(ctx, run, checkoutKeys(r))
}

// capturedRemoval checks, under the runtime's lock through the VM's
// removal, that the VM is at the wake c captured and its state disk, whose
// digest is disk, is the one captured.
func (s *Scheduler) capturedRemoval(ctx context.Context, r *domain.Run, c capturedRelease, wake uint64, disk artifact.Digest) error {
	if wake != c.Wake || r.VMGeneration != c.Generation {
		return errors.New("scheduler: the sandbox ran since its work was captured")
	}
	if err := s.checkCaptured(ctx, r, c); err != nil {
		return err
	}
	_, err := s.capturedFor(ctx, r, wake, disk)
	return err
}
