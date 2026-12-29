package scheduler

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// An agent that never answered, its task's first prompt included, gets an
// open's pack with its next message: a run launched with a task whose
// first prompt was refused for want of a sign-in, restarted for it, sends
// the account it then moves to the continuation with the pack.
func TestKnowledgeAMoveBeforeAnyAnswerCarriesThePack(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	e.rt.fixture.RefuseNext = new(atomic.Int32)
	e.rt.fixture.RefuseNext.Store(1)
	run := e.launch(t, "say pong", domain.LaunchACP)
	entry := e.entry(run.ID)
	waitItems(t, e.sched, run.ID, "the sign-in restart", noticeTitled("Sign-in refused"))
	waitFor(t, "the restarted agent's pack", func() bool {
		d := latestDelivery(t, e.testEnv, run.ID)
		return d.Event == store.KnowledgeOpen && e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID)
	})
	swap := &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: "go on"}
	e.sched.mu.Lock()
	entry.accountSwap = swap
	e.sched.mu.Unlock()
	if err := e.sched.acp.openRestored(t.Context(), entry, openContinue); err != nil {
		t.Fatal(err)
	}
	execs := e.rt.all()
	agent := execs[len(execs)-1]
	before := len(agent.wire.prompts(t))
	e.sched.acp.sendContinuation(entry, swap)
	var got []string
	waitFor(t, "the continuation", func() bool {
		prompts := agent.wire.prompts(t)
		if len(prompts) == before {
			return false
		}
		got = textOf(prompts[before])
		return true
	})
	d := latestDelivery(t, e.testEnv, run.ID)
	if d.Event != store.KnowledgeOpen || len(got) != 2 || got[0] != "go on" || !strings.HasSuffix(got[1], "\n\n"+d.InlineBody) {
		t.Fatalf("continuation %q, delivery %+v; want it, then the instructions with the open's pack", got, d)
	}
	waitFor(t, "the open's pack given", func() bool { return firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageGiven, "") })
}

// A restart whose agent cannot restore the conversation of a run
// launched with a task starts an empty one, which the next message gives
// the open's pack.
func TestKnowledgeARestartIntoAnEmptyConversationCarriesThePack(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.rt.dropAdapters(t)
	e.rt.mu.Lock()
	e.rt.fixture.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{}}`)
	e.rt.mu.Unlock()
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.UseCoordination(e.coord, e.bin)
	startScheduler(t, s)
	waitFor(t, "the new conversation", func() bool { return s.acp.session(run.ID) != nil && !s.acp.starting(run.ID) })
	d := latestDelivery(t, e.testEnv, run.ID)
	if d.Event != store.KnowledgeOpen || d.FirstMessage != store.KnowledgeFirstMessageWaiting {
		t.Fatalf("delivery %+v; want the open's pack waiting for the next message", d)
	}
	execs := e.rt.all()
	agent := execs[len(execs)-1]
	e.prompt(t, s, run.ID, "hello")
	var got string
	waitFor(t, "the next message", func() bool {
		prompts := agent.wire.prompts(t)
		if len(prompts) == 0 {
			return false
		}
		got = strings.Join(textOf(prompts[0]), "")
		return true
	})
	if !strings.HasSuffix(got, "\n\n"+d.InlineBody) {
		t.Fatalf("next message %q; want the open's pack", got)
	}
	waitFor(t, "the open's pack given", func() bool { return firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageGiven, "") })
}
