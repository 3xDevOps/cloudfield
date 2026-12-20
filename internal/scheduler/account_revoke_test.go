package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const continuedOnAda = "Your previous turn stopped because Grace revoked access to their account. The session continues on Ada's account. Continue the task where you stopped."

// launchOnGrace starts Ada's Enhanced run on Grace's shared account.
func (e *shareEnv) launchOnGrace(t *testing.T) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	return run
}

// revoke revokes Grace's share with Ada on a scheduler that has finished
// recovering, which these tests never Start.
func (e *shareEnv) revoke(t *testing.T) {
	t.Helper()
	if _, err := e.db.RevokeAccountShare(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	e.sched.RevokeAccount(e.owner.ID, e.member.ID)
}

// revokeNow revokes Grace's share with Ada and runs the revoke's pass over
// every run before it returns, so a run it cannot claim yet is left to
// whatever checks the share later.
func (e *shareEnv) revokeNow(t *testing.T) {
	t.Helper()
	if _, err := e.db.RevokeAccountShare(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Error(err)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	e.sched.mu.Lock()
	entries := slices.Collect(maps.Values(e.sched.runs))
	e.sched.mu.Unlock()
	for _, entry := range entries {
		e.sched.leaveRevokedAccount(entry)
	}
}

func (e *shareEnv) assertMovedToAda(t *testing.T, rt *acpRuntime, run domain.RunID, notes *roomNotes, note int) {
	t.Helper()
	waitFor(t, "the session on Ada's account", func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		return err == nil && row.AccountMemberID == e.member.ID
	})
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.Status.Terminal() {
		t.Fatalf("moved run = %+v, %v; want it live", row, err)
	}
	segments, err := e.db.ListRunAccountSegments(t.Context(), run)
	if err != nil || len(segments) != 2 || segments[0].AccountMemberID != e.owner.ID || segments[0].Reason != store.RunAccountLaunchReason ||
		segments[1].AccountMemberID != e.member.ID || segments[1].Reason != revokedSegment {
		t.Fatalf("segments = %+v, %v", segments, err)
	}
	waitFor(t, "the room note", func() bool {
		all := notes.all()
		return len(all) > note && all[note] == "Continued on Ada's account because Grace revoked access to their account."
	})
	c := e.rt.byName(string(run))
	if c == nil || c.spec.Env["AETHER_ACCOUNT_MEMBER_ID"] != string(e.member.ID) {
		t.Fatalf("new container = %+v, want it on Ada's account", c)
	}
	e.assertOwnerExposedOnlyAt(t, c.spec)
	waitFor(t, "the continuation prompt", func() bool {
		execs := rt.all()
		prompts := execs[len(execs)-1].wire.prompts(t)
		return len(prompts) == 1 && prompts[0][0].Text != nil && prompts[0][0].Text.Text == continuedOnAda
	})
}

func TestRevokeMovesALiveRunToTheLaunchersOwnAccount(t *testing.T) {
	t.Parallel()
	e, rt, notes := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	run := e.launchOnGrace(t)
	first := e.rt.byName(string(run.ID))

	e.revoke(t)

	e.assertMovedToAda(t, rt, run.ID, notes, 0)
	if e.rt.byName(string(run.ID)) == first || e.containerCount() != 1 {
		t.Fatalf("%d containers, want only the session's new one", e.containerCount())
	}
	waitFor(t, "the move settled on Ada's login", func() bool {
		sc, err := e.sched.readSidecar(run.ID)
		return err == nil && sc.AccountSwap == nil
	})

	// A second revoke job queued before the move finished finds the run
	// already off Grace's account and leaves it.
	moved := e.rt.byName(string(run.ID))
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	e.sched.leaveRevokedAccount(entry)
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status.Terminal() || row.AccountMemberID != e.member.ID || e.rt.byName(string(run.ID)) != moved {
		t.Fatalf("run after a stale revoke = %+v, %v; want it kept on Ada's account", row, err)
	}
	e.sched.mu.Lock()
	claimed := entry.moving || entry.finalizing
	e.sched.mu.Unlock()
	if claimed {
		t.Fatal("a stale revoke kept its claim on the run")
	}
}

func TestRevokeStopsARunNoOtherAccountCanTake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		setup        func(*shareEnv, domain.RunID)
	}{
		{"no account", "account share revoked: Grace revoked access to their account; no other account can run claude", func(e *shareEnv, _ domain.RunID) {
			e.sched.UseUsageFallback(UsageFallback{Usage: claudeUsage{e.member.ID: 100}, AuthorizationMu: &ctxlock.Mutex{}, Note: (&roomNotes{}).post})
		}},
		{"from before narrowed shares", "account share revoked: Grace revoked access to their account; cannot continue on another account: the session predates narrowed account shares, and its container mounts the account owner's whole home", func(e *shareEnv, run domain.RunID) {
			e.clearHomeMember(t, run)
		}},
		{"paused", "account share revoked: Grace revoked access to their account; cannot continue on another account: the session is paused", func(e *shareEnv, run domain.RunID) {
			if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _, notes := newFallbackEnv(t, enhancedClaude)
			e.share(t)
			run := e.launchOnGrace(t)
			tc.setup(e, run.ID)

			e.revoke(t)

			got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
			if got.Reason != tc.reason || got.AccountMemberID != e.owner.ID || len(notes.all()) != 0 {
				t.Fatalf("run = reason %q account %s, want %q on Grace's account", got.Reason, got.AccountMemberID, tc.reason)
			}
			waitFor(t, "the container removed", func() bool { return e.rt.byName(string(run.ID)) == nil })
		})
	}
}

// A revoke touches only runs on the revoked account that the revoked member
// may no longer use: Ada's run on her own account, her own-account run handed
// to Lin, who has no share of Ada's, and Lin's on Grace's, still shared with
// Lin, keep their containers, through the sweep too.
func TestRevokeLeavesOtherRunsAlone(t *testing.T) {
	t.Parallel()
	e, _, notes := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	lin := e.addRecipient(t)
	if _, err := e.db.ShareAccount(t.Context(), e.owner.ID, lin.ID); err != nil {
		t.Fatal(err)
	}
	own, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "own", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.sched.Launch(t.Context(), e.ws.ID, lin.ID, e.owner.ID, "lin's", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	handed, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "handed", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransferRunWithHandoff(t.Context(), &store.HandoffOutbox{
		ID: "handoff-test", WorkspaceID: e.ws.ID, RunID: handed.ID, ActorID: e.member.ID,
		FromMemberID: e.member.ID, ToMemberID: lin.ID,
		EvidenceState: store.HandoffEvidencePending, PublicationState: store.HandoffPublicationPending,
	}); err != nil {
		t.Fatal(err)
	}
	containers := map[domain.RunID]*fakeContainer{own.ID: e.rt.byName(string(own.ID)), other.ID: e.rt.byName(string(other.ID)), handed.ID: e.rt.byName(string(handed.ID))}

	e.revoke(t)
	e.sched.leaveRevokedAccounts(t.Context(), nil)
	time.Sleep(100 * time.Millisecond)

	for id, want := range map[domain.RunID]domain.MemberID{own.ID: e.member.ID, other.ID: e.owner.ID, handed.ID: e.member.ID} {
		row, err := e.db.GetRun(t.Context(), id)
		if err != nil || row.Status != domain.RunRunning || row.AccountMember() != want {
			t.Fatalf("run %s = %+v, %v; want it running on %s", id, row, err, want)
		}
		if c := e.rt.byName(string(id)); c != containers[id] || c.currentState() != "running" {
			t.Fatalf("run %s lost its container", id)
		}
	}
	if len(notes.all()) != 0 {
		t.Fatalf("notes = %v, want no move", notes.all())
	}
}

// After a revoke moved Ada's run off Grace's account, Grace can share it again:
// a new run launches on it and stays there until the next revoke.
func TestShareAgainAfterARevoke(t *testing.T) {
	t.Parallel()
	e, rt, notes := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	first := e.launchOnGrace(t)
	e.revoke(t)
	e.assertMovedToAda(t, rt, first.ID, notes, 0)

	e.share(t)
	second := e.launchOnGrace(t)
	container := e.rt.byName(string(second.ID))
	e.sched.leaveRevokedAccounts(t.Context(), nil)
	time.Sleep(100 * time.Millisecond)
	if row, err := e.db.GetRun(t.Context(), second.ID); err != nil || row.AccountMemberID != e.owner.ID || e.rt.byName(string(second.ID)) != container {
		t.Fatalf("run on the shared-again account = %+v, %v; want it kept on Grace's account", row, err)
	}

	e.revoke(t)
	e.assertMovedToAda(t, rt, second.ID, notes, 1)
	if row, err := e.db.GetRun(t.Context(), first.ID); err != nil || row.AccountMemberID != e.member.ID {
		t.Fatalf("first run = %+v, %v; want it still on Ada's account", row, err)
	}
	if !slices.Equal(notes.all()[:1], []string{"Continued on Ada's account because Grace revoked access to their account."}) {
		t.Fatalf("notes = %v", notes.all())
	}
}

// A revoke whose move the server never started, as when it stopped first,
// is found by the sweep.
func TestSweepMovesARunOnARevokedAccount(t *testing.T) {
	t.Parallel()
	e, rt, notes := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	run := e.launchOnGrace(t)
	if _, err := e.db.RevokeAccountShare(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}

	e.sched.leaveRevokedAccounts(t.Context(), nil)

	e.assertMovedToAda(t, rt, run.ID, notes, 0)
}

// A revoke that commits while Ada's launch on Grace's account is creating
// its container finds no container to move, and the sweep that would catch
// it later runs only on a started scheduler. The launch itself moves the run
// off Grace's account once it is running.
func TestRevokeDuringLaunchMovesTheRunOnceItRuns(t *testing.T) {
	t.Parallel()
	e, rt, notes := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	var once sync.Once
	e.rt.createHook = func() { once.Do(func() { e.revokeNow(t) }) }

	run := e.launchOnGrace(t)

	e.assertMovedToAda(t, rt, run.ID, notes, 0)
}

// A revoke that commits while Ada's launch on Grace's account prepares its
// checkout refuses the launch with the revoke before any container exists.
func TestRevokeBeforeTheContainerRefusesTheLaunch(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	e.git.createHook = func(domain.RunID) {
		if _, err := e.db.RevokeAccountShare(t.Context(), e.owner.ID, e.member.ID); err != nil {
			t.Error(err)
		}
	}

	_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "revoked", "claude", domain.LaunchACP)
	if err == nil || !strings.Contains(err.Error(), "check the account share") {
		t.Fatalf("Launch = %v, want a refusal from the share check", err)
	}
	if n := e.containerCount(); n != 0 {
		t.Fatalf("%d containers, want none started with Grace's login", n)
	}
}

// A revoke that commits while a usage move takes Ada's run onto Grace's
// account finds the run mid-move and leaves it; the move itself then takes
// the run off Grace's account again.
func TestRevokeDuringAMoveOntoTheAccountLeavesIt(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	var once sync.Once
	e.rt.createHook = func() { once.Do(func() { e.revokeNow(t) }) }

	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)

	waitFor(t, "the run off Grace's revoked account", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil {
			return false
		}
		if row.Status == domain.RunFailed {
			return strings.HasPrefix(row.Reason, revokedReason)
		}
		segments, err := e.db.ListRunAccountSegments(t.Context(), run.ID)
		return err == nil && len(segments) == 3 && segments[2].Reason == revokedSegment
	})
}

// heldRecheckStore holds each revoke recheck's read of the run, which it
// makes while it claims the session, until the test lets it go or ends.
type heldRecheckStore struct {
	store.Store
	held, release, free chan struct{}
}

func (s *heldRecheckStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if calledFrom("leaveRevokedAccount") {
		select {
		case s.held <- struct{}{}:
			select {
			case <-s.release:
			case <-s.free:
			}
		case <-s.free:
		}
	}
	return s.Store.GetRun(ctx, id)
}

// recheck starts a revoke recheck of entry and returns once it holds the
// session; done lets it go and waits for it to end. A recheck that does not
// claim the session fails the test and returns nil.
func (s *heldRecheckStore) recheck(t *testing.T, sched *Scheduler, entry *supervised) (done func()) {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		sched.leaveRevokedAccount(entry)
	}()
	select {
	case <-s.held:
	case <-ended:
		t.Error("the recheck did not claim the session")
		return nil
	case <-time.After(waitTimeout):
		t.Error("the recheck did not reach its read of the run")
		return nil
	}
	return func() {
		s.release <- struct{}{}
		<-ended
	}
}

func calledFrom(function string) bool {
	pcs := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pcs[:goruntime.Callers(2, pcs)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, "."+function) {
			return true
		}
		if !more {
			return false
		}
	}
}

// newRecheckEnv is newFallbackEnv past recovery, with Grace's account shared
// when shared is set, whose store holds every revoke recheck.
func newRecheckEnv(t *testing.T, shared bool, mutate func(*Config)) (*shareEnv, *heldRecheckStore, *roomNotes) {
	t.Helper()
	st := &heldRecheckStore{held: make(chan struct{}), release: make(chan struct{}), free: make(chan struct{})}
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		mutate(cfg)
		st.Store = cfg.Store
		cfg.Store = st
	})
	t.Cleanup(func() { close(st.free) })
	if shared {
		e.share(t)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	return e, st, notes
}

// hitLimit ends the turn of the Enhanced or Background session's agent on
// Ada's usage limit, as its turn-state callback does.
func (e *shareEnv) hitLimit(entry *supervised) {
	e.sched.mu.Lock()
	e.sched.setUsageLimitLocked(entry, sessionLimit)
	oneShot := entry.launchMode == domain.LaunchHeadless
	e.sched.mu.Unlock()
	e.sched.acp.usageLimit(entry, e.sched.acp.current(entry.runID), oneShot,
		acphost.TurnState{Reason: "error", Failed: errors.New(sessionLimit)}, sessionLimit)
}

// waitContinuedOnGrace waits until run's session continues on Grace's
// account. The move posts its room note only once the replacement has
// started and, for an Enhanced or Background session, its agent session
// opened. The continuation turn may have ended by then: an Enhanced session
// parks after it and a Background session completes, so the run is only
// briefly running.
func (e *shareEnv) waitContinuedOnGrace(t *testing.T, run *domain.Run, notes *roomNotes) {
	t.Helper()
	var last string
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("last seen: %s", last)
		}
	})
	waitFor(t, "the session continued on Grace's account", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil {
			last = err.Error()
			return false
		}
		last = fmt.Sprintf("run %s on %s, reason %q, room notes %q", row.Status, row.AccountMemberID, row.Reason, notes.all())
		ended := row.Status == domain.RunNeedsAttention && run.Mode == domain.LaunchACP ||
			row.Status == domain.RunCompleted && run.Mode == domain.LaunchHeadless
		return row.AccountMemberID == e.owner.ID && (row.Status == domain.RunRunning || ended) &&
			slices.Equal(notes.all(), []string{"Continued on Grace's account because Ada's usage ran out."})
	})
}

// A usage limit the agent hits while a revoke recheck holds Ada's session,
// which stays on her own account, is followed once the recheck lets go: the
// session moves to Grace's shared account instead of staying Working.
func TestAUsageLimitDuringARevokeRecheckIsFollowed(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.LaunchMode{domain.LaunchACP, domain.LaunchHeadless, domain.LaunchTUI} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			e, st, notes := newRecheckEnv(t, true, func(cfg *Config) {
				switch mode {
				case domain.LaunchACP:
					enhancedClaude(cfg)
				case domain.LaunchHeadless:
					cfg.Harnesses["codex"] = HarnessSpec{HeadlessArgs: []string{"fake-agent", "-p", "{task}"}, ACPArgs: []string{"acp-mock"}}
				case domain.LaunchTUI:
					delete(cfg.Harnesses, "claude")
				}
			})
			harness, task := "claude", "fix it"
			switch mode {
			case domain.LaunchACP:
				task = ""
			case domain.LaunchHeadless:
				writeHomeFiles(t, e.ownerHome, ".codex/auth.json")
				e.sched.UseUsageFallback(UsageFallback{Usage: codexUsage{}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
				harness, task = "codex", acpmock.PromptWait
			}
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, harness, mode)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case domain.LaunchTUI:
				if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
					t.Fatal(err)
				}
			case domain.LaunchHeadless:
				// The limit ends a turn that has started: the turn's start,
				// accepted after the recheck lets go, would be a newer report
				// that drops the held limit.
				waitFor(t, "the task's turn started", func() bool {
					e.sched.mu.Lock()
					defer e.sched.mu.Unlock()
					entry := e.sched.runs[run.ID]
					return entry != nil && entry.agentReport.State == agentstatus.Working
				})
			default:
				waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			e.sched.mu.Unlock()

			done := st.recheck(t, e.sched, entry)
			if done == nil {
				t.FailNow()
			}
			if mode == domain.LaunchTUI {
				if err = e.sched.ReportAgentState(t.Context(), run.ID, standardLimit(t)); err != nil {
					t.Fatal(err)
				}
			} else {
				e.hitLimit(entry)
			}
			done()
			e.waitContinuedOnGrace(t, run, notes)
		})
	}
}

// A Standard session's limit report held by a revoke recheck ends as one
// reported after it would: the move resumes the conversation the report
// names, and a session that cannot move closes the question the report
// replaced.
func TestAHeldStandardLimitEndsAsOneReportedAfterTheRecheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"new conversation", "closed question"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			e, st, notes := newRecheckEnv(t, tc == "new conversation", func(cfg *Config) { delete(cfg.Harnesses, "claude") })
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
				t.Fatal(err)
			}
			if err = e.sched.ReportAgentState(t.Context(), run.ID, permissionInput("open")); err != nil {
				t.Fatal(err)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			e.sched.mu.Unlock()
			limit := standardLimit(t)
			limit.SessionID = "sess-2"
			limit.InputUpdates = []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}

			done := st.recheck(t, e.sched, entry)
			if done == nil {
				t.FailNow()
			}
			if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
				t.Fatal(err)
			}
			done()

			if tc == "new conversation" {
				e.waitContinuedOnGrace(t, run, notes)
				cmd := e.rt.byName(string(run.ID)).spec.Command
				agent := cmd[slices.Index(cmd, "aether-run-supervisor")+1:]
				if i := slices.Index(agent, "--resume"); i < 0 || i+1 >= len(agent) || agent[i+1] != "sess-2" {
					t.Fatalf("replacement agent %q; want it to resume sess-2", agent)
				}
				return
			}
			waitFor(t, "the session parked on its limit", func() bool {
				row, err := e.db.GetRun(t.Context(), run.ID)
				return err == nil && row.Status == domain.RunNeedsAttention &&
					row.Reason == "Usage limit reached on Ada's account; no other account is shared to fall back on"
			})
			if opened := e.sched.InputOpened(run.ID); len(opened) != 0 {
				t.Fatalf("open requests %v; want the question the report replaced closed", opened)
			}
		})
	}
}

// A second revoke recheck that claims the session while the first, which
// held back its usage limit, still probes the container on letting go does
// not lose the limit: the session moves to Grace's account.
func TestAUsageLimitHeldAcrossTwoRevokeRechecksIsFollowed(t *testing.T) {
	t.Parallel()
	e, st, notes := newRecheckEnv(t, true, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	first := st.recheck(t, e.sched, entry)
	if first == nil {
		t.FailNow()
	}
	e.hitLimit(entry)
	var second func()
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.waitHook = func() {
		if calledFrom("releaseMoveClaim") {
			once.Do(func() { second = st.recheck(t, e.sched, entry) })
		}
	}
	e.rt.mu.Unlock()
	first()
	if second == nil {
		t.Fatal("no second recheck claimed the session")
	}
	second()
	e.waitContinuedOnGrace(t, run, notes)
}

// Reports a Standard session's agent sends while a released revoke recheck
// still probes the container are newer than the limit report the recheck
// held, which is dropped: the session keeps the new conversation and its
// question, and is not moved for the earlier turn's limit.
func TestAReportDuringTheRecheckReleaseSupersedesTheHeldLimit(t *testing.T) {
	t.Parallel()
	e, st, _ := newRecheckEnv(t, false, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	limit := standardLimit(t)
	limit.InputUpdates = []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}

	done := st.recheck(t, e.sched, entry)
	if done == nil {
		t.FailNow()
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	var reported error
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.waitHook = func() {
		if calledFrom("releaseMoveClaim") {
			once.Do(func() {
				reported = errors.Join(
					e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true, SessionID: "sess-2"}),
					e.sched.ReportAgentState(t.Context(), run.ID, permissionInput("open")))
			})
		}
	}
	e.rt.mu.Unlock()
	done()
	if reported != nil {
		t.Fatal(reported)
	}
	e.sched.mu.Lock()
	session, mark := entry.agentSessionID, entry.usageLimit
	e.sched.mu.Unlock()
	if opened := e.sched.InputOpened(run.ID); session != "sess-2" || mark != "" || len(opened) != 1 {
		t.Fatalf("session %q, usage limit %q, open requests %v; want sess-2, none and the new question", session, mark, opened)
	}
}

// A revoke recheck that claims an Enhanced session while the move for a
// limit another recheck held finds no account, which would refuse the stop,
// follows the limit once it lets go: the session stops on its limit.
func TestANoFallbackStopDuringARecheckIsFollowed(t *testing.T) {
	t.Parallel()
	e, st, _ := newRecheckEnv(t, false, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	first := st.recheck(t, e.sched, entry)
	if first == nil {
		t.FailNow()
	}
	e.hitLimit(entry)
	claimed := make(chan func(), 1)
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.waitHook = func() {
		if calledFrom("continueLiveRun") {
			once.Do(func() { claimed <- st.recheck(t, e.sched, entry) })
		}
	}
	e.rt.mu.Unlock()
	first()
	var second func()
	select {
	case second = <-claimed:
	case <-time.After(waitTimeout):
		t.Fatal("the limit's move never let go of the session")
	}
	if second == nil {
		t.FailNow()
	}
	// The move's stop has been refused, or held, once its handler returned.
	waitFor(t, "the limit's handler to return", func() bool {
		buf := make([]byte, 1<<22)
		return !strings.Contains(string(buf[:goruntime.Stack(buf, true)]), ".(*acpDriver).usageLimit(")
	})
	second()
	waitFor(t, "the session stopped on its limit", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Status == domain.RunNeedsAttention &&
			row.Reason == "Usage limit reached on Ada's account; no other account is shared to fall back on"
	})
}

// A turn sent to an Enhanced session while a released revoke recheck still
// probes the container is newer than the limit the recheck held, which is
// dropped: the new turn is not moved to Grace's account.
func TestATurnDuringTheRecheckReleaseSupersedesTheHeldLimit(t *testing.T) {
	t.Parallel()
	e, st, _ := newRecheckEnv(t, true, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	old := entry.containerID
	e.sched.mu.Unlock()

	done := st.recheck(t, e.sched, entry)
	if done == nil {
		t.FailNow()
	}
	e.hitLimit(entry)
	var injected error
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.waitHook = func() {
		if calledFrom("releaseMoveClaim") {
			once.Do(func() {
				// Off the recheck's stack, whose run reads the store holds.
				sent := make(chan struct{})
				go func() {
					defer close(sent)
					_, injected = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil)
				}()
				<-sent
				for deadline := time.Now().Add(waitTimeout); ; time.Sleep(time.Millisecond) {
					e.sched.mu.Lock()
					working := entry.agentReport.State == agentstatus.Working
					e.sched.mu.Unlock()
					if working {
						break
					}
					if time.Now().After(deadline) {
						t.Error("the new turn was not accepted")
						break
					}
				}
			})
		}
	}
	e.rt.mu.Unlock()
	done()
	if injected != nil {
		t.Fatal(injected)
	}
	e.sched.mu.Lock()
	mark, cid := entry.usageLimit, entry.containerID
	e.sched.mu.Unlock()
	if mark != "" || cid != old {
		t.Fatalf("usage limit %q, container %s; want no limit followed and container %s kept", mark, cid, old)
	}
}

// A revoke recheck that claims and releases a Standard session with nothing
// held, while another recheck's release still probes the container, leaves
// that release's held limit to be followed: the session moves to Grace's
// account.
func TestARecheckWithNothingHeldKeepsAnotherReleasesLimit(t *testing.T) {
	t.Parallel()
	e, st, notes := newRecheckEnv(t, true, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	first := st.recheck(t, e.sched, entry)
	if first == nil {
		t.FailNow()
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, standardLimit(t)); err != nil {
		t.Fatal(err)
	}
	// The second recheck's own release waits inside this hook too, so a
	// sync.Once would block it on the first call.
	var started atomic.Bool
	e.rt.mu.Lock()
	e.rt.waitHook = func() {
		if calledFrom("releaseMoveClaim") && started.CompareAndSwap(false, true) {
			if second := st.recheck(t, e.sched, entry); second != nil {
				second()
			}
		}
	}
	e.rt.mu.Unlock()
	first()
	e.waitContinuedOnGrace(t, run, notes)
}
