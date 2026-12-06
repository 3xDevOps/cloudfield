package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const laterRule = "Never push to main."

// openDelivery is run's newest delivery once an open after launch
// recorded it on channel.
func openDelivery(t *testing.T, e *testEnv, run domain.RunID, launch int64, channel string) *store.KnowledgeDelivery {
	t.Helper()
	var d *store.KnowledgeDelivery
	waitFor(t, "the open's delivery", func() bool {
		d = latestDelivery(t, e, run)
		return d.ID != launch && d.Event == store.KnowledgeOpen && d.Channel == channel
	})
	return d
}

// A Standard agent whose process survives a server restart keeps the
// system prompt of its launch, so the restart records the pack resolved
// then as not reaching the agent, and owes it a notice of the change.
func TestKnowledgeASurvivingStandardAgentIsNotReached(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	c, bin := withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	launch := latestDelivery(t, e, run.ID)
	addRule(t, e, h.Service)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	s2.UseCoordination(c, bin)
	startScheduler(t, s2)
	d := openDelivery(t, e, run.ID, launch.ID, channelSystemPrompt)
	if !d.Unreached || d.InlineBody != "" || !strings.Contains(d.Body, laterRule) || d.Notice != store.KnowledgeNoticeOwed || d.Member != e.member.ID {
		t.Fatalf("restart's delivery %+v; want the pack resolved then, not reached, with a notice owed", d)
	}
}

// A switch to Standard starts the agent's terminal with the pack resolved
// for its owner then, given once the terminal started. With the switch
// off it gets the team memory brief and records nothing.
func TestKnowledgeASwitchToStandardGivesThePack(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "switch on", false: "switch off"}[on], func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seedKnowledge(t, e.testEnv, h.Service, true)
			run := e.launch(t, "say pong", domain.LaunchACP)
			waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
			launch := latestDelivery(t, e.testEnv, run.ID)
			addRule(t, e.testEnv, h.Service)
			if !on {
				switchOff(t, e.testEnv)
			}
			if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
				t.Fatalf("switch to Standard: %v", err)
			}
			bodies := e.sup.ran()
			if len(bodies) != 1 {
				t.Fatalf("terminal commands %q; want one", bodies)
			}
			if !on {
				if strings.Contains(bodies[0], "<cloudfield-context") || !strings.Contains(bodies[0], "<team-memory") {
					t.Fatalf("terminal command %q; want the brief and no pack", bodies[0])
				}
				if d := latestDelivery(t, e.testEnv, run.ID); d.ID != launch.ID {
					t.Fatalf("latest delivery %+v; want only the launch's %d", d, launch.ID)
				}
				return
			}
			d := openDelivery(t, e.testEnv, run.ID, launch.ID, channelSystemPrompt)
			if d.Unreached || d.File != store.KnowledgeFileWritten || !strings.Contains(d.InlineBody, laterRule) || d.Member != e.member.ID {
				t.Fatalf("switch's delivery %+v; want the pack resolved then, given", d)
			}
			if strings.Contains(bodies[0], "<team-memory") || !strings.Contains(bodies[0], firstLine(d.InlineBody)) {
				t.Fatalf("terminal command %q; want the recorded pack and no brief", bodies[0])
			}
		})
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// A switch to Standard whose terminal does not start leaves the agent
// Enhanced on the pack it had: the switch's pack is not given, and it
// owes the agent a notice when the reopened agent was given no newer pack.
func TestKnowledgeAFailedSwitchToStandardOwesANotice(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	launch := latestDelivery(t, e.testEnv, run.ID)
	addRule(t, e.testEnv, h.Service)
	hold := make(chan struct{})
	e.sup.mu.Lock()
	e.sup.hold, e.sup.faults = hold, []string{"down"}
	e.sup.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
	d := openDelivery(t, e.testEnv, run.ID, launch.ID, channelSystemPrompt)
	// The Enhanced agent the rollback reopens gets no newer pack.
	h.fail.Store(true)
	e.sup.mu.Lock()
	e.sup.hold = nil
	e.sup.mu.Unlock()
	close(hold)
	if err := <-done; err == nil {
		t.Fatal("a switch whose terminal never started succeeded")
	}
	got := latestDelivery(t, e.testEnv, run.ID)
	if got.ID != d.ID || got.File != store.KnowledgeFileFailed || got.Notice != store.KnowledgeNoticeOwed || got.NoticeKey == "" {
		t.Fatalf("after the rollback the newest delivery is %+v; want the switch's %d, not given, with a notice owed", got, d.ID)
	}
}

// A closed Standard VM started from its disk gives the pack resolved once
// for the relaunch in both the command that reopens its conversation and
// the one that starts a new conversation when that fails.
func TestKnowledgeADiskStartResolvesOnce(t *testing.T) {
	h := &hookedMemory{}
	var sr *saveRuntime
	e := newSwitchEnv(t, withHookedMemory(t, h), func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].agentSessionID = "sess-1"
	e.sched.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	launch := latestDelivery(t, e.testEnv, run.ID)
	addRule(t, e.testEnv, h.Service)
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	all := deliveries(t, e.testEnv, run.ID)
	if len(all) != 2 || all[0].ID != launch.ID {
		t.Fatalf("deliveries %+v; want the launch's and one for the relaunch", all)
	}
	d := all[1]
	if d.Event != store.KnowledgeOpen || d.Channel != channelSystemPrompt || d.Unreached || d.File != store.KnowledgeFileWritten || !strings.Contains(d.InlineBody, laterRule) {
		t.Fatalf("relaunch's delivery %+v; want the pack resolved then, given", d)
	}
	command := sr.command(e.cid(t, run.ID))
	next, err := os.ReadFile(filepath.Join(e.coord.root, string(run.ID), coordtransport.NextCommandName))
	if err != nil {
		t.Fatal(err)
	}
	for what, script := range map[string]string{"the resume": command[len(command)-1], "the new conversation": string(next)} {
		if !strings.Contains(script, firstLine(d.InlineBody)) || strings.Contains(script, "<team-memory") {
			t.Fatalf("%s is %q; want the relaunch's pack", what, script)
		}
	}
}

// A Standard session moved to another account starts its agent there with
// the pack resolved for its owner then.
func TestKnowledgeAStandardMoveGivesThePack(t *testing.T) {
	h := &hookedMemory{}
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	withCoordination(t, e.testEnv)
	e.share(t)
	seedKnowledge(t, e.testEnv, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	launch := latestDelivery(t, e.testEnv, run.ID)
	addRule(t, e.testEnv, h.Service)
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	spec := e.assertMovedToOwner(t, run.ID, notes)
	d := openDelivery(t, e.testEnv, run.ID, launch.ID, channelSystemPrompt)
	waitFor(t, "the move's pack given", func() bool { return latestDelivery(t, e.testEnv, run.ID).File == store.KnowledgeFileWritten })
	if d.Unreached || !strings.Contains(d.InlineBody, laterRule) || d.Member != e.member.ID {
		t.Fatalf("move's delivery %+v; want the pack resolved then", d)
	}
	if prompt := argAfter(spec.Command, "--append-system-prompt", ""); !strings.HasSuffix(prompt, d.InlineBody) || strings.Contains(prompt, "<team-memory") {
		t.Fatalf("moved agent's system prompt %q; want the move's pack", prompt)
	}
}

// A Standard open never waits for a handoff that holds the session's
// ownership, though it holds the session's lifecycle: a switch to Standard
// starts the terminal with the card alone, and a relaunch leaves the
// instructions file as it was. Each gives the pack, resolved for the owner
// then, once the hold is let go.
func TestKnowledgeAStandardOpenTriesTheHoldOnce(t *testing.T) {
	t.Run("switch to Standard", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		launch := latestDelivery(t, e.testEnv, run.ID)
		release, err := e.sched.tryHoldOwnership(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
		select {
		case err = <-done:
		case <-time.After(waitTimeout):
			t.Fatal("the switch waited for the ownership a handoff holds")
		}
		if err != nil {
			t.Fatalf("switch to Standard: %v", err)
		}
		bodies := e.sup.ran()
		if len(bodies) != 1 || !strings.Contains(bodies[0], "You are Cloudfield session") || strings.Contains(bodies[0], "<cloudfield-context") || strings.Contains(bodies[0], "<team-memory") {
			t.Fatalf("terminal command %q; want the card alone", bodies)
		}
		if d := latestDelivery(t, e.testEnv, run.ID); d.ID != launch.ID {
			t.Fatalf("delivery %+v recorded while the hold was taken", d)
		}
		release()
		if d := openDelivery(t, e.testEnv, run.ID, launch.ID, channelSystemPrompt); !d.Unreached {
			t.Fatalf("delivery after the hold %+v; want the pack, not reaching the started agent", d)
		}
	})
	t.Run("frozen relaunch", func(t *testing.T) {
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
			cfg.RunContainerTTL = time.Hour
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		profile, _ := harness.Lookup("copilot")
		launch := latestDelivery(t, e, run.ID)
		if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
		addRule(t, e, h.Service)
		release, err := e.sched.tryHoldOwnership(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Relaunch: %v", err)
		}
		if got := rc.fileBody(run.ID, profile.InstructionsFile); strings.Contains(got, laterRule) {
			t.Fatalf("instructions file %q rewritten while the hold was taken", got)
		}
		if d := latestDelivery(t, e, run.ID); d.ID != launch.ID {
			t.Fatalf("delivery %+v recorded while the hold was taken", d)
		}
		release()
		openDelivery(t, e, run.ID, launch.ID, channelFile)
		var d *store.KnowledgeDelivery
		waitFor(t, "the file written", func() bool { d = latestDelivery(t, e, run.ID); return d.File == store.KnowledgeFileWritten })
		if got := rc.fileBody(run.ID, profile.InstructionsFile); d.Unreached || !strings.Contains(got, d.InlineBody) || !strings.Contains(d.InlineBody, laterRule) {
			t.Fatalf("instructions file %q with delivery %+v; want the pack resolved after the hold", got, d)
		}
	})
}
