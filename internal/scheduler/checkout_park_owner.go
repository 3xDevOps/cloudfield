package scheduler

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ownerParks are the images a member acts on: the selected set and each
// image no reader could open, which can share a checkout with it.
type ownerParks interface {
	ShownParks(context.Context, domain.RunID) ([]artifact.Park, error)
	ForgetShownParks(context.Context, domain.RunID, map[artifact.ParkImage]bool) error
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

// ParkStatus is what the server keeps whole for run's next sandbox and
// each image no reader could open, listed only while run has no sandbox, and whether a release waits on a park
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
	owner, ok := s.parks.(ownerParks)
	if !ok {
		return out, errParksOff
	}
	shown, err := owner.ShownParks(ctx, run)
	if err != nil {
		return out, err
	}
	names := make(map[domain.RunID]string, len(r.Extras))
	order := make(map[domain.RunID]int, len(r.Extras)+1)
	for i, key := range checkoutKeys(r) {
		order[key] = i
	}
	for _, repo := range r.Extras {
		names[repo.Key] = repo.Name
	}
	slices.SortFunc(shown, func(a, b artifact.Park) int {
		return cmp.Or(cmp.Compare(order[a.Checkout], order[b.Checkout]), a.At.Compare(b.At), bytes.Compare(a.Manifest[:], b.Manifest[:]))
	})
	for _, p := range shown {
		if _, ok = order[p.Checkout]; !ok {
			continue
		}
		out.Parked = append(out.Parked, protocol.ParkedCheckout{
			Checkout: string(p.Checkout), Repo: names[p.Checkout], Manifest: hex.EncodeToString(p.Manifest[:]),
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
	forgetter, ok := s.parks.(ownerParks)
	if !ok {
		return errParksOff
	}
	set := make(map[artifact.ParkImage]bool, len(shown))
	for _, ref := range shown {
		image := artifact.ParkImage{Checkout: domain.RunID(ref.Checkout)}
		if ref.Checkout == "" || image.Manifest.UnmarshalText([]byte(ref.Manifest)) != nil || set[image] {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "parked names each image once, with its checkout and manifest"}
		}
		set[image] = true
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
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s still has a checkout on this server. It may contain newer work. Nothing was discarded. Resume the session to continue from that checkout", run)}
		}
	}
	if err = forgetter.ForgetShownParks(ctx, run, set); errors.Is(err, store.ErrConflict) {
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
	p, err := s.shownPark(ctx, run, ref)
	if err != nil {
		return protocol.ParkExport{}, err
	}
	return protocol.ParkExport{Size: p.Size}, nil
}

// OpenPark returns a verified raw image of a parked checkout its member
// is shown.
func (s *Scheduler) OpenPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (io.ReadCloser, error) {
	p, err := s.shownPark(ctx, run, ref)
	if err != nil {
		return nil, err
	}
	return s.cfg.StateObjects.ExportPark(ctx, p)
}

func (s *Scheduler) shownPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (artifact.Park, error) {
	if err := s.parksOff(); err != nil {
		return artifact.Park{}, err
	}
	owner, ok := s.parks.(ownerParks)
	if !ok {
		return artifact.Park{}, errParksOff
	}
	shown, err := owner.ShownParks(ctx, run)
	if err != nil {
		return artifact.Park{}, err
	}
	for _, p := range shown {
		if string(p.Checkout) == ref.Checkout && hex.EncodeToString(p.Manifest[:]) == ref.Manifest {
			return p, nil
		}
	}
	return artifact.Park{}, errParkChanged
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
