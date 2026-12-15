package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberrule"
	"github.com/3xDevOps/cloudfield/internal/present"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// rulesAddRequest saves the rule of the member's parked rule request on the
// person's Save rule: the stored body is checked again and saved with its
// predicate, and the request's chip is replaced by the saved rule.
func (s *Server) rulesAddRequest(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesAddParams) (any, error) {
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	if p.Words != "" || p.Reason != "" || p.Scope != nil || p.Until != nil {
		return nil, &memberrule.FieldError{Field: "request_id", Reason: "saves the request as the person read it: leave out words, reason, scope and until"}
	}
	req, err := svc.ParkedPresentRule(ctx, member, p.RequestID, p.PayloadHash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + p.RequestID + " not found"}
	}
	if err != nil {
		return nil, err
	}
	body, err := memberrule.ParseRuleBody(json.RawMessage(req.Body))
	if err != nil {
		return nil, fmt.Errorf("rule request %s: %w", req.ID, err)
	}
	if err = memberrule.CheckDirection(body.Direction); err != nil {
		return nil, err
	}
	reason := ""
	if body.Reason != nil {
		reason = cmp.Or(body.Reason.Quote, body.Reason.Summary)
	}
	w, err := s.typedRule(ctx, member, body.Words, reason, &body.Scope, body.Until)
	if err != nil {
		return nil, err
	}
	w.Source, w.SourceRef, w.Merges = "message", req.ID, p.Merges
	if body.Reason != nil && body.Reason.Summary != "" {
		w.ReasonBy = "assistant"
	}
	if body.Predicate != nil {
		if err = memberrule.Validate(*body.Predicate); err != nil {
			return nil, err
		}
		if s.preferenceWorkspace(ctx, member, body.Predicate.Repo) != nil {
			return nil, &memberrule.FieldError{Field: "predicate.repo", Reason: body.Predicate.Repo + " not found"}
		}
		if w.Predicate, err = json.Marshal(body.Predicate); err != nil {
			return nil, err
		}
	}
	var nearest json.RawMessage
	if body.Nearest != nil {
		if nearest, err = json.Marshal(body.Nearest); err != nil {
			return nil, err
		}
	}
	r, req, err := svc.AddMemberRuleFromRequest(ctx, w, req.ID, p.PayloadHash, nearest)
	if err != nil {
		return nil, err
	}
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	wr := v.wire(r)
	sentence := wr.Sentence
	if body.Nearest != nil {
		sentence = memberrule.Sentence(body.Nearest, memberrule.Scope{Workspace: string(r.Workspace), WorkID: string(r.WorkID),
			UntilAt: r.UntilAt, UntilEvent: r.UntilEvent}, v.names)
	}
	if err = s.recordScreens(ctx, member, []protocol.Screen{present.Replaced(req, protocol.PresentShown, r.ID,
		&protocol.ScreenRule{Words: wr.Words, Sentence: sentence, Enforcement: wr.Enforcement})}); err != nil {
		return nil, err
	}
	return protocol.MemberRuleResult{Rule: wr}, nil
}

// rulesDismiss dismisses the member's rule request still waiting for Save
// rule, on the person's Dismiss: its words and reason are cleared, the
// database's log is scrubbed, and its chip is replaced by one that holds
// neither. It runs to the end even if the caller leaves; a repeat Dismiss
// replaces the chip again.
func (s *Server) rulesDismiss(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesDismissParams) (any, error) {
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	ctx = context.WithoutCancel(ctx)
	req, err := svc.DismissPresentRule(ctx, member, p.RequestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + p.RequestID + " not found"}
	}
	if err != nil {
		return nil, err
	}
	if prefs := s.cfg.Services.Preferences; prefs != nil {
		prefs.Scrub()
	}
	if err = s.recordScreens(ctx, member, []protocol.Screen{present.Replaced(req, protocol.PresentDismissed, "", nil)}); err != nil {
		return nil, err
	}
	return protocol.RulesDismissResult{RequestID: req.ID, State: req.State}, nil
}

// rulesRequest reads the member's rule request as its chip shows it. Any
// other request, and another member's, reads as missing.
func (s *Server) rulesRequest(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesRequestParams) (any, error) {
	req, err := svc.PresentRequest(ctx, member, p.RequestID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && req.Kind != protocol.PresentRule) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + p.RequestID + " not found"}
	}
	if err != nil {
		return nil, err
	}
	out := protocol.RulesRequestResult{RequestID: req.ID, State: req.State}
	if req.State != protocol.PresentParked || req.PayloadHash == "" || req.Body == "" {
		return out, nil
	}
	body, err := memberrule.ParseRuleBody(json.RawMessage(req.Body))
	if err != nil {
		return nil, fmt.Errorf("rule request %s: %w", req.ID, err)
	}
	shown, err := memberrule.ShapeOf(body)
	if err != nil {
		return nil, fmt.Errorf("rule request %s: %w", req.ID, err)
	}
	out.Words, out.Reason, out.Enforcement, out.PayloadHash = body.Words, req.Reason, shown.Enforcement, req.PayloadHash
	if shown.Predicate != nil {
		names, nerr := memberrule.NamesFor(ctx, s.cfg.Store, member, shown.Scope)
		if nerr != nil {
			return nil, nerr
		}
		out.Sentence = memberrule.Sentence(shown.Predicate, shown.Scope, names)
	}
	return out, nil
}

// replaceRuleChips replaces the chip of every saved request naming rule
// with one in state.
func (s *Server) replaceRuleChips(ctx context.Context, svc MemberRuleService, member domain.MemberID, rule, state string) error {
	reqs, err := svc.PresentRuleRequestsNaming(ctx, member, rule)
	if err != nil {
		return err
	}
	screens := make([]protocol.Screen, 0, len(reqs))
	for _, req := range reqs {
		screens = append(screens, present.Replaced(req, state, rule, nil))
	}
	return s.recordScreens(ctx, member, screens)
}

func (s *Server) recordScreens(ctx context.Context, member domain.MemberID, screens []protocol.Screen) error {
	if len(screens) == 0 || s.cfg.RecordScreens == nil {
		return nil
	}
	if err := s.cfg.RecordScreens(ctx, member, screens); err != nil {
		return fmt.Errorf("the rule changed, but its chip in the conversation was not updated: %w", err)
	}
	return nil
}
