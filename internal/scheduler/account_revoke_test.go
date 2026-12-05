package scheduler

import (
	"context"
	"errors"
	"maps"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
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

// heldRecheckStore holds a revoke recheck's read of the run, which it makes
// while it claims the session, until release is closed.
type heldRecheckStore struct {
	store.Store
	once          sync.Once
	held, release chan struct{}
}

func (s *heldRecheckStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	pcs := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pcs[:goruntime.Callers(2, pcs)])
	for more := true; more; {
		var frame goruntime.Frame
		frame, more = frames.Next()
		if strings.HasSuffix(frame.Function, ".leaveRevokedAccount") {
			s.once.Do(func() { close(s.held) })
			<-s.release
			break
		}
	}
	return s.Store.GetRun(ctx, id)
}

// A usage limit the agent hits while a revoke recheck holds Ada's session,
// which stays on her own account, is followed once the recheck lets go: the
// session moves to Grace's shared account instead of staying Working.
func TestAUsageLimitDuringARevokeRecheckIsFollowed(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.LaunchMode{domain.LaunchACP, domain.LaunchHeadless, domain.LaunchTUI} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			st := &heldRecheckStore{held: make(chan struct{}), release: make(chan struct{})}
			e, _, _ := newFallbackEnv(t, func(cfg *Config) {
				switch mode {
				case domain.LaunchACP:
					enhancedClaude(cfg)
				case domain.LaunchHeadless:
					cfg.Harnesses["codex"] = HarnessSpec{HeadlessArgs: []string{"fake-agent", "-p", "{task}"}, ACPArgs: []string{"acp-mock"}}
				case domain.LaunchTUI:
					delete(cfg.Harnesses, "claude")
				}
				st.Store = cfg.Store
				cfg.Store = st
			})
			e.share(t)
			e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
			harness, task := "claude", "fix it"
			switch mode {
			case domain.LaunchACP:
				task = ""
			case domain.LaunchHeadless:
				writeHomeFiles(t, e.ownerHome, ".codex/auth.json")
				e.sched.UseUsageFallback(UsageFallback{Usage: codexUsage{}, AuthorizationMu: &ctxlock.Mutex{}, Note: (&roomNotes{}).post})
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
			default:
				waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			e.sched.mu.Unlock()

			rechecked := make(chan struct{})
			go func() {
				defer close(rechecked)
				e.sched.leaveRevokedAccount(entry)
			}()
			<-st.held
			switch mode {
			case domain.LaunchTUI:
				if err = e.sched.ReportAgentState(t.Context(), run.ID, standardLimit(t)); err != nil {
					t.Fatal(err)
				}
			default:
				// As the session's turn-state callback does.
				e.sched.mu.Lock()
				e.sched.setUsageLimitLocked(entry, sessionLimit)
				e.sched.mu.Unlock()
				e.sched.acp.usageLimit(entry, e.sched.acp.current(run.ID), mode == domain.LaunchHeadless,
					acphost.TurnState{Reason: "error", Failed: errors.New(sessionLimit)}, sessionLimit)
			}
			close(st.release)
			<-rechecked

			waitFor(t, "the session on Grace's account", func() bool {
				row, err := e.db.GetRun(t.Context(), run.ID)
				return err == nil && row.AccountMemberID == e.owner.ID && !row.Status.Terminal()
			})
		})
	}
}
