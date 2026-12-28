package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ResumeChangedError refuses a resume whose digest is not the one of the
// list the hold keeps now; List is that list.
type ResumeChangedError struct {
	List protocol.AssistantResume
}

func (*ResumeChangedError) Error() string {
	return "what resumes changed since you looked; review the new list"
}

const (
	// autoApproveWording is the resume item of auto-approval.
	autoApproveWording = "Act without asking: launches, saves, and messages or stops your own sessions with no card."
	pausedReason       = protocol.AssistantResumePaused
	revokedReason      = "your grant in its workspace is revoked, so its calls there show a card"
	unsharedReason     = "a launch cannot use another member's account"
	unreachedReason    = "you no longer reach its workspace"
)

// resumeListers turn a hold into the items it lists, one kind each.
var resumeListers = []func(h store.AssistantHold) []protocol.AssistantResumeItem{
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
// nothing is held, as always with the assistant-wake option off.
func (s *Service) ResumeList(ctx context.Context, id domain.MemberID) (protocol.AssistantResume, bool, error) {
	if !s.cfg.Wake {
		return protocol.AssistantResume{}, false, nil
	}
	h, err := s.cfg.Store.AssistantHold(ctx, id)
	if err != nil {
		return protocol.AssistantResume{}, false, fmt.Errorf("assistant: %w", err)
	}
	if !h.Held() {
		return protocol.AssistantResume{}, false, nil
	}
	return resumeList(h), true, nil
}

// resumeList is the list of h. Every item and reason comes from h, which
// the store read in one transaction, so the digest covers all it shows.
func resumeList(h store.AssistantHold) protocol.AssistantResume {
	out := protocol.AssistantResume{HeldSince: h.Since.Format(time.RFC3339), Items: []protocol.AssistantResumeItem{}, Digest: h.Digest()}
	for _, list := range resumeListers {
		out.Items = append(out.Items, list(h)...)
	}
	return out
}

// ResumeHold lifts the member's hold when digest is the digest of the list
// it keeps now, read in the store transaction that clears it. Under
// m.settings, a resume falls wholly before or after a call's rule check. It
// refuses with ErrOff while the Assistant is off, read in that transaction.
// A list that changed is refused with *ResumeChangedError; with nothing
// held, as always with the assistant-wake option off, it reports false.
func (s *Service) ResumeHold(ctx context.Context, id domain.MemberID, digest string, w store.GrantWriter) (bool, error) {
	if !s.cfg.Wake {
		return false, nil
	}
	m := s.member(id)
	m.settings.Lock()
	defer m.settings.Unlock()
	h, ok, err := s.cfg.Store.ResumeAssistantHold(ctx, id, digest, w)
	switch {
	case errors.Is(err, store.ErrAssistantOff):
		return false, ErrOff
	case errors.Is(err, store.ErrConflict):
		return false, &ResumeChangedError{List: resumeList(h)}
	case err != nil:
		return false, fmt.Errorf("assistant: %w", err)
	}
	if ok {
		slog.Info("assistant hold resumed", "member", id, "generation", h.Generation)
		m.notify()
	}
	return ok, nil
}

func resumeAutoApprove(h store.AssistantHold) []protocol.AssistantResumeItem {
	if !h.AutoApprove {
		return nil
	}
	item := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove,
		Wording: autoApproveWording, Paused: h.Paused}
	if h.Paused {
		item.Inactive = pausedReason
	}
	return []protocol.AssistantResumeItem{item}
}

// resumeRules lists every rule with what stops it now. A rule in a
// workspace the member no longer reaches is named by its method alone.
func resumeRules(h store.AssistantHold) []protocol.AssistantResumeItem {
	out := make([]protocol.AssistantResumeItem, 0, len(h.Rules))
	for _, hr := range h.Rules {
		r := hr.Rule
		item := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeRule, ID: r.ID, Workspace: r.Key.WorkspaceID, Wording: r.Wording, Paused: h.Paused}
		var why []string
		if !hr.Reached {
			item.Workspace = ""
			item.Wording = "A rule that approves " + r.Key.Method + " in a workspace you no longer reach"
			why = append(why, unreachedReason)
		}
		if h.Paused {
			why = append(why, pausedReason)
		}
		if hr.Revoked {
			why = append(why, revokedReason)
		}
		if hr.Unshared {
			why = append(why, unsharedReason)
		}
		item.Inactive = strings.Join(why, "; ")
		out = append(out, item)
	}
	return out
}

func resumeGrants(h store.AssistantHold) []protocol.AssistantResumeItem {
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
	return out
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
		if hg.Expired {
			text += ", expired "
		} else {
			text += ", expires "
		}
		text += g.ExpiresAt.Format(time.RFC3339)
	}
	text += ")"
	if paused {
		text += " · " + pausedReason
	}
	return text
}
