package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	acp "github.com/coder/acp-go-sdk"
)

// slowStart is a runtime whose container start takes delay, or ends with
// its context.
type slowStart struct {
	runtime.Runtime
	delay time.Duration
}

func (r slowStart) Start(ctx context.Context, id runtime.ID) error {
	select {
	case <-time.After(r.delay):
		return r.Runtime.Start(ctx, id)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// packedTUIEnv is a Standard launch's environment whose switch gives the
// pack.
func packedTUIEnv(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
		if mutate != nil {
			mutate(cfg)
		}
	})
	withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	return e
}

// waitingForOwnership reports whether someone waits for run's ownership
// while another holds it.
func waitingForOwnership(s *Scheduler, run domain.RunID) bool {
	s.ownersMu.Lock()
	defer s.ownersMu.Unlock()
	l := s.owners[run]
	return l != nil && l.refs > 1
}

// A launch waits for the session's ownership at most launchOwnershipWait,
// and fails past it.
func TestKnowledgeALaunchsWaitForOwnershipIsBounded(t *testing.T) {
	wait := launchOwnershipWait
	launchOwnershipWait = 300 * time.Millisecond
	t.Cleanup(func() { launchOwnershipWait = wait })
	e := packedTUIEnv(t, nil)
	e.git.createHook = func(r domain.RunID) {
		release, _ := e.sched.TryHoldOwnership(r)
		t.Cleanup(release)
	}
	launched := make(chan error, 1)
	go func() {
		_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
		launched <- err
	}()
	select {
	case err := <-launched:
		if err == nil || !strings.Contains(err.Error(), "wait for the session's ownership: context deadline exceeded") {
			t.Fatalf("launch = %v; want it failed past its wait for the session's ownership", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the launch waited for the session's ownership past its bound")
	}
}

// A container start slower than the launch's wait for the session's
// ownership does not fail the launch: no timer of the hold's bounds it.
func TestKnowledgeASlowContainerStartKeepsItsLaunch(t *testing.T) {
	wait := launchOwnershipWait
	launchOwnershipWait = 200 * time.Millisecond
	t.Cleanup(func() { launchOwnershipWait = wait })
	e := packedTUIEnv(t, func(cfg *Config) { cfg.Runtime = slowStart{cfg.Runtime, time.Second} })
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI); err != nil {
		t.Fatalf("a launch whose container starts in a second: %v", err)
	}
}

// A launch waits for the session's ownership before it takes the member's
// cache lock or, Enhanced, the session's op lock, so it never waits
// holding another lock.
func TestKnowledgeALaunchWaitsForOwnershipHoldingNoOtherLock(t *testing.T) {
	for _, kind := range []struct {
		name string
		env  func(t *testing.T) *testEnv
		mode domain.LaunchMode
	}{
		{"standard", func(t *testing.T) *testEnv { return packedTUIEnv(t, nil) }, domain.LaunchTUI},
		{"enhanced", func(t *testing.T) *testEnv {
			h := &hookedMemory{}
			e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))
			withCoordination(t, e)
			seedKnowledge(t, e, h.Service, true)
			return e
		}, domain.LaunchACP},
	} {
		t.Run(kind.name, func(t *testing.T) {
			e := kind.env(t)
			runs := make(chan domain.RunID, 1)
			releases := make(chan func(), 1)
			e.git.createHook = func(r domain.RunID) {
				release, _ := e.sched.TryHoldOwnership(r)
				runs <- r
				releases <- release
			}
			launched := make(chan error, 1)
			go func() {
				_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", kind.mode)
				launched <- err
			}()
			run := <-runs
			release := <-releases
			waitFor(t, "the launch's wait for the session's ownership", func() bool { return waitingForOwnership(e.sched, run) })
			unlock, free := e.sched.cfg.Homes.TryLockCaches(e.member.ID)
			if free {
				unlock()
			}
			e.sched.acp.mu.Lock()
			opLocked := e.sched.acp.ops[run] != nil
			e.sched.acp.mu.Unlock()
			release()
			if !free || opLocked {
				t.Fatalf("while the launch waited for the session's ownership, the member's cache lock was free %v and the op lock taken %v; want it holding neither", free, opLocked)
			}
			if err := <-launched; err != nil {
				t.Fatalf("the launch after the hold: %v", err)
			}
		})
	}
}

// A launch whose container fails to start lets go of the session's
// ownership before it removes the container.
func TestKnowledgeAFailedLaunchLetsGoBeforeItsDestroy(t *testing.T) {
	e := packedTUIEnv(t, nil)
	e.rt.startErr = errors.New("the container would not start")
	var run domain.RunID
	e.git.createHook = func(r domain.RunID) { run = r }
	took := make(chan bool, 1)
	e.rt.destroyHook = func(runtime.ID) {
		release, ok := e.sched.TryHoldOwnership(run)
		if ok {
			release()
		}
		select {
		case took <- ok:
		default:
		}
	}
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI); err == nil {
		t.Fatal("a launch whose container would not start did not fail")
	}
	select {
	case ok := <-took:
		if !ok {
			t.Fatal("the failed launch held the session's ownership while it removed its container")
		}
	default:
		t.Fatal("the failed launch removed no container")
	}
}

// A taskless session reopened after a restart lets go of the session's
// ownership before it is published, so a person's message right after
// that is sent, with the pack, rather than refused for a handoff that is
// not happening.
func TestKnowledgeAMessageRightAfterAReopenIsSent(t *testing.T) {
	e := newHandoffEnv(t)
	c, bin := withCoordination(t, e.testEnv)
	e.launch(t)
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
	noted, sent := make(chan struct{}), make(chan struct{})
	var once sync.Once
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	cfg.Bus = gatedBus{Bus: e.cfg.Bus, gate: func(ev events.Event) {
		if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == e.run.ID && strings.HasPrefix(p.Message, "session instructions:") {
			once.Do(func() { close(noted) })
			select {
			case <-sent:
			case <-time.After(10 * time.Second):
			}
		}
	}}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.UseCoordination(c, bin)
	startScheduler(t, s)
	select {
	case <-noted:
	case <-time.After(10 * time.Second):
		t.Fatal("the reopen never published the session")
	}
	_, err = s.Inject(t.Context(), e.run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil)
	close(sent)
	if err != nil {
		t.Fatalf("a message right after the reopen published the session: %v", err)
	}
	reopened := func() []string {
		execs := e.rt.all()
		var got []string
		for _, p := range execs[len(execs)-1].wire.prompts(t) {
			got = append(got, strings.Join(textOf(p), ""))
		}
		return got
	}
	waitFor(t, "the message", func() bool { return len(reopened()) == 1 })
	if got := reopened()[0]; !strings.Contains(got, e.seed.ruleText) {
		t.Fatalf("the message %q; want it to carry the launcher's pack", got)
	}
}

// gatedBus runs gate before it publishes each event.
type gatedBus struct {
	events.Bus
	gate func(events.Event)
}

func (b gatedBus) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	b.gate(e)
	return b.Bus.Publish(ctx, e)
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
	mem   *hookedMemory
	run   *domain.Run
	to    *domain.Member
}

func newFreshEnv(t *testing.T, opts ...func(*Config)) *freshEnv {
	t.Helper()
	h := &hookedMemory{}
	e, rt := newACPEnv(t, append(opts, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))...)
	c, bin := withCoordination(t, e)
	f := &freshEnv{testEnv: e, rt: rt, coord: c, bin: bin, seed: seedKnowledge(t, e, h.Service, true), mem: h, to: grace(t, e)}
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
	e.dropTranscript(t, e.run.ID)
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
	if len(got) != before+1 || !strings.HasSuffix(got[before], "\n\n"+d.InlineBody) || strings.Contains(got[before], e.seed.ruleText) || strings.Contains(d.InlineBody, e.seed.ruleText) {
		t.Fatalf("%d conversations after the hold, the first with %q; want one, with the new owner's pack %q", len(got)-before, got[min(before, len(got)-1)], d.InlineBody)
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
		e.dropTranscript(t, e.run.ID)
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

// A claim takes its session's ownership with a try, under the session's
// lifecycle lock, and never waits for it: a spare whose ownership is held
// is missed and the launch starts cold.
func TestKnowledgeAClaimNeverWaitsForOwnership(t *testing.T) {
	h := &hookedMemory{}
	e, _ := newSpareEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e, h.Service, true)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	release, _ := e.sched.TryHoldOwnership(spare)
	defer release()
	start := time.Now()
	launched, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil || launched.ID == spare {
		t.Fatalf("launch = %v, %v; want a cold launch, not the claim of spare %s", launched, err, spare)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the launch took %s with the spare's ownership held", took)
	}
}
