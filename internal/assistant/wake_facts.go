package assistant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// WakeReads is what the door of a turn the Assistant started on its own
// reads besides Store. Satisfied by *store.DB.
type WakeReads interface {
	GetWake(ctx context.Context, batch string) (*store.Wake, error)
	AssistantHeld(ctx context.Context, member domain.MemberID) (bool, error)
	MemberWorkspaces(ctx context.Context, member domain.MemberID) (domain.WorkspaceAccess, error)
	GetWatch(ctx context.Context, id string) (*store.Watch, error)
	RunPullRequests(ctx context.Context, run domain.RunID) ([]*store.RunPullRequest, error)
	WokenMemberEvents(ctx context.Context, member domain.MemberID, batch string) ([]*store.MemberEvent, error)
	// MarkAssistantFirstPrompt enrols member: their needs may start turns.
	MarkAssistantFirstPrompt(ctx context.Context, member domain.MemberID, at time.Time) error
}

var errNoWakeReads = errors.New("assistant: this server reads nothing for turns the Assistant starts on its own")

// wakeFacts is grant.WakeFacts from the service's store and sessions.
type wakeFacts struct{ s *Service }

func (f wakeFacts) reads() (WakeReads, error) {
	if f.s.cfg.WakeReads == nil {
		return nil, errNoWakeReads
	}
	return f.s.cfg.WakeReads, nil
}

func (f wakeFacts) WakeState(ctx context.Context, batch string) (string, error) {
	r, err := f.reads()
	if err != nil {
		return "", err
	}
	w, err := r.GetWake(ctx, batch)
	if err != nil {
		return "", err
	}
	return w.State, nil
}

func (f wakeFacts) AssistantOff(ctx context.Context, m domain.MemberID) (bool, error) {
	st, err := f.s.cfg.Store.AssistantSettings(ctx, m)
	return st.Off, err
}

func (f wakeFacts) AssistantHeld(ctx context.Context, m domain.MemberID) (bool, error) {
	r, err := f.reads()
	if err != nil {
		return false, err
	}
	return r.AssistantHeld(ctx, m)
}

// InputRequest reads request from run's live agent: only a request that
// waits there is found, as open.
func (f wakeFacts) InputRequest(_ context.Context, run domain.RunID, request string) (*grant.InputRequest, error) {
	if f.s.cfg.Runs == nil {
		return nil, errNoWakeReads
	}
	for _, r := range f.s.cfg.Runs.ACPPending(run) {
		if r.ID != request || r.Status != acphost.RequestPending {
			continue
		}
		out := &grant.InputRequest{Kind: r.Kind, State: "open"}
		for _, o := range r.Options {
			out.Options = append(out.Options, grant.InputOption{ID: o.ID, Kind: o.Kind})
		}
		return out, nil
	}
	return nil, fmt.Errorf("request %s of session %s: %w", request, run, store.ErrNotFound)
}

func (f wakeFacts) OwnsWorkspace(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	r, err := f.reads()
	if err != nil {
		return false, err
	}
	a, err := r.MemberWorkspaces(ctx, m)
	return a.Owned[ws], err
}

func (f wakeFacts) Watch(ctx context.Context, id string) (*store.Watch, error) {
	r, err := f.reads()
	if err != nil {
		return nil, err
	}
	return r.GetWatch(ctx, id)
}

func (f wakeFacts) RunPullRequests(ctx context.Context, run domain.RunID) ([]*store.RunPullRequest, error) {
	r, err := f.reads()
	if err != nil {
		return nil, err
	}
	return r.RunPullRequests(ctx, run)
}
