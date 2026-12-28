package present

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// rule has r, already holding its key, decided by the rule saver from raw,
// then stores the outcome, with reason once accepted, and shows its chip.
// A saver error frees the key, so a retry decides afresh.
func (s *Service) rule(ctx context.Context, c Call, r store.PresentRequest, reason string, raw json.RawMessage) (protocol.PresentResult, *protocol.Error) {
	var body struct {
		Words   string          `json:"words"`
		Nearest json.RawMessage `json:"nearest,omitempty"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return protocol.PresentResult{}, s.drop(ctx, r, internal(err))
	}
	if s.Rules == nil {
		return protocol.PresentResult{}, s.drop(ctx, r, refuse(protocol.CodeUnavailable, "`%s`: kind rule is not switched on on this server", method))
	}
	got, err := s.Rules.SaveRuleRequest(ctx, c.Member, c.Prompt, c.HavePrompt, c.Origin, r.ID, raw)
	if err != nil {
		return protocol.PresentResult{}, s.drop(ctx, r, internal(err))
	}
	screen := protocol.Screen{RequestID: r.ID, Kind: protocol.ScreenRuleKind, WorkspaceID: r.WorkspaceID}
	switch got.State {
	case protocol.PresentShown:
		saved, encErr := json.Marshal(struct {
			RuleID  string          `json:"rule_id"`
			Nearest json.RawMessage `json:"nearest,omitempty"`
		}{got.RuleID, body.Nearest})
		if encErr != nil {
			return protocol.PresentResult{}, s.drop(ctx, r, internal(encErr))
		}
		r.State, r.Body, screen.RuleID = protocol.PresentShown, string(saved), got.RuleID
		r.Reason, screen.Reason = reason, reason
		screen.Rule = &protocol.ScreenRule{Words: body.Words, Sentence: got.Sentence, Enforcement: got.Enforcement}
	case protocol.PresentParked:
		// The chip names the request only: its words, reason and sentence
		// are read from the stored request, so clearing it clears them.
		r.Body, r.Reason = string(raw), reason
		screen.Rule = &protocol.ScreenRule{Level: r.ContextLevel, ParkedBy: got.Reason}
		got.Reason = ""
	case protocol.PresentRefused:
		if got.Reason == "" {
			got.Reason = "present: the rule was refused"
		}
		r.State, r.Refusal, screen.Refusal = protocol.PresentRefused, got.Reason, got.Reason
	default:
		return protocol.PresentResult{}, s.drop(ctx, r, internal(fmt.Errorf("the rule saver answered state %q", got.State)))
	}
	screen.State = r.State
	if err = s.Store.SettlePresentRequest(ctx, r); err != nil {
		return protocol.PresentResult{}, internal(err)
	}
	got.State = r.State
	out := protocol.PresentResult{RequestID: r.ID, State: r.State, Reason: r.Refusal, Rule: &got}
	seq, err := s.Record(ctx, c.Member, screen)
	if err != nil {
		return out, &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: request %s was stored as %s; its chip was not shown: %v", method, r.ID, r.State, err)}
	}
	if err := s.Store.SetPresentRequestItem(ctx, c.Member, r.ID, seq); err != nil {
		return out, internal(err)
	}
	return out, nil
}

// drop frees r's key after perr, returning perr.
func (s *Service) drop(ctx context.Context, r store.PresentRequest, perr *protocol.Error) *protocol.Error {
	if err := s.Store.DropPresentRequest(ctx, r.MemberID, r.ID); err != nil {
		return internal(errors.Join(errors.New(perr.Message), err))
	}
	return perr
}
