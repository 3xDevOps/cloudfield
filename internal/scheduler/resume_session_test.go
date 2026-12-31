package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// claimHookStore runs claim in place of the claim of a session's sandbox,
// and makes the claim itself when claim returns no error.
type claimHookStore struct {
	store.Store
	claim func(*domain.Run) error
}

func (s *claimHookStore) ClaimRunSandbox(ctx context.Context, r *domain.Run) error {
	if s.claim != nil {
		if err := s.claim(r); err != nil {
			return err
		}
	}
	return s.Store.ClaimRunSandbox(ctx, r)
}

// endedWithNoSandbox launches a Standard session and closes it as merged.
func endedWithNoSandbox(t *testing.T) (*testEnv, *domain.Run) {
	t.Helper()
	e := newTestEnv(t, nil)
	return e, e.endWithoutSandbox(t)
}

func endedWithClaimHook(t *testing.T) (*testEnv, *domain.Run, *claimHookStore) {
	t.Helper()
	hook := &claimHookStore{}
	e := newTestEnv(t, func(c *Config) {
		hook.Store = c.Store
		c.Store = hook
	})
	return e, e.endWithoutSandbox(t), hook
}

func (e *testEnv) endWithoutSandbox(t *testing.T) *domain.Run {
	t.Helper()
	run, _ := e.launchFake(t, "resume in a new sandbox")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	return e.waitStoreStatus(t, run.ID, domain.RunMerged)
}

func waitAwake(t *testing.T, s *Scheduler, run domain.RunID) {
	t.Helper()
	waitFor(t, "the sandbox of "+string(run)+" to be awake", func() bool { return s.Sandbox(run).State == protocol.SandboxAwake })
}

// failedStart resumes ended session run on a runtime that starts nothing,
// waits for the start to fail and returns the runtime's words.
func failedStart(t *testing.T, e *testEnv, run domain.RunID) string {
	t.Helper()
	const failure = "fake runtime: no room to start"
	e.rt.startErr = errors.New(failure)
	if _, err := e.sched.ResumeSession(t.Context(), run, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	// The error is shown before the build lets go of the session.
	waitFor(t, "the start to fail and end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run]
		return entry != nil && entry.startErr != "" && entry.waking == nil
	})
	e.rt.startErr = nil
	return failure
}

func TestResumeRestoreBeforeCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Status: domain.RunRunning, Mode: domain.LaunchTUI, Harness: "claude"}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.db.ReconcileRestore(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	_, err := e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{})
	if !errors.Is(err, ErrInvalidTransition) || !strings.HasPrefix(err.Error(), ErrInvalidTransition.Error()+": ") {
		t.Fatalf("resume before checkout: %v", err)
	}
	var wire *protocol.Error
	if !errors.As(err, &wire) || wire.Code != protocol.CodeInvalidState || wire.Message != "The backup was taken before checkout finished. Start a new session." {
		t.Fatalf("resume message: %v", err)
	}
	got, err := e.db.GetRun(ctx, run.ID)
	if err != nil || got.Status != domain.RunInterrupted || got.SandboxReleasedAt == nil || got.FinishedAt == nil {
		t.Fatalf("session after refused resume = %+v, %v", got, err)
	}
}

func TestResumeOfAnEndedSessionBuildsOnItsBranchTip(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	reopened, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{})
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if reopened.Status != domain.RunNeedsAttention || reopened.Activity != domain.ActivityWaiting || reopened.FinishedAt != nil || reopened.Branch != ended.Branch || reopened.BaseCommit != ended.BaseCommit {
		t.Fatalf("resumed row = %+v; want it open on the branch and fork point it had", reopened)
	}
	waitAwake(t, e.sched, ended.ID)
	e.git.mu.Lock()
	did := slices.Clone(e.git.reopened)
	e.git.mu.Unlock()
	if len(did) != 1 || did[0].Key != ended.ID || did[0].How != gitengine.ReopenAtTip {
		t.Fatalf("checkouts made for the resume = %+v; want one, new, at the branch tip", did)
	}
	container := e.rt.byName(string(ended.ID))
	if container == nil || container.currentState() != "running" {
		t.Fatalf("sandbox after the resume = %v; want a new one running", container)
	}
	// The fake agent has no resume command, so the terminal is a shell that
	// says so, and says where the new sandbox's checkout stands.
	line := strings.TrimPrefix(e.sched.newSandboxLine(reopened, did, false), fromCloudfield)
	if !strings.Contains(line, "a new checkout of "+ended.Branch) {
		t.Fatalf("the new sandbox's line is %q, want the checkout at the branch tip", line)
	}
	if got, want := container.spec.Command, wrapShell(shellNotice("fake", "", "no conversation was recorded")+" "+line); !slices.Equal(got, want) {
		t.Fatalf("the new sandbox runs %q, want the login shell with its line %q", got, want)
	}
	sc, err := e.sched.readSidecar(ended.ID)
	if err != nil || sc.ContainerID == "" || sc.Starting != nil || sc.EndedBefore != nil || sc.StartError != "" {
		t.Fatalf("record after the resume = %+v, %v; want the new sandbox and nothing of the start", sc, err)
	}
	if row, err := e.db.GetRun(ctx, ended.ID); err != nil || row.Status != domain.RunNeedsAttention || row.SandboxReleasedAt != nil {
		t.Fatalf("row after the build = %+v, %v; want it open, holding a sandbox", row, err)
	}
	var steps []string
	noted := false
	waitFor(t, "the steps of the build and its line on the timeline", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == ended.ID && p.Kind == events.TimelineNote && p.Message == line {
					noted = true
				}
				if p, ok := ev.Payload.(events.RunSleepPayload); ok && ev.RunID == ended.ID && p.Sandbox != nil && p.Sandbox.State == protocol.SandboxStarting {
					steps = append(steps, p.Sandbox.Step)
				}
			default:
				return noted && slices.Contains(steps, protocol.SandboxStepStart) && slices.Contains(steps, protocol.SandboxStepConversation)
			}
		}
	})
}

func TestARefusedResumeChangesNothing(t *testing.T) {
	t.Parallel()
	refusal := errors.New("not allowed")
	for name, refuse := range map[string]func(hook *claimHookStore, opts *ResumeOptions){
		"the caller's checks": func(_ *claimHookStore, opts *ResumeOptions) {
			opts.Allowed = func(*domain.Run) error { return refusal }
		},
		"the claim": func(hook *claimHookStore, _ *ResumeOptions) {
			hook.claim = func(*domain.Run) error { return refusal }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, ended, hook := endedWithClaimHook(t)
			ctx := t.Context()
			var opts ResumeOptions
			refuse(hook, &opts)
			if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, opts); !errors.Is(err, refusal) {
				t.Fatalf("ResumeSession = %v, want the refusal", err)
			}
			row, err := e.db.GetRun(ctx, ended.ID)
			if err != nil || row.Status != ended.Status || row.Reason != ended.Reason || !row.StatusChangedAt.Equal(*ended.StatusChangedAt) || !row.FinishedAt.Equal(*ended.FinishedAt) {
				t.Fatalf("row after the refusal = %+v, %v; want it as the session ended", row, err)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[ended.ID]
			e.sched.mu.Unlock()
			if _, statErr := os.Stat(e.sched.sidecarPath(ended.ID)); entry != nil || !os.IsNotExist(statErr) {
				t.Fatalf("after the refusal: record %v, record file %v; want neither", entry, statErr)
			}
			e.git.mu.Lock()
			defer e.git.mu.Unlock()
			if len(e.git.reopened) != 0 || e.rt.byName(string(ended.ID)) != nil {
				t.Fatalf("the refused resume made checkouts %+v and a sandbox %v", e.git.reopened, e.rt.byName(string(ended.ID)))
			}
		})
	}
}

// Each case is a server that stops at one step of a resume, as the record
// file and the row are then, and what the next server makes of it.
func TestTheIntentIsOnDiskBeforeTheRowIsClaimed(t *testing.T) {
	t.Parallel()
	t.Run("before the claim", func(t *testing.T) {
		t.Parallel()
		e, ended, hook := endedWithClaimHook(t)
		ctx := t.Context()
		var atClaim []byte
		stop := errors.New("the server stops here")
		hook.claim = func(r *domain.Run) error {
			row, err := e.db.GetRun(ctx, r.ID)
			if err != nil || !row.Status.Terminal() {
				t.Errorf("row at the claim = %+v, %v; want it still ended", row, err)
			}
			if atClaim, err = os.ReadFile(e.sched.sidecarPath(r.ID)); err != nil {
				t.Errorf("record file at the claim: %v", err)
			}
			return stop
		}
		if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); !errors.Is(err, stop) {
			t.Fatalf("ResumeSession = %v", err)
		}
		var sc sidecar
		if err := json.Unmarshal(atClaim, &sc); err != nil || sc.Starting == nil || sc.EndedBefore == nil || sc.EndedBefore.Status != domain.RunMerged || sc.ContainerID != "" {
			t.Fatalf("record at the claim = %+v, %v; want the intent and the end it reopens from", sc, err)
		}
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.sched.sidecarPath(ended.ID), atClaim, 0o600); err != nil {
			t.Fatal(err)
		}
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		t.Cleanup(func() { _ = s2.Close() })
		if err := s2.recoverRuns(ctx); err != nil {
			t.Fatal(err)
		}
		row, err := e.db.GetRun(ctx, ended.ID)
		if _, statErr := os.Stat(s2.sidecarPath(ended.ID)); err != nil || row.Status != domain.RunMerged || !os.IsNotExist(statErr) {
			t.Fatalf("after the restart: row %+v, %v, record file %v; want the session ended as before, with no record", row, err, statErr)
		}
	})
	t.Run("during the build", func(t *testing.T) {
		t.Parallel()
		e, ended := endedWithNoSandbox(t)
		ctx := t.Context()
		if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
			t.Fatal(err)
		}
		// The server stops once the build has made and started its
		// container: the record is read there, and put back as it was.
		var during []byte
		e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
			during, _ = os.ReadFile(e.sched.sidecarPath(ended.ID))
			return nil, errors.New("the server stops here")
		}
		if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the build to stop", func() bool { return e.sched.Sandbox(ended.ID).Error != "" })
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		var sc sidecar
		if err := json.Unmarshal(during, &sc); err != nil || sc.Starting == nil || sc.Starting.Agent || len(sc.Starting.Reopened) != 1 || sc.ContainerID == "" {
			t.Fatalf("record during the build = %+v, %v; want the intent with the checkout and the container it made", sc, err)
		}
		if err := os.WriteFile(e.sched.sidecarPath(ended.ID), during, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(e.git.checkoutPath(ended.ID), 0o755); err != nil {
			t.Fatal(err)
		}
		claimed, err := e.db.GetRun(ctx, ended.ID)
		if err == nil {
			err = e.db.ClaimRunSandbox(ctx, claimed)
		}
		if err != nil {
			t.Fatal(err)
		}
		e.rt.attachHook = nil
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		t.Cleanup(func() { _ = s2.Close() })
		if err = s2.recoverRuns(ctx); err != nil {
			t.Fatal(err)
		}
		sandbox := s2.Sandbox(ended.ID)
		row, err := e.db.GetRun(ctx, ended.ID)
		if err != nil || row.Status != domain.RunNeedsAttention || row.SandboxReleasedAt == nil || sandbox.State != protocol.SandboxNone || !strings.Contains(sandbox.Error, "restarted") || sandbox.EndedBefore != string(domain.RunMerged) {
			t.Fatalf("after the restart: row %+v, %v, sandbox %+v; want the session open with no sandbox and a start error", row, err, sandbox)
		}
		if row.Reason != domain.SandboxNotStartedReasonPrefix+sandbox.Error || row.Activity != domain.ActivityNeedsYou {
			t.Fatalf("after the restart: %s %q; want needs-you, its reason saying the sandbox did not start because of the restart", row.Activity, row.Reason)
		}
		if _, statErr := os.Stat(e.git.checkoutPath(ended.ID)); e.rt.byName(string(ended.ID)) != nil || !os.IsNotExist(statErr) {
			t.Fatalf("after the restart: sandbox %v, checkout %v; want what the build made removed", e.rt.byName(string(ended.ID)), statErr)
		}
	})
	t.Run("after the agent started", func(t *testing.T) {
		t.Parallel()
		e, ended := endedWithNoSandbox(t)
		ctx := t.Context()
		if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
			t.Fatal(err)
		}
		waitAwake(t, e.sched, ended.ID)
		e.sched.mu.Lock()
		sc := e.sched.runs[ended.ID].sidecar()
		e.sched.mu.Unlock()
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		sc.Starting = &startIntent{Step: protocol.SandboxStepConversation, Agent: true}
		if err := e.sched.writeSidecar(sc); err != nil {
			t.Fatal(err)
		}
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		t.Cleanup(func() { _ = s2.Close() })
		if err := s2.recoverRuns(ctx); err != nil {
			t.Fatal(err)
		}
		row, err := e.db.GetRun(ctx, ended.ID)
		if sandbox := s2.Sandbox(ended.ID); err != nil || row.Status != domain.RunNeedsAttention || sandbox.State != protocol.SandboxAwake || e.rt.byName(string(ended.ID)) == nil {
			t.Fatalf("after the restart: row %+v, %v, sandbox %+v; want the started sandbox taken up", row, err, sandbox)
		}
	})
}

func TestAFailedStartLeavesTheSessionOpenWithNoSandbox(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	failure := failedStart(t, e, ended.ID)
	sandbox := e.sched.Sandbox(ended.ID)
	if sandbox.State != protocol.SandboxNone || !strings.Contains(sandbox.Error, failure) || sandbox.ReleasedAt == nil || sandbox.EndedBefore != string(domain.RunMerged) {
		t.Fatalf("sandbox after the failed start = %+v; want none, with the runtime's error", sandbox)
	}
	row, err := e.db.GetRun(ctx, ended.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || row.SandboxReleasedAt == nil ||
		!strings.HasPrefix(row.Reason, domain.SandboxNotStartedReasonPrefix) || !strings.Contains(row.Reason, failure) {
		t.Fatalf("row after the failed start = %+v, %v; want it needing its owner, holding no sandbox, its reason saying the sandbox did not start", row, err)
	}
	// The end removed the session's checkout, so the build made it new, and
	// the failed build removed what it made.
	if _, statErr := os.Stat(e.git.checkoutPath(ended.ID)); e.rt.byName(string(ended.ID)) != nil || !os.IsNotExist(statErr) {
		t.Fatalf("after the failed start: sandbox %v, checkout %v; want neither", e.rt.byName(string(ended.ID)), statErr)
	}
	// Nobody asked for the next start, so none is made.
	if err = e.sched.WakeRun(ctx, ended.ID, ""); err == nil || !strings.Contains(err.Error(), failure) || e.rt.byName(string(ended.ID)) != nil {
		t.Fatalf("an unattended wake after the failed start = %v, sandbox %v; want it refused with the error", err, e.rt.byName(string(ended.ID)))
	}
	if err = e.sched.Resume(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("Resume after the failed start: %v", err)
	}
	if sandbox = e.sched.Sandbox(ended.ID); sandbox.State != protocol.SandboxAwake || sandbox.Error != "" || sandbox.EndedBefore != "" {
		t.Fatalf("sandbox after the person's resume = %+v; want it awake, with nothing of the failed start", sandbox)
	}
	waitFor(t, "the reason of the failed start gone", func() bool {
		now, readErr := e.db.GetRun(ctx, ended.ID)
		return readErr == nil && !strings.HasPrefix(now.Reason, domain.SandboxNotStartedReasonPrefix)
	})
}

func TestCloseAfterAFailedStartWritesBackTheEarlierStatus(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	report := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: ended.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "success-1"}
	if err := e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	failedStart(t, e, ended.ID)
	if err := e.sched.CloseRun(ctx, ended.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	row, err := e.db.GetRun(ctx, ended.ID)
	if err != nil || row.Status != domain.RunMerged || row.Reason != ended.Reason || !row.FinishedAt.Equal(*ended.FinishedAt) || !row.StatusChangedAt.Equal(*ended.StatusChangedAt) {
		t.Fatalf("row after the close = %+v, %v; want the end the session had: %+v", row, err, ended)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[ended.ID]
	e.sched.mu.Unlock()
	if _, statErr := os.Stat(e.sched.sidecarPath(ended.ID)); entry != nil || !os.IsNotExist(statErr) {
		t.Fatalf("after the close: record %v, record file %v; want neither", entry, statErr)
	}
	if got, err := e.db.GetCoordReport(ctx, report.ID); err != nil || got.SupersededAt != nil {
		t.Fatalf("final report after the close = %+v, %v; want it still the session's", got, err)
	}
}

// updateHookStore calls before ahead of each write of a whole session row.
type updateHookStore struct {
	store.Store
	before func(*domain.Run)
}

func (s *updateHookStore) UpdateRun(ctx context.Context, r *domain.Run) error {
	s.before(r)
	return s.Store.UpdateRun(ctx, r)
}

// A session's protection changes only when someone sets it: the close
// that writes back the earlier end keeps a protection set after it read
// the row.
func TestCloseAfterAFailedStartKeepsTheProtectionSetDuringIt(t *testing.T) {
	t.Parallel()
	for _, protect := range []bool{true, false} {
		t.Run(fmt.Sprintf("protected=%v", protect), func(t *testing.T) {
			t.Parallel()
			e, ended := endedWithNoSandbox(t)
			ctx := t.Context()
			if err := e.db.SetRunProtected(ctx, ended.ID, !protect); err != nil {
				t.Fatal(err)
			}
			failedStart(t, e, ended.ID)
			var set atomic.Bool
			e.sched.cfg.Store = &updateHookStore{Store: e.db, before: func(r *domain.Run) {
				if r.ID != ended.ID || r.Status != domain.RunMerged || !set.CompareAndSwap(false, true) {
					return
				}
				if _, err := e.db.SetRunProtectedAndCancelQueuedSteerRequests(ctx, r.ID, protect, e.member.ID, time.Now().UTC()); err != nil {
					t.Errorf("set protection: %v", err)
				}
			}}
			if err := e.sched.CloseRun(ctx, ended.ID, e.member.ID, domain.RunAbandoned); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
			row, err := e.db.GetRun(ctx, ended.ID)
			if err != nil || !set.Load() || row.Status != domain.RunMerged || row.Protected != protect {
				t.Fatalf("row after the close = %+v, %v (protection set during the close: %v); want the earlier end with protected %v", row, err, set.Load(), protect)
			}
		})
	}
}

// A second resume of a session whose new sandbox is still being built
// answers at once with the open session and never waits for the build.
func TestAResumeOfAnOpenSessionNeverWaitsForItsBuild(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	reached, release := make(chan struct{}), make(chan struct{})
	e.git.mu.Lock()
	e.git.reopenHook = func(ctx context.Context) error {
		close(reached)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	e.git.mu.Unlock()
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	<-reached
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	again, err := e.sched.ResumeSession(bounded, ended.ID, e.member.ID, ResumeOptions{})
	if err != nil || again.Status != domain.RunNeedsAttention {
		t.Fatalf("second ResumeSession during the build = %+v, %v; want the open session at once", again, err)
	}
	if got := e.sched.Sandbox(ended.ID); got.State != protocol.SandboxStarting {
		t.Fatalf("sandbox after the second resume = %+v; want the build still under way", got)
	}
	close(release)
	waitAwake(t, e.sched, ended.ID)
}

func TestAKillDuringABuildCancelsItAtTheNextStep(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]struct {
		call func(*Scheduler, context.Context, domain.RunID, domain.MemberID) error
		want domain.RunStatus
	}{
		"kill": {call: (*Scheduler).Kill, want: domain.RunAbandoned},
		"close": {call: func(s *Scheduler, ctx context.Context, run domain.RunID, actor domain.MemberID) error {
			return s.CloseRun(ctx, run, actor, domain.RunAbandoned)
		}, want: domain.RunAbandoned},
		"delete": {call: (*Scheduler).DeleteRun},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, ended := endedWithNoSandbox(t)
			ctx := t.Context()
			if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
				t.Fatal(err)
			}
			// The build waits at its checkout until it is told to stop.
			reached := make(chan struct{})
			e.git.mu.Lock()
			e.git.reopenHook = func(ctx context.Context) error {
				close(reached)
				<-ctx.Done()
				return context.Cause(ctx)
			}
			e.git.mu.Unlock()
			if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
				t.Fatal(err)
			}
			<-reached
			if got := e.sched.Sandbox(ended.ID); got.State != protocol.SandboxStarting {
				t.Fatalf("sandbox during the build = %+v", got)
			}
			if err := end.call(e.sched, ctx, ended.ID, e.member.ID); err != nil {
				t.Fatalf("%s during the build: %v", name, err)
			}
			waitFor(t, "the session to end", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.runs[ended.ID] == nil
			})
			row, err := e.db.GetRun(ctx, ended.ID)
			if end.want == "" {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("row after the delete = %+v, %v; want none", row, err)
				}
			} else if err != nil || row.Status != end.want {
				t.Fatalf("row after the %s = %+v, %v; want it %s", name, row, err, end.want)
			}
			if _, statErr := os.Stat(e.git.checkoutPath(ended.ID)); e.rt.byName(string(ended.ID)) != nil || !os.IsNotExist(statErr) {
				t.Fatalf("after the %s: sandbox %v, checkout %v; want nothing of the build left", name, e.rt.byName(string(ended.ID)), statErr)
			}
		})
	}
}

func TestStartingASandboxNeverUnpauses(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	failedStart(t, e, ended.ID)
	if err := e.sched.Pause(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("Pause with no sandbox: %v", err)
	}
	if sc, err := e.sched.readSidecar(ended.ID); err != nil || !sc.PersonPaused || !e.sched.Paused(ended.ID) {
		t.Fatalf("record after the pause = %+v, %v, paused %v; want the person's pause", sc, err, e.sched.Paused(ended.ID))
	}
	for who, actor := range map[string]domain.MemberID{"a person's message": e.member.ID, "mail": ""} {
		if err := e.sched.WakeRun(ctx, ended.ID, actor); !errors.Is(err, ErrInvalidTransition) && actor != "" || err == nil {
			t.Fatalf("a wake for %s of the paused session = %v; want it refused", who, err)
		}
		if got := e.sched.Sandbox(ended.ID); got.State != protocol.SandboxNone || !e.sched.Paused(ended.ID) || e.rt.byName(string(ended.ID)) != nil {
			t.Fatalf("after a wake for %s: sandbox %+v, paused %v; want none started and the pause kept", who, got, e.sched.Paused(ended.ID))
		}
	}
	if err := e.sched.Resume(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("Resume of the paused session: %v", err)
	}
	if got := e.sched.Sandbox(ended.ID); got.State != protocol.SandboxAwake || e.sched.Paused(ended.ID) {
		t.Fatalf("after Resume: sandbox %+v, paused %v; want it awake and not paused", got, e.sched.Paused(ended.ID))
	}
}

func TestOnlyAPersonsPauseOutlivesTheSandbox(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "pause and resume")
	ctx := t.Context()
	persons := func(when string, want bool) {
		t.Helper()
		if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.PersonPaused != want {
			t.Fatalf("record %s: a person's pause %v, %v; want %v", when, sc.PersonPaused, err, want)
		}
	}
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	persons("after a person paused", true)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	persons("after Resume", false)
	if err := e.sched.Pause(ctx, run.ID, ""); err != nil {
		t.Fatal(err)
	}
	persons("after the server paused it for disk", false)
}

// A session resumed in a new sandbox keeps its final report while that
// sandbox does not start, and its agent may report again once a Retry
// starts one.
func TestTheFinalReportStandsUntilTheNewSandboxStarts(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	report := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: ended.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "success-1"}
	if err := e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	failedStart(t, e, ended.ID)
	if got, err := e.db.GetCoordReport(ctx, report.ID); err != nil || got.SupersededAt != nil {
		t.Fatalf("final report after the failed start = %+v, %v; want it still the session's", got, err)
	}
	if err := e.sched.Resume(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, ended.ID)
	if got, err := e.db.GetCoordReport(ctx, report.ID); err != nil || got.SupersededAt == nil {
		t.Fatalf("final report once the new sandbox started = %+v, %v; want it superseded", got, err)
	}
}

func TestAKillAfterTheNewSandboxsAgentStartedKeepsItsWork(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(e.git.checkoutPath(ended.ID), "work.txt")
	killed := make(chan error, 1)
	var committed atomic.Bool
	e.git.commitHook = func(run domain.RunID, message string) {
		if _, err := os.Stat(work); err == nil && run == ended.ID && strings.HasPrefix(message, "wip: ") {
			committed.Store(true)
		}
	}
	e.git.mu.Lock()
	e.git.watchHook = func(domain.RunID) {
		if err := os.WriteFile(work, []byte("the agent wrote this"), 0o600); err != nil {
			t.Error(err)
		}
		go func() { killed <- e.sched.Kill(ctx, ended.ID, e.member.ID) }()
		waitFor(t, "the kill to stop the build", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			entry := e.sched.runs[ended.ID]
			return entry != nil && entry.ending > 0
		})
	}
	e.git.mu.Unlock()
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := <-killed; err != nil {
		t.Fatalf("Kill: %v", err)
	}
	// The kill's end commits the work before its status, then removes the
	// checkout by rule 5.
	e.waitStoreStatus(t, ended.ID, domain.RunAbandoned)
	if !committed.Load() {
		t.Fatal("the kill made no wip commit of what the agent wrote")
	}
}

// A sandbox that was made but did not start ran no agent: the checkout its
// build made goes with it.
func TestASandboxThatDidNotStartTakesTheCheckoutItsBuildMade(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	if err := e.git.RemoveRunCheckout(t.Context(), ended.ID); err != nil {
		t.Fatal(err)
	}
	failedStart(t, e, ended.ID)
	waitFor(t, "the checkout the failed start made to go", func() bool {
		_, err := os.Stat(e.git.checkoutPath(ended.ID))
		return os.IsNotExist(err)
	})
}

// A restart while a resume saves the work of the sandbox an older server
// kept ends the session again as it was, and says why it did not resume.
func TestARestartDuringTheSaveOfAKeptSandboxSaysTheResumeDidNotHappen(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "resume cut by a restart")
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	var held atomic.Bool
	reached, release := make(chan struct{}), make(chan struct{})
	e.git.mu.Lock()
	e.git.commitHook = func(r domain.RunID, _ string) {
		if r == run.ID && held.CompareAndSwap(false, true) {
			close(reached)
			<-release
		}
	}
	e.git.mu.Unlock()
	t.Cleanup(func() { close(release) })
	if _, err := s2.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	select {
	case <-reached:
	case <-time.After(waitTimeout):
		t.Fatal("the resume never saved the kept sandbox's work")
	}

	s3 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s3.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	s3.drainOne(ctx)
	waitEnded(t, s3, run.ID)
	if note := timelineNote(t, sub, run.ID, "did not resume"); !strings.Contains(note, "restarted") {
		t.Fatalf("the end after the restart notes %q; want it to name the restart", note)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunMerged {
		t.Fatalf("row after the restart's end = %+v, %v; want it merged again", row, err)
	}
}

// A start that cannot record that it began fails as any start does: its
// owner finds the session in Needs you, saying its sandbox did not start.
func TestAStartThatCannotRecordItselfNeedsItsOwner(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	ctx := t.Context()
	run := e.idleSession(t)
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	dir := e.sched.cfg.StateDir
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(dir)
		_ = os.Rename(dir+".away", dir)
	})
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = e.sched.Resume(ctx, run.ID, e.member.ID)
	waitFor(t, "the failed start in Needs you", func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Activity == domain.ActivityNeedsYou && strings.HasPrefix(row.Reason, domain.SandboxNotStartedReasonPrefix+"record the start: ")
	})
}
