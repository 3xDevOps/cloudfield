package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	acp "github.com/coder/acp-go-sdk"
)

// hangingStart is a runtime whose container start never ends on its own.
type hangingStart struct{ runtime.Runtime }

func (hangingStart) Start(ctx context.Context, _ runtime.ID) error {
	<-ctx.Done()
	return ctx.Err()
}

// A Standard launch whose agent never starts lets go of the session's
// ownership by launchHoldTimeout, failing the launch, and a handoff after
// it takes the session.
func TestKnowledgeALaunchsHoldEndsWithinItsBound(t *testing.T) {
	bound := launchHoldTimeout
	launchHoldTimeout = 500 * time.Millisecond
	t.Cleanup(func() { launchHoldTimeout = bound })
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
		cfg.Runtime = hangingStart{cfg.Runtime}
	})
	withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	to := grace(t, e)
	var run domain.RunID
	e.git.createHook = func(r domain.RunID) { run = r }
	launched := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
		launched <- err
	}()
	select {
	case err := <-launched:
		if err == nil || !strings.Contains(err.Error(), "start container: context deadline exceeded") {
			t.Fatalf("launch = %v; want it failed past its hold's bound", err)
		}
	case <-time.After(launchHoldTimeout + 10*time.Second):
		t.Fatal("the launch held the session's ownership past its bound")
	}
	if took := time.Since(start); took > launchHoldTimeout+5*time.Second {
		t.Fatalf("the launch took %s, past its hold's bound %s", took, launchHoldTimeout)
	}
	release, ok := e.sched.TryHoldOwnership(run)
	if !ok {
		t.Fatal("the failed launch kept the session's ownership")
	}
	defer release()
	if err := e.db.TransferRun(t.Context(), run, to.ID); err != nil {
		t.Fatalf("the handoff after the launch: %v", err)
	}
}

// systemPrompts are the system prompts of every conversation the agents
// on rt were asked to open, in order.
func systemPrompts(t *testing.T, rt *acpRuntime) []string {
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
					Meta map[string]any `json:"_meta"`
				} `json:"params"`
			}
			if err := json.Unmarshal(line, &request); err != nil {
				t.Fatalf("decode ACP request: %v", err)
			}
			if request.Method == acp.AgentMethodSessionNew {
				system, _ := request.Params.Meta["systemPrompt"].(map[string]any)
				text, _ := system["append"].(string)
				got = append(got, text)
			}
		}
	}
	return got
}

// freshEnv is an Enhanced Claude Code session in a workspace whose switch
// gives the pack, which has had its first turn, and a member to hand it to.
type freshEnv struct {
	*testEnv
	rt    *acpRuntime
	coord *fakeCoordinator
	bin   string
	seed  packSeed
	run   *domain.Run
	to    *domain.Member
}

func newFreshEnv(t *testing.T, opts ...func(*Config)) *freshEnv {
	t.Helper()
	h := &hookedMemory{}
	e, rt := newACPEnv(t, append(opts, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))...)
	c, bin := withCoordination(t, e)
	f := &freshEnv{testEnv: e, rt: rt, coord: c, bin: bin, seed: seedKnowledge(t, e, h.Service, true), to: grace(t, e)}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	f.run = run
	waitItems(t, e.sched, f.run.ID, "the task's turn", turnEnded("end_turn", 1))
	return f
}

// forget drops the session's recorded conversation, as a server stopped
// during the launch's open leaves it: its next open still owes the launch.
func (e *freshEnv) forget(t *testing.T, s *Scheduler) {
	t.Helper()
	if err := e.db.SetRunAgentSession(t.Context(), e.run.ID, ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	entry := s.runs[e.run.ID]
	s.mu.Unlock()
	s.acp.record(entry, func() { entry.agentSessionID = "" })
}

// handedOver hands the session to e.to while ownership is held, lets go,
// and checks that exactly one conversation opens after that, with the new
// owner's pack.
func (e *freshEnv) handedOver(t *testing.T, release func(), before int) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if got := systemPrompts(t, e.rt); len(got) != before {
		t.Fatalf("%d conversations opened while ownership was held; want none", len(got)-before)
	}
	if err := e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
		t.Fatal(err)
	}
	release()
	waitFor(t, "the conversation after the hold", func() bool { return len(systemPrompts(t, e.rt)) > before })
	time.Sleep(time.Second)
	got := systemPrompts(t, e.rt)
	d := latestDelivery(t, e.testEnv, e.run.ID)
	if len(got) != before+1 || !strings.HasSuffix(got[before], "\n\n"+d.Body) || strings.Contains(got[before], e.seed.ruleText) || strings.Contains(d.Body, e.seed.ruleText) {
		t.Fatalf("%d conversations after the hold, the first with %q; want one, with the new owner's pack %q", len(got)-before, got[min(before, len(got)-1)], d.Body)
	}
}

// Every open but a launch's tries the session's ownership once: one that
// finds it held returns at once, opens nothing, and the session gets its
// first conversation once the hold is let go, with the owner it has then.
func TestKnowledgeAnOpenThatFindsOwnershipHeldOpensOnceAfterIt(t *testing.T) {
	t.Run("relaunch", func(t *testing.T) {
		e := newFreshEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
		if err := e.sched.CloseRun(t.Context(), e.run.ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
		e.forget(t, e.sched)
		before := len(systemPrompts(t, e.rt))
		release, _ := e.sched.TryHoldOwnership(e.run.ID)
		start := time.Now()
		if _, err := e.sched.Relaunch(t.Context(), e.run.ID, e.member.ID); err != nil {
			t.Fatalf("Relaunch: %v", err)
		}
		// A relaunch's own steps take about a second here; one whose open
		// waited would not return until the hold is let go below.
		if took := time.Since(start); took > 5*time.Second {
			t.Fatalf("the relaunch took %s with ownership held", took)
		}
		e.handedOver(t, release, before)
	})
	t.Run("wake", func(t *testing.T) {
		e := newFreshEnv(t)
		e.forget(t, e.sched)
		e.sched.mu.Lock()
		entry := e.sched.runs[e.run.ID]
		e.sched.mu.Unlock()
		before := len(systemPrompts(t, e.rt))
		release, _ := e.sched.TryHoldOwnership(e.run.ID)
		start := time.Now()
		if err := e.sched.acp.openRestored(t.Context(), entry, openRestore); !errors.Is(err, errHandoffInProgress) {
			t.Fatalf("the open a wake reaches = %v; want it refused while ownership is held", err)
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("the open took %s with ownership held", took)
		}
		e.handedOver(t, func() {
			release()
			// The wake's own retry: coord tries a mail wake again.
			if err := e.sched.acp.openRestored(t.Context(), entry, openRestore); err != nil {
				t.Error(err)
			}
		}, before)
	})
	t.Run("recovery", func(t *testing.T) {
		e := newFreshEnv(t)
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		sc, err := e.sched.readSidecar(e.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		sc.AgentSessionID = ""
		if err = e.sched.writeSidecar(sc); err != nil {
			t.Fatal(err)
		}
		if err = e.db.SetRunAgentSession(t.Context(), e.run.ID, ""); err != nil {
			t.Fatal(err)
		}
		before := len(systemPrompts(t, e.rt))
		cfg := e.cfg
		cfg.PTY = newFakePTY()
		cfg.PTY.(*fakePTY).logDir = e.pty.logDir
		s, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		s.UseCoordination(e.coord, e.bin)
		release, _ := s.TryHoldOwnership(e.run.ID)
		startScheduler(t, s)
		select {
		case <-s.RecoveryReady():
		case <-time.After(10 * time.Second):
			t.Fatal("recovery waited on the session's ownership")
		}
		start := time.Now()
		if _, err = s.Inject(t.Context(), e.run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err == nil {
			t.Fatal("a steer reached a session that has no conversation yet")
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("the steer took %s with ownership held", took)
		}
		e.sched = s
		e.handedOver(t, release, before)
	})
}

// A wake that comes while a claimed spare's launch gives it its first
// conversation is refused at once, so it holds no control while the
// launch waits for the session's ownership, and is delivered after it.
func TestKnowledgeAWakeDuringAClaimedSparesOpenIsRefusedAtOnce(t *testing.T) {
	h := &hookedMemory{}
	e, _ := newSpareEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e, h.Service, true)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	release, _ := e.sched.TryHoldOwnership(spare)
	claimed, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil || claimed.ID != spare {
		t.Fatalf("launch = %v, %v; want it to claim spare %s", claimed, err, spare)
	}
	waitFor(t, "the claim's open", func() bool { return e.sched.acp.starting(spare) })
	start := time.Now()
	if err = e.sched.Wake(t.Context(), spare, "you have mail"); !errors.Is(err, errACPBusy) {
		t.Fatalf("a wake during the claim's open = %v; want it refused as busy", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the wake took %s during the claim's open", took)
	}
	release()
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
	waitFor(t, "the claimed session to take a wake", func() bool { return e.sched.Wakeable(spare) })
	if err = e.sched.Wake(t.Context(), spare, "you have mail"); err != nil {
		t.Fatalf("the wake after the open: %v", err)
	}
	waitItems(t, e.sched, spare, "the wake's turn", turnEnded("end_turn", 2))
}
