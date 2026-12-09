package scheduler

import (
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestSwitchSubscriptionWithFallbackOff(t *testing.T) {
	t.Parallel()
	e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP,
		domain.LaunchOptions{Fallback: domain.AccountFallback{Disabled: true}})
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
	if _, err = e.db.ShareAccount(ctx, e.member.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, run.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: usageLimitReason + "an earlier login", UsageLimit: true}
	e.sched.mu.Unlock()
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); err == nil || !strings.Contains(err.Error(), "off for automatic use") {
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
	if row.Account() != second || row.HarnessSessionID != originalSession || !row.Fallback.Disabled {
		t.Fatalf("session = %s, conversation %q, fallback %+v", row.Account(), row.HarnessSessionID, row.Fallback)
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
	e.sched.UseUsageFallback(UsageFallback{Usage: usage, AuthorizationMu: mu, Note: notes.post})
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the original conversation", func() bool {
		row, getErr := e.db.GetRun(ctx, run.ID)
		return getErr == nil && row.HarnessSessionID != ""
	})
	if _, err = e.db.ShareAccount(ctx, e.member.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, run.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	ran := e.moveGap(run.ID, mu, func() {
		if gapErr := e.db.SetAgentLoginAutomatic(ctx, e.member.ID, "claude", second.Login, false); gapErr != nil {
			panic(gapErr)
		}
	})
	if err = e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); err != nil {
		t.Fatalf("switch to a teammate's login that turned Automatic off after the old sandbox went: %v", err)
	}
	if !ran.Load() {
		t.Fatal("the gap never ran")
	}
	waitFor(t, "the conversation resumed on the teammate's login", func() bool {
		return len(rt.all()) == 2 && e.sched.acp.session(run.ID) != nil && e.sched.IdleEnhanced(run.ID)
	})
	if row, getErr := e.db.GetRun(ctx, run.ID); getErr != nil || row.Account() != second {
		t.Fatalf("session = %+v, %v; want it on %s", row, getErr, second)
	}
}
