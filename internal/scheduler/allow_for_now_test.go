package scheduler

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (e *testEnv) allowForNow(t *testing.T, hours int) {
	t.Helper()
	ctx := t.Context()
	state, err := e.db.MemberAllowForNow(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.SetAllowForNow(ctx, e.member.ID, store.AllowForNowChange{Was: state.Revision, Hours: hours, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
}

func TestAllowForNowOnlyAnswersNewRequestsAndDoesNotChangeLaunchPolicy(t *testing.T) {
	e, _ := newACPEnv(t)
	ctx := t.Context()
	launch := func() *domain.Run {
		t.Helper()
		r := e.launchClaude(t, acpmock.PromptAskPermission, domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
		e.opened(t, r.ID)
		return r
	}
	first := launch()
	waiting := e.waitToolPermission(t, first.ID)
	e.allowForNow(t, 1)
	if policy, err := e.sched.launchPrompts(ctx, e.member.ID, "omp", domain.LaunchOptions{PromptParent: first.ID}); err != nil || policy != domain.PermissionPromptsAsk {
		t.Fatalf("child policy = %s, %v", policy, err)
	}
	next := launch()
	waitItems(t, e.sched, next.ID, "temporary approval", assistantSaid("permission: allow"))
	if p := e.sched.ACPPending(first.ID); len(p) != 1 || p[0].ID != waiting.ID {
		t.Fatalf("pending request changed: %v", p)
	}
	e.allowForNow(t, 0)
	if _, err := e.sched.Inject(ctx, next.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitToolPermission(t, next.ID)
}

func TestAllowForNowCoversBackgroundACPAsk(t *testing.T) {
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	e.allowForNow(t, 1)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptAskPermission, enhancedAgent, domain.LaunchHeadless,
		domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	waitItems(t, e.sched, run.ID, "temporary background approval", assistantSaid("permission: allow"))
}

func TestAllowForNowAcrossSessionChanges(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	closed, standard := e.run(t, ""), e.run(t, "")
	for _, r := range []*domain.Run{closed, standard} {
		if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: r.ID, SetBy: e.member.ID,
			SetAt: time.Now(), Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientCLI}); err != nil {
			t.Fatal(err)
		}
	}
	e.allowForNow(t, 1)
	if !e.answered(closed.ID) || !e.answered(standard.ID) {
		t.Fatal("initial session choices")
	}
	e.close(t, closed)
	if err := e.db.SetRunMode(ctx, standard.ID, domain.LaunchTUI, false); err != nil {
		t.Fatal(err)
	}
	if ids, err := e.db.AllowForNowCandidates(ctx, e.member.ID); err != nil || len(ids) != 0 {
		t.Fatalf("session count = %d, %v", len(ids), err)
	}
	if e.answered(closed.ID) || e.answered(standard.ID) {
		t.Fatal("unexpected answer while inactive")
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, e.lib.ID, e.member.ID, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if err := EndLostAutoAllow(ctx, e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(ctx, e.lib.ID, e.member.ID, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, closed.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunMode(ctx, standard.ID, domain.LaunchACP, true); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*domain.Run{closed, standard} {
		if e.answered(r.ID) || !e.ended(t, r.ID, e.member.ID) {
			t.Error("unexpected choice after session change")
		}
	}
	if !e.answered(e.run(t, "").ID) {
		t.Fatal("new session did not use active timer")
	}
}

func TestAllowForNowHonorsControlTimelineAndRightsLoss(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	ctl := control.New(control.Config{})
	e.sched.cfg.Control = ctl
	r := e.run(t, "")
	if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: r.ID, SetBy: e.member.ID, SetAt: time.Now(), Client: domain.AutoAllowClientCLI, Source: domain.AutoAllowSourceLaunch}); err != nil {
		t.Fatal(err)
	}
	e.allowForNow(t, 8)
	held, _, err := ctl.Acquire(string(r.ID), string(e.bob.ID), "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	if e.answered(r.ID) {
		t.Fatal("approved with another controller")
	}
	if err = ctl.Release(string(r.ID), e.bob.ID, held.SessionID, held.Generation); err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.Bus = &failOnce{Bus: e.bus}
	if e.answered(r.ID) || !e.answered(r.ID) {
		t.Fatal("approval did not depend on a written timeline entry")
	}
	if err = e.db.RevokeWorkspaceGrant(ctx, e.lib.ID, e.member.ID, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if err = EndLostAutoAllow(ctx, e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	if err = e.db.GrantWorkspace(ctx, e.lib.ID, e.member.ID, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if e.answered(r.ID) || !e.ended(t, r.ID, e.member.ID) {
		t.Fatal("restoring access revived lost approval")
	}
	other := e.run(t, "")
	if err = e.db.TransferRun(ctx, other.ID, e.bob.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, other.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if e.answered(other.ID) {
		t.Fatal("approved after handoff")
	}
}
