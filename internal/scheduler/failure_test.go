package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type failedVM struct{ vmACPRuntime }

const panicLine = "Kernel panic - not syncing: test fault"

func (v failedVM) SandboxFailure(_ context.Context, id runtime.ID, code int) (runtime.Failure, error) {
	if _, err := v.get(id); err != nil || code != 255 {
		return runtime.Failure{}, err
	}
	return runtime.Failure{Reason: "The guest kernel panicked.", Evidence: panicLine, Console: []byte("boot\n" + panicLine)}, nil
}

func TestDeadVMOutranksTheAdapterDisconnect(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) { cfg.Runtime = failedVM{vmACPRuntime{cfg.Runtime.(*acpRuntime)}} })
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	sub := e.subscribe(t)
	rt.byName(string(run.ID)).exitNow(255)
	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if !strings.Contains(row.Reason, "kernel panicked") || strings.Contains(row.Reason, panicLine) {
		t.Fatalf("public reason = %q, want the cause without private console text", row.Reason)
	}
	waitItems(t, e.sched, run.ID, "the kernel evidence in chat", noticed("Sandbox stopped", panicLine))
	for {
		msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload)
		if strings.Contains(msg.Message, panicLine) {
			if !msg.AgentNamed {
				t.Fatal("guest text was published as trusted server text")
			}
			break
		}
	}
	waitFor(t, "VM removal", func() bool { return rt.byName(string(run.ID)) == nil })
	last := e.sched.LastInterruption(run.ID, true)
	log, err := e.sched.RunConsole(run.ID)
	if last == nil || last.Evidence != panicLine || err != nil || !strings.Contains(string(log), panicLine) {
		t.Fatalf("after removal: last interruption %+v, console %q, %v", last, log, err)
	}
}

func TestMissingReplacementDoesNotShowThePreviousVMConsole(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) { cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)} })
	const run = "run-replaced"
	if err := e.sched.recordInterruption(run, runtime.Failure{Reason: "VM stopped", Console: []byte(panicLine)}); err != nil {
		t.Fatal(err)
	}
	e.sched.sandboxExit(t.Context(), &supervised{workspaceID: e.ws.ID, runID: run, containerID: "gone"}, -1)
	if last := e.sched.LastInterruption(run, true); last == nil || !strings.Contains(last.Reason, "disappeared") || last.ConsoleUntil != "" {
		t.Fatalf("last interruption after the replacement went missing: %+v", last)
	}
}

func TestViewerWaitingForReconnectSeesTheSandboxExit(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "first reply", turnEnded("end_turn", 1))
	if err := e.sched.acp.stopAdapter(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	stream, err := e.sched.ACPSubscribe(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Cancel()
	e.sched.sandboxExit(t.Context(), &supervised{workspaceID: e.ws.ID, runID: run.ID, containerID: "gone", acp: true}, -1)
	select {
	case <-stream.Started:
	case <-time.After(time.Second):
		t.Fatal("viewer still waiting for an agent that cannot return")
	}
	next, err := e.sched.ACPSubscribe(run.ID, stream.Seq)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Cancel()
	if !noticed("Sandbox stopped", "disappeared")(next.Replay) {
		t.Fatalf("new items after the disconnect: %+v", next.Replay)
	}
}

func TestRecoveryNoticeDoesNotRefuseAPendingPrompt(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	d := e.sched.acp
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "first reply", turnEnded("end_turn", 1))
	if err := d.stopAdapter(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	e.sched.recovering.Store(true)
	defer e.sched.recovering.Store(false)
	result := make(chan error, 1)
	go func() {
		_, err := d.live(t.Context(), run)
		result <- err
	}()
	var first *waiter
	waitFor(t, "the sender waiting for recovery", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		first = d.waiters[run]
		return first != nil
	})
	d.switchNotice(run, "warning", "Agent restarted", "Restoring the conversation.")
	waitFor(t, "the sender still waiting after the notice", func() bool {
		select {
		case err := <-result:
			t.Fatalf("a notice settled a prompt before the agent was ready: %v", err)
		default:
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.waiters[run] != nil && d.waiters[run] != first
	})
	d.connect(t.Context(), entry, openRestore)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("sender refused after the session opened: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("sender kept waiting after the session opened")
	}
}

func TestAdapterExitDuringInitializeKeepsTheExitCode(t *testing.T) {
	t.Parallel()
	for _, code := range []int32{0, 42} {
		want := fmt.Sprintf("The agent exited with code %d.", code)
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			e, rt := newACPEnv(t)
			rt.fixture.OnInitialize = func() {
				exec := rt.all()[0]
				exec.exitCode.Store(code)
				_ = exec.agentOut.Close()
				_ = exec.agentIn.Close()
			}
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "failure during initialize", noticed("Enhanced agent failed", want))
			if got := e.sched.LastInterruption(run.ID, true); got == nil || got.Reason != want {
				t.Fatalf("lost exit before initialize: %+v, want %q", got, want)
			}
		})
	}
}

type failedDocker struct{ *fakeRuntime }

func (failedDocker) SandboxFailure(context.Context, runtime.ID, int) (runtime.Failure, error) {
	return runtime.Failure{Reason: "Docker reported exit code 137. The cause is unknown.", CodeOnly: true}, nil
}

func TestDockerBackgroundExitPreservesCommandOutput(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Runtime = failedDocker{c.Runtime.(*fakeRuntime)} })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "build", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	c := e.rt.byName(string(run.ID))
	c.output("linker failed\r\n")
	c.exitNow(137)
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if got.Reason != "agent exited 137: linker failed" {
		t.Fatalf("failed background command: %q", got.Reason)
	}
}
