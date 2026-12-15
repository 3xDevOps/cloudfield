package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ResumeChangedError refuses a resume whose digest is not the one of the
// list the hold keeps now; List is that list.
type ResumeChangedError struct {
	List protocol.AssistantResume
}

func (*ResumeChangedError) Error() string {
	return "what resumes changed since you looked; review the new list"
}

// autoApproveWording is the resume item of auto-approval.
const autoApproveWording = "Act without asking: launches, saves, and messages or stops your own sessions with no card."

// resumeListers turn a hold into the items it lists, one kind each.
var resumeListers = []func(ctx context.Context, s *Service, m *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error){
	resumeAutoApprove, resumeRules, resumeGrants,
}

// Held reports whether the member's hold stands.
func (s *Service) Held(ctx context.Context, id domain.MemberID) (bool, error) {
	held, err := s.cfg.Store.AssistantHeld(ctx, id)
	if err != nil {
		return false, fmt.Errorf("assistant: %w", err)
	}
	return held, nil
}

// ResumeList returns what the member's hold keeps from passing; false when
// nothing is held.
func (s *Service) ResumeList(ctx context.Context, id domain.MemberID) (protocol.AssistantResume, bool, error) {
	if held, err := s.Held(ctx, id); err != nil || !held {
		return protocol.AssistantResume{}, false, err
	}
	m := s.member(id)
	reach, err := s.reach(ctx, m)
	if err != nil {
		return protocol.AssistantResume{}, false, err
	}
	h, err := s.cfg.Store.AssistantHold(ctx, id, reach)
	if err != nil {
		return protocol.AssistantResume{}, false, fmt.Errorf("assistant: %w", err)
	}
	if !h.Held() {
		return protocol.AssistantResume{}, false, nil
	}
	list, err := s.resumeList(ctx, m, h)
	return list, true, err
}

// reach lists the workspaces the member reaches now, never nil.
func (s *Service) reach(ctx context.Context, m *member) ([]domain.WorkspaceID, error) {
	res, err := callAs(ctx, s, m, protocol.MethodWorkspaceList, struct{}{}, new(protocol.WorkspaceListResult))
	if err != nil {
		return nil, fmt.Errorf("assistant: list the workspaces you reach: %w", err)
	}
	out := make([]domain.WorkspaceID, 0, len(res.Workspaces))
	for _, w := range res.Workspaces {
		out = append(out, domain.WorkspaceID(w.ID))
	}
	return out, nil
}

func (s *Service) resumeList(ctx context.Context, m *member, h store.AssistantHold) (protocol.AssistantResume, error) {
	out := protocol.AssistantResume{HeldSince: h.Since.Format(time.RFC3339), Items: []protocol.AssistantResumeItem{}, Digest: h.Digest()}
	for _, list := range resumeListers {
		items, err := list(ctx, s, m, h)
		if err != nil {
			return protocol.AssistantResume{}, fmt.Errorf("assistant: list what resumes: %w", err)
		}
		out.Items = append(out.Items, items...)
	}
	return out, nil
}

// ResumeHold lifts the member's hold when digest is the digest of the list
// it keeps now, read in the store transaction that clears it. Under
// m.settings, a resume falls wholly before or after a call's rule check. It
// refuses with ErrOff while the Assistant is off, read in that transaction.
// A list that changed is refused with *ResumeChangedError; with nothing
// held it reports false.
func (s *Service) ResumeHold(ctx context.Context, id domain.MemberID, digest string, w store.GrantWriter) (bool, error) {
	m := s.member(id)
	reach, err := s.reach(ctx, m)
	if err != nil {
		return false, err
	}
	m.settings.Lock()
	defer m.settings.Unlock()
	h, ok, err := s.cfg.Store.ResumeAssistantHold(ctx, id, digest, reach, w)
	if errors.Is(err, store.ErrAssistantOff) {
		return false, ErrOff
	}
	if errors.Is(err, store.ErrConflict) {
		list, lerr := s.resumeList(ctx, m, h)
		if lerr != nil {
			return false, lerr
		}
		return false, &ResumeChangedError{List: list}
	}
	if err != nil {
		return false, fmt.Errorf("assistant: %w", err)
	}
	if ok {
		slog.Info("assistant hold resumed", "member", id, "generation", h.Generation)
		m.notify()
	}
	return ok, nil
}

func resumeAutoApprove(_ context.Context, _ *Service, _ *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	if !h.AutoApprove {
		return nil, nil
	}
	return []protocol.AssistantResumeItem{{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove,
		Wording: autoApproveWording}}, nil
}

// resumeRules lists every rule; one whose check fails is listed with the
// error as why it may pass nothing now, so the list still shows.
func resumeRules(ctx context.Context, s *Service, m *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	out := make([]protocol.AssistantResumeItem, 0, len(h.Rules))
	for _, r := range h.Rules {
		inactive, err := s.inactive(ctx, m, r)
		if err != nil {
			inactive = "could not check whether it applies now: " + err.Error()
		}
		out = append(out, protocol.AssistantResumeItem{Kind: protocol.AssistantResumeRule, ID: r.ID, Workspace: r.Key.WorkspaceID,
			Wording: r.Wording, Inactive: inactive})
	}
	return out, nil
}

func resumeGrants(_ context.Context, _ *Service, _ *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	out := make([]protocol.AssistantResumeItem, 0, len(h.Grants))
	for _, hg := range h.Grants {
		g := hg.Grant
		item := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: g.Version,
			Wording: grantWording(hg, h.Paused), Paused: h.Paused}
		if hg.Reached {
			item.Workspace = string(g.Workspace)
		}
		out = append(out, item)
	}
	return out, nil
}

// grantWording names what a grant lets the Assistant do. Of a workspace
// the member no longer reaches it names no workspace.
func grantWording(hg store.HeldGrant, paused bool) string {
	g := hg.Grant
	var caps []string
	for _, c := range g.Capabilities {
		switch c {
		case store.CapObserve:
		case store.CapAnswerQuestions:
			caps = append(caps, "answer your own sessions' questions with one of their options")
		default:
			caps = append(caps, string(c))
		}
	}
	what := strings.Join(caps, ", ")
	switch {
	case g.Revoked:
		what = "revoked"
	case len(caps) == 0:
		what = "observe only"
	}
	where := "a workspace you no longer reach"
	if hg.Reached {
		where = hg.WorkspaceName
	}
	text := fmt.Sprintf("In %s: %s (grant v%d", where, what, g.Version)
	if g.ExpiresAt != nil {
		if g.ExpiresAt.After(time.Now()) {
			text += ", expires "
		} else {
			text += ", expired "
		}
		text += g.ExpiresAt.Format(time.RFC3339)
	}
	text += ")"
	if paused {
		text += " · paused until cfd grant resume"
	}
	return text
}
