package scheduler

import (
	"errors"
	"slices"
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

// Codex reports a turn waiting on an approval or on the user's input only as
// its reason. Its messages go through its app-server; without one they are
// typed, and the reason holds them back as a reported request does.
func TestNoMessageIsTypedWhileCodexWaitsForAnAnswerInItsTerminal(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	rt.startErr = errors.New("no such container")
	run, _ := e.launchOn(t, "codex")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, errWaitsInTerminal) {
		t.Fatalf("a message while Codex waits for an answer = %v, want it refused", err)
	}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil {
		t.Fatalf("a message once Codex was answered: %v", err)
	}
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	if len(e.pty.injects) != 1 || e.pty.injects[0].message != "hello" {
		t.Fatalf("terminal injects = %+v, want the message typed once Codex was answered", e.pty.injects)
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
