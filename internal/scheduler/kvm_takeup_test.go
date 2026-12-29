//go:build kvm

package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// TestKVMARestartTakesUpHaltedSessions halts three idle Enhanced sessions in
// real VMs and restarts the server over them. The next server must take each
// up behind its recovery: reattach to its agent and halt its VM again, with
// the session asleep since when it was and nothing noted in it. A wake then
// only runs the guest again, as before the restart, and reattaches to
// nothing; the test logs both wakes of each session. The session taken up
// first is sent a prompt as soon as its VM runs for the take-up, which must
// reach the same agent. No agent may be restarted.
func TestKVMARestartTakesUpHaltedSessions(t *testing.T) {
	e, first, cid := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, time.Hour
	})
	vms := e.cfg.Runtime.(*vm.Runtime)
	runs, cids := []domain.RunID{first.ID}, map[domain.RunID]runtime.ID{first.ID: cid}
	for len(runs) < 3 {
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatalf("launch %d: %v", len(runs)+1, err)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		runs, cids[run.ID] = append(runs, run.ID), runtime.ID(sc.ContainerID)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = vms.Destroy(ctx, runtime.ID(sc.ContainerID))
		})
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	}
	// wake wakes run as a port forward does, and returns how long the wake
	// took with the guest's boot and the agent's process.
	const identity = `cat /proc/sys/kernel/random/boot_id; for p in /proc/[0-9]*; do [ "$(cat "$p/comm" 2>/dev/null)" != acp-mock ] || echo "${p#/proc/}"; done`
	wake := func(s *Scheduler, run domain.RunID) (time.Duration, string) {
		t.Helper()
		start := time.Now()
		release, err := s.HoldRunAwake(t.Context(), run)
		took := time.Since(start)
		if err != nil {
			t.Fatalf("wake %s: %v", run, err)
		}
		defer release()
		code, stdout, stderr, err := vms.Exec(t.Context(), cids[run], []string{"/bin/sh", "-c", identity}, "")
		if err != nil || code != 0 {
			t.Fatalf("read the boot and agent of %s: exit %d, %v: %s", run, code, err, stderr)
		}
		return took, strings.TrimSpace(stdout)
	}
	halt := func(run domain.RunID) time.Time {
		t.Helper()
		e.sleepRun(t, run)
		state := e.sched.Sleep(run)
		if !state.InMemory || !vms.Halted(t.Context(), cids[run]) {
			t.Fatalf("idle session %s is %+v, its VM halted %v; want it asleep and halted in memory", run, state, vms.Halted(t.Context(), cids[run]))
		}
		return *state.AsleepSince
	}
	before, held, since := map[domain.RunID]string{}, map[domain.RunID]time.Duration{}, map[domain.RunID]time.Time{}
	for _, run := range runs {
		halt(run)
		held[run], before[run] = wake(e.sched, run)
		if len(strings.Fields(before[run])) != 2 {
			t.Fatalf("the boot and the one agent of %s read %q", run, before[run])
		}
		since[run] = halt(run)
	}

	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	ready := time.Now()
	// The session asleep latest is taken up first.
	during := runs[len(runs)-1]
	inTakeUp := false
	for deadline := time.Now().Add(5 * time.Second); !inTakeUp && time.Now().Before(deadline); {
		next.mu.Lock()
		done := next.runs[during].asleepHeld
		next.mu.Unlock()
		if done {
			break
		}
		inTakeUp = !vms.Halted(t.Context(), cids[during])
	}
	answered := func(run domain.RunID, text string) {
		t.Helper()
		start := time.Now()
		if _, err := next.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
			t.Fatalf("a prompt to %s %s: %v", run, text, err)
		}
		accepted := time.Since(start)
		items := waitItems(t, next, run, "a turn "+text, turnEnded("end_turn", 2))
		if _, after := wake(next, run); after != before[run] || hasNotice("Agent restarted")(items) {
			t.Fatalf("%s the boot and agent of %s are %q, were %q; agent restarted %v", text, run, after, before[run], hasNotice("Agent restarted")(items))
		}
		t.Logf("a prompt to %s %s was accepted in %s and answered after %s", run, text, accepted.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	}
	answered(during, "during the take-up")
	t.Logf("the prompt to %s was sent with its VM running for the take-up: %v", during, inTakeUp)

	for _, run := range runs[:len(runs)-1] {
		agent := takenUp(t, next, run)
		tookUp := time.Since(ready)
		page, err := next.ACPHistory(run, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		state := next.Sleep(run)
		if agent == nil || !state.InMemory || !state.AsleepSince.Equal(since[run]) || !vms.Halted(t.Context(), cids[run]) ||
			hasNotice("Agent restarted")(page.Items) || hasNotice("Woke from sleep")(page.Items) {
			t.Fatalf("taken up, session %s is %+v (asleep since %s before), its VM halted %v, agent session %v; want it asleep in memory as it was, with nothing noted",
				run, state, since[run], vms.Halted(t.Context(), cids[run]), agent)
		}
		woke, after := wake(next, run)
		if next.acp.session(run) != agent || after != before[run] {
			t.Fatalf("the wake of %s after the take-up reattached to its agent, or found boot and agent %q, were %q", run, after, before[run])
		}
		t.Logf("session %s was taken up within %s of the next server being ready; its wake took %s, and %s before the restart",
			run, tookUp.Round(time.Millisecond), woke.Round(100*time.Microsecond), held[run].Round(100*time.Microsecond))
		answered(run, "after the take-up")
	}
}
