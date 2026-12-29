package sshd

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func newNeedingRun(t *testing.T, e *testEnv) *domain.Run {
	t.Helper()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	return run
}

// The scheduler closes a request and moves the row in one step; one that
// lands between the list's read of the row and its read of the requests
// lists nothing for the session, not a needs-you row with no request.
func TestAttentionListReadsARunsNeedsFromOneState(t *testing.T) {
	e := newTestEnv(t, nil)
	run := newNeedingRun(t, e)
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test"}}}
	e.runs.mu.Unlock()
	if got := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{}); got[run.ID].Kind != protocol.AttentionKindPermission {
		t.Fatalf("before the answer: %+v, want the permission", got[run.ID])
	}

	answer := func() {
		e.runs.mu.Lock()
		delete(e.runs.acpPending, run.ID)
		e.runs.mu.Unlock()
		if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
			t.Errorf("UpdateRunStatus: %v", err)
		}
	}
	e.runs.beforeInputs.Store(&answer)
	got := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	if e.runs.beforeInputs.Load() != nil {
		t.Fatal("the list never read the requests")
	}
	if item, listed := got[run.ID]; listed {
		t.Fatalf("listed %+v for a session that went back to work", item)
	}
}

// Between an agent's exit and its final status the row still needs a member
// and nobody can answer: the list holds the session back.
func TestAttentionListHoldsBackAnExitingSession(t *testing.T) {
	e := newTestEnv(t, nil)
	run := newNeedingRun(t, e)
	e.runs.mu.Lock()
	e.runs.exiting = map[domain.RunID]bool{run.ID: true}
	e.runs.mu.Unlock()
	if item, listed := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]; listed {
		t.Fatalf("listed %+v for a session whose agent exited", item)
	}
}
