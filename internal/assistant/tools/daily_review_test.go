package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// reviewCaller answers run.get with run-1, whose reported success awaits
// review, and run.close_check with warnings.
type reviewCaller struct {
	fakeCaller
	mu       sync.Mutex
	warnings []protocol.CloseWarning
	// owner, when set, replaces run-1's owner m1; untitled, when set, is
	// run-1's task, with no title.
	owner, untitled string
}

func (c *reviewCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	_, _ = c.fakeCaller.Call(ctx, method, params)
	switch method {
	case protocol.MethodRunGet:
		c.mu.Lock()
		defer c.mu.Unlock()
		run := protocol.Run{ID: "run-1", Title: "Fix login", Task: "t", MemberID: cmp.Or(c.owner, "m1"), Review: "ready"}
		if c.untitled != "" {
			run.Title, run.Task = "", c.untitled
		}
		b, _ := json.Marshal(map[string]protocol.Run{"run": run})
		return b, nil
	case protocol.MethodRunCloseCheck:
		c.mu.Lock()
		defer c.mu.Unlock()
		b, _ := json.Marshal(protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{{RunID: "run-1", Warnings: c.warnings}}})
		return b, nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

func (c *reviewCaller) set(w ...protocol.CloseWarning) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.warnings = w
}

// reviewCard raises the card of run.review complete of run-1 on caller.
func reviewCard(t *testing.T, caller *reviewCaller) (*Server, protocol.AssistantConfirmation) {
	t.Helper()
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = &c
		return nil
	}}
	raw, _ := json.Marshal(protocol.RunReviewParams{RunID: "run-1", Action: protocol.RunReviewComplete})
	if _, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: raw}); perr != nil || card == nil {
		t.Fatalf("review card = %v, %+v", perr, card)
	}
	return s, *card
}

func messagesFrom(detail string, runs ...string) protocol.CloseWarning {
	return protocol.CloseWarning{Kind: protocol.CloseWarningMessages, Count: len(runs), RunIDs: runs, Detail: detail}
}

// TestDailyReviewCardRefusedWhenCloseWarningsChange: a review-complete card
// runs nothing once the session's close warnings differ from those it
// showed.
func TestDailyReviewCardRefusedWhenCloseWarningsChange(t *testing.T) {
	caller := &reviewCaller{}
	s, card := reviewCard(t, caller)
	if rpcErr := s.Recheck(t.Context(), card); rpcErr != nil {
		t.Fatalf("recheck with the same warnings = %v", rpcErr)
	}
	caller.set(messagesFrom("1 message from Release train is unread or arrived in the last 30 minutes", "run-2"))
	rpcErr := s.Recheck(t.Context(), card)
	if rpcErr == nil || rpcErr.Code != protocol.CodeConflict || !strings.HasPrefix(rpcErr.Message, "Nothing was run: Close warnings changed after the card was made.") {
		t.Fatalf("recheck after a message arrived = %v; want the close warnings named", rpcErr)
	}
}

// TestReviewCardFactIgnoresWhenWarningsWereChecked: the close-warnings fact
// holds what the warnings are, not when they were read, so a card that
// waits refuses only when a warning itself changes.
func TestReviewCardFactIgnoresWhenWarningsWereChecked(t *testing.T) {
	caller := &reviewCaller{}
	pr := func(observed string) protocol.CloseWarning {
		return protocol.CloseWarning{Kind: protocol.CloseWarningPullRequest, URL: "https://example.com/acme/api/pull/12", Number: 12, ObservedAt: observed,
			Detail: "Pull request acme/api#12 was open, not merged, when Cloudfield last checked " + observed}
	}
	caller.set(pr("2026-12-15T10:00:00Z"), messagesFrom("2 messages from Release train are unread or arrived in the last 30 minutes", "run-2"))
	s, card := reviewCard(t, caller)
	caller.set(pr("2026-12-15T10:40:00Z"), messagesFrom("2 messages from Release train are unread or arrived in the last 30 minutes", "run-2"))
	if rpcErr := s.Recheck(t.Context(), card); rpcErr != nil {
		t.Fatalf("recheck after the pull request was checked again = %v", rpcErr)
	}
}

// TestReviewRefusesHandoff: a review-complete card pins the session's
// owner, so once the session is handed to another member it runs nothing.
func TestReviewRefusesHandoff(t *testing.T) {
	caller := &reviewCaller{}
	s, card := reviewCard(t, caller)
	caller.mu.Lock()
	caller.owner = "m2"
	caller.mu.Unlock()
	rpcErr := s.Recheck(t.Context(), card)
	if want := "Nothing was run: Session owner changed after the card was made. It was m1; it is now m2."; rpcErr == nil || rpcErr.Code != protocol.CodeConflict || rpcErr.Message != want {
		t.Fatalf("recheck after a handoff = %v; want %q", rpcErr, want)
	}
}

// TestFollowUpCardNamesAnUntitledSessionByItsTaskFirstLine: a session with
// no title and a task of several lines is named on its card by the task's
// first line, and the card raises.
func TestFollowUpCardNamesAnUntitledSessionByItsTaskFirstLine(t *testing.T) {
	caller := &reviewCaller{untitled: "Fix the login redirect\nthen add a test\nand open a pull request"}
	_, card := reviewCard(t, caller)
	if card.Daily.Target.Label != "Fix the login redirect…" || strings.Contains(card.Daily.Title, "\n") {
		t.Fatalf("card = %+v; want the task's first line as the session's name", card.Daily)
	}
}
