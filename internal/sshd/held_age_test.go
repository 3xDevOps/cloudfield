package sshd

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAHeldSessionsRowIsAsOldAsItsFirstHold: a session whose start is
// held for its owner twice reads on Needs you as waiting since the first
// hold.
func TestAHeldSessionsRowIsAsOldAsItsFirstHold(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	refusal := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.Machine}).Error()
	hold := func() *domain.Run {
		t.Helper()
		if _, err := e.db.HoldRunForOwner(ctx, e.run.ID, domain.RunNeedsAttention, refusal, domain.ActivityNeedsYou, nil, nil, string(reason.Machine)); err != nil {
			t.Fatal(err)
		}
		row, err := e.db.GetRun(ctx, e.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	first := hold()
	again := hold()
	if !again.StatusChangedAt.After(*first.StatusChangedAt) {
		t.Fatalf("the second hold left the status time at %s", again.StatusChangedAt)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	var listed protocol.AttentionListResult
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	want := since(first.HeldForOwnerAt)
	for _, item := range listed.Items {
		if item.RunID != string(e.run.ID) {
			continue
		}
		if item.StatusChangedAt != since(again.StatusChangedAt) {
			t.Errorf("the second refusal must be distinguishable from the first: %+v", item)
		}
		if item.Since != want {
			t.Errorf("the %s row waits since %s, want the first hold, %s", item.Kind, item.Since, want)
		}
		return
	}
	t.Fatalf("no row for the held session in %+v", listed.Items)
}
