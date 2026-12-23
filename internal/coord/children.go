package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ChildService is the optional child-run authority behind the run socket.
// It owns the child methods and the parent-child relation; the transport
// binds identity.
type ChildService interface {
	Capabilities(ctx context.Context, run domain.RunID) ([]string, error)
	HandleAgent(ctx context.Context, run domain.RunID, method string, params json.RawMessage) (any, error)
	// Related reports whether two runs are parent and child.
	Related(ctx context.Context, a, b domain.RunID) (bool, error)
	// Lineage is the run's parent and started children.
	Lineage(ctx context.Context, run domain.RunID) ([]domain.RunID, error)
	ReportRecipient(ctx context.Context, run domain.RunID) (domain.RunID, error)
	ValidateReport(ctx context.Context, run domain.RunID, outcome store.CoordOutcome) error
	NeedsInput(ctx context.Context, run domain.RunID, question string)
	// Unfinished counts run's attached subsessions that still owe it a
	// report.
	Unfinished(ctx context.Context, run domain.RunID) (int, error)
}

func (s *Service) handleChild(ctx context.Context, run domain.RunID, method string, params json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Disabled {
		return nil, unavailable(method)
	}
	if s.cfg.Children == nil {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	if !s.enterRun(run) {
		return nil, runClosing(method)
	}
	defer s.leaveRun(run)
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if rpcErr := s.ownerReaches(ctx, method, self); rpcErr != nil {
		return nil, rpcErr
	}
	if method == protocol.MethodChildStart {
		lock := s.reportLock(run)
		lock.Lock()
		defer lock.Unlock()
	}
	result, err := s.cfg.Children.HandleAgent(ctx, run, method, params)
	return result, rpcError(method, err)
}

// Notify appends a server-written message from one run to another, which
// no route authorizes, and wakes the recipient. A retry with the same key
// adds nothing. The children service sends it from a subsession to its
// parent, or from the parent to itself; the subsession's is stored quiet,
// which wakes the parent only while its reported success does not stand
// (Config.SuccessStands).
func (s *Service) Notify(ctx context.Context, from, to domain.RunID, body, correlation, key string) error {
	_, err := s.notifyRun(ctx, from, to, "", body, correlation, key, false, from != to, nil)
	return err
}

// NotifyStored is Notify for a notice the server sends on its own clock: a
// recipient with no sandbox keeps it unread, and none is started for it. A
// recipient that ended is an error: it gets nothing.
func (s *Service) NotifyStored(ctx context.Context, from, to domain.RunID, body, correlation, key string) error {
	reached, err := s.notifyRun(ctx, from, to, "", body, correlation, key, true, from != to, nil)
	if err == nil && !reached {
		err = fmt.Errorf("notify session %s: it has ended", to)
	}
	return err
}

// NotifyRun is Notify reporting whether the message is in the recipient's
// inbox: false for a run that ended, which gets nothing. Each line of body
// is kept. A notice relayed about another run names it as source, and an
// agent reads body only if it reads what source writes.
func (s *Service) NotifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string) (bool, error) {
	return s.notifyRun(ctx, from, to, source, body, correlation, key, false, false, nil)
}

// NotifyWait is NotifyRun from run to itself for the delivery of claim,
// written only while claim stands as claimed (store.RunMessage.Claim).
func (s *Service) NotifyWait(ctx context.Context, claim *store.RunWait, source domain.RunID, body, correlation, key string) (bool, error) {
	return s.notifyRun(ctx, claim.OwnerRunID, claim.OwnerRunID, source, body, correlation, key, false, false, claim)
}

func (s *Service) notifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string, stored, quiet bool, claim *store.RunWait) (bool, error) {
	target, err := s.cfg.Store.GetRun(ctx, to)
	if err != nil {
		return false, fmt.Errorf("notify session %s: %w", to, err)
	}
	if target.Status.Terminal() {
		return false, nil
	}
	msg := &store.RunMessage{
		WorkspaceID: target.WorkspaceID, FromRun: from, ToRun: to, SourceRun: source, Kind: store.RunMessageKindMessage,
		Body: cleanNoticeText(body, protocol.CoordMaxBodyBytes), CorrelationID: correlation, IdempotencyKey: key, Quiet: quiet, Claim: claim,
	}
	created, err := appendRunMessage(ctx, s.cfg.Mail, msg)
	if err != nil {
		return false, fmt.Errorf("notify session %s: %w", to, err)
	}
	if created {
		if stored && s.cfg.Waker != nil && s.cfg.Waker.Sandbox(to).State == protocol.SandboxNone {
			// Counted as woken for, so it starts no sandbox by itself; the
			// agent reads it with the mail that does.
			s.mu.Lock()
			s.markWokenLocked(to, []string{msg.ID})
			s.mu.Unlock()
		}
		s.wakeInbox(to)
	}
	return true, nil
}

// NotifyQuiet writes run a server notice that starts no turn: no prompt,
// idle wake or typed line follows it. Hooks announce it at the agent's next
// tool call, a turn in flight that takes a steer is steered, and an inbox
// read returns it. It returns the message's ID, empty for a run that ended.
// A retry with the same key adds nothing and returns the first message.
func (s *Service) NotifyQuiet(ctx context.Context, run domain.RunID, body, key string) (string, error) {
	target, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", fmt.Errorf("notify session %s: %w", run, err)
	}
	if target.Status.Terminal() {
		return "", nil
	}
	msg := &store.RunMessage{
		WorkspaceID: target.WorkspaceID, FromRun: run, ToRun: run, Kind: store.RunMessageKindMessage,
		Body: cleanNoticeText(body, protocol.CoordMaxBodyBytes), IdempotencyKey: key, Quiet: true,
	}
	created, err := appendRunMessage(ctx, s.cfg.Mail, msg)
	if err != nil {
		return "", fmt.Errorf("notify session %s: %w", run, err)
	}
	if created {
		s.mu.Lock()
		if waiter := s.inboxWaiters[run]; waiter != nil {
			close(waiter.ch)
			delete(s.inboxWaiters, run)
		}
		s.wakeEnhancedLocked(run)
		s.mu.Unlock()
	}
	return msg.ID, nil
}

// cleanNoticeText turns control characters into spaces, keeping a
// server-written message's lines and the spacing within them: a command it
// quotes, such as a path holding two spaces, runs as printed.
func cleanNoticeText(text string, maxBytes int) string {
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return ' '
	}, text)
	return cutText(text, maxBytes)
}

// cutText is the start of text, which is valid UTF-8, that whole characters
// fill up to maxBytes.
func cutText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	for maxBytes > 0 && !utf8.RuneStart(text[maxBytes]) {
		maxBytes--
	}
	return text[:maxBytes]
}

func isChildMethod(method string) bool {
	switch method {
	case protocol.MethodChildOptions, protocol.MethodChildStart, protocol.MethodChildList,
		protocol.MethodChildCancel, protocol.MethodChildFetch, protocol.MethodChildDiscard:
		return true
	}
	return false
}
