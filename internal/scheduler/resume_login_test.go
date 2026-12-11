package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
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

// A session from before account shares were narrowed records no home
// member, so a sandbox built for it mounts its account owner's whole home:
// a resume that would mount another member's account is refused, and the
// session stays ended.
func TestALegacySessionNeverResumesOnAnotherMembersHome(t *testing.T) {
	t.Parallel()
	for name, launchedOnOwner := range map[string]bool{"launched on the owner's account": true, "resumed on the owner's login": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newShareEnv(t, func(cfg *Config) { cfg.RunContainerTTL = -time.Second })
			ctx := t.Context()
			if _, err := e.db.ShareAccount(ctx, e.owner.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			account, owners := e.member.ID, domain.AccountOf(e.owner.ID)
			var opts ResumeOptions
			if launchedOnOwner {
				account = e.owner.ID
			} else {
				opts.Account = &owners
			}
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, account, "legacy", "fake", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the ended session's sandbox removed", func() bool { return e.containerCount() == 0 })
			e.waitStoreStatus(t, run.ID, domain.RunMerged)
			e.clearHomeMember(t, run.ID)
			if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, opts); err == nil || !strings.Contains(err.Error(), "predates the narrowed account share") {
				t.Fatalf("ResumeSession = %v; want it refused", err)
			}
			if row, rowErr := e.db.GetRun(ctx, run.ID); rowErr != nil || row.Status != domain.RunMerged || row.AccountMember() != account || e.containerCount() != 0 {
				t.Fatalf("after the refusal: row %+v, %v, %d sandboxes; want it ended on its account, with none", row, rowErr, e.containerCount())
			}
		})
	}
}

// An open session from that time whose sandbox is gone gets no new one on
// another member's account either: the build is refused, and the refusal is
// the session's start error.
func TestALegacySessionWithNoSandboxGetsNoNewOneOnAnotherMembersHome(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t, nil)
	ctx := t.Context()
	run, err := e.launch(t, "fake")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session's sandbox", func() bool { return e.containerCount() == 1 })
	e.clearHomeMember(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	cid := entry.containerID
	e.sched.mu.Unlock()
	e.rt.mu.Lock()
	delete(e.rt.containers, cid)
	e.rt.mu.Unlock()
	e.sched.sandboxGone(entry, nil)
	const refusal = "predates the narrowed account share"
	if err = e.sched.Resume(ctx, run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("Resume = %v; want the build refused", err)
	}
	if sandbox := e.sched.Sandbox(run.ID); !strings.Contains(sandbox.Error, refusal) || e.containerCount() != 0 {
		t.Fatalf("after the refusal: sandbox %+v, %d sandboxes; want none, with the refusal", sandbox, e.containerCount())
	}
}

// A resume on another login that the live-session limit refuses keeps the
// sandbox the session kept, to resume in once a slot is free.
func TestALimitRefusalOfAResumeOnAnotherLoginKeepsTheKeptSandbox(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "kept", "claude", domain.LaunchTUI, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	startScheduler(t, e.sched)
	kept := e.rt.byName(string(run.ID))
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if _, err = e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "takes the slot", "claude", domain.LaunchTUI, domain.LaunchOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	var limit *store.LiveSessionLimitError
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Account: &second}); !errors.As(err, &limit) {
		t.Fatalf("ResumeSession at the limit = %v; want the limit's refusal", err)
	}
	if sc, scErr := e.sched.readSidecar(run.ID); e.rt.byName(string(run.ID)) != kept || scErr != nil || !sc.Retained {
		t.Fatalf("after the refusal: sandbox %v (kept %v), record %+v, %v; want the kept sandbox and its record", e.rt.byName(string(run.ID)), kept, sc, scErr)
	}
}

// accountHookStore runs set before a session's login is written.
type accountHookStore struct {
	store.Store
	set func()
}

func (s *accountHookStore) SetRunAccount(ctx context.Context, id domain.RunID, account domain.Account, perUse bool, reason string, at time.Time) (int, error) {
	s.set()
	return s.Store.SetRunAccount(ctx, id, account, perUse, reason, at)
}

// A resume on another login shows the session open only once its row names
// that login, so a caller that wakes it on the news never builds a sandbox
// on the login it leaves.
func TestAResumeOnAnotherLoginShowsTheSessionOpenOnlyOnIt(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { cfg.RunContainerTTL = -time.Second })
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "change login", "claude", domain.LaunchTUI, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool { return e.containerCount() == 0 })
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	sub := e.subscribe(t)
	shownEarly := false
	e.sched.cfg.Store = &accountHookStore{Store: e.db, set: func() {
		// Events reach a subscription on their own goroutine.
		waited := time.After(2 * time.Second)
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == run.ID && p.To == domain.RunNeedsAttention {
					shownEarly = true
					return
				}
			case <-waited:
				return
			}
		}
	}}
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Account: &second}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if shownEarly {
		t.Fatal("the session was shown open before its row named the chosen login")
	}
}
