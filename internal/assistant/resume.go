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
	h, err := s.cfg.Store.AssistantHold(ctx, id)
	if err != nil {
		return protocol.AssistantResume{}, false, fmt.Errorf("assistant: %w", err)
	}
	if !h.Held() {
		return protocol.AssistantResume{}, false, nil
	}
	list, err := s.resumeList(ctx, s.member(id), h)
	return list, true, err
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
// m.settings, a resume falls wholly before or after a call's rule check. A
// list that changed is refused with *ResumeChangedError; with nothing held
// it reports false.
func (s *Service) ResumeHold(ctx context.Context, id domain.MemberID, digest string, w store.GrantWriter) (bool, error) {
	if err := s.refuseOff(ctx, id); err != nil {
		return false, err
	}
	m := s.member(id)
	m.settings.Lock()
	defer m.settings.Unlock()
	h, ok, err := s.cfg.Store.ResumeAssistantHold(ctx, id, digest, w)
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

// liftEmptyHold lifts the member's hold when it keeps nothing from
// passing: no rule, no grant and auto-approval off. Its audit entry names
// the member and no door: the server lifted it.
func (s *Service) liftEmptyHold(ctx context.Context, id domain.MemberID) error {
	h, err := s.cfg.Store.AssistantHold(ctx, id)
	if err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	if !h.Held() || h.AutoApprove || len(h.Rules) > 0 || len(h.Grants) > 0 {
		return nil
	}
	if _, _, err = s.cfg.Store.ResumeAssistantHold(ctx, id, h.Digest(), store.GrantWriter{By: id}); err != nil && !errors.Is(err, store.ErrConflict) {
		return fmt.Errorf("assistant: %w", err)
	}
	return nil
}

func resumeAutoApprove(_ context.Context, _ *Service, _ *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	if !h.AutoApprove {
		return nil, nil
	}
	return []protocol.AssistantResumeItem{{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove,
		Wording: autoApproveWording}}, nil
}

func resumeRules(ctx context.Context, s *Service, m *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	out := make([]protocol.AssistantResumeItem, 0, len(h.Rules))
	for _, r := range h.Rules {
		inactive, err := s.inactive(ctx, m, r)
		if err != nil {
			return nil, fmt.Errorf("check approval rule %s: %w", r.ID, err)
		}
		out = append(out, protocol.AssistantResumeItem{Kind: protocol.AssistantResumeRule, ID: r.ID, Workspace: r.Key.WorkspaceID,
			Wording: r.Wording, Inactive: inactive})
	}
	return out, nil
}

func resumeGrants(ctx context.Context, s *Service, m *member, h store.AssistantHold) ([]protocol.AssistantResumeItem, error) {
	out := make([]protocol.AssistantResumeItem, 0, len(h.Grants))
	for _, hg := range h.Grants {
		g := hg.Grant
		ws, err := callAs(ctx, s, m, protocol.MethodWorkspaceGet, protocol.WorkspaceGetParams{WorkspaceID: string(g.Workspace)}, new(protocol.WorkspaceGetResult))
		if err != nil {
			return nil, fmt.Errorf("read workspace %s of grant %s: %w", g.Workspace, g.ID, err)
		}
		out = append(out, protocol.AssistantResumeItem{Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: g.Version,
			Workspace: string(g.Workspace), Wording: grantWording(ws.Workspace.Name, g, h.Paused), Paused: h.Paused})
	}
	return out, nil
}

// grantWording names what grant g lets the Assistant do in workspace name.
func grantWording(name string, g *store.Grant, paused bool) string {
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
	text := fmt.Sprintf("In %s: %s (grant v%d", name, strings.Join(caps, ", "), g.Version)
	if g.ExpiresAt != nil {
		text += ", expires " + g.ExpiresAt.Format(time.RFC3339)
	}
	text += ")"
	if paused {
		text += " · paused until cfd grant resume"
	}
	return text
}
