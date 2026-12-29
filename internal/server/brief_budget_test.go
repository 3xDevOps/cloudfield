package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The brief a server with assistant-wake serves counts a member's used-up
// daily limit of turns their Assistant starts on its own.
func TestBriefCountsAUsedUpWakeBudget(t *testing.T) {
	ctx := t.Context()
	s, err := New(ctx, Config{DataDir: t.TempDir(), Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36", AssistantWake: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = s.db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	atLimit := func() int {
		t.Helper()
		b, berr := s.assistant.Brief(ctx, ada.ID, time.Now())
		if berr != nil {
			t.Fatal(berr)
		}
		return b.AtLimit
	}
	limit := store.DefaultBudgetLimits.Wakes
	for i := range limit - 1 {
		if _, _, err = s.db.ChargeBudget(ctx, store.BudgetCharge{Member: ada.ID, Kind: store.BudgetWake, Ref: fmt.Sprintf("wb-%d", i), At: time.Now()}, limit); err != nil {
			t.Fatal(err)
		}
	}
	if n := atLimit(); n != 0 {
		t.Fatalf("at_limit with one turn left = %d; want 0", n)
	}
	if _, _, err = s.db.ChargeBudget(ctx, store.BudgetCharge{Member: ada.ID, Kind: store.BudgetWake, Ref: "wb-last", At: time.Now()}, limit); err != nil {
		t.Fatal(err)
	}
	if n := atLimit(); n != 1 {
		t.Fatalf("at_limit with the daily limit used up = %d; want 1", n)
	}
}
