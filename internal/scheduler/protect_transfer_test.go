package scheduler

import (
	"errors"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A message protection cancels while the launch hands it from its hold to
// the opened session is let go once the session has it: nothing waits
// behind the launch's task, and its sender is told once.
func TestAMessageCancelledOnItsWayFromTheLaunchToTheSessionIsNotQueued(t *testing.T) {
	t.Parallel()
	hook := &atomic.Pointer[func(domain.RunID)]{}
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Store = onGetRun{Unscoped: cfg.Store.(storetest.Unscoped), hook: hook}
	})
	launched, open := e.launchOpening(t, rt, acpmock.PromptWait)
	reference, err := e.sched.SaveTerminalImage(t.Context(), e.member.ID, launched.ID, ".png", schedulerPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	mate := addMember(t, e, "Lin", domain.RoleCollaborator)
	m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: launched.ID, ActorID: mate.ID, Kind: store.RoomMessageSteerRequest, Body: "on its way", IdempotencyKey: "on its way"}
	if _, err = e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if ok, waitErr := e.db.MarkRoomMessageWaiting(t.Context(), m.ID, time.Now(), ""); waitErr != nil || !ok {
		t.Fatalf("mark waiting = (%v, %v)", ok, waitErr)
	}
	told := make(chan error, 2)
	outcome, err := e.sched.Inject(t.Context(), launched.ID, mate.ID, domain.AgentPrompt{Text: "on its way", Attachments: []string{reference}, MessageID: m.ID}, false, func(err error) { told <- err })
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("Inject = %q, %v; want it held while the launch opens", outcome, err)
	}
	onTheWay, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	block := func(domain.RunID) {
		if strings.Contains(string(debug.Stack()), ").deliverHeld(") && !once.Swap(true) {
			close(onTheWay)
			<-release
		}
	}
	hook.Store(&block)
	open(nil)
	<-onTheWay
	cancelled, err := e.db.SetRunProtectedAndCancelQueuedSteerRequests(t.Context(), launched.ID, true, e.member.ID, time.Now())
	if err != nil || len(cancelled) != 1 {
		t.Fatalf("protect = %+v, %v; want the message cancelled", cancelled, err)
	}
	e.sched.LetGoMessages(launched.ID, []string{m.ID})
	close(release)
	e.waitAgentWorking(t, launched.ID)
	waitFor(t, "the launch's open to end", func() bool { return !e.sched.acp.starting(launched.ID) })
	if st := e.sched.acp.session(launched.ID).State(); st.Queued != 0 {
		t.Fatalf("%d prompts wait behind the task, want none", st.Queued)
	}
	select {
	case got := <-told:
		if !errors.Is(got, acphost.ErrNotTaken) {
			t.Fatalf("the sender was told %v, want acphost.ErrNotTaken", got)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the sender was not told")
	}
	if n := agentsGot(rt, "on its way"); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}
