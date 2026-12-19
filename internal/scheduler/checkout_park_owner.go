package scheduler

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type selectedParkForgetter interface {
	ForgetSelectedParks(context.Context, domain.RunID, map[domain.RunID]artifact.Digest) error
}

// errParkChanged answers an action on a parked checkout that is no longer
// the one the member was shown.
var errParkChanged = &protocol.Error{Code: protocol.CodeConflict, Message: "the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now"}

var errParksOff = &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "this server does not park checkouts"}

// ParksOn reports whether this server parks checkouts.
func (s *Scheduler) ParksOn() bool {
	return s.parks != nil && s.images != nil && s.cfg.StateObjects != nil
}

func (s *Scheduler) parksOff() error {
	if s.ParksOn() {
		return nil
	}
	return errParksOff
}

// ParkStatus is what the server keeps whole for run's next sandbox, listed
// only while run has no sandbox, and whether a release waits on a park
// that did not finish. The caller has checked that it answers run's member.
func (s *Scheduler) ParkStatus(ctx context.Context, run domain.RunID) (protocol.RunParksResult, error) {
	out := protocol.RunParksResult{Parked: []protocol.ParkedCheckout{}}
	if err := s.parksOff(); err != nil {
		return out, err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return out, err
	}
	if elsewhere(r) {
		return out, nil
	}
	s.mu.Lock()
	entry := s.runs[run]
	none := entry == nil || entry.sandboxNoneLocked()
	if entry != nil && entry.end != nil && entry.end.Park != nil && entry.end.RemoveError != "" {
		out.Incomplete = &protocol.ParkIncomplete{Reason: entry.end.RemoveError, Retrying: entry.endDone != nil}
		if !entry.end.RetryAt.IsZero() {
			out.Incomplete.RetryAt = entry.end.RetryAt.UTC().Format(time.RFC3339)
		}
	}
	s.mu.Unlock()
	if !none {
		return out, nil
	}
	selected, err := s.parks.SelectedParks(ctx, run)
	if err != nil {
		return out, err
	}
	names := make(map[domain.RunID]string, len(r.Extras))
	for _, repo := range r.Extras {
		names[repo.Key] = repo.Name
	}
	for _, key := range checkoutKeys(r) {
		p, ok := selected[key]
		if !ok {
			continue
		}
		out.Parked = append(out.Parked, protocol.ParkedCheckout{
			Checkout: string(key), Repo: names[key], Manifest: hex.EncodeToString(p.Manifest[:]),
			Size: p.Size, SHA256: hex.EncodeToString(p.Disk[:]), At: p.At.UTC().Format(time.RFC3339), Reason: p.Reason, Readable: p.Readable,
		})
	}
	return out, nil
}

// DiscardParks forgets the parked checkouts of run when shown is exactly
// the set the server holds for it, and run has no sandbox, none starting
// or ending, and no checkout left on this server. Its next sandbox then
// starts where a reopen puts a new checkout: at the tip of its branch.
func (s *Scheduler) DiscardParks(ctx context.Context, run domain.RunID, shown []protocol.ParkRef, actor domain.MemberID) error {
	if err := s.parksOff(); err != nil {
		return err
	}
	forgetter, ok := s.parks.(selectedParkForgetter)
	if !ok {
		return errParksOff
	}
	set := make(map[domain.RunID]artifact.Digest, len(shown))
	for _, ref := range shown {
		var manifest artifact.Digest
		if _, dup := set[domain.RunID(ref.Checkout)]; dup || ref.Checkout == "" || manifest.UnmarshalText([]byte(ref.Manifest)) != nil {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "parked names each checkout once, with its manifest"}
		}
		set[domain.RunID(ref.Checkout)] = manifest
	}
	if len(set) == 0 {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "parked is required"}
	}
	r, release, err := s.holdKept(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	if elsewhere(r) {
		return errParkChanged
	}
	// A start that failed after it restored a disk keeps that disk, and
	// the next start reuses it. Its contents cannot be told from the
	// image's here, so it is neither removed nor left behind a discard.
	for _, key := range checkoutKeys(r) {
		kept, keptErr := s.cfg.Git.KeptCheckoutOf(key)
		if keptErr != nil {
			return fmt.Errorf("scheduler: read session %s's checkout %s: %w", run, key, keptErr)
		}
		if kept.Kept {
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s still has a checkout on this server, which may hold work newer than the parked image; nothing was discarded. Resume the session to continue from that checkout", run)}
		}
	}
	if err = forgetter.ForgetSelectedParks(ctx, run, set); errors.Is(err, store.ErrConflict) {
		return errParkChanged
	} else if err != nil {
		return fmt.Errorf("scheduler: discard session %s's parked checkout: %w", run, err)
	}
	slog.Info("scheduler: a member discarded a session's parked checkout", "run", run, "member", actor, "checkouts", len(set))
	return nil
}

// CheckPark describes the parked checkout ref names, which must be one the
// server holds for run now.
func (s *Scheduler) CheckPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (protocol.ParkExport, error) {
	p, err := s.selectedPark(ctx, run, ref)
	if err != nil {
		return protocol.ParkExport{}, err
	}
	return protocol.ParkExport{Size: p.Size}, nil
}

// OpenPark returns a verified raw image of the selected checkout.
func (s *Scheduler) OpenPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (io.ReadCloser, error) {
	p, err := s.selectedPark(ctx, run, ref)
	if err != nil {
		return nil, err
	}
	return s.cfg.StateObjects.ExportPark(ctx, p)
}

func (s *Scheduler) selectedPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (artifact.Park, error) {
	if err := s.parksOff(); err != nil {
		return artifact.Park{}, err
	}
	selected, err := s.parks.SelectedParks(ctx, run)
	if err != nil {
		return artifact.Park{}, err
	}
	p, ok := selected[domain.RunID(ref.Checkout)]
	if !ok || hex.EncodeToString(p.Manifest[:]) != ref.Manifest {
		return artifact.Park{}, errParkChanged
	}
	return p, nil
}

// RetryPark runs again now the release of run that waits because its park
// did not finish. The release keeps every disk until the whole set is
// parked and verified, as it does on its own retry.
func (s *Scheduler) RetryPark(run domain.RunID) error {
	if err := s.parksOff(); err != nil {
		return err
	}
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil || entry.end == nil || entry.end.Park == nil || entry.end.RemoveError == "" {
		s.mu.Unlock()
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s has no unfinished park to retry", run)}
	}
	done := s.goEndLocked(entry)
	s.mu.Unlock()
	if done == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "the server is shutting down"}
	}
	s.publishSleep(entry)
	return nil
}
