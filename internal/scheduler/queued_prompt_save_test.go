package scheduler

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A prompt queued behind a turn when the memory guard saves the working VM
// either reaches the agent once the woken turn ends, or its sender is told
// it was not sent.
func TestAPromptQueuedBehindATurnSurvivesTheMemoryGuardsSave(t *testing.T) {
	t.Parallel()
	const want = "queued behind the turn"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	id := e.runOf(t, cid)
	run := e.waitStoreStatus(t, id, domain.RunRunning)

	var mu sync.Mutex
	var calls []error
	outcome, err := e.sched.Inject(t.Context(), id, e.member.ID, domain.AgentPrompt{Text: want}, false, func(err error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, err)
	})
	before := e.sched.acp.session(id)
	if err != nil || outcome != acphost.OutcomeQueued || before == nil || before.State().Queued != 1 {
		t.Fatalf("Inject behind the running turn = %q, %v; want it queued", outcome, err)
	}

	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) || e.memorySaved(id) != 3<<30 {
		t.Fatal("the guard did not save the working VM")
	}
	queuedAtSave := before.State().Queued

	mr.setAvailable(2*memoryFloor(32<<30) + 3<<30)
	e.guard(t)
	if e.asleep(id) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	woken := e.sched.acp.session(id)
	if woken == nil || !woken.State().TurnInFlight {
		t.Fatal("the woken session's turn did not carry on")
	}
	queuedAtWake := woken.State().Queued
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}

	sent := func() int {
		n := 0
		for _, x := range mr.all() {
			for _, p := range x.agent.Prompts() {
				if strings.Contains(string(p), want) {
					n++
				}
			}
		}
		return n
	}
	told := func() []error {
		mu.Lock()
		defer mu.Unlock()
		return append([]error(nil), calls...)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(told()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	page, _ := e.sched.ACPHistory(id, 0, 0)
	said, notices := 0, 0
	for _, it := range page.Items {
		switch {
		case it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, want):
			said++
		case it.Kind == acphost.KindNotice && strings.HasPrefix(it.Notice.Title, "Message not delivered"):
			notices++
		}
	}
	got := fmt.Sprintf("queued at the save's end %d, after the wake %d; the agent got it %d times, the history shows it %d times; delivered callback %v; %d not-delivered notices",
		queuedAtSave, queuedAtWake, sent(), said, told(), notices)
	switch taken := told(); {
	case sent() == 1 && said == 1 && len(taken) == 1 && taken[0] == nil:
	case sent() == 0 && len(taken) == 1 && taken[0] != nil:
	default:
		t.Fatalf("the prompt queued behind the turn was neither delivered once nor reported unsent: %s", got)
	}
}
