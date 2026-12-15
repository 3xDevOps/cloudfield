package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ciReason keeps every start out of confinement for why while it is set.
type ciReason struct {
	mu     sync.Mutex
	why    reason.Reason
	checks int
}

func (c *ciReason) set(why reason.Reason) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.why = why
}

func (c *ciReason) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checks
}

func (c *ciReason) CheckMode(context.Context, string, domain.WorkspaceID, string, domain.MemberID) (carry.Mode, reason.Reason, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks++
	if c.why != "" {
		return carry.ModeFallback, c.why, nil
	}
	return carry.ModeConfined, "", nil
}

// TestMustStayConfinedGateWalk walks the starts of the hold rule: a session
// that started confined, or whose parent runs confined, starts confined or
// not at all; any other session still starts in fallback.
func TestMustStayConfinedGateWalk(t *testing.T) {
	t.Parallel()
	const held = "the session runs only confined"

	t.Run("never confined with a reason starts in fallback", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{} })
		ci := &ciReason{why: reason.CIWrite}
		e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, allMarked{}, nil), e.db, noLFS{}, noForge{}, ci))
		run, _ := e.launchFake(t, "fix it")
		if got := e.sched.confinementOf(run.ID); got.Confined || got.Reason != reason.CIWrite {
			t.Fatalf("confinement %+v, want fallback for %s", got, reason.CIWrite)
		}
	})

	t.Run("child of a confined parent with a reason is refused at launch", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{} })
		ci := &ciReason{}
		confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
		e.sched.SetConfiner(confiner)
		parent, _ := e.launchFake(t, "parent")
		if err := confiner.Record(t.Context(), parent.ID, carry.Confinement{Confined: true, Sandbox: "sbx-parent"}); err != nil {
			t.Fatal(err)
		}
		ci.set(reason.CIWrite)
		reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
			ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchTUI,
			Purpose: "say pong", Task: "say pong", IdempotencyKey: "k", RequestHash: "h",
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI,
			domain.LaunchOptions{ReservedRunID: reserved.RunID})
		if err == nil || !strings.Contains(err.Error(), held+", as its parent session runs confined") || !strings.Contains(err.Error(), "(ci_write)") {
			t.Fatalf("child launch = %v, want the refusal naming its parent and the reason", err)
		}
		if c := e.rt.byName(string(reserved.RunID)); c != nil {
			t.Fatalf("the refused child has the container %s", c.id)
		}
	})

	t.Run("confined before starts confined again or not at all", func(t *testing.T) {
		t.Parallel()
		ci := &ciReason{}
		e, _ := newACPEnv(t, func(cfg *Config) {
			cfg.RunSleepAfter = time.Nanosecond
			cfg.sleepAnyAgent = true
			cfg.Egress = fakeEgress{}
		})
		e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci))
		run := e.launchACP(t, "say pong")
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		first := e.container(t, run.ID)
		if err := e.sched.confiner().Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: first.id}); err != nil {
			t.Fatal(err)
		}

		e.sleepRun(t, run.ID)
		e.rt.mu.Lock()
		delete(e.rt.containers, first.id)
		e.rt.mu.Unlock()
		ci.set(reason.CIWrite)
		err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID)
		if err == nil || !strings.Contains(err.Error(), held+", as it ran confined before") || !strings.Contains(err.Error(), "(ci_write)") {
			t.Fatalf("wake = %v, want the refusal naming the reason", err)
		}
		if c := e.rt.byName(string(run.ID)); c != nil {
			t.Fatalf("the refused wake started the container %s", c.id)
		}
		checks := ci.count()
		if err = e.sched.WakeRun(t.Context(), run.ID, ""); err == nil || !strings.Contains(err.Error(), held) {
			t.Fatalf("an unattended wake after the refusal = %v, want the refusal again", err)
		}
		if n := ci.count(); n != checks {
			t.Fatalf("an unattended wake after the refusal decided again (%d checks, want %d)", n, checks)
		}

		ci.set("")
		e.sched.mu.Lock()
		entry := e.sched.runs[run.ID]
		e.sched.mu.Unlock()
		if err = e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
			t.Fatal(err)
		}
		if got := e.sched.confinementOf(run.ID); !got.Confined || !e.container(t, run.ID).spec.Egress {
			t.Fatalf("resumed with the reason gone: confinement %+v, want confined behind the proxy", got)
		}
	})

	t.Run("account move with a reason is refused and keeps the sandbox", func(t *testing.T) {
		t.Parallel()
		ci := &ciReason{}
		e, _, _ := newFallbackEnv(t, func(cfg *Config) {
			delete(cfg.Harnesses, "claude")
			cfg.Egress = fakeEgress{}
		})
		confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
		e.sched.SetConfiner(confiner)
		e.share(t)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
			t.Fatal(err)
		}
		first := e.rt.byName(string(run.ID))
		if err = confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: first.id}); err != nil {
			t.Fatal(err)
		}
		e.confine(run.ID, true)
		ci.set(reason.CIWrite)
		limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
		if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the refused move's reason", func() bool {
			row, rowErr := e.db.GetRun(t.Context(), run.ID)
			return rowErr == nil && strings.Contains(row.Reason, "cannot continue on another account: "+held) && strings.Contains(row.Reason, "(ci_write). Fix that, or start a new session")
		})
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil || row.AccountMemberID != e.member.ID || row.Status.Terminal() {
			t.Fatalf("run %+v, %v; want it live on Ada's account", row, err)
		}
		if c := e.rt.byName(string(run.ID)); c != first || e.containerCount() != 1 {
			t.Fatalf("%d containers after the refused move; want the session's own %s only", e.containerCount(), first.id)
		}
	})
}
