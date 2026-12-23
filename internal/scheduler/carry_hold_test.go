package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ciReason keeps every start out of confinement for why while it is set.
type ciReason struct {
	mu     sync.Mutex
	why    reason.Reason
	then   reason.Reason
	checks int
	// during runs once, in the first check that gives a reason.
	during func()
}

// after has every check after the next one give why.
func (c *ciReason) after(why reason.Reason) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.then = why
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
	why := c.why
	if c.then != "" {
		c.why, c.then = c.then, ""
	}
	if why != "" {
		if during := c.during; during != nil {
			c.during = nil
			c.mu.Unlock()
			during()
			c.mu.Lock()
		}
		return carry.ModeFallback, why, nil
	}
	return carry.ModeConfined, "", nil
}

// carriedFake is the shipped agent the fake agent runs as where a test
// carries it: only a shipped agent can be carried.
const carriedFake = "pi"

func withCarriedFake(cfg *Config) { cfg.Harnesses[carriedFake] = cfg.Harnesses["fake"] }

func (e *testEnv) launchCarriedFake(t *testing.T, task string, mode domain.LaunchMode) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, carriedFake, mode)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if mode == domain.LaunchACP {
		e.opened(t, run.ID)
	}
	return run
}

// TestMustStayConfinedGateWalk walks the starts of the hold rule: a session
// that started confined, or whose parent runs confined, starts confined or
// not at all; any other session still starts in fallback.
func TestMustStayConfinedGateWalk(t *testing.T) {
	t.Parallel()
	const (
		ciWords    = "GitHub Actions can write to the repository"
		childText  = "This session can only run as a carried session, as its parent does, and it cannot right now: " + ciWords + ". Fix that in the repository's settings, or start a new session."
		wakeText   = "This session ran as a carried session before and can only run that way. It cannot right now: " + ciWords + ". Fix that, or start a new session."
		notStarted = "Sandbox did not start: "
		moveText   = "Usage limit reached on Ada's account. The session cannot continue on another account because it can only run as a carried session, and it cannot right now: " + ciWords + "."
	)
	// shown is what Needs you and a push say of run; "" is nothing.
	shown := func(t *testing.T, db *store.DB, run domain.RunID) (*domain.Run, string) {
		t.Helper()
		row, err := db.GetRun(t.Context(), run)
		if err != nil {
			t.Fatal(err)
		}
		return row, push.AttentionBody(row)
	}

	t.Run("never confined with a reason starts in fallback", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{}; withCarriedFake(cfg) })
		ci := &ciReason{why: reason.CIWrite}
		e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, allMarked{}, nil), e.db, noLFS{}, noForge{}, ci))
		run := e.launchCarriedFake(t, "fix it", domain.LaunchTUI)
		if got := e.sched.confinementOf(run.ID); got.Confined || got.Reason != reason.CIWrite {
			t.Fatalf("confinement %+v, want fallback for %s", got, reason.CIWrite)
		}
		if row, said := shown(t, e.db, run.ID); said != "" || strings.Contains(row.Reason, "carried") {
			t.Fatalf("the fallback start shows %q (reason %q), want nothing", said, row.Reason)
		}
	})

	t.Run("child of a confined parent with a reason is held at launch", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{}; withCarriedFake(cfg) })
		ci := &ciReason{}
		confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
		e.sched.SetConfiner(confiner)
		parent := e.launchCarriedFake(t, "parent", domain.LaunchTUI)
		if err := confiner.Record(t.Context(), parent.ID, carry.Confinement{Confined: true, Sandbox: "sbx-parent"}); err != nil {
			t.Fatal(err)
		}
		ci.set(reason.CIWrite)
		reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
			ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: carriedFake, Mode: domain.LaunchTUI,
			Purpose: "say pong", Task: "say pong", IdempotencyKey: "k", RequestHash: "h",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", carriedFake, domain.LaunchTUI,
			domain.LaunchOptions{ReservedRunID: reserved.RunID}); err != nil {
			t.Fatalf("child launch = %v, want the session held open", err)
		}
		if row, said := shown(t, e.db, reserved.RunID); row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || said != notStarted+childText {
			t.Fatalf("held child: status %s, activity %s, shown %q (reason %q); want it needing you with the refusal", row.Status, row.Activity, said, row.Reason)
		}
		ended, err := e.db.ListEndedUnopened(t.Context(), store.RunFilter{Workspace: e.ws.ID, Member: e.member.ID}, time.Now().Add(-time.Hour))
		if err != nil || slices.ContainsFunc(ended, func(r *domain.Run) bool { return r.ID == reserved.RunID }) {
			t.Fatalf("ended sessions for the person %v, %v; want the held child open", ended, err)
		}
		if c := e.rt.byName(string(reserved.RunID)); c != nil {
			t.Fatalf("the held child has the container %s", c.id)
		}
		if got := e.sched.Sandbox(reserved.RunID); got.State != protocol.SandboxNone || got.Step != "" {
			t.Fatalf("the held child's sandbox = %+v, want none", got)
		}
	})

	t.Run("confined before starts confined again or not at all", func(t *testing.T) {
		t.Parallel()
		ci := &ciReason{}
		e, _ := newACPEnv(t, func(cfg *Config) {
			cfg.RunSleepAfter = time.Nanosecond
			cfg.sleepAnyAgent = true
			cfg.Egress = fakeEgress{}
			withCarriedFake(cfg)
		})
		e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci))
		run := e.launchCarriedFake(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		first := e.container(t, run.ID)
		if err := e.sched.confiner().Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: first.id}); err != nil {
			t.Fatal(err)
		}

		e.sleepRun(t, run.ID)
		e.rt.mu.Lock()
		delete(e.rt.containers, first.id)
		e.rt.mu.Unlock()
		e.rt.mu.Lock()
		e.rt.createErr = errors.New("fakeRuntime: no space left on device")
		e.rt.mu.Unlock()
		if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err == nil {
			t.Fatal("a wake whose sandbox cannot be created succeeded")
		}
		if row, said := shown(t, e.db, run.ID); said != notStarted+"create container: fakeRuntime: no space left on device" || domain.CarriedRefusal(row.Reason) {
			t.Fatalf("another start error shows %q (reason %q), want it as an ordinary start error", said, row.Reason)
		}
		e.rt.mu.Lock()
		e.rt.createErr = nil
		e.rt.mu.Unlock()
		ci.set(reason.CIWrite)
		e.sched.mu.Lock()
		entry := e.sched.runs[run.ID]
		e.sched.mu.Unlock()
		sub := e.subscribe(t)
		err := e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry)
		if err == nil || !strings.HasSuffix(err.Error(), wakeText) {
			t.Fatalf("wake = %v, want the refusal naming the reason", err)
		}
		if row, said := shown(t, e.db, run.ID); row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || said != notStarted+wakeText {
			t.Fatalf("refused wake: status %s, activity %s, shown %q; want it needing you with the refusal", row.Status, row.Activity, said)
		}
		// One refused start is one Needs you item and one push: one status
		// change gives the session a reason it did not start.
		var refusals []string
		for quiet := time.After(300 * time.Millisecond); quiet != nil; {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == run.ID &&
					(domain.CarriedRefusal(p.Reason) || strings.HasPrefix(p.Reason, domain.SandboxNotStartedReasonPrefix)) {
					refusals = append(refusals, p.Reason)
				}
			case <-quiet:
				quiet = nil
			}
		}
		if len(refusals) != 1 || refusals[0] != domain.SandboxNotStartedReasonPrefix+wakeText {
			t.Fatalf("the refused wake gave the reasons %q, want one: %q", refusals, domain.SandboxNotStartedReasonPrefix+wakeText)
		}
		if c := e.rt.byName(string(run.ID)); c != nil {
			t.Fatalf("the refused wake started the container %s", c.id)
		}
		checks := ci.count()
		if err = e.sched.WakeRun(t.Context(), run.ID, ""); err == nil || err.Error() != "The session's sandbox did not start, and Cloudfield will not try again on its own. Resume the session to try again." {
			t.Fatalf("an unattended wake after the refusal = %v, want the refusal again", err)
		}
		if n := ci.count(); n != checks {
			t.Fatalf("an unattended wake after the refusal decided again (%d checks, want %d)", n, checks)
		}

		ci.set("")
		if err = e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
			t.Fatal(err)
		}
		if got := e.sched.confinementOf(run.ID); !got.Confined || !e.container(t, run.ID).spec.Egress {
			t.Fatalf("resumed with the reason gone: confinement %+v, want confined behind the proxy", got)
		}
		if row, said := shown(t, e.db, run.ID); said == notStarted+wakeText || domain.CarriedRefusal(row.Reason) {
			t.Fatalf("after the confined start: shown %q, reason %q; want the refusal gone", said, row.Reason)
		}
	})

	t.Run("child woken after its parent became carried", func(t *testing.T) {
		t.Parallel()
		ci := &ciReason{}
		e, _ := newACPEnv(t, func(cfg *Config) {
			cfg.RunSleepAfter = time.Nanosecond
			cfg.sleepAnyAgent = true
			cfg.Egress = fakeEgress{}
			withCarriedFake(cfg)
		})
		confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
		e.sched.SetConfiner(confiner)
		parent := e.launchCarriedFake(t, "parent", domain.LaunchACP)
		waitItems(t, e.sched, parent.ID, "the parent's turn", turnEnded("end_turn", 1))
		reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
			ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: carriedFake, Mode: domain.LaunchACP,
			Purpose: "say pong", Task: "say pong", IdempotencyKey: "k", RequestHash: "h",
		})
		if err != nil {
			t.Fatal(err)
		}
		child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", carriedFake, domain.LaunchACP,
			domain.LaunchOptions{ReservedRunID: reserved.RunID})
		if err != nil {
			t.Fatal(err)
		}
		e.opened(t, child.ID)
		waitItems(t, e.sched, child.ID, "the child's turn", turnEnded("end_turn", 1))
		if got := e.sched.confinementOf(child.ID); got.Confined {
			t.Fatalf("child of an uncarried parent: confinement %+v, want unconfined", got)
		}
		if err = confiner.Record(t.Context(), parent.ID, carry.Confinement{Confined: true, Sandbox: e.container(t, parent.ID).id}); err != nil {
			t.Fatal(err)
		}
		e.sleepRun(t, child.ID)
		asleep := e.rt.byName(string(child.ID))
		e.rt.mu.Lock()
		delete(e.rt.containers, asleep.id)
		e.rt.mu.Unlock()

		ci.set(reason.CIWrite)
		e.sched.mu.Lock()
		entry := e.sched.runs[child.ID]
		e.sched.mu.Unlock()
		err = e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry)
		if err == nil || !strings.HasSuffix(err.Error(), childText) {
			t.Fatalf("wake = %v, want the refusal naming its parent and the reason", err)
		}
		if row, said := shown(t, e.db, child.ID); row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || said != notStarted+childText {
			t.Fatalf("refused wake: status %s, activity %s, shown %q; want it needing you with the refusal", row.Status, row.Activity, said)
		}
		if c := e.rt.byName(string(child.ID)); c != nil {
			t.Fatalf("the refused wake started the container %s", c.id)
		}
		checks := ci.count()
		if err = e.sched.WakeRun(t.Context(), child.ID, ""); err == nil || err.Error() != "The session's sandbox did not start, and Cloudfield will not try again on its own. Resume the session to try again." {
			t.Fatalf("an unattended wake after the refusal = %v, want the refusal again", err)
		}
		if n := ci.count(); n != checks {
			t.Fatalf("an unattended wake after the refusal decided again (%d checks, want %d)", n, checks)
		}

		ci.set("")
		if err = e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
			t.Fatal(err)
		}
		if got := e.sched.confinementOf(child.ID); !got.Confined || !e.container(t, child.ID).spec.Egress {
			t.Fatalf("resumed with the reason gone: confinement %+v, want confined behind the proxy", got)
		}
		if row, said := shown(t, e.db, child.ID); said == notStarted+childText || domain.CarriedRefusal(row.Reason) {
			t.Fatalf("after the confined start: shown %q, reason %q; want the refusal gone", said, row.Reason)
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
			return rowErr == nil && row.Reason == moveText
		})
		if _, said := shown(t, e.db, run.ID); said != moveText {
			t.Fatalf("the refused move shows %q, want %q", said, moveText)
		}
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil || row.AccountMemberID != e.member.ID || row.Status.Terminal() {
			t.Fatalf("run %+v, %v; want it live on Ada's account", row, err)
		}
		if c := e.rt.byName(string(run.ID)); c != first || e.containerCount() != 1 {
			t.Fatalf("%d containers after the refused move; want the session's own %s only", e.containerCount(), first.id)
		}
	})
}

// TestAccountMoveRefusedAfterOldSandboxGoneKeepsSession holds that an
// account move refused after it removed the session's sandbox leaves the
// session open with no sandbox, as a refused wake does, on the account the
// move recorded, and a resume starts it once the reason is gone.
func TestAccountMoveRefusedAfterOldSandboxGoneKeepsSession(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{}
	})
	ci := &ciReason{}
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
	if err = confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: e.rt.byName(string(run.ID)).id}); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	ci.after(reason.CIWrite)
	limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	want := domain.SandboxNotStartedReasonPrefix + "This session ran as a carried session before and can only run that way. It cannot right now: " + reason.CIWrite.Words() + ". Fix that, or start a new session."
	waitFor(t, "the refused start's reason", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && row.Reason == want
	})
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || row.AccountMemberID != e.owner.ID {
		t.Fatalf("run %+v, %v; want it needing you on the account the move recorded", row, err)
	}
	if c := e.rt.byName(string(run.ID)); c != nil {
		t.Fatalf("the refused move left the container %s", c.id)
	}

	ci.set("")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err = e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.confinementOf(run.ID); !got.Confined || e.rt.byName(string(run.ID)) == nil {
		t.Fatalf("resumed with the reason gone: confinement %+v, want confined in a new sandbox", got)
	}
	if row, err = e.db.GetRun(t.Context(), run.ID); err != nil || domain.CarriedRefusal(row.Reason) {
		t.Fatalf("after the resume: reason %q, %v; want the refusal gone", row.Reason, err)
	}
}

// TestAccountMoveRefusedAfterKillEndsSession holds that a kill that came
// while an account move replaced the session's sandbox ends the session when
// the move is then refused, as it ends after any other failed move.
func TestAccountMoveRefusedAfterKillEndsSession(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{}
	})
	ci := &ciReason{}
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
	if err = confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: e.rt.byName(string(run.ID)).id}); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	killed := make(chan error, 1)
	ci.mu.Lock()
	ci.during = func() {
		go func() { killed <- e.sched.Kill(context.Background(), run.ID, e.member.ID) }()
		waitFor(t, "the kill recorded during the move", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return e.sched.runs[run.ID].killRequested
		})
	}
	ci.mu.Unlock()
	ci.after(reason.CIWrite)
	limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session ended", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && row.Status.Terminal()
	})
	if err = <-killed; err != nil {
		t.Fatalf("kill: %v", err)
	}
	if c := e.rt.byName(string(run.ID)); c != nil {
		t.Fatalf("the ended session kept the container %s", c.id)
	}
}

// TestHeadlessAccountMoveRefusedEndsSession holds that a background
// session, whose sandbox cannot be started again, ends failed with the
// refusal as its reason when its account move is refused.
func TestHeadlessAccountMoveRefusedEndsSession(t *testing.T) {
	t.Parallel()
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{}
	})
	ci := &ciReason{}
	confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
	e.sched.SetConfiner(confiner)
	e.share(t)
	e.sched.UseUsageFallback(UsageFallback{Usage: claudeUsage{e.owner.ID: 10}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	startScheduler(t, e.sched)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	<-e.sched.RecoveryReady()
	if err = confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: e.rt.byName(string(run.ID)).id}); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	ci.after(reason.CIWrite)
	if _, err = e.bus.Publish(t.Context(), events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunUsageLimitPayload{
		Message: "You've hit your session limit · resets 3pm (UTC)", SessionID: "sess-1",
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the usage limit recorded", func() bool {
		sc, scErr := e.sched.readSidecar(run.ID)
		return scErr == nil && sc.UsageLimit != ""
	})
	e.rt.byName(string(run.ID)).exitNow(1)
	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	want := "This session ran as a carried session before and can only run that way. It cannot right now: " + reason.CIWrite.Words() + ". Fix that, or start a new session."
	if !strings.Contains(row.Reason, want) {
		t.Fatalf("reason %q, want it to give %q", row.Reason, want)
	}
}

// TestCarriedWakeRefusalKeepsTheAgentsQuestion holds that a refused carried
// start does not lose the question the agent asked before it: once a start
// succeeds, the session asks it again.
func TestCarriedWakeRefusalKeepsTheAgentsQuestion(t *testing.T) {
	t.Parallel()
	ci := &ciReason{}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		cfg.Egress = fakeEgress{}
		withCarriedFake(cfg)
	})
	e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci))
	run := e.launchCarriedFake(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.confiner().Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: e.container(t, run.ID).id}); err != nil {
		t.Fatal(err)
	}
	asked := needsInputReasonPrefix + "Which branch should the fix go on?"
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "ask-1", "Which branch should the fix go on?", time.Now()); err != nil {
		t.Fatal(err)
	}
	reasonIs := func(want string) func() bool {
		return func() bool {
			row, err := e.db.GetRun(t.Context(), run.ID)
			return err == nil && row.Reason == want && row.Activity == domain.ActivityNeedsYou
		}
	}
	waitFor(t, "the agent's question", reasonIs(asked))
	e.sleepRun(t, run.ID)
	asleep := e.rt.byName(string(run.ID))
	e.rt.mu.Lock()
	delete(e.rt.containers, asleep.id)
	e.rt.mu.Unlock()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	ci.set(reason.CIWrite)
	if err := e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err == nil {
		t.Fatal("a wake with a reason started the carried session")
	}
	waitFor(t, "the refusal", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && strings.HasPrefix(row.Reason, domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix)
	})
	ci.set("")
	if err := e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the agent's question again", reasonIs(asked))
}

// TestHeldMessageDuringRefusedMoveWaitsForTheNextStart holds that a message
// sent while an account move replaces the session's sandbox, and held for
// it, still waits when the move is refused, and reaches the agent once a
// resume starts the session.
func TestHeldMessageDuringRefusedMoveWaitsForTheNextStart(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, func(cfg *Config) {
		enhancedClaude(cfg)
		cfg.Egress = fakeEgress{}
	})
	ci := &ciReason{}
	confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, ci)
	e.sched.SetConfiner(confiner)
	e.share(t)
	run := e.launchOnGrace(t)
	if err := confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: e.rt.byName(string(run.ID)).id}); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	var d delivery
	m1 := e.sending(t, run.ID, "carry on")
	// The conversation's hold parks a prompt while the move holds the
	// session; Inject refuses one with ErrMoving.
	ci.during = func() {
		e.sched.park(parkedPrompt{ctx: t.Context(), run: run, prompt: domain.AgentPrompt{Text: "carry on", MessageID: m1}, delivered: d.of("carry on")}, func() bool { return true })
	}
	ci.after(reason.CIUnparsed)
	e.revoke(t)
	waitFor(t, "the refused start's reason", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && domain.CarriedRefusal(row.Reason)
	})
	time.Sleep(300 * time.Millisecond)
	if sent, settled := d.got("carry on"); settled {
		t.Fatalf("the refused move settled the held message: %v", sent)
	}
	if got := e.sched.Awaiting(run.ID, m1); got != store.CauseSandbox {
		t.Fatalf("the message is held for %q after the refused move, want the sandbox", got)
	}

	ci.set("")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the held message settled", func() bool { _, settled := d.got("carry on"); return settled })
	if sent, _ := d.got("carry on"); sent != nil {
		t.Fatalf("the held message was not delivered after the resume: %v", sent)
	}
}

// homeTree is each path under dir with its mode, size, time and link
// target, to show a home unchanged.
func homeTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link, _ := os.Readlink(p)
		tree[p] = fmt.Sprint(info.Mode(), info.Size(), info.ModTime().UnixNano(), link)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// An account move of a carried session that cannot link its agent's
// install is refused before the old sandbox is removed, says why with the
// error on a line of its own, and writes nothing into the member's home or
// the account owner's.
func TestCarriedAccountMoveRefusedWritesNoHome(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{}
	})
	confiner := carry.NewConfiner(carry.NewService(e.db, marksOf{}, nil), e.db, noLFS{}, noForge{}, &ciReason{})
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
	install := filepath.Join(e.adaHome, ".local", "share", "claude")
	if err = os.RemoveAll(install); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(install), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(t.TempDir(), install); err != nil {
		t.Fatal(err)
	}
	ada, grace := homeTree(t, e.adaHome), homeTree(t, e.ownerHome)
	limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	tail := "it cannot right now: " + reason.InstallLink.Words() + ".\nDetail: the install cannot be linked: ~/.local/share/claude is a symlink"
	waitFor(t, "the refused move's reason", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && strings.HasPrefix(row.Reason, "Usage limit reached on Ada's account. The session cannot continue on another account") && strings.HasSuffix(row.Reason, tail)
	})
	if c := e.rt.byName(string(run.ID)); c != first {
		t.Errorf("the session's sandbox after the refused move is %+v, want %s kept", c, first.id)
	}
	for name, before := range map[string]map[string]string{e.adaHome: ada, e.ownerHome: grace} {
		if after := homeTree(t, name); !maps.Equal(before, after) {
			t.Errorf("the refused move changed the home %s: before %v, after %v", name, before, after)
		}
	}
}
