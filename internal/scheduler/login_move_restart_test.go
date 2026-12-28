package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRestartRejectsLegacyForeignLogin(t *testing.T) {
	for _, source := range []string{"row", "mount", "switch"} {
		t.Run(source, func(t *testing.T) {
			e, _, _ := newSubscriptionEnv(t, enhancedClaude)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch source {
			case "row":
				run.AccountMemberID = e.owner.ID
				if err = e.db.UpdateRun(t.Context(), run); err != nil {
					t.Fatal(err)
				}
			case "mount":
				sc.LoginMember = string(e.owner.ID)
			case "switch":
				sc.AccountSwap = &accountSwap{From: e.owner.ID, To: e.member.ID, Container: sc.ContainerID, Continuation: "continue"}
			}
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			s2 := restartOn(t, e.testEnv)
			e.waitStoreStatus(t, run.ID, domain.RunInterrupted)
			if s2.acp.session(run.ID) != nil || e.containerCount() != 0 {
				t.Fatal("a legacy sandbox using another member's login was reattached")
			}
		})
	}
}

// A Background session whose agent is working on its continuation when the
// server restarts is not ended by the restart: the turn's end ends it.
func TestRestartLetsAContinuationsTurnFinish(t *testing.T) {
	t.Parallel()
	e, _, _ := newSubscriptionEnv(t, func(cfg *Config) {
		cfg.Harnesses["codex"] = HarnessSpec{HeadlessArgs: []string{"fake-agent", "-p", "{task}"}, ACPArgs: []string{"acp-mock"}}
	})
	writeHomeFiles(t, e.adaHome, ".codex/auth.json")
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptThink, "codex", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitAgentWorking(t, run.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	markContinuationSending(t, e.sched, run.ID, e.member.ID, e.member.ID)
	s2 := restartOn(t, e.testEnv)
	waitFor(t, "the marker cleared", func() bool {
		sc, scErr := s2.readSidecar(run.ID)
		return scErr == nil && sc.AccountSwap == nil
	})
	time.Sleep(300 * time.Millisecond)
	if row, rowErr := e.db.GetRun(t.Context(), run.ID); rowErr != nil || row.Status.Terminal() || !s2.acp.session(run.ID).State().TurnInFlight {
		t.Fatalf("run = %+v, %v; want it live in its turn", row, rowErr)
	}
	if err = s2.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.waitStoreStatus(t, run.ID, domain.RunFailed); !strings.Contains(got.Reason, "cancelled") {
		t.Fatalf("run ended with %q; want the cancelled turn's end", got.Reason)
	}
}

// markContinuationSending records, as a stopped server would have, that the
// run's move from from to to was sending its continuation.
func markContinuationSending(t *testing.T, s *Scheduler, run domain.RunID, from, to domain.MemberID) {
	t.Helper()
	sc, err := s.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	sc.UsageLimit = ""
	sc.AccountSwap = &accountSwap{From: from, To: to, Continuation: "continue", Sending: true, Container: sc.ContainerID}
	if err = s.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
}

// restartOn starts the next server process on e's state and runtime.
func restartOn(t *testing.T, e *testEnv) *Scheduler {
	t.Helper()
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	startScheduler(t, s)
	return s
}
