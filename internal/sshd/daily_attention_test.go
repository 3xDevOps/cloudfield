package sshd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func cardItems(t *testing.T, e *testEnv, member domain.MemberID, params string) []protocol.AttentionItem {
	t.Helper()
	res, perr := e.srv.attentionList(context.Background(), member, json.RawMessage(params))
	if perr != nil {
		t.Fatal(perr)
	}
	var items []protocol.AttentionItem
	for _, it := range res.(protocol.AttentionListResult).Items {
		if it.Kind == protocol.AttentionKindAssistantCard {
			items = append(items, it)
		}
	}
	return items
}

// TestDailyCardIsANeedsYouItemOfItsMemberOnly: a waiting card with a daily
// payload is a Needs you item of its member, from the moment it is stored,
// naming the card to open; another member, a card without the payload and
// a decided card list none.
func TestDailyCardIsANeedsYouItemOfItsMemberOnly(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	_, other := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	daily := &protocol.DailyCard{Title: "Commit in session run-1", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}}
	for _, c := range []struct {
		id, state string
		daily     *protocol.DailyCard
	}{
		{"card-daily", protocol.AssistantCardPending, daily},
		{"card-plain", protocol.AssistantCardPending, nil},
		{"card-declined", protocol.AssistantCardDeclined, daily},
	} {
		raw, err := json.Marshal(protocol.AssistantConfirmation{ID: c.id, Method: "test.daily", Daily: c.daily})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: c.id, MemberID: e.member.ID, Method: "test.daily", Params: "{}",
			Card: string(raw), Origin: "{}", State: c.state, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	items := cardItems(t, e, e.member.ID, `{}`)
	want := protocol.AttentionItem{Kind: protocol.AttentionKindAssistantCard, Title: "Commit in session run-1", Reason: "Fix login",
		Since: now.Format(time.RFC3339), Card: &protocol.AttentionCard{ID: "card-daily", ExpiresAt: now.Add(10 * time.Minute).Format(time.RFC3339)}}
	if len(items) != 1 || items[0].Title != want.Title || items[0].Reason != want.Reason || *items[0].Card != *want.Card {
		t.Fatalf("the member's card items = %+v, want %+v", items, want)
	}
	if items := cardItems(t, e, other.ID, `{}`); len(items) != 0 {
		t.Fatalf("another member lists %+v", items)
	}
}
