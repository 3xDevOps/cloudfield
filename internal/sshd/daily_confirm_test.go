package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// confirmsOnly is an assistant service that records the decisions it gets.
type confirmsOnly struct {
	AssistantService
	calls chan string
}

func (a confirmsOnly) Confirm(_ context.Context, _ domain.MemberID, id string, approve bool) error {
	if approve {
		a.calls <- "approve " + id
	} else {
		a.calls <- "decline " + id
	}
	return nil
}

// TestDailyCardApprovalNamesTheDigestOfTheCardDrawn: a card with a daily
// payload is approved only with the digest of that payload, which the
// server sent with it; one sent without it is refused naming the version
// that draws the card, and a decline or a card without one needs none.
func TestDailyCardApprovalNamesTheDigestOfTheCardDrawn(t *testing.T) {
	t.Parallel()
	svc := confirmsOnly{calls: make(chan string, 8)}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	ctx := context.Background()
	daily := &protocol.DailyCard{Title: "Commit in session run-1", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"},
		Facts: []protocol.DailyFact{{Name: "head", Label: "Head commit", Value: "abc123"}}}
	now := time.Now()
	for id, c := range map[string]protocol.AssistantConfirmation{
		"card-daily": {ID: "card-daily", Method: "test.daily", Daily: daily},
		"card-plain": {ID: "card-plain", Method: protocol.MethodRunKill},
	} {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: c.Method, Params: "{}",
			Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	confirm := func(p protocol.AssistantConfirmParams) *protocol.Error {
		raw, _ := json.Marshal(p)
		_, perr := e.srv.assistantConfirm(ctx, e.member.ID, raw)
		return perr
	}
	perr := confirm(protocol.AssistantConfirmParams{ConfirmationID: "card-daily", Approve: true})
	if perr == nil || !strings.Contains(perr.Message, "Cloudfield "+version.Version+" or later") {
		t.Fatalf("approving a daily card with no digest = %v, want refused naming the version", perr)
	}
	if perr = confirm(protocol.AssistantConfirmParams{ConfirmationID: "card-daily", Approve: true, DailyDigest: strings.Repeat("0", 64)}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("approving a daily card with another digest = %v, want a conflict", perr)
	}
	select {
	case call := <-svc.calls:
		t.Fatalf("a refused approval reached the service: %s", call)
	default:
	}
	for _, p := range []protocol.AssistantConfirmParams{
		{ConfirmationID: "card-daily", Approve: true, DailyDigest: protocol.DailyDigest(daily)},
		{ConfirmationID: "card-daily"},
		{ConfirmationID: "card-plain", Approve: true},
	} {
		if perr = confirm(p); perr != nil {
			t.Fatalf("%+v = %v", p, perr)
		}
		if call := <-svc.calls; !strings.HasSuffix(call, p.ConfirmationID) {
			t.Fatalf("%+v reached the service as %s", p, call)
		}
	}
}
