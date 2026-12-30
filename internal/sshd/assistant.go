package sshd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type AssistantService interface {
	Status(ctx context.Context, member domain.MemberID) (protocol.AssistantStatus, error)
	Start(ctx context.Context, member domain.MemberID, p protocol.AssistantStartParams) (protocol.AssistantStatus, error)
	Prompt(ctx context.Context, member domain.MemberID, text, idempotencyKey string, view *protocol.AssistantViewContext, origin assistant.Origin) (assistant.Entry, error)
	AskAgain(ctx context.Context, member domain.MemberID, card, text, idempotencyKey string, view *protocol.AssistantViewContext, origin assistant.Origin) (assistant.Entry, error)
	RemoveQueued(ctx context.Context, member domain.MemberID, entryID string) error
	SetView(ctx context.Context, member domain.MemberID, view *protocol.AssistantViewContext) error
	Cancel(ctx context.Context, member domain.MemberID) error
	Answer(member domain.MemberID, requestID, optionID string, values map[string]any) error
	Confirm(ctx context.Context, member domain.MemberID, confirmationID string, approve bool) error
	StopApproved(ctx context.Context, member domain.MemberID, id, why string) (bool, error)
	ApproveAlways(ctx context.Context, member domain.MemberID, confirmationID string) (protocol.AssistantRule, error)
	Rules(ctx context.Context, member domain.MemberID) ([]protocol.AssistantRule, error)
	RevokeRule(ctx context.Context, member domain.MemberID, ruleID string) error
	Reset(ctx context.Context, member domain.MemberID) (protocol.AssistantStatus, error)
	ResetUnreadable(ctx context.Context, member domain.MemberID) (protocol.AssistantStatus, bool, error)
	History(member domain.MemberID, beforeSeq int64, limit int) (acphost.HistoryPage, error)
	Item(member domain.MemberID, seq int64) (acphost.Item, error)
	ResumeHold(ctx context.Context, member domain.MemberID, digest string, w store.GrantWriter) (bool, error)
	Brief(ctx context.Context, member domain.MemberID, now time.Time) (protocol.AssistantBrief, error)
	BriefSeen(ctx context.Context, member domain.MemberID, at, now time.Time) error
	Remove(ctx context.Context, member domain.MemberID) error
	Subscribe(ctx context.Context, member domain.MemberID, afterSeq, viewerEpoch int64) (assistant.Stream, error)
	Generation(ctx context.Context, member domain.MemberID) (int64, error)
	Fence(ctx context.Context, member domain.MemberID) error
	Unfence(member domain.MemberID)
	Settings(ctx context.Context, member domain.MemberID) (protocol.AssistantSettings, error)
	SetSettings(ctx context.Context, member domain.MemberID, p protocol.AssistantSettingsParams) (protocol.AssistantSettings, error)
	SetShareView(ctx context.Context, member domain.MemberID, on bool) error
	SignIn(ctx context.Context, member domain.MemberID, start func(context.Context) error) error
	Account(ctx context.Context, member domain.MemberID, agent string) (protocol.AssistantAccount, error)
	Entry(ctx context.Context, member domain.MemberID, id string) (assistant.Entry, error)
	GrantTurn(ctx context.Context, member domain.MemberID, grant, text string, since time.Time) (assistant.Entry, bool, error)
	GrantCard(ctx context.Context, member domain.MemberID, grant, id string) (assistant.ConnectorCard, error)
	ConnectorReply(ctx context.Context, member domain.MemberID, reply string) (string, error)
	UndoMemoryWrite(ctx context.Context, member domain.MemberID, id string, version int, device domain.DeviceID) (protocol.AssistantMemoryEntry, error)
}

func init() {
	registerMethod(protocol.MethodAssistantStatus, (*Server).assistantStatus)
	registerMethod(protocol.MethodAssistantStart, (*Server).assistantStart)
	registerGuarded(protocol.MethodAssistantPrompt, permissions.Launch, nil, (*Server).assistantPrompt)
	registerMethod(protocol.MethodAssistantCancel, (*Server).assistantCancel)
	registerMethod(protocol.MethodAssistantAnswer, (*Server).assistantAnswer)
	registerMethod(protocol.MethodAssistantConfirm, (*Server).assistantConfirm)
	registerMethod(protocol.MethodAssistantReset, (*Server).assistantReset)
	registerMethod(protocol.MethodAssistantHistory, (*Server).assistantHistory)
	registerMethod(protocol.MethodAssistantItem, (*Server).assistantItem)
	registerMethod(protocol.MethodAssistantSettings, (*Server).assistantSettings)
	registerMethod(protocol.MethodAssistantView, (*Server).assistantView)
	registerMethod(protocol.MethodAssistantRules, (*Server).assistantRules)
	registerMethod(protocol.MethodAssistantRuleRevoke, (*Server).assistantRuleRevoke)
	registerMethod(protocol.MethodAssistantAccount, (*Server).assistantAccount)
	registerMethod(protocol.MethodAssistantQueueRemove, (*Server).assistantQueueRemove)
}

var errAssistantUnavailable = &protocol.Error{Code: protocol.CodeUnavailable, Message: "the assistant is not configured on this server"}

func (s *Server) assistantStatus(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	status, err := svc.Status(ctx, member)
	if err != nil {
		return nil, assistantError(err)
	}
	return status, nil
}

func (s *Server) assistantAccount(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantAccountParams](raw)
	if perr != nil {
		return nil, perr
	}
	account, err := svc.Account(ctx, member, p.Agent)
	if err != nil {
		return nil, assistantError(err)
	}
	return account, nil
}

func (s *Server) assistantStart(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantStartParams](raw)
	if perr != nil {
		return nil, perr
	}
	status, err := svc.Start(ctx, member, p)
	if err != nil {
		return nil, assistantError(err)
	}
	return status, nil
}

func (s *Server) assistantPrompt(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantPromptParams](raw)
	if perr != nil {
		return nil, perr
	}
	if strings.TrimSpace(p.Text) == "" || p.IdempotencyKey == "" {
		return nil, invalidParams("text and idempotency_key are required")
	}
	view, err := assistant.CleanViewContext(p.ViewContext)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	// With the server's assistant-actions option off, an Ask again is the
	// prompt it carries.
	if p.AskAgain != "" && s.cfg.AssistantActions {
		// A card is asked again from the member's own Assistant panel, never
		// for them.
		if notAPerson(ctx) != "" {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodAssistantPrompt + ": only you ask again for a card, in the Assistant panel"}
		}
		entry, askErr := svc.AskAgain(ctx, member, p.AskAgain, p.Text, p.IdempotencyKey, view, assistant.Door(p.Door))
		if askErr != nil {
			return nil, assistantError(askErr)
		}
		return protocol.AssistantPromptResult{Entry: entry.AssistantQueueEntry}, nil
	}
	entry, err := svc.Prompt(ctx, member, p.Text, p.IdempotencyKey, view, assistant.Door(p.Door))
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantPromptResult{Entry: entry.AssistantQueueEntry}, nil
}

// assistantQueueRemove removes one of the caller's own queued prompts. No
// connector may call it, and the assistant's tool socket does not serve it.
func (s *Server) assistantQueueRemove(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantQueueRemoveParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.EntryID == "" {
		return nil, invalidParams("entry_id is required")
	}
	if err := svc.RemoveQueued(ctx, member, p.EntryID); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}

// assistantView offers a navigation update as the caller's held view
// context, which the assistant reads with its view context tool.
func (s *Server) assistantView(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantViewParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.ViewContext == nil {
		return nil, invalidParams("view_context is required")
	}
	view, err := assistant.CleanViewContext(p.ViewContext)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	if err := svc.SetView(ctx, member, view); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}

func (s *Server) assistantCancel(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	if err := svc.Cancel(ctx, member); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}

func (s *Server) assistantAnswer(_ context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantAnswerParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.RequestID == "" || p.OptionID == "" {
		return nil, invalidParams("request_id and option_id are required")
	}
	if err := svc.Answer(member, p.RequestID, p.OptionID, p.Values); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}

func (s *Server) assistantConfirm(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantConfirmParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.ConfirmationID == "" {
		return nil, invalidParams("confirmation_id is required")
	}
	if perr := s.dailyDrawn(ctx, member, p); perr != nil {
		return nil, perr
	}
	if !p.Always {
		if err := svc.Confirm(ctx, member, p.ConfirmationID, p.Approve); err != nil {
			return nil, assistantError(err)
		}
		return protocol.AssistantConfirmResult{}, nil
	}
	if !p.Approve {
		return nil, invalidParams("always needs approve: a declined card saves no rule")
	}
	if perr := memberOnly(ctx, protocol.MethodAssistantConfirm+" with always"); perr != nil {
		return nil, perr
	}
	rule, err := svc.ApproveAlways(ctx, member, p.ConfirmationID)
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantConfirmResult{Rule: &rule}, nil
}

// memberOnly refuses what changes how the assistant is gated to the
// assistant's own calls and to connectors: only the member, from a Cloudfield
// device, may.
func memberOnly(ctx context.Context, what string) *protocol.Error {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: what + ": only you can change what the Assistant may do without asking, from the Cloudfield app or the cloudfield CLI"}
	}
	return nil
}

func (s *Server) assistantRules(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	if perr := s.rulesFromAssistant(ctx); perr != nil {
		return nil, perr
	}
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	rules, err := svc.Rules(ctx, member)
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantRulesResult{Rules: append([]protocol.AssistantRule{}, rules...)}, nil
}

func (s *Server) assistantRuleRevoke(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.narrowFromAssistant(ctx, member, protocol.MethodAssistantRuleRevoke, raw); perr != nil {
		return nil, perr
	}
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantRuleRevokeParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.ID == "" {
		return nil, invalidParams("id is required")
	}
	if err := svc.RevokeRule(ctx, member, p.ID); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}

// assistantSettings reads or changes the caller's own assistant settings. The
// assistant's tool socket does not serve it, so the assistant cannot change
// what gates it.
func (s *Server) assistantSettings(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantSettingsParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch p.Suggestion {
	case "", protocol.AssistantSuggestionLater, protocol.AssistantSuggestionNever:
	default:
		return nil, invalidParams(fmt.Sprintf("suggestion %q: want %q or %q", p.Suggestion, protocol.AssistantSuggestionLater, protocol.AssistantSuggestionNever))
	}
	if p.MemoryHistory != nil {
		if perr := s.checkMemoryHistory(ctx, *p.MemoryHistory); perr != nil {
			return nil, perr
		}
	}
	// SetSettings refuses a model before it stores anything, so it runs
	// first: a refused request changes nothing.
	var settings protocol.AssistantSettings
	var err error
	set := p.AutoApprove != nil || p.Suggestion != "" || p.PreferencesEnabled != nil || p.Temporary != nil || p.Model != nil || p.UseAssistant != nil
	if p.UseAssistant != nil && !*p.UseAssistant {
		s.drives.endAll(member, errDriveOff)
	}
	if set {
		if settings, err = svc.SetSettings(ctx, member, p); err != nil {
			return nil, assistantError(err)
		}
	}
	if p.ShareView != nil {
		if err = svc.SetShareView(ctx, member, *p.ShareView); err != nil {
			return nil, assistantError(err)
		}
	}
	if p.MemoryHistory != nil {
		if err = s.cfg.Store.SetMemoryHistory(ctx, member); err != nil {
			return nil, rpcError(err)
		}
	}
	if p.ShareView != nil || p.MemoryHistory != nil || !set {
		if settings, err = svc.Settings(ctx, member); err != nil {
			return nil, assistantError(err)
		}
	}
	return settings, nil
}

// checkMemoryHistory refuses memory_history as the memory methods refuse
// a change: from a connector, with the switch off, or set to false, which
// cannot be undone.
func (s *Server) checkMemoryHistory(ctx context.Context, on bool) *protocol.Error {
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); (ok && id.connector != "") || domain.ViaFrom(ctx) != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrConnector.Error()}
	}
	if !s.cfg.AssistantMemory {
		return switchedOff()
	}
	if !on {
		return invalidParams("memory_history: versions once kept stay kept; send true or leave it out")
	}
	return nil
}

func (s *Server) assistantReset(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantResetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.UnreadableOnly {
		status, kept, err := svc.ResetUnreadable(ctx, member)
		if err != nil {
			return nil, assistantError(err)
		}
		return protocol.AssistantResetResult{AssistantStatus: status, Kept: kept}, nil
	}
	status, err := svc.Reset(ctx, member)
	if err != nil {
		return nil, assistantError(err)
	}
	return status, nil
}

func (s *Server) assistantHistory(_ context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantHistoryParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Limit <= 0 || p.Limit > protocol.ACPHistoryMaxLimit {
		p.Limit = protocol.ACPHistoryMaxLimit
	}
	page, err := svc.History(member, p.BeforeSeq, p.Limit)
	if err != nil {
		return nil, assistantError(err)
	}
	frames := make([]protocol.ACPFrame, len(page.Items))
	for i, it := range page.Items {
		b, truncated, err := s.forClient(it, p.Kinds).Wire(protocol.ACPWireItemBytes)
		if err != nil {
			return nil, rpcError(err)
		}
		frames[i] = protocol.ACPFrame{Seq: it.Seq, Item: b, Truncated: truncated}
	}
	return protocol.RunACPHistoryResult{Frames: frames, OldestSeq: page.OldestSeq, TruncatedBefore: page.TruncatedBefore}, nil
}

func (s *Server) assistantItem(_ context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantItemParams](raw)
	if perr != nil {
		return nil, perr
	}
	it, err := svc.Item(member, p.Seq)
	if err != nil {
		return nil, assistantError(err)
	}
	b, err := json.Marshal(s.forClient(it, p.Kinds))
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunACPItemResult{Item: b}, nil
}

// The update rows that stand in for a screen a client does not draw: one
// for a decision kind, one for every other kind.
var (
	updateRowDecision = acphost.Notice{Severity: "info", Title: "1 decision needs a newer app", Description: "Update the app to see it."}
	updateRowOther    = acphost.Notice{Severity: "info", Title: "This needs a newer app", Description: "Update the app to see it."}
)

// forClient is it as a client that draws kinds receives it: with
// -assistant-screens on, a screen of a kind the client did not declare
// reaches it with the same seq, epoch, turn and time and none of the
// screen's content: as one update row where the request is first shown, and
// as an item of unknown kind, which clients skip, where it only replaces an
// earlier item, so each request makes at most one row. With it off, a
// recommend, order or open screen stored while it was on reaches every
// client as an item of unknown kind.
func (s *Server) forClient(it acphost.Item, kinds []string) acphost.Item {
	if it.Screen == nil {
		return it
	}
	if !s.cfg.AssistantScreens {
		switch it.Screen.Kind {
		case protocol.PresentRecommend, protocol.PresentOrder, protocol.PresentOpen:
			return acphost.Item{Seq: it.Seq, Epoch: it.Epoch, Time: it.Time, Turn: it.Turn, Kind: acphost.KindUnknown}
		}
		return it
	}
	if slices.Contains(kinds, protocol.DrawScreen(it.Screen.Kind)) {
		return it
	}
	if it.Screen.Replaces {
		return acphost.Item{Seq: it.Seq, Epoch: it.Epoch, Time: it.Time, Turn: it.Turn, Kind: acphost.KindUnknown}
	}
	row := updateRowOther
	switch it.Screen.Kind {
	case protocol.PresentRecommend, protocol.PresentDecide, protocol.PresentOrder:
		row = updateRowDecision
	}
	return acphost.Item{Seq: it.Seq, Epoch: it.Epoch, Time: it.Time, Turn: it.Turn, Kind: acphost.KindNotice, Notice: &row}
}

func (s *Server) fenceAssistant(ctx context.Context, member domain.MemberID) error {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil
	}
	if err := svc.Fence(ctx, member); err != nil {
		return fmt.Errorf("stop the member's assistant: %w", err)
	}
	return nil
}

// removeAssistant stops a removed member's assistant and deletes its files.
func (s *Server) removeAssistant(ctx context.Context, member domain.MemberID) error {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil
	}
	if err := svc.Remove(ctx, member); err != nil {
		return fmt.Errorf("remove the member's assistant: %w", err)
	}
	return nil
}

func assistantError(err error) *protocol.Error {
	var notReady *assistant.AgentNotReadyError
	var asked *assistant.AskedAgainError
	switch {
	case errors.As(err, &notReady):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	case errors.As(err, &asked):
		data, _ := json.Marshal(map[string]time.Time{"asked_again_at": asked.At})
		return &protocol.Error{Code: protocol.CodeConflict, Message: protocol.MethodAssistantPrompt + ": " + asked.Error(), Data: data}
	case errors.Is(err, assistant.ErrNoCard):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	case errors.Is(err, assistant.ErrNotAskable):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	case errors.Is(err, assistant.ErrAskAgainEarlier):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: protocol.MethodAssistantPrompt + ": " + err.Error()}
	case errors.Is(err, assistant.ErrNoConfirmation), errors.Is(err, assistant.ErrNoSuchRule), errors.Is(err, assistant.ErrNoEntry):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	case errors.Is(err, assistant.ErrNoRule), errors.Is(err, assistant.ErrOff):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	case errors.Is(err, assistant.ErrBriefOff):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	case errors.Is(err, assistant.ErrUnknownModel), errors.Is(err, assistant.ErrBriefSeenAhead):
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	case errors.Is(err, assistant.ErrTurnRunning), errors.Is(err, assistant.ErrQueueFull):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	case errors.Is(err, assistant.ErrNotRunning), errors.Is(err, assistant.ErrNoAgent), errors.Is(err, assistant.ErrClosed), errors.Is(err, assistant.ErrRemoving):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	case errors.Is(err, assistant.ErrConversationRead):
		return &protocol.Error{Code: protocol.CodeDenied, Message: err.Error()}
	}
	return acpError(err)
}

// serveAssistant serves a cloudfield-assistant channel: one header line, an ack,
// then one protocol.AssistantFrame per line until the session stream ends. A
// member's assistant is theirs alone, so there is no control lease.
func (s *Server) serveAssistant(ctx context.Context, member domain.MemberID, ch subsystemConn) {
	defer func() { _ = ch.Close() }()
	capped := &capReader{r: ch, left: maxSubsystemHeaderBytes}
	r := bufio.NewReaderSize(capped, 4<<10)
	line, err := protocol.ReadLine(r)
	if err != nil {
		return
	}
	capped.left = -1
	var writeMu sync.Mutex
	write := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeJSONLine(ch, v)
	}
	refuse := func(code int, message string) {
		_ = write(protocol.ACPStreamResponse{Code: code, Error: message})
	}
	var req protocol.AssistantStreamRequest
	if err = json.Unmarshal(line, &req); err != nil {
		refuse(protocol.CodeParse, "parse error: "+err.Error())
		return
	}
	if err = s.checkMember(ctx, member); err != nil {
		e := rpcError(err)
		refuse(e.Code, e.Message)
		return
	}
	svc := s.cfg.Services.Assistant
	if svc == nil {
		refuse(errAssistantUnavailable.Code, errAssistantUnavailable.Message)
		return
	}
	stream, err := svc.Subscribe(ctx, member, req.AfterSeq, req.Epoch)
	if err != nil {
		e := assistantError(err)
		_ = write(protocol.ACPStreamResponse{Code: e.Code, Error: e.Message, Reason: e.Reason()})
		return
	}
	defer stream.Cancel()
	ack := protocol.ACPStreamResponse{
		OK: true, Seq: stream.Seq, Epoch: stream.Epoch, Replay: len(stream.Replay), Live: stream.Items != nil,
		OldestSeq: stream.OldestSeq, TruncatedBefore: stream.TruncatedBefore,
	}
	if stream.State != nil {
		ack.State, _ = json.Marshal(stream.State)
	}
	var lastStatus []byte
	var used *bool
	sendStatus := func() error {
		status, err := svc.Status(ctx, member)
		if err != nil {
			// A failed read does not say whether the member has the
			// assistant on: the error goes with the switch last read, and
			// before any was read the dashboard's own status read reports it.
			if used == nil {
				return nil
			}
			status = protocol.AssistantStatus{State: protocol.AssistantStateFailed, Error: err.Error(), UseAssistant: *used, Agents: []protocol.AssistantAgent{}, Confirmations: []protocol.AssistantConfirmation{}}
		} else {
			used = &status.UseAssistant
		}
		b, err := json.Marshal(status)
		if err != nil || bytes.Equal(b, lastStatus) {
			return err
		}
		lastStatus = b
		return write(protocol.AssistantFrame{Status: &status})
	}
	if write(ack) != nil || sendStatus() != nil {
		return
	}
	if stream.Reset && write(protocol.ACPFrame{Reset: true, Epoch: stream.Epoch}) != nil {
		return
	}
	item := func(it acphost.Item) error {
		b, truncated, err := s.forClient(it, req.Kinds).Wire(protocol.ACPWireItemBytes)
		if err != nil {
			return err
		}
		return write(protocol.AssistantFrame{ACPFrame: protocol.ACPFrame{Seq: it.Seq, Item: b, Truncated: truncated}})
	}
	for _, it := range stream.Replay {
		if item(it) != nil {
			return
		}
	}

	ctx, revoke := context.WithCancelCause(ctx)
	defer revoke(nil)
	s.spawn(func() {
		defer revoke(nil)
		_, _ = r.Peek(1)
	})
	s.spawn(func() { s.watchAssistantMembership(ctx, member, revoke) })

	status := 0
	items := stream.Items
	for status == 0 {
		select {
		case <-ctx.Done():
			status = 1
		case <-stream.Started:
			status = 1
		case <-stream.Updates:
			if sendStatus() != nil {
				status = 1
			}
		case it, ok := <-items:
			if !ok {
				status = 1
			} else if item(it) != nil {
				status = 1
			}
		}
	}
	if errors.Is(context.Cause(ctx), errAssistantMemberCheck) {
		ch.exit(protocol.AttachExitMemberCheckFailed)
		return
	}
	if errors.Is(context.Cause(ctx), errAttachMembershipRevoked) {
		ch.exit(protocol.AttachExitMembershipRevoked)
		return
	}
	// A reset ends the stream like any session end; tell the viewer which.
	if generation, err := svc.Generation(context.WithoutCancel(ctx), member); err == nil && generation != stream.Generation {
		_ = write(protocol.ACPFrame{Reset: true, Epoch: assistant.Epoch(generation, 0)})
	}
	ch.exit(0)
}

var errAssistantMemberCheck = errors.New("sshd: member check failed")

func (s *Server) watchAssistantMembership(ctx context.Context, member domain.MemberID, revoke context.CancelCauseFunc) {
	interval := s.cfg.revalidateInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.checkMember(ctx, member); err != nil {
				if errors.Is(err, errMemberRemoved) || errors.Is(err, errMemberPending) {
					revoke(errAttachMembershipRevoked)
				} else {
					revoke(errAssistantMemberCheck)
				}
				return
			}
		}
	}
}
