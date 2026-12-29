package scheduler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	acp "github.com/coder/acp-go-sdk"
)

// openedPrompts are the system prompts of every conversation the agents
// on rt were asked to open or restore, in order.
func openedPrompts(t *testing.T, rt *acpRuntime) []string {
	t.Helper()
	var got []string
	for _, x := range rt.all() {
		x.wire.mu.Lock()
		lines := bytes.Split(x.wire.data.Bytes(), []byte("\n"))
		x.wire.mu.Unlock()
		for _, line := range lines[:len(lines)-1] {
			var request struct {
				Method string `json:"method"`
				Params struct {
					Meta         map[string]any `json:"_meta"`
					SystemPrompt struct {
						Content []acp.ContentBlock `json:"content"`
					} `json:"systemPrompt"`
				} `json:"params"`
			}
			if err := json.Unmarshal(line, &request); err != nil {
				t.Fatalf("decode ACP request: %v", err)
			}
			switch request.Method {
			case acp.AgentMethodSessionNew, acp.AgentMethodSessionResume, acp.AgentMethodSessionLoad:
				system, _ := request.Params.Meta["systemPrompt"].(map[string]any)
				text, _ := system["append"].(string)
				got = append(got, text+strings.Join(textOf(request.Params.SystemPrompt.Content), ""))
			}
		}
	}
	return got
}

func TestEnhancedLegacyKeeperKeepsItsFirstMessageRoute(t *testing.T) {
	e := newHandoffEnv(t)
	coord, bin := withCoordination(t, e.testEnv)
	e.rt.identifyAs("omp")
	var err error
	e.run, err = e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, e.run.ID)
	entry := e.entry(e.run.ID)
	if err := e.sched.acp.persist(entry, func() {
		record := *entry.agentKeeper
		record.NegotiatesInstructions = false
		entry.agentKeeper = &record
	}); err != nil {
		t.Fatal(err)
	}
	if err := coord.RemoveFile(e.run.ID, acpInstructionsFile); err != nil {
		t.Fatal(err)
	}
	recovered := &freshEnv{testEnv: e.testEnv, coord: coord, bin: bin, run: e.run}
	s := recovered.recover(t)
	waitFor(t, "the adopted conversation", func() bool { return s.acp.session(e.run.ID) != nil && !s.acp.starting(e.run.ID) })
	e.prompt(t, s, e.run.ID, "hello")
	waitFor(t, "the original keeper's first prompt", func() bool { return len(e.prompts(t)) == 1 })
	if got := e.prompts(t)[0]; !strings.Contains(got, "You are Cloudfield session") || !strings.Contains(got, e.seed.ruleText) {
		t.Fatalf("legacy keeper cannot load a native file: %q", got)
	}
}

func TestEnhancedNegotiatedInstructions(t *testing.T) {
	for _, task := range []string{"", "say pong"} {
		t.Run("task="+task, func(t *testing.T) {
			h := &hookedMemory{}
			e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), withHookedMemory(t, h))
			withCoordination(t, e)
			seed := seedKnowledge(t, e, h.Service, true)
			rt.fixture.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"systemPrompt":{},"resume":{}}}}`)
			run := e.launchACP(t, task)
			if task == "" {
				if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			waitItems(t, e.sched, run.ID, "the first turn", turnEnded("end_turn", 1))
			wire := &rt.all()[0].wire
			if got := wire.prompts(t); len(got) != 1 || !slices.Equal(textOf(got[0]), []string{"say pong"}) {
				t.Fatalf("the user prompt carried extra instructions: %+v", got)
			}
			d := latestDelivery(t, e, run.ID)
			if d.Channel != channelSystemPrompt || d.File != store.KnowledgeFileWritten || d.FirstMessage == store.KnowledgeFirstMessageWaiting {
				t.Fatalf("negotiated delivery: %+v", d)
			}
			addRule(t, e, h.Service)
			if err := e.sched.acp.openRestored(t.Context(), e.entry(run.ID), openSwitch); err != nil {
				t.Fatal(err)
			}
			got := openedPrompts(t, rt)
			if len(got) != 2 || !strings.Contains(got[0], seed.ruleText) || !strings.Contains(got[1], "Never push to main.") {
				t.Fatalf("want current instructions on both opens, got %q", got)
			}
		})
	}
}

// recover closes the scheduler and recovers the session in a new one,
// which reattaches to the agent's keeper and adopts its conversation.
func (e *freshEnv) recover(t *testing.T) *Scheduler {
	t.Helper()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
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
	e.sched = s
	return s
}

func (e *testEnv) entry(run domain.RunID) *supervised {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run]
}

// Every open of an Enhanced session records its own delivery for the
// owner the session has. Claude gets it in the system prompt of the
// conversation it restores; a conversation it adopts is sent nothing, so
// the open records the pack as not reaching the agent and owes a notice.
func TestKnowledgeAClaudeOpenRecordsItsPack(t *testing.T) {
	t.Run("restored", func(t *testing.T) {
		e := newFreshEnv(t)
		addRule(t, e.testEnv, e.mem.Service)
		before := len(openedPrompts(t, e.rt))
		if err := e.sched.acp.openRestored(t.Context(), e.entry(e.run.ID), openSwitch); err != nil {
			t.Fatal(err)
		}
		got := openedPrompts(t, e.rt)
		d := latestDelivery(t, e.testEnv, e.run.ID)
		if d.Event != store.KnowledgeOpen || d.Channel != channelSystemPrompt || d.Member != e.member.ID || !strings.Contains(d.InlineBody, "Never push to main.") || d.File != store.KnowledgeFileWritten {
			t.Fatalf("delivery %+v; want the open's pack with the new rule, given in the system prompt", d)
		}
		if len(got) != before+1 || !strings.HasSuffix(got[before], "\n\n"+d.InlineBody) {
			t.Fatalf("%d conversations opened, the last with %q; want one, with the open's pack", len(got)-before, got[len(got)-1])
		}
	})
	t.Run("adopted", func(t *testing.T) {
		e := newFreshEnv(t)
		addRule(t, e.testEnv, e.mem.Service)
		before := len(openedPrompts(t, e.rt))
		s := e.recover(t)
		waitFor(t, "the adopted conversation", func() bool { return s.acp.session(e.run.ID) != nil && !s.acp.starting(e.run.ID) })
		d := latestDelivery(t, e.testEnv, e.run.ID)
		if d.Event != store.KnowledgeOpen || d.InlineBody != "" || len(d.Lines) == 0 || d.Notice != store.KnowledgeNoticeOwed {
			t.Fatalf("delivery %+v; want the open's pack recorded with no inline form and a notice owed", d)
		}
		for _, l := range d.Lines {
			if l.Form == store.KnowledgeFormInline {
				t.Fatalf("delivery lines %+v; want none inline", d.Lines)
			}
		}
		if got := openedPrompts(t, e.rt); len(got) != before {
			t.Fatalf("%d conversations opened; want the agent's adopted", len(got)-before)
		}
	})
}

// Each open that records its pack says so in the session's timeline, the
// change a mounted Context section reads again on: a Claude open once the
// agent's start gave it, another agent's open once it is recorded.
func TestKnowledgeAnOpenNotesItsPackInTheTimeline(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		e := newFreshEnv(t)
		sub := e.subscribe(t)
		if err := e.sched.acp.openRestored(t.Context(), e.entry(e.run.ID), openSwitch); err != nil {
			t.Fatal(err)
		}
		waitNote(t, sub, fmt.Sprintf("context pack v%d recorded at open", latestDelivery(t, e.testEnv, e.run.ID).Seq))
	})
	t.Run("first message", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) })
		sub := e.subscribe(t)
		if err := e.sched.acp.openRestored(t.Context(), e.entry(run.ID), openSwitch); err != nil {
			t.Fatal(err)
		}
		waitNote(t, sub, fmt.Sprintf("context pack v%d recorded at open", latestDelivery(t, e.testEnv, run.ID).Seq))
	})
}

// A Claude pack rides the system prompt of the conversation the agent's
// start opens, so it is given only once that start opened it: a launch or
// an open whose agent fails to start records the pack not given, with the
// error.
func TestKnowledgeAClaudePackIsGivenOnlyOnceItsAgentStarts(t *testing.T) {
	const startErr = "exec: no such file"
	failed := func(t *testing.T, e *testEnv, run domain.RunID, event store.KnowledgeDeliveryEvent) {
		t.Helper()
		if d := latestDelivery(t, e, run); d.Event != event || d.File != store.KnowledgeFileFailed || !strings.Contains(d.FileError, startErr) {
			t.Fatalf("delivery %+v; want the %s's pack not given, with the start's error", d, event)
		}
	}
	t.Run("open", func(t *testing.T) {
		e := newFreshEnv(t)
		e.rt.mu.Lock()
		e.rt.startErr = errors.New(startErr)
		e.rt.mu.Unlock()
		if err := e.sched.acp.openRestored(t.Context(), e.entry(e.run.ID), openSwitch); err == nil {
			t.Fatal("the open succeeded with no agent to start")
		}
		failed(t, e.testEnv, e.run.ID, store.KnowledgeOpen)
	})
	t.Run("launch", func(t *testing.T) {
		h := &hookedMemory{}
		e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), withHookedMemory(t, h))
		withCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		rt.mu.Lock()
		rt.startErr = errors.New(startErr)
		rt.mu.Unlock()
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the failed open", func() bool { return latestDelivery(t, e, run.ID).File != store.KnowledgeFilePending })
		failed(t, e, run.ID, store.KnowledgeLaunch)
	})
}

// Another agent gets an open's pack with its next message while the
// conversation it has, restored or started anew, has answered none. One
// that has answered is sent nothing more, and the open says so.
func TestKnowledgeAFirstMessageOpenRecordsItsPack(t *testing.T) {
	t.Run("before an answer", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) })
		addRule(t, e.testEnv, h.Service)
		if err := e.sched.acp.openRestored(t.Context(), e.entry(run.ID), openSwitch); err != nil {
			t.Fatal(err)
		}
		d := latestDelivery(t, e.testEnv, run.ID)
		if d.Event != store.KnowledgeOpen || d.FirstMessage != store.KnowledgeFirstMessageWaiting || !strings.Contains(d.InlineBody, "Never push to main.") {
			t.Fatalf("delivery %+v; want the open's pack waiting for the first message", d)
		}
		e.prompt(t, e.sched, run.ID, "hello")
		var got string
		waitFor(t, "the first message", func() bool {
			execs := e.rt.all()
			prompts := execs[len(execs)-1].wire.prompts(t)
			if len(prompts) == 0 {
				return false
			}
			got = strings.Join(textOf(prompts[0]), "")
			return true
		})
		if !strings.HasSuffix(got, "\n\n"+d.InlineBody) {
			t.Fatalf("first message %q; want the open's pack", got)
		}
		waitFor(t, "the open's pack given", func() bool { return firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageGiven, "") })
	})
	t.Run("after an answer", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		addRule(t, e.testEnv, h.Service)
		if err := e.sched.acp.openRestored(t.Context(), e.entry(run.ID), openSwitch); err != nil {
			t.Fatal(err)
		}
		d := latestDelivery(t, e.testEnv, run.ID)
		if d.Event != store.KnowledgeOpen || d.InlineBody != "" || d.FirstMessage != "" || d.Notice != store.KnowledgeNoticeOwed {
			t.Fatalf("delivery %+v; want the open's pack recorded with no inline form and a notice owed", d)
		}
		e.prompt(t, e.sched, run.ID, "hello")
		var got string
		waitFor(t, "the next message", func() bool {
			execs := e.rt.all()
			prompts := execs[len(execs)-1].wire.prompts(t)
			if len(prompts) == 0 {
				return false
			}
			got = strings.Join(textOf(prompts[len(prompts)-1]), "")
			return true
		})
		if got != "hello" {
			t.Fatalf("next message %q; want it alone", got)
		}
	})
}

// An open of a conversation the agent had tries the session's ownership
// once: finding it held, it opens at once without the pack and records
// the pack for the owner the session has once the hold is let go.
func TestKnowledgeAnOpenOfAKeptConversationPacksAfterTheHold(t *testing.T) {
	e := newFreshEnv(t)
	before := len(deliveries(t, e.testEnv, e.run.ID))
	release, _ := e.sched.TryHoldOwnership(e.run.ID)
	start := time.Now()
	if err := e.sched.acp.openRestored(t.Context(), e.entry(e.run.ID), openSwitch); err != nil {
		release()
		t.Fatalf("an open with ownership held: %v; want it opened", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the open took %s with ownership held", took)
	}
	prompts := openedPrompts(t, e.rt)
	if got := prompts[len(prompts)-1]; strings.Contains(got, "<cloudfield-context") {
		t.Fatalf("system prompt %q with ownership held; want no pack", got)
	}
	if n := len(deliveries(t, e.testEnv, e.run.ID)); n != before {
		t.Fatalf("%d deliveries recorded with ownership held; want none", n-before)
	}
	if err := e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
		t.Fatal(err)
	}
	release()
	waitFor(t, "the open's pack", func() bool { return len(deliveries(t, e.testEnv, e.run.ID)) == before+1 })
	if d := latestDelivery(t, e.testEnv, e.run.ID); d.Event != store.KnowledgeOpen || d.Member != e.to.ID || d.InlineBody != "" || strings.Contains(d.Body, e.seed.ruleText) {
		t.Fatalf("delivery %+v; want the new owner's pack, recorded as not reaching the agent", d)
	}
}

// A move to another account before a taskless agent's first answer sends
// the continuation with the instructions that carry the pack, in a block
// of its own, and records the pack given. With the switch off the
// continuation goes alone.
func TestKnowledgeAContinuationCarriesAnOwedPack(t *testing.T) {
	for _, on := range []bool{true, false} {
		name := "switch on"
		if !on {
			name = "switch off"
		}
		t.Run(name, func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seedKnowledge(t, e.testEnv, h.Service, on)
			run := e.launch(t, "", domain.LaunchACP)
			waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) })
			entry := e.entry(run.ID)
			swap := &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: "go on"}
			e.sched.mu.Lock()
			entry.accountSwap = swap
			e.sched.mu.Unlock()
			e.sched.acp.sendContinuation(entry, swap)
			var got []string
			waitFor(t, "the continuation", func() bool {
				prompts := e.rt.all()[0].wire.prompts(t)
				if len(prompts) == 0 {
					return false
				}
				got = textOf(prompts[0])
				return true
			})
			if !on {
				if len(got) != 1 || got[0] != "go on" {
					t.Fatalf("continuation %q; want it alone", got)
				}
				return
			}
			d := latestDelivery(t, e.testEnv, run.ID)
			if len(got) != 2 || got[0] != "go on" || !strings.HasPrefix(got[1], "\n\n") || !strings.HasSuffix(got[1], "\n\n"+d.InlineBody) {
				t.Fatalf("continuation %q; want it, then the instructions with the pack in a block of their own", got)
			}
			items := waitItems(t, e.sched, run.ID, "the continuation recorded", func(items []acphost.Item) bool { return len(userMessages(items)) > 0 })
			if recorded := userMessages(items); !slices.Equal(recorded, []string{"go on"}) {
				t.Fatalf("recorded user messages %q; want the continuation alone", recorded)
			}
			waitFor(t, "the pack given", func() bool { return firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageGiven, "") })
		})
	}
}

// The wake of a halted VM keeps the agent's conversation and sends it
// nothing: instructions still owed to its first message carry the pack
// resolved at the wake, and the mail that woke it takes them.
func TestKnowledgeAHaltedWakeArmsThePackResolvedThen(t *testing.T) {
	e, hr, run := haltedWake(t, func(e *testEnv, h *hookedMemory) { addRule(t, e, h.Service) })
	var got string
	waitFor(t, "the wake's message", func() bool {
		execs := hr.all()
		prompts := execs[len(execs)-1].wire.prompts(t)
		if len(prompts) == 0 {
			return false
		}
		got = strings.Join(textOf(prompts[0]), "")
		return true
	})
	waitFor(t, "the wake's pack given", func() bool { return firstMessageIs(t, e, run, store.KnowledgeFirstMessageGiven, "") })
	d := latestDelivery(t, e, run)
	if d.Event != store.KnowledgeOpen || !strings.Contains(d.InlineBody, "Never push to main.") || !strings.HasSuffix(got, "\n\n"+d.InlineBody) {
		t.Fatalf("message %q, delivery %+v; want the wake's pack", got, d)
	}
}

// A pause and resume while the first message, sent with the pack, waits
// for the agent to take it re-arms nothing: the pack goes out once, and
// that message records it given.
func TestKnowledgeAResumeWhileTheFirstMessageIsInFlightSendsThePackOnce(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the pack waiting", func() bool {
		return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
			firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
	})
	launch := latestDelivery(t, e.testEnv, run.ID)
	// The agent takes the message only once the command exits, after the
	// prompt's acceptance grace let the session's ownership go.
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRunPrefix + "sleep 3; exit 0"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first message given", func() bool {
		got, err := e.db.GetKnowledgeDelivery(t.Context(), launch.ID)
		return err == nil && got.FirstMessage == store.KnowledgeFirstMessageGiven
	})
	if d := latestDelivery(t, e.testEnv, run.ID); d.ID != launch.ID {
		t.Fatalf("the newest delivery is %+v; want the launch's, given", d)
	}
	e.prompt(t, e.sched, run.ID, "hello")
	var packs int
	waitFor(t, "the next message", func() bool {
		prompts := e.rt.all()[0].wire.prompts(t)
		if len(prompts) < 2 {
			return false
		}
		packs = 0
		for _, p := range prompts {
			packs += strings.Count(strings.Join(textOf(p), ""), "<cloudfield-context")
		}
		return true
	})
	if packs != 1 {
		t.Fatalf("the agent got the pack %d times; want once", packs)
	}
}

// With the switch on, an open that adopts a conversation whose keeper
// holds the first message in flight records the pack that message took
// as given, and its own pack as not reaching the agent.
func TestKnowledgeAnOpenAdoptingTheFirstMessageInFlightGivesIt(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the pack waiting", func() bool {
		return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
			firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
	})
	launch := latestDelivery(t, e.testEnv, run.ID)
	// The agent answers nothing for 5 seconds, and the instructions after
	// the command never run.
	go func() {
		_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRunPrefix + "sleep 5; exit 0"}, false, nil)
	}()
	waitFor(t, "the first message sent", func() bool { return len(e.rt.all()[0].wire.prompts(t)) == 1 })
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := e.db.GetKnowledgeDelivery(t.Context(), launch.ID); err != nil || got.FirstMessage != store.KnowledgeFirstMessageWaiting {
		t.Fatalf("the launch's pack is %+v, %v before the next server; want it still waiting", got, err)
	}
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
	waitFor(t, "the adopted session", func() bool { return s.acp.session(run.ID) != nil && !s.acp.starting(run.ID) })
	if got, err := e.db.GetKnowledgeDelivery(t.Context(), launch.ID); err != nil || got.FirstMessage != store.KnowledgeFirstMessageGiven {
		t.Fatalf("the launch's pack is %+v, %v; want it given with the prompt in flight", got, err)
	}
	if d := latestDelivery(t, e.testEnv, run.ID); d.Event != store.KnowledgeOpen || d.InlineBody != "" || d.FirstMessage != "" {
		t.Fatalf("the open's delivery is %+v; want it recorded as not reaching the agent", d)
	}
}
