package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/evidence"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// claimHookStore runs claim in place of the claim of a session's sandbox,
// and makes the claim itself when claim returns no error.
type claimHookStore struct {
	store.Store
	claim func(*domain.Run) error
}

func (s *claimHookStore) ClaimRunSandbox(ctx context.Context, r *domain.Run) error {
	if err := s.claim(r); err != nil {
		return err
	}
	return s.Store.ClaimRunSandbox(ctx, r)
}

// endedWithNoSandbox launches a Standard session and closes it as merged on
// a server that keeps no sandbox after an end.
func endedWithNoSandbox(t *testing.T) (*testEnv, *domain.Run) {
	t.Helper()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = -time.Second })
	run, _ := e.launchFake(t, "resume in a new sandbox")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	return e, e.waitStoreStatus(t, run.ID, domain.RunMerged)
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
	if got, want := container.spec.Command, wrapShell(e.sched.createdDir(), shellNotice("fake", "", "no conversation was recorded")+" "+line); !slices.Equal(got, want) {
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
	for name, refuse := range map[string]func(e *testEnv, opts *ResumeOptions){
		"the caller's checks": func(_ *testEnv, opts *ResumeOptions) {
			opts.Allowed = func(*domain.Run) error { return refusal }
		},
		"the claim": func(e *testEnv, _ *ResumeOptions) {
			e.sched.cfg.Store = &claimHookStore{Store: e.db, claim: func(*domain.Run) error { return refusal }}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, ended := endedWithNoSandbox(t)
			ctx := t.Context()
			var opts ResumeOptions
			refuse(e, &opts)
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
		e, ended := endedWithNoSandbox(t)
		ctx := t.Context()
		var atClaim []byte
		stop := errors.New("the server stops here")
		e.sched.cfg.Store = &claimHookStore{Store: e.db, claim: func(r *domain.Run) error {
			row, err := e.db.GetRun(ctx, r.ID)
			if err != nil || !row.Status.Terminal() {
				t.Errorf("row at the claim = %+v, %v; want it still ended", row, err)
			}
			if atClaim, err = os.ReadFile(e.sched.sidecarPath(r.ID)); err != nil {
				t.Errorf("record file at the claim: %v", err)
			}
			return stop
		}}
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
	if err != nil || row.Status != domain.RunNeedsAttention || row.SandboxReleasedAt == nil {
		t.Fatalf("row after the failed start = %+v, %v; want it open, holding no sandbox", row, err)
	}
	if _, statErr := os.Stat(e.git.checkoutPath(ended.ID)); e.rt.byName(string(ended.ID)) != nil || statErr != nil {
		t.Fatalf("after the failed start: sandbox %v, checkout %v; want no sandbox and the checkout the build reused", e.rt.byName(string(ended.ID)), statErr)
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

// A close that keeps the sandbox frozen is no person's pause: a session
// resumed in it after a restart is not left paused, so mail still wakes it.
func TestAKeptFrozenSandboxResumedAfterARestartIsNotPaused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	run, _ := e.launchFake(t, "frozen kept sandbox")
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.Retained || !sc.Paused || sc.PersonPaused {
		t.Fatalf("record after the close = %+v, %v; want the sandbox kept frozen", sc, err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	if _, err := s2.Relaunch(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	s2.mu.Lock()
	persons := s2.runs[run.ID].personPaused
	s2.mu.Unlock()
	if sc, err := s2.readSidecar(run.ID); persons || err != nil || sc.PersonPaused {
		t.Fatalf("after the resume: a person's pause %v, record %+v, %v; want none", persons, sc, err)
	}
}

// failedKeptResume closes a Standard session with its sandbox kept frozen,
// restarts the server and resumes the session on a runtime that cannot thaw
// that sandbox, which leaves the session open and asleep in it. process
// reports whether the container still runs the agent it kept, and its state.
func failedKeptResume(t *testing.T) (e *testEnv, s2 *Scheduler, pty *fakePTY, run *domain.Run, container *fakeContainer, process func() (bool, string)) {
	t.Helper()
	e = newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = time.Hour
	})
	ctx := t.Context()
	run, container = e.launchFake(t, "thaw on wake")
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	rt := &resumeFailureRuntime{Runtime: e.rt, resumeErr: errors.New("runtime resume unavailable")}
	pty = newFakePTY()
	s2 = e.newScheduler(t, rt, pty)
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	if _, err := s2.Relaunch(ctx, run.ID, e.member.ID); !errors.Is(err, rt.resumeErr) {
		t.Fatalf("Relaunch error = %v, want the resume error", err)
	}
	container.mu.Lock()
	kept := container.done
	container.mu.Unlock()
	process = func() (bool, string) {
		container.mu.Lock()
		defer container.mu.Unlock()
		return container.done == kept, container.state
	}
	rt.resumeErr = nil
	return e, s2, pty, run, container, process
}

func annotations(pty *fakePTY) []fakeInject {
	pty.mu.Lock()
	defer pty.mu.Unlock()
	return slices.Clone(pty.annotations)
}

// A wake after a kept frozen sandbox did not start thaws that sandbox with
// the agent it kept: starting the container again would run its first task
// again. A wake whose reattach fails freezes it again, and one that works
// leaves nothing of the end the resume reopened the session from, tells
// nobody that the session's processes stopped, and still ends the session
// when its agent exits.
func TestAWakeAfterAFailedResumeThawsTheKeptSandbox(t *testing.T) {
	t.Parallel()
	e, s2, pty, run, container, process := failedKeptResume(t)
	ctx := t.Context()

	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("attach unavailable")
	}
	e.rt.mu.Unlock()
	if err := s2.WakeRun(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("a wake whose reattach fails succeeded")
	}
	if same, state := process(); !same || state != "paused" {
		t.Fatalf("after a failed reattach: same process %v, state %q; want the kept process frozen again", same, state)
	}

	e.rt.mu.Lock()
	e.rt.attachHook = nil
	e.rt.mu.Unlock()
	notes := len(annotations(pty))
	if err := s2.WakeRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("WakeRun: %v", err)
	}
	if same, state := process(); !same || state != "running" {
		t.Fatalf("after the wake: same process %v, state %q; want the kept process thawed", same, state)
	}
	if sandbox := s2.Sandbox(run.ID); sandbox.State != protocol.SandboxAwake || sandbox.EndedBefore != "" {
		t.Fatalf("sandbox after the wake = %+v; want it awake and no longer reopened from an end", sandbox)
	}
	if got := annotations(pty); len(got) != notes {
		t.Fatalf("terminal notes after the thaw = %+v; want none", got[notes:])
	}
	container.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}

// A session closed again after its kept sandbox did not start, and resumed,
// carries on in that sandbox with the agent it kept, as any kept frozen
// sandbox does, and its terminal reads no note that its processes are gone.
func TestAResumeAfterAFailedResumeAndACloseThawsTheKeptSandbox(t *testing.T) {
	t.Parallel()
	e, s2, pty, run, _, process := failedKeptResume(t)
	ctx := t.Context()
	if err := s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	notes := len(annotations(pty))
	if _, err := s2.Relaunch(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if same, state := process(); !same || state != "running" {
		t.Fatalf("after the resume: same process %v, state %q; want the kept process thawed", same, state)
	}
	if got := annotations(pty); len(got) != notes {
		t.Fatalf("terminal notes after the resume = %+v; want none", got[notes:])
	}
}

// A server restart after a kept sandbox did not start leaves that sandbox
// frozen, open or closed again, and the next wake or resume thaws the agent
// it kept: stopping the container would kill that agent, and starting it
// again would run its first task again.
func TestAKeptSandboxThatDidNotStartStaysFrozenAcrossARestart(t *testing.T) {
	t.Parallel()
	for name, closed := range map[string]bool{"open": false, "closed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, s2, _, run, container, process := failedKeptResume(t)
			ctx := t.Context()
			if closed {
				if err := s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
					t.Fatalf("CloseRun: %v", err)
				}
			}
			if err := s2.Close(); err != nil {
				t.Fatalf("Close scheduler: %v", err)
			}
			s3 := e.newScheduler(t, e.rt, newFakePTY())
			t.Cleanup(func() { _ = s3.Close() })
			if err := s3.recoverRuns(ctx); err != nil {
				t.Fatalf("recoverRuns: %v", err)
			}
			if got := container.currentState(); got != "paused" {
				t.Fatalf("container after the restart = %q, want it still frozen", got)
			}
			var err error
			if closed {
				_, err = s3.Relaunch(ctx, run.ID, e.member.ID)
			} else {
				err = s3.WakeRun(ctx, run.ID, e.member.ID)
			}
			if err != nil {
				t.Fatalf("wake or resume after the restart: %v", err)
			}
			if same, state := process(); !same || state != "running" {
				t.Fatalf("after the restart: same process %v, state %q; want the kept process thawed", same, state)
			}
		})
	}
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

// resumeDuringCleanup runs resume when the sweep has read the session and
// is about to remove its checkout.
type resumeDuringCleanup struct {
	*schedulerEvidenceCapture
	resume func()
}

func (c resumeDuringCleanup) CaptureBeforeCleanup(ctx context.Context, req evidence.Request, cleanup func(context.Context) error) (protocol.EvidencePacket, error) {
	c.resume()
	return c.schedulerEvidenceCapture.CaptureBeforeCleanup(ctx, req, cleanup)
}

func TestAResumeDuringTheCheckoutSweepKeepsItsCheckout(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	old := time.Now().UTC().Add(-2 * e.sched.cfg.CheckoutTTL)
	ended.FinishedAt = &old
	if err := e.db.UpdateRun(ctx, ended); err != nil {
		t.Fatal(err)
	}
	var resumeErr error
	e.sched.UseEvidence(resumeDuringCleanup{newSchedulerEvidenceCapture(e.ws.ID), func() {
		_, resumeErr = e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{})
	}})
	e.sched.sweepCheckouts(ctx, time.Now().UTC().Add(-e.sched.cfg.CheckoutTTL))
	if resumeErr == nil {
		waitAwake(t, e.sched, ended.ID)
		if _, err := os.Stat(ended.Worktree); err != nil {
			t.Fatalf("checkout of the resumed session after the sweep: %v; want it kept", err)
		}
		return
	}
	if !errors.Is(resumeErr, ErrInvalidTransition) {
		t.Fatalf("resume during the sweep = %v, want a refusal to try again", resumeErr)
	}
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("resume after the sweep: %v", err)
	}
	waitAwake(t, e.sched, ended.ID)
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
	e.waitStoreStatus(t, ended.ID, domain.RunAbandoned)
	if got, err := os.ReadFile(work); err != nil || string(got) != "the agent wrote this" {
		t.Fatalf("what the agent wrote after the kill = %q, %v; want it kept", got, err)
	}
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
