package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

const maxNoticeBodyRunes = 500

var sessionEndWait = 5 * time.Second

// Watches creates the watches the assistant keeps on the runs it launches
// and writes to. Satisfied by *watch.Service.
type Watches interface {
	Follow(ctx context.Context, member domain.MemberID, run domain.RunID) (protocol.WatchResult, error)
}

// UseWatches has every run the assistant launches or writes to watched
// for its member. Call it before the first session starts.
func (s *Service) UseWatches(w Watches) { s.watches = w }

var targetWords = map[string]string{
	protocol.WatchTargetRun: "Session", protocol.WatchTargetPR: "Pull request",
}

// Transcribe writes a notice of one of member's assistant watches into
// their conversation and announces it unless quiet. It returns when ctx ends
// even while the member's session is starting or stopping; the write then
// still happens unless ctx ended before it began.
func (s *Service) Transcribe(ctx context.Context, member domain.MemberID, n watch.AssistantNotice) error {
	subject := fmt.Sprintf("%s %q", targetWords[n.TargetKind], n.Title)
	kind, severity, title := events.AssistantNoticeFinished, "info", subject+": "+n.Body
	switch {
	case n.Condition == protocol.WatchNeedsYou && strings.HasPrefix(n.Key, "input:"):
		kind, severity, title = events.AssistantNoticeNeedsInput, "warning", subject+" needs your input"
	case n.Condition == protocol.WatchNeedsYou:
		kind, severity, title = events.AssistantNoticeNeedsAttention, "warning", subject+" needs your attention"
	case n.Condition == protocol.WatchFinished && n.Key == "failed":
		title = subject + " failed"
	case n.Condition == protocol.WatchFinished:
		title = subject + " finished"
	}
	body := n.Body
	if strings.HasPrefix(title, subject+": ") {
		body = ""
	}
	if body != "" {
		body = truncate(body, maxNoticeBodyRunes) + "\n\n"
	}
	body += "[Stop or change this watch](" + strings.TrimPrefix(n.WatchLink, "/") + ")"
	done := make(chan error, 1)
	go func() {
		done <- s.note(ctx, s.member(member), acphost.Notice{Severity: severity, Title: title, Description: body})
	}()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	if n.Quiet {
		return nil
	}
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.cfg.Bus.Publish(pubCtx, events.Event{
		WorkspaceID: cmp.Or(n.WorkspaceID, events.ServerScope), RunID: n.RunID, ActorID: member,
		Payload: events.AssistantNoticePayload{MemberID: member, RunID: n.RunID, SourceRunID: n.SourceRun, WatchID: n.WatchID, Kind: kind, Title: title, Body: n.Body},
	}); err != nil {
		return fmt.Errorf("%w: %w", watch.ErrNotAnnounced, err)
	}
	return nil
}

func truncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return strings.TrimRight(string(runes[:limit]), " ") + "…"
}

// record puts a notice in the member's transcript, unless ctx ended while it
// waited for the member's op lock: in the live session, or else in the item
// log, which no session writes while m.op is held.
func (s *Service) record(ctx context.Context, m *member, n acphost.Notice) error {
	m.op.Lock()
	defer m.op.Unlock()
	return s.recordLocked(ctx, m, n)
}

// recordLocked is record for a caller that holds m.op.
func (s *Service) recordLocked(ctx context.Context, m *member, n acphost.Notice) error {
	_, err := s.appendLocked(ctx, m, acphost.Item{Kind: acphost.KindNotice, Notice: &n},
		func(live *acphost.Session) (int64, error) { return 0, live.Record(n) })
	return err
}

// appendLocked writes it through the live session with write, or else to
// the item log, for a caller that holds m.op. It returns the item's
// sequence number where the write reports one.
func (s *Service) appendLocked(ctx context.Context, m *member, it acphost.Item, write func(*acphost.Session) (int64, error)) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if m.removing {
		return 0, ErrRemoving
	}
	if live := m.live(); live != nil {
		seq, err := write(live.acp)
		if err == nil {
			return seq, nil
		}
		if !errors.Is(err, acphost.ErrClosed) {
			return 0, err
		}
		select {
		case <-live.acp.Done():
		case <-time.After(sessionEndWait):
			return 0, fmt.Errorf("the closing session did not end: %w", err)
		}
	}
	if err := s.ensureLog(ctx, m.id); err != nil {
		return 0, err
	}
	log, err := acphost.OpenLogWithDurability(s.logPath(m.id), s.cfg.DurableHistory)
	if err != nil {
		return 0, err
	}
	appendErr := log.Append(&it)
	if err = errors.Join(appendErr, log.Close()); err != nil {
		return 0, err
	}
	m.mu.Lock()
	m.signalLocked()
	m.mu.Unlock()
	return it.Seq, nil
}

// note is record without waiting for m.op while a session is live: a stopped
// session refuses the notice, which then goes through record.
func (s *Service) note(ctx context.Context, m *member, n acphost.Notice) error {
	if live := m.live(); live != nil {
		if err := live.acp.Record(n); !errors.Is(err, acphost.ErrClosed) {
			return err
		}
	}
	return s.record(ctx, m, n)
}
