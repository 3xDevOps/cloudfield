package scheduler

import (
	"errors"
	"strings"
	"testing"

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
		row, err := e.db.GetRun(ctx, run.ID)
		if err == nil {
			originalSession = row.HarnessSessionID
		}
		return originalSession != ""
	})
	if err := e.db.SetAgentLoginAutomatic(ctx, e.member.ID, "claude", second.Login, false); err != nil {
		t.Fatal(err)
	}
	choices, err := e.sched.SubscriptionChoices(ctx, run.ID, e.member.ID)
	if err != nil || len(choices) != 1 || choices[0].Account != second {
		t.Fatalf("choices = %v, %v; want second subscription", choices, err)
	}
	if err := e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("non-owner switch: %v", err)
	}
	if _, err := e.db.ShareAccount(ctx, e.member.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransferRun(ctx, run.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchSubscription(ctx, run.ID, e.owner.ID, second, admitNow); err == nil || !strings.Contains(err.Error(), "off for automatic use") {
		t.Fatalf("switch to a teammate's login with Automatic off after handoff: %v", err)
	}
	if err := e.db.TransferRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatal(err)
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
