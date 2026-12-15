package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Mode is what a carried session's sandbox is.
type Mode string

const (
	ModeOff      Mode = "off"
	ModeFallback Mode = "fallback"
	ModeConfined Mode = "confined"
)

// CIFallback reports whether a confined run's repository keeps it in
// fallback mode, and why.
type CIFallback interface {
	Fallback(ctx context.Context, run domain.RunID) (reason.Reason, bool, error)
}

// Service holds the carry facts of sessions: their sandboxes' confinement,
// lifts, requests and refusals.
type Service struct {
	store    store.CarryStore
	marks    Marks
	sink     RefusalSink
	ci       CIFallback
	sessions Sessions
	merger   Merger
	now      func() time.Time
}

// NewService returns a Service reading marks from marks. A nil sink records
// refusals as rows only.
func NewService(st store.CarryStore, marks Marks, sink RefusalSink) *Service {
	return &Service{store: st, marks: marks, sink: sink, now: time.Now}
}

// SetCI sets the repository rule that can keep a confined run in fallback.
func (s *Service) SetCI(ci CIFallback) { s.ci = ci }

// modeOf gives the mode of run, whose mark the caller has read: carried is
// false for no mark or a tree taken over. Confinement is what run's newest
// sandbox started with; a sandbox that started before the mark, or no
// sandbox yet, is fallback with reason.Running. An error leaves the caller
// to treat the run as off.
func (s *Service) modeOf(ctx context.Context, run domain.RunID, carried bool) (mode Mode, why reason.Reason, liftable, lifted bool, err error) {
	if !carried {
		return ModeOff, "", false, false, nil
	}
	sb, err := s.store.NewestCarrySandbox(ctx, run)
	none := errors.Is(err, store.ErrNotFound)
	if err != nil && !none {
		return ModeOff, "", false, false, fmt.Errorf("carry: mode of %s: %w", run, err)
	}
	mode = ModeConfined
	switch {
	case none || (!sb.Confined && sb.Reason == ""):
		mode, why = ModeFallback, reason.Running
	case !sb.Confined:
		mode, why = ModeFallback, reason.Reason(sb.Reason)
	case s.ci != nil:
		ciWhy, fallback, ciErr := s.ci.Fallback(ctx, run)
		if ciErr != nil {
			return ModeOff, "", false, false, fmt.Errorf("carry: mode of %s: %w", run, ciErr)
		}
		if fallback {
			mode, why = ModeFallback, ciWhy
		}
	}
	lifted, err = s.Lifted(ctx, run)
	if err != nil {
		return ModeOff, "", false, false, fmt.Errorf("carry: mode of %s: %w", run, err)
	}
	return mode, why, mode == ModeConfined && !lifted, lifted, nil
}

// Lifted reports whether the owner of run's session tree lets it merge.
func (s *Service) Lifted(ctx context.Context, run domain.RunID) (bool, error) {
	root, owner, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil {
		return false, fmt.Errorf("carry: read the session tree of %s: %w", run, err)
	}
	_, lifted, err := s.store.CarryLifted(ctx, owner, root)
	if err != nil {
		return false, fmt.Errorf("carry: read the lift of %s: %w", root, err)
	}
	return lifted, nil
}

// Confined reports whether run's newest sandbox started confined.
func (s *Service) Confined(ctx context.Context, run domain.RunID) (bool, error) {
	sb, err := s.store.NewestCarrySandbox(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("carry: read the sandbox of %s: %w", run, err)
	}
	return sb.Confined, nil
}

// Sandboxes reads which of a run's sandboxes started confined.
type Sandboxes interface {
	EverConfined(ctx context.Context, run domain.RunID) (bool, error)
}

var _ Sandboxes = (*Service)(nil)

// EverConfined reports whether any sandbox of run started confined.
func (s *Service) EverConfined(ctx context.Context, run domain.RunID) (bool, error) {
	ever, err := s.store.EverConfined(ctx, run)
	if err != nil {
		return false, fmt.Errorf("carry: read the sandboxes of %s: %w", run, err)
	}
	return ever, nil
}

// Forwarded returns the head last forwarded for run's branch in ws; "" when
// none was.
func (s *Service) Forwarded(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (string, error) {
	f, err := s.store.GetCarryForward(ctx, run, ws, branch)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("carry: read the forward of %s: %w", branch, err)
	}
	return f.Head, nil
}
