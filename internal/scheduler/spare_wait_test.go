package scheduler

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// waitingLaunch records a launch that waits for room.
func (e *testEnv) waitingLaunch(t *testing.T) *domain.LaunchIntent {
	t.Helper()
	waiting, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: "run.launch", Params: []byte("{}"), Refusal: "no room",
	}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	return waiting
}

// A launch that waits for room is ahead of any spare: none is made while
// one waits.
func TestNoSpareIsMadeWhileALaunchWaitsForRoom(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	waiting := e.waitingLaunch(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitNoSpares(t)
	e.sched.mu.Lock()
	sessions := len(e.sched.runs)
	e.sched.mu.Unlock()
	if sessions != 1 {
		t.Fatalf("%d sessions run while a launch waits for room, want the launched one alone", sessions)
	}
	if err := e.db.EndLaunchIntent(t.Context(), waiting.ID, domain.IntentCancelled, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitSpare(t)
}

// A launch that asks to wait behind the launches already waiting still
// claims its member's spare: the claim takes no room from them.
func TestALaunchThatWouldWaitClaimsItsSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	e.waitingLaunch(t)
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{Queue: true}); claimed.ID != spare {
		t.Fatalf("the launch made %s, want the spare %s", claimed.ID, spare)
	}
}
