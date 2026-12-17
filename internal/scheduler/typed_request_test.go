package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// asksAtTheRead has the agent of e's session report report the first time
// the server reads that its command runs once armed is set.
func (e *switchEnv) asksAtTheRead(t *testing.T, report agentstatus.Report) *atomic.Bool {
	t.Helper()
	armed := &atomic.Bool{}
	supervisor := e.rt.execHandler
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		code, out, err := supervisor(id, argv)
		if len(argv) == 5 && argv[3] == "aether-state" && agentRuns(out) && armed.CompareAndSwap(true, false) {
			if reportErr := e.sched.ReportAgentState(t.Context(), e.sup.run, report); reportErr != nil {
				t.Errorf("report %+v: %v", report, reportErr)
			}
		}
		return code, out, err
	}
	return armed
}

// The check is made at the last read before the write, so a request the
// agent opens after the message was accepted still holds it back.
func TestNoMessageIsTypedWhileTheAgentReportsARequestInItsTerminal(t *testing.T) {
	t.Parallel()
	t.Run("a message sent while the agent runs", func(t *testing.T) {
		t.Parallel()
		e := newSwitchEnv(t)
		armed := e.asksAtTheRead(t, permissionInput("open"))
		run := e.launchTerminal(t, "omp", true)
		id := e.sending(t, run, "also run the tests")
		armed.Store(true)
		_, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "also run the tests", MessageID: id}, false, nil)
		if !errors.Is(err, errWaitsInTerminal) {
			t.Fatalf("a message as the agent opens a request = %v, want it refused", err)
		}
		if got := e.typed(run); len(got) != 0 {
			t.Fatalf("typed %q into a terminal showing a request", got)
		}
		if m, getErr := e.db.GetRoomMessage(t.Context(), id); getErr != nil || m.AgentDelivery == store.AgentTaken || m.AgentDelivery == store.AgentDelivered {
			t.Fatalf("the refused message is %+v, %v; want it not handed to the agent", m, getErr)
		}
		e.reports(t, run, permissionInput("close"))
		if outcome := e.send(t, run, "also run the tests", nil); outcome != "" || !slices.Equal(e.typed(run), []string{"also run the tests"}) {
			t.Fatalf("once the request closed: outcome %q, typed %q; want the message typed", outcome, e.typed(run))
		}
	})
	t.Run("a message held until the agent runs", func(t *testing.T) {
		t.Parallel()
		e := newSwitchEnv(t)
		armed := e.asksAtTheRead(t, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{
			Operation: "open", SessionID: "session-1", Kind: "question", ID: "question-1",
		}}})
		run := e.launchTerminal(t, "omp", true)
		e.agentExits(t, run, "130")
		var d delivery
		if outcome := e.send(t, run, "held", &d); outcome != acphost.OutcomeQueued {
			t.Fatalf("a message to a session whose agent is not running = %q, want it queued", outcome)
		}
		armed.Store(true)
		if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		waitFor(t, "the held message's sender told", func() bool { _, told := d.got("held"); return told })
		if err, _ := d.got("held"); !errors.Is(err, errWaitsInTerminal) {
			t.Fatalf("the held message ended with %v, want it refused", err)
		}
		if got := e.typed(run); len(got) != 0 {
			t.Fatalf("typed %q into a terminal showing a question", got)
		}
	})
}

// codexAsking launches a Standard Codex session whose app-server reports its
// thread with flags, waits for the session to say so, and returns the run
// and its first bridge.
func codexAsking(t *testing.T, e *testEnv, rt *codexRuntime, flags ...string) (domain.RunID, *acpExec) {
	t.Helper()
	launched, _ := e.launchOn(t, "codex")
	run := launched.ID
	srv, bridge := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active", flags...)
	want := appServerAskingReason
	if len(flags) == 0 {
		want = ""
	}
	waitFor(t, "the reported status", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		r := e.sched.runs[run].agentReport
		return r.Reason == want && (want != "" || r.State == agentstatus.Working)
	})
	return run, bridge
}

// dropBridge ends run's app-server connection for good: its bridge cannot
// start again, and the session says so.
func dropBridge(t *testing.T, e *testEnv, rt *codexRuntime, run domain.RunID, bridge *acpExec) {
	t.Helper()
	rt.mu.Lock()
	rt.startErr = errors.New("no such container")
	rt.mu.Unlock()
	_ = bridge.agentOut.Close()
	waitFor(t, "the lost connection", func() bool {
		r, err := e.db.GetRun(t.Context(), run)
		return err == nil && strings.HasPrefix(r.Reason, appServerFailedReason)
	})
}

func (e *testEnv) typedCount() int {
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	return len(e.pty.injects)
}

// Codex's message is typed when its app-server is not connected. A turn
// Codex reported waiting on an approval or the user's input holds it back
// until Codex reports another status, also after the connection is lost.
func TestNoMessageIsTypedWhileCodexWaitsForAnAnswerInItsTerminal(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"waitingOnApproval", "waitingOnUserInput"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			e, rt, _ := newCodexEnv(t)
			run, bridge := codexAsking(t, e, rt, flag)
			dropBridge(t, e, rt, run, bridge)
			if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, errWaitsInTerminal) {
				t.Fatalf("a message while Codex waits for an answer = %v, want it refused", err)
			}
			if n := e.typedCount(); n != 0 {
				t.Fatalf("typed %d messages into Codex's open request", n)
			}
		})
	}
	t.Run("answered", func(t *testing.T) {
		t.Parallel()
		e, rt, _ := newCodexEnv(t)
		run, bridge := codexAsking(t, e, rt, "waitingOnApproval")
		srv, _ := rt.bridge(t, 1)
		srv.SetStatus("thread-1", "active")
		waitFor(t, "the answered turn", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return e.sched.runs[run].agentReport.State == agentstatus.Working
		})
		dropBridge(t, e, rt, run, bridge)
		if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil {
			t.Fatalf("a message once Codex was answered: %v", err)
		}
		if n := e.typedCount(); n != 1 {
			t.Fatalf("typed %d messages, want the one once Codex was answered", n)
		}
	})
}

// Releasing the sandbox, or the agent exiting, ends the terminal Codex asked
// in: a message to the terminal that follows is not held back by it.
func TestCodexsOpenRequestEndsWithItsTerminal(t *testing.T) {
	t.Parallel()
	asks := func(e *testEnv, run domain.RunID) bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		saved, err := e.sched.readSidecar(run)
		return e.sched.runs[run].asksInTerminal() || err == nil && saved.CodexAsksStartedAt != nil
	}
	t.Run("released", func(t *testing.T) {
		t.Parallel()
		e, rt, _ := newCodexEnv(t, func(cfg *Config) { cfg.RunReleaseAfter = time.Hour })
		run, _ := codexAsking(t, e, rt, "waitingOnUserInput")
		e.unused(run)
		e.releasePasses(t, run)
		e.waitReleased(t, run)
		if asks(e, run) {
			t.Fatal("the released session still counts Codex's request as open")
		}
	})
	t.Run("the agent exited", func(t *testing.T) {
		t.Parallel()
		e, rt, _ := newCodexEnv(t)
		run, _ := codexAsking(t, e, rt, "waitingOnApproval")
		e.rt.mu.Lock()
		e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
			if len(argv) == 5 && argv[3] == "aether-state" {
				return 0, "exited 1\n", nil
			}
			return 0, "", nil
		}
		e.rt.mu.Unlock()
		if err := e.sched.TerminalChanged(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the agent not running", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return strings.HasPrefix(e.sched.runs[run].agentReport.Reason, agentNotRunningReason)
		})
		if asks(e, run) {
			t.Fatal("a terminal whose agent exited still counts Codex's request as open")
		}
	})
}

// While Codex's request counts as open and no connection follows its
// thread, a message dials the app-server again: a connection that finds
// the request answered takes the message.
func TestAMessageWhileCodexAsksConnectsAgain(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, bridge := codexAsking(t, e, rt, "waitingOnApproval")
	dropBridge(t, e, rt, run, bridge)
	srv, _ := rt.bridge(t, 1)
	srv.SetStatus("thread-1", "idle")
	rt.mu.Lock()
	rt.startErr = nil
	rt.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil {
		t.Fatalf("a message once Codex was answered in the terminal: %v", err)
	}
	if starts := srv.Requests("turn/start"); len(starts) != 1 {
		t.Fatalf("turn/start = %s, want the message as one turn", starts)
	}
	if n := e.typedCount(); n != 0 {
		t.Fatalf("typed %d messages, want the message sent through the app-server", n)
	}
}

// A server that restarts while the runtime cannot be read keeps the session
// with Codex's request still open and no connection: a message dials the
// app-server, is refused while the dial fails, and goes to Codex once a
// connection finds the request answered.
func TestAMessageAfterARestartWithoutAConnectionDials(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, bridge := codexAsking(t, e, rt, "waitingOnApproval")
	dropBridge(t, e, rt, run, bridge)
	srv, _ := rt.bridge(t, 1)
	srv.SetStatus("thread-1", "idle")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.rt.setWaitError(errors.New("the runtime is busy"))
	cfg := e.cfg
	pty := newFakePTY()
	pty.logDir = e.pty.logDir
	cfg.PTY = pty
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	waitFor(t, "the kept session", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		entry := s2.runs[run]
		return entry != nil && entry.codexAsks
	})
	e.rt.setWaitError(nil)
	if _, err := s2.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, errWaitsInTerminal) {
		t.Fatalf("a message while the app-server cannot be reached = %v, want it refused", err)
	}
	rt.mu.Lock()
	rt.startErr = nil
	rt.mu.Unlock()
	if _, err := s2.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil {
		t.Fatalf("a message once Codex was answered in the terminal: %v", err)
	}
	if starts := srv.Requests("turn/start"); len(starts) != 1 {
		t.Fatalf("turn/start = %s, want the message as one turn", starts)
	}
	pty.mu.Lock()
	defer pty.mu.Unlock()
	if len(pty.injects) != 0 {
		t.Fatalf("typed %+v, want the message sent through the app-server", pty.injects)
	}
}

// Codex's request counts as open in the same terminal after a server
// restart, until Codex reports another status.
func TestCodexsOpenRequestOutlastsAServerRestart(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := codexAsking(t, e, rt, "waitingOnApproval")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.startErr = errors.New("no such container")
	rt.mu.Unlock()
	cfg := e.cfg
	pty := newFakePTY()
	pty.logDir = e.pty.logDir
	cfg.PTY = pty
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	waitFor(t, "the failed reattachment", func() bool {
		r, getErr := e.db.GetRun(t.Context(), run)
		return getErr == nil && strings.HasPrefix(r.Reason, appServerFailedReason)
	})
	if _, err := s2.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, errWaitsInTerminal) {
		t.Fatalf("a message while Codex waits for an answer after a restart = %v, want it refused", err)
	}
	pty.mu.Lock()
	defer pty.mu.Unlock()
	if len(pty.injects) != 0 {
		t.Fatalf("typed %+v into Codex's open request", pty.injects)
	}
}

// A question the agent reported as its outcome is answered by the next
// message, which is typed.
func TestTheAnswerToAReportedQuestionIsTyped(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	if err := e.sched.ReportNeedsInput(t.Context(), run, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	if outcome := e.send(t, run, "us-east", nil); outcome != "" || !slices.Equal(e.typed(run), []string{"us-east"}) {
		t.Fatalf("the answer: outcome %q, typed %q; want it typed", outcome, e.typed(run))
	}
}
