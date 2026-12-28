package scheduler

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestSwitchSubscriptionBetweenPersonalLogins(t *testing.T) {
	t.Parallel()
	e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	var originalSession string
	waitFor(t, "the original conversation", func() bool {
		row, getErr := e.db.GetRun(ctx, run.ID)
		if getErr == nil {
			originalSession = row.HarnessSessionID
		}
		return originalSession != ""
	})
	if err = e.db.SetAgentLoginAutomatic(ctx, e.member.ID, "claude", second.Login, false); err != nil {
		t.Fatal(err)
	}
	console := e.addLogin(t, e.member.ID, "lgn-console000", "console", "")
	choices, err := e.sched.SubscriptionChoices(ctx, run.ID, e.member.ID)
	if err != nil || len(choices) != 2 || choices[0].Account != second || choices[0].Refusal != "" ||
		choices[1].Account != console || !strings.Contains(choices[1].Refusal, "billed per use") {
		t.Fatalf("choices = %+v, %v; want second, then the console login refused with its reason", choices, err)
	}
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("non-owner switch: %v", err)
	}
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, domain.AccountOf(e.owner.ID), admitNow); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("switch to another member's login: %v", err)
	}
	if err = e.db.TransferRun(ctx, run.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: usageLimitReason + "an earlier login", UsageLimit: true}
	e.sched.mu.Unlock()
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("switch to a teammate's login with Automatic off after handoff: %v", err)
	}
	e.sched.mu.Lock()
	stale := entry.usageLimit
	e.sched.mu.Unlock()
	if stale != "" {
		t.Fatalf("a refused switch replayed a usage limit held before it: %q", stale)
	}
	if err = e.db.TransferRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, needsInputReasonPrefix+"Which database should I use?", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the conversation resumed on the new login", func() bool {
		return len(rt.all()) == 2 && e.sched.acp.session(run.ID) != nil && e.sched.IdleEnhanced(run.ID)
	})
	if sent := sentPrompts(t, rt.all()[1]); len(sent) != 0 {
		t.Fatalf("the agent waiting on its owner was prompted %q after the switch", sent)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Account() != second || row.HarnessSessionID != originalSession {
		t.Fatalf("session = %s, conversation %q", row.Account(), row.HarnessSessionID)
	}
	if len(rt.all()) != 2 || !e.mountsLogin(t, e.rt.byName(string(run.ID)).spec, second) {
		t.Fatal("replacement did not mount the chosen login")
	}
	segments, err := e.db.ListRunAccountSegments(ctx, run.ID)
	if err != nil || len(segments) != 2 || segments[1].Reason != store.RunAccountManualReason {
		t.Fatalf("account segments = %+v, %v", segments, err)
	}
}

func TestSwitchSubscriptionLandsWhenTheLoginTurnsAutomaticOffMidMove(t *testing.T) {
	t.Parallel()
	e, rt, notes, usage, second := newLoginMoveEnv(t, enhancedClaude)
	mu := &ctxlock.Mutex{}
	e.sched.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: mu, Note: notes.post})
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the original conversation", func() bool {
		row, getErr := e.db.GetRun(ctx, run.ID)
		return getErr == nil && row.HarnessSessionID != ""
	})
	ran := e.moveGap(run.ID, mu, func() {
		if gapErr := e.db.SetAgentLoginAutomatic(ctx, e.member.ID, "claude", second.Login, false); gapErr != nil {
			panic(gapErr)
		}
	})
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatalf("switch to a login that turned Automatic off after the old sandbox went: %v", err)
	}
	if !ran.Load() {
		t.Fatal("the gap never ran")
	}
	waitFor(t, "the conversation resumed on the chosen login", func() bool {
		return len(rt.all()) == 2 && e.sched.acp.session(run.ID) != nil && e.sched.IdleEnhanced(run.ID)
	})
	if row, getErr := e.db.GetRun(ctx, run.ID); getErr != nil || row.Account() != second {
		t.Fatalf("session = %+v, %v; want it on %s", row, getErr, second)
	}
}

// An open session whose sandbox is gone mounts no login: the login it
// records can be removed or signed in again, its owner switches it to
// another login by a write to its row alone, and the sandbox built for it
// next mounts that login and holds it.
func TestASessionWithNoSandboxDoesNotHoldItsLogin(t *testing.T) {
	t.Parallel()
	e, rt, _, _, second := newLoginMoveEnv(t, func(*Config) {})
	ctx := t.Context()
	first := domain.AccountOf(e.member.ID)
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "hold a login", "claude", domain.LaunchTUI, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	startScheduler(t, e.sched)
	inUse := func(login domain.Account) bool {
		t.Helper()
		var sessions map[domain.RunID]domain.MemberID
		waitFor(t, "the sessions on the login", func() bool {
			sessions, err = e.sched.LoginInUse(ctx, login, "claude")
			return err == nil
		})
		return sessions[run.ID] == e.member.ID
	}
	if !inUse(first) {
		t.Fatal("the running session does not hold the login it mounts")
	}
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e.testEnv, run.ID)
	if inUse(first) {
		t.Fatal("an open session with no sandbox holds the login it records")
	}
	made := len(rt.all())
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatalf("switch of a session with no sandbox: %v", err)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Account() != second || row.SandboxReleasedAt == nil || len(rt.all()) != made {
		t.Fatalf("after the switch: row %+v, %v, %d sandboxes made; want it on %s with no sandbox built", row, err, len(rt.all())-made, second)
	}
	if segments, segErr := e.db.ListRunAccountSegments(ctx, run.ID); segErr != nil || len(segments) != 2 || segments[1].Reason != store.RunAccountManualReason {
		t.Fatalf("account segments = %+v, %v; want the owner's switch recorded", segments, segErr)
	}
	if inUse(second) {
		t.Fatal("a session with no sandbox holds the login it was switched to")
	}
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err == nil || !strings.Contains(err.Error(), "already on that subscription") {
		t.Fatalf("switch to the login the session is on = %v; want refused", err)
	}
	if err = e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	if !e.mountsLogin(t, e.rt.byName(string(run.ID)).spec, second) || !inUse(second) {
		t.Fatal("the sandbox built after the switch does not mount and hold the chosen login")
	}
}

// A finished session's agent cut off in a turn by a switch of login is
// told to go on, though the session showed its success throughout.
func TestSwitchSubscriptionContinuesATurnUnderASuccess(t *testing.T) {
	t.Parallel()
	e, rt, notes, usage, second := newLoginMoveEnv(t, enhancedClaude)
	e.sched.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err = e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	finished := func() bool {
		row, getErr := e.db.GetRun(ctx, run.ID)
		return getErr == nil && row.AwaitsReview(false)
	}
	waitFor(t, "Finished: review", finished)
	if err = e.sched.WakeEnhanced(ctx, run.ID, acpmock.PromptWait); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the notice's turn", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.worksUnderSuccessLocked(e.sched.runs[run.ID])
	})
	if !finished() {
		t.Fatal("the notice's turn set the success aside")
	}
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn to go on under the new login", func() bool {
		return len(rt.all()) == 2 && len(sentPrompts(t, rt.all()[1])) != 0
	})
}

// A launcher who changed their git email since launch gets a replacement
// that commits under the new address, and the run records that address as
// its own, so it is not also listed as a co-author.
func TestMoveRecordsTheReplacementsGitAuthor(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	if err = e.db.UpdateMemberGitIdentity(t.Context(), e.member.ID, "Ada Lovelace", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	e.switchLogin(t, run.ID, second)
	spec := e.rt.byName(string(run.ID)).spec
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || spec.Env["GIT_AUTHOR_EMAIL"] != "ada@example.com" || sc.GitAuthorEmail != "ada@example.com" {
		t.Fatalf("replacement commits as %q, session records %q, %v; want both the new address", spec.Env["GIT_AUTHOR_EMAIL"], sc.GitAuthorEmail, err)
	}
}
