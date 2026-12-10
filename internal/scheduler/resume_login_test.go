package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A resume that names another login builds the session a sandbox that
// mounts it, and never starts the sandbox the session kept, which mounts
// the login it leaves.
func TestAResumeOnAnotherLoginBuildsASandboxThatMountsIt(t *testing.T) {
	t.Parallel()
	for name, ttl := range map[string]time.Duration{"no kept sandbox": -time.Second, "a kept sandbox": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { cfg.RunContainerTTL = ttl })
			ctx := t.Context()
			run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "change login", "claude", domain.LaunchTUI, domain.LaunchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			startScheduler(t, e.sched)
			old := e.rt.byName(string(run.ID))
			if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunMerged)
			if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Account: &second}); err != nil {
				t.Fatalf("ResumeSession: %v", err)
			}
			waitAwake(t, e.sched, run.ID)
			built := e.rt.byName(string(run.ID))
			if built == nil || built == old || !e.mountsLogin(t, built.spec, second) {
				t.Fatal("the resumed session's sandbox is not a new one on the chosen login")
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || row.Account() != second {
				t.Fatalf("row = %+v, %v; want it on %s", row, err, second)
			}
			if segments, segErr := e.db.ListRunAccountSegments(ctx, run.ID); segErr != nil || len(segments) != 2 || segments[1].Reason != store.RunAccountManualReason {
				t.Fatalf("account segments = %+v, %v; want the change of login recorded", segments, segErr)
			}
		})
	}
}

// A build checks the account share as a launch does: a session on another
// member's account whose share was revoked while it had no sandbox shows a
// start error, and nothing starts on that account.
func TestABuildOnARevokedShareIsAStartError(t *testing.T) {
	t.Parallel()
	e, _, _ := newFallbackEnv(t, func(cfg *Config) { cfg.RunContainerTTL = -time.Second })
	e.share(t)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.owner.ID, "shared account", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool { return e.containerCount() == 0 })
	if _, err = e.db.RevokeAccountShare(ctx, e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitFor(t, "the start to fail", func() bool { return e.sched.Sandbox(run.ID).Error != "" })
	if got := e.sched.Sandbox(run.ID).Error; !strings.Contains(got, "check the account share") || e.containerCount() != 0 {
		t.Fatalf("start error = %q with %d sandboxes; want the share check's refusal and none", got, e.containerCount())
	}
}
