package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Picks records the calls of turns the Assistant started on its own.
// Satisfied by *shadow.Recorder.
type Picks interface {
	Record(ctx context.Context, c shadow.Call) (string, error)
}

// recordedText is what a call recorded as the Assistant's pick returns to
// the model, with the item it is for.
const recordedText = "Recorded as your pick for %s; the person answers it."

var errNoPicks = errors.New("this server records no picks")

// wakeGate decides a confirmed call of a turn the Assistant started on its
// own at its door. Nothing passes: an answer on the member's own open item
// is recorded as a pick, a call a card could pass parks on its card and is
// recorded on it, and the rest is refused. Each call is noted on its wake.
func (s *Service) wakeGate(ctx context.Context, m *member, c *protocol.AssistantConfirmation, origin Origin) error {
	tools.Decided(ctx)
	if c.LevelNote != "" {
		c.LevelNote = contextlevel.WakeNote(c.LevelNote)
	}
	d, derr := s.doors.Decide(ctx, grant.DoorCall{Call: grant.Call{Origin: origin.ForGrant(true), Member: m.id, Method: c.Method,
		Params: c.Params, Confirmed: true, OtherMember: c.OtherMember}, Door: grant.DoorWake, Batch: origin.Batch})
	if derr != nil {
		slog.Warn("assistant: no door decision, so the call is refused", "member", m.id, "method", c.Method, "error", derr)
	}
	switch d.Kind {
	case grant.Recorded:
		if err := s.recordPick(ctx, m, c, origin, shadow.DoorRecorded, d.ItemKey, ""); err != nil {
			return s.noteRefused(ctx, origin, c.Method, err.Error())
		}
		if err := s.noteWakeCall(ctx, origin, store.WakeTry{Method: c.Method, Outcome: store.WakeCallRecorded}, ""); err != nil {
			return err
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(recordedText, itemName(d.ItemKey))}
	case grant.Park:
		need, err := s.parkedNeed(ctx, m, origin, c)
		if err != nil {
			return s.noteRefused(ctx, origin, c.Method, c.Method+" was not run: "+err.Error())
		}
		if _, _, err = s.raise(ctx, m, c, origin, true); err != nil {
			return s.noteRefused(ctx, origin, c.Method, err.Error())
		}
		if err = s.recordPick(ctx, m, c, origin, shadow.DoorPark, shadow.CallItem(c.ID), need); err != nil {
			return s.noteRefused(ctx, origin, c.Method, errors.Join(err, s.withdraw(context.WithoutCancel(ctx), m, c.ID, err)).Error())
		}
		if err = s.noteWakeCall(ctx, origin, store.WakeTry{Method: c.Method, Outcome: store.WakeCallParked}, c.ID); err != nil {
			return err
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(parkedText, c.ID)}
	}
	reason := d.Reason
	if derr != nil && reason == "" {
		reason = derr.Error()
	}
	return s.noteRefused(ctx, origin, c.Method, c.Method+" was not run: "+reason)
}

// wakeNote counts, on the wake origin names, each call its tool socket
// answered without its door: a read, or a refusal before any card.
func (s *Service) wakeNote(origin Origin) func(context.Context, string, *protocol.Error) *protocol.Error {
	return func(ctx context.Context, method string, refused *protocol.Error) *protocol.Error {
		t := store.WakeTry{Method: method, Outcome: store.WakeCallRead}
		if refused != nil {
			t.Outcome, t.Reason = store.WakeCallRefused, refused.Message
		}
		var pe *protocol.Error
		if err := s.noteWakeCall(ctx, origin, t, ""); errors.As(err, &pe) {
			return pe
		}
		return nil
	}
}

// noteRefused notes a refused call on its wake and returns the refusal.
func (s *Service) noteRefused(ctx context.Context, origin Origin, method, reason string) error {
	refusal := &protocol.Error{Code: protocol.CodeDenied, Message: reason}
	if err := s.noteWakeCall(ctx, origin, store.WakeTry{Method: method, Outcome: store.WakeCallRefused, Reason: reason}, ""); err != nil {
		return err
	}
	return refusal
}

// noteWakeCall counts a call of the wake origin names. A wake its breaker
// stopped refuses the call; a note that cannot be written fails it.
func (s *Service) noteWakeCall(ctx context.Context, origin Origin, t store.WakeTry, card string) error {
	if s.cfg.NoteWakeCall == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: t.Method + " was not run: this server counts no calls of turns the Assistant starts on its own"}
	}
	stop, err := s.cfg.NoteWakeCall(context.WithoutCancel(ctx), origin.Batch, t, card)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: t.Method + ": count the call: " + err.Error()}
	}
	if stop {
		return &protocol.Error{Code: protocol.CodeDenied, Message: t.Method + ": the turn your Assistant started on its own has stopped"}
	}
	return nil
}

// recordPick records c, which the door answered with door, on item key.
func (s *Service) recordPick(ctx context.Context, m *member, c *protocol.AssistantConfirmation, origin Origin, door, key, need string) error {
	if s.cfg.Picks == nil {
		return fmt.Errorf("%s: recording your Assistant's pick failed: %w", c.Method, errNoPicks)
	}
	item, err := s.pickItem(ctx, m.id, key, c)
	if err != nil {
		return fmt.Errorf("%s: recording your Assistant's pick failed: %w", c.Method, err)
	}
	call := shadow.Call{Item: item, Wake: origin.Batch, Method: c.Method, Params: c.Params, Door: door, Need: need,
		Pick: pick(c), Reason: c.Reason}
	if c.LevelNote != "" {
		call.LevelVerdict = contextlevel.Card
	}
	if door == shadow.DoorPark {
		call.CardID = c.ID
	}
	var refs struct {
		Evidence []shadow.Ref  `json:"evidence"`
		Cites    []shadow.Cite `json:"cites"`
	}
	if json.Unmarshal(c.Params, &refs) == nil {
		call.Evidence, call.Cites = refs.Evidence, refs.Cites
	}
	_, err = s.cfg.Picks.Record(context.WithoutCancel(ctx), call)
	return err
}

// pickItem is the item key names, with its session and workspace: a
// question, a permission request, or a parked call's card on the session
// or workspace the call names.
func (s *Service) pickItem(ctx context.Context, member domain.MemberID, key string, c *protocol.AssistantConfirmation) (shadow.Item, error) {
	item := shadow.Item{Member: member, Key: key}
	var run domain.RunID
	switch {
	case strings.HasPrefix(key, "question:"):
		q, err := s.cfg.Store.QuestionByID(ctx, strings.TrimPrefix(key, "question:"))
		if err != nil {
			return item, err
		}
		run, item.Workspace, item.Version = q.RunID, q.WorkspaceID, q.Version
	case strings.HasPrefix(key, "permission:"):
		run = domain.RunID(strings.SplitN(strings.TrimPrefix(key, "permission:"), ":", 2)[0])
	default:
		var target struct {
			RunID       string `json:"run_id"`
			WorkspaceID string `json:"workspace_id"`
		}
		_ = json.Unmarshal(c.Params, &target)
		run, item.Workspace = domain.RunID(target.RunID), domain.WorkspaceID(target.WorkspaceID)
	}
	if run == "" {
		return item, nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return item, err
	}
	item.Run, item.Tree, item.Workspace = r.ID, contextlevel.Root(r), r.WorkspaceID
	return item, nil
}

// parkedNeed is the need of the wake's batch a parked call answers: the
// one event of the batch on the session the call names.
func (s *Service) parkedNeed(ctx context.Context, m *member, origin Origin, c *protocol.AssistantConfirmation) (string, error) {
	if s.cfg.WakeReads == nil {
		return "", errNoWakeReads
	}
	var target struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(c.Params, &target)
	events, err := s.cfg.WakeReads.WokenMemberEvents(ctx, m.id, origin.Batch)
	if err != nil {
		return "", fmt.Errorf("read the needs this turn prepares for: %w", err)
	}
	var needs []string
	for _, e := range events {
		if target.RunID != "" && string(e.RunID) == target.RunID {
			needs = append(needs, e.NeedKey)
		}
	}
	if len(needs) != 1 {
		return "", errors.New("a turn your Assistant started on its own raises a card only for the one need of a session it prepares for")
	}
	return needs[0], nil
}

// pick is the option c's answer names, or its words; a permission's pick
// is its option alone.
func pick(c *protocol.AssistantConfirmation) string {
	var p struct {
		OptionID string `json:"option_id"`
		Text     string `json:"text"`
	}
	_ = json.Unmarshal(c.Params, &p)
	if p.Text != "" && c.Method != protocol.MethodRunInputRespond {
		return p.Text
	}
	return p.OptionID
}

// itemName is how a recorded pick names its item.
func itemName(key string) string {
	if strings.HasPrefix(key, "question:") {
		return "question " + strings.TrimPrefix(key, "question:")
	}
	parts := strings.SplitN(strings.TrimPrefix(key, "permission:"), ":", 2)
	if len(parts) == 2 {
		return "permission request " + parts[1] + " of session " + parts[0]
	}
	return key
}
