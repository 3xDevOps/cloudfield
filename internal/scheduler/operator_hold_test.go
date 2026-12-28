package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func withHolds(cfg *Config) { cfg.Holds = cfg.Store.(storetest.Unscoped).DB }

// recovered marks s as past its startup recovery, which a hold waits for.
func recovered(s *Scheduler) { s.recoveryReadyOnce.Do(func() { close(s.recoveryReady) }) }

func newHoldEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t, withHolds)
	recovered(e.sched)
	return e
}

func waitWarning(t *testing.T, sub events.Subscription, run domain.RunID, want string) {
	t.Helper()
	waitForEvent(t, sub, func(ev events.Event) bool {
		p, ok := ev.Payload.(events.RunStatusPayload)
		return ok && ev.RunID == run && p.Warning == want
	})
}

func holdAudits(t *testing.T, e *testEnv, method string) []*store.AuditEntry {
	t.Helper()
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Method: method, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestOperatorHoldFreezesOneSessionUntilTheOperatorReleasesIt(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	sub, statuses := e.subscribe(t), e.subscribe(t)
	ctx := t.Context()
	held, c := e.launchFake(t, "held")
	_, neighbour := e.launchFake(t, "neighbour")

	if err := e.sched.HoldForOperator(ctx, held.ID, "upstream", "report 1"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("hold with an unknown source: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, held.ID, store.HoldProvider, " "); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("hold with no reason: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, "run_unknown", store.HoldProvider, "report 1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("hold of an unknown session: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, held.ID, store.HoldProvider, "report 1"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	waitTimelineEvent(t, sub, held.ID, events.TimelinePause)
	if note := waitTimelineEvent(t, sub, held.ID, events.TimelineNote); note.Payload.(events.TimelinePayload).Message != "Paused by the operator: report 1" {
		t.Fatalf("note = %+v", note.Payload)
	}
	waitWarning(t, statuses, held.ID, "Paused by the operator: report 1")
	if c.currentState() != "paused" || neighbour.currentState() != "running" {
		t.Fatalf("held %q, neighbour %q; want paused and running", c.currentState(), neighbour.currentState())
	}
	if !e.sched.Paused(held.ID) || e.sched.Warning(held.ID, "") != "Paused by the operator: report 1" {
		t.Fatalf("row: paused %v, warning %q", e.sched.Paused(held.ID), e.sched.Warning(held.ID, ""))
	}

	var refusal *HeldError
	for what, start := range map[string]func() error{
		"a member's resume": func() error { return e.sched.Resume(ctx, held.ID, e.member.ID) },
		"an admin's resume": func() error {
			hold, _ := e.sched.OperatorHold(held.ID)
			return e.sched.Resume(WithAdminResume(ctx, hold), held.ID, e.member.ID)
		},
		"a wake":   func() error { return e.sched.WakeRun(ctx, held.ID, "") },
		"a reopen": func() error { _, err := e.sched.ResumeSession(ctx, held.ID, e.member.ID, ResumeOptions{}); return err },
		"an admin's release": func() error {
			return e.sched.ReleaseOperatorHold(ctx, held.ID, HoldActor{Member: e.member.ID, Via: "cli", Client: "1.2.3"}, "")
		},
	} {
		// A wake of a frozen session is no thaw, held or not.
		err := start()
		if what != "a wake" && (!errors.As(err, &refusal) || !strings.HasSuffix(err.Error(), "Only the operator can resume it.")) {
			t.Fatalf("%s of a held session: %v", what, err)
		}
		if c.currentState() != "paused" {
			t.Fatalf("%s thawed a held session", what)
		}
	}
	if err := e.sched.HoldForOperator(ctx, held.ID, store.HoldDetector, "weaker"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("a detector's hold replaced a provider's: %v", err)
	}
	if err := e.sched.ReleaseOperatorHold(ctx, held.ID, HoldActor{}, ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("release with no reason: %v", err)
	}

	stored, err := e.db.RunHolds(ctx)
	if err != nil || len(stored) != 1 || stored[0].Run != held.ID || stored[0].Source != store.HoldProvider {
		t.Fatalf("stored holds: %+v, %v", stored, err)
	}
	if a := holdAudits(t, e, "operator.hold"); len(a) != 1 || a[0].Via != "operator" || !a[0].Security ||
		a[0].Target != string(held.ID)+` source=provider reason="report 1"` {
		t.Fatalf("hold audit: %+v", a)
	}

	if err = e.sched.ReleaseOperatorHold(ctx, held.ID, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	waitTimelineEvent(t, sub, held.ID, events.TimelineResume)
	if c.currentState() != "running" || e.sched.Paused(held.ID) {
		t.Fatalf("after release: %q, paused %v", c.currentState(), e.sched.Paused(held.ID))
	}
	if a := holdAudits(t, e, "operator.release"); len(a) != 1 || a[0].Member != "" || a[0].Via != "operator" ||
		a[0].Target != string(held.ID)+` source=provider reason="report withdrawn"` {
		t.Fatalf("release audit: %+v", a)
	}
	waitWarning(t, statuses, held.ID, "")
	if err = e.sched.ReleaseOperatorHold(ctx, held.ID, HoldActor{}, "again"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second release: %v", err)
	}
}

func TestAnAdminEndsADetectorsHold(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldDetector, "review 2"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil || !strings.HasSuffix(err.Error(), "An admin can resume it.") {
		t.Fatalf("resume of a held session: %v", err)
	}
	hold, _ := e.sched.OperatorHold(run.ID)
	if err := e.sched.Resume(WithAdminResume(ctx, hold), run.ID, e.member.ID); err != nil {
		t.Fatalf("an admin's resume: %v", err)
	}
	if _, held := e.sched.OperatorHold(run.ID); !held || c.currentState() != "running" {
		t.Fatalf("after an admin's resume: held %v, %q; the hold ends with its release", held, c.currentState())
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{Member: e.member.ID, Via: "cli", Client: "1.2.3", Hold: hold}, ""); err != nil {
		t.Fatalf("an admin's release: %v", err)
	}
	if _, held := e.sched.OperatorHold(run.ID); held || c.currentState() != "running" || e.sched.Paused(run.ID) {
		t.Fatalf("after the release: held %v, %q, paused %v", held, c.currentState(), e.sched.Paused(run.ID))
	}
	if a := holdAudits(t, e, "operator.release"); len(a) != 1 || a[0].Member != e.member.ID || a[0].Via != "cli" || a[0].Client != "1.2.3" {
		t.Fatalf("release audit: %+v", a)
	}
}

func TestAHeldSleepingSessionIsNotWoken(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
	}, withHolds)
	recovered(e.sched)
	ctx := t.Context()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run)
	if err := e.sched.HoldForOperator(ctx, run, store.HoldProvider, "report 3"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if e.sched.Wakeable(run) || !e.sched.Paused(run) {
		t.Fatalf("held and asleep: wakeable %v, paused %v", e.sched.Wakeable(run), e.sched.Paused(run))
	}
	var refusal *HeldError
	for what, wake := range map[string]func(context.Context) error{
		"mail":           func(ctx context.Context) error { return e.sched.Wake(ctx, run, "you have mail") },
		"a prompt":       func(ctx context.Context) error { return e.sched.WakeEnhanced(ctx, run, "you have mail") },
		"a bare wake":    func(ctx context.Context) error { return e.sched.WakeRun(ctx, run, "") },
		"a person's key": func(ctx context.Context) error { return e.sched.WakeRun(ctx, run, e.member.ID) },
	} {
		if err := wake(ctx); err == nil {
			t.Errorf("%s woke a held session", what)
		} else if what != "mail" && what != "a prompt" && !errors.As(err, &refusal) {
			t.Errorf("%s: %v", what, err)
		}
		if e.sched.Sleep(run).AsleepSince == nil {
			t.Fatalf("after %s the held session is awake", what)
		}
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if e.sched.Sleep(run).AsleepSince == nil {
		t.Fatal("the release woke a sleeping session without a use")
	}
	if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
		t.Fatalf("wake after the release: %v", err)
	}
}

func TestHoldsOutliveARestart(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	run, _ := e.launchFake(t, "task")
	if err := e.sched.HoldForOperator(t.Context(), run.ID, store.HoldProvider, "report 4"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	next := e.newScheduler(t, e.rt, newFakePTY())
	recovered(next)
	if h, ok := next.OperatorHold(run.ID); !ok || h.Reason != "report 4" || len(next.OperatorHolds()) != 1 {
		t.Fatalf("hold after a restart: %+v, %v", h, ok)
	}
	var refusal *HeldError
	if _, err := next.ResumeSession(t.Context(), run.ID, e.member.ID, ResumeOptions{}); !errors.As(err, &refusal) {
		t.Fatalf("reopen after a restart: %v", err)
	}
}

func TestAReleaseLeavesAMembersOwnPause(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 5"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if c.currentState() != "paused" || !e.sched.Paused(run.ID) {
		t.Fatalf("the release lifted the member's pause: %q, paused %v", c.currentState(), e.sched.Paused(run.ID))
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil || c.currentState() != "running" {
		t.Fatalf("the member's resume: %v, %q", err, c.currentState())
	}
}

func TestAnUnattendedPauseIsItsMembersToResume(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	held, _ := e.launchFake(t, "held")
	const note = "Paused by the operator: no one has used it for 12 hours. Resume the session to continue."

	if err := e.sched.PauseUnattended(ctx, "run_unknown", "r"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pause of an unknown session: %v", err)
	}
	if err := e.sched.PauseUnattended(ctx, run.ID, ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("pause with no reason: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, held.ID, store.HoldProvider, "report 6"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	var refusal *HeldError
	if err := e.sched.PauseUnattended(ctx, held.ID, "r"); !errors.As(err, &refusal) {
		t.Fatalf("pause of a held session: %v", err)
	}
	if err := e.sched.PauseUnattended(ctx, run.ID, "no one has used it for 12 hours"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if c.currentState() != "paused" || !e.sched.Paused(run.ID) || e.sched.Warning(run.ID, "") != note {
		t.Fatalf("after the pause: %q, paused %v, warning %q", c.currentState(), e.sched.Paused(run.ID), e.sched.Warning(run.ID, ""))
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.PersonPaused || sc.PauseNote != note {
		t.Fatalf("sidecar: %+v, %v", sc, err)
	}
	if err := e.sched.PauseUnattended(ctx, run.ID, "again"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("pause of a paused session: %v", err)
	}
	if a := holdAudits(t, e, "operator.pause"); len(a) != 1 || a[0].Pending || a[0].Target != string(run.ID)+` reason="no one has used it for 12 hours"` {
		t.Fatalf("pause audit: %+v", a)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("the member's resume: %v", err)
	}
	if c.currentState() != "running" || e.sched.Warning(run.ID, "") != "" {
		t.Fatalf("after the resume: %q, warning %q", c.currentState(), e.sched.Warning(run.ID, ""))
	}
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil || e.sched.Warning(run.ID, "") != "" {
		t.Fatalf("a member's later pause shows the operator's reason: %v, %q", err, e.sched.Warning(run.ID, ""))
	}
}

func TestAReleaseEndsThePauseOfAHeldSessionWhoseSandboxWasRemoved(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	heldGone := func(task string) *supervised {
		t.Helper()
		run, _ := e.launchFake(t, task)
		if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 7"); err != nil {
			t.Fatalf("hold: %v", err)
		}
		e.sched.mu.Lock()
		entry := e.sched.runs[run.ID]
		e.sched.mu.Unlock()
		setGone(e.sched, entry, true)
		t.Cleanup(func() { setGone(e.sched, entry, false) })
		if !e.sched.Paused(run.ID) {
			t.Fatal("a held session with no sandbox does not show as paused")
		}
		return entry
	}

	run := heldGone("released").runID
	if err := e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if e.sched.Paused(run) {
		t.Fatal("the release left the hold's pause on a session with no sandbox")
	}
	if sc, err := e.sched.readSidecar(run); err != nil || sc.PersonPaused {
		t.Fatalf("sidecar after the release: %+v, %v", sc, err)
	}

	// A directory that is not empty in the record's place fails its write.
	run = heldGone("unwritable").runID
	record := e.sched.sidecarPath(run)
	if err := errors.Join(os.Remove(record), os.MkdirAll(filepath.Join(record, "in-the-way"), 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(record) })
	err := e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report withdrawn")
	if err == nil || !strings.Contains(err.Error(), "is released, but its pause is not ended") {
		t.Fatalf("release whose record could not be written: %v", err)
	}
	if _, held := e.sched.OperatorHold(run); held || !e.sched.Paused(run) {
		t.Fatalf("after the failed write: held %v, paused %v; want released and still paused", held, e.sched.Paused(run))
	}
}

func TestAHoldWaitsForTheSessionsARestartLeft(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withHolds)
	run, c := e.launchFake(t, "task")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	for what, call := range map[string]func() error{
		"a hold":    func() error { return e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 8") },
		"a pause":   func() error { return e.sched.PauseUnattended(ctx, run.ID, "report 8") },
		"a release": func() error { return e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{}, "report 8") },
	} {
		if err := call(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s before recovery ended: %v", what, err)
		}
	}
	stored, err := e.db.RunHolds(t.Context())
	if err != nil || len(stored) != 0 || len(holdAudits(t, e, "operator.hold")) != 0 || c.currentState() != "running" {
		t.Fatalf("a hold before recovery ended left %+v, %v, container %q", stored, err, c.currentState())
	}
}

func TestAHoldOfAStartingSessionFreezesItOnceItRuns(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	starting := func(intent *startIntent) {
		e.sched.mu.Lock()
		e.sched.runs[run.ID].starting = intent
		e.sched.mu.Unlock()
	}
	starting(&startIntent{})
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 9"); !errors.Is(err, ErrHoldNotFrozen) {
		t.Fatalf("hold of a starting session: %v", err)
	}
	if _, held := e.sched.OperatorHold(run.ID); !held || c.currentState() != "running" {
		t.Fatalf("while starting: held %v, %q", held, c.currentState())
	}
	starting(nil)
	e.sched.enforceOperatorHolds(ctx)
	if c.currentState() != "paused" || !e.sched.Paused(run.ID) || e.sched.Warning(run.ID, "") != "Paused by the operator: report 9" {
		t.Fatalf("after the sweep: %q, paused %v, warning %q", c.currentState(), e.sched.Paused(run.ID), e.sched.Warning(run.ID, ""))
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{}, "report withdrawn"); err != nil || c.currentState() != "running" {
		t.Fatalf("release: %v, %q", err, c.currentState())
	}
}

func TestAHoldSetWhileAReopenIsAllowedRefusesIt(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, _ := e.launchFake(t, "task")
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	var refusal *HeldError
	_, err := e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Allowed: func(*domain.Run) error {
		return e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 10")
	}})
	if !errors.As(err, &refusal) {
		t.Fatalf("reopen of a session held meanwhile: %v", err)
	}
	if after, err := e.db.GetRun(ctx, run.ID); err != nil || after.Status != domain.RunMerged {
		t.Fatalf("the refused reopen left the session %+v, %v", after, err)
	}
}

func TestDeletingAHeldSessionForgetsItsHold(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	ended := createStatusRun(t, e, domain.RunMerged)
	if err := e.sched.HoldForOperator(ctx, ended.ID, store.HoldProvider, "report 11"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.sched.DeleteRun(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if h, held := e.sched.OperatorHold(ended.ID); held || len(e.sched.OperatorHolds()) != 0 {
		t.Fatalf("hold of a deleted session: %+v", h)
	}
}

func TestStoppingTerminalsKeepsAPauseAndAHold(t *testing.T) {
	e := newTerminalTestEnv(t, withHolds)
	recovered(e.sched)
	rt := e.sched.cfg.Runtime.(*terminalTestRuntime)
	ctx := t.Context()
	personPaused := func(run domain.RunID) bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run].personPaused
	}

	paused, pc := e.launchFake(t, "paused")
	startTestTerminal(t, e, paused.ID, "server")
	if err := e.sched.Pause(ctx, paused.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.stopDevelopmentProcesses(ctx, paused.ID, e.sched.developmentContainer(paused.ID)); err != nil {
		t.Fatalf("stop a paused session's terminals: %v", err)
	}
	if pc.currentState() != "paused" || !personPaused(paused.ID) {
		t.Fatalf("after its terminals stopped: %q, its member's pause %v", pc.currentState(), personPaused(paused.ID))
	}

	held, hc := e.launchFake(t, "held")
	startTestTerminal(t, e, held.ID, "server")
	if err := e.sched.HoldForOperator(ctx, held.ID, store.HoldProvider, "report 12"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	resumes := rt.resumes.Load()
	_ = e.sched.stopDevelopmentProcesses(ctx, held.ID, e.sched.developmentContainer(held.ID))
	if rt.resumes.Load() != resumes || hc.currentState() != "paused" || !personPaused(held.ID) {
		t.Fatalf("stopping a held session's terminals: %d resumes, %q, paused %v", rt.resumes.Load()-resumes, hc.currentState(), personPaused(held.ID))
	}
}
