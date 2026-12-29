package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// watchFailGit is fakeGit whose diff watch does not start while fail is set.
type watchFailGit struct {
	*fakeGit
	fail atomic.Bool
}

func (g *watchFailGit) StartDiffWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID) error {
	if g.fail.Load() {
		return errors.New("fake git: the diff watch did not start")
	}
	return g.fakeGit.StartDiffWatch(ctx, workspace, run)
}

func waitBuilt(t *testing.T, s *Scheduler, run domain.RunID) SandboxState {
	t.Helper()
	waitFor(t, "the build to end", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		entry := s.runs[run]
		return entry != nil && entry.waking == nil && (!entry.gone || entry.startErr != "")
	})
	return s.Sandbox(run)
}

// A session whose checkout the sweep removed, leaving its row with no
// checkout path, resumes on a new checkout that the row names again, so the
// sweep finds it after the session's next end.
func TestAResumeAfterTheSweepRecordsTheNewCheckout(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if err := e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.ClearRunWorktree(ctx, ended.ID, ended.Worktree, ended.Status); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if sandbox := waitBuilt(t, e.sched, ended.ID); sandbox.State != protocol.SandboxAwake {
		t.Fatalf("sandbox after the resume = %+v, want it up", sandbox)
	}
	checkout := e.git.checkoutPath(ended.ID)
	if c := e.rt.byName(string(ended.ID)); c == nil || c.spec.WorktreeHostPath != checkout {
		t.Fatalf("the new sandbox = %+v, want it on the checkout %s", c, checkout)
	}
	if row, err := e.db.GetRun(ctx, ended.ID); err != nil || row.Worktree != checkout {
		t.Fatalf("row after the resume = %+v, %v; want its checkout %s", row, err, checkout)
	}
}

func TestAReleasedTreeSurvivesAFailedResume(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e.sched.captures = db
	if err = e.git.RemoveRunCheckout(ctx, ended.ID); err != nil {
		t.Fatal(err)
	}
	tree := artifact.Receipt{Run: ended.ID, Checkout: ended.ID, Generation: ended.VMGeneration, Wake: 2, Kind: "tree", Manifest: artifact.Digest{1}, At: time.Now().UTC()}
	carry := tree
	carry.Kind, carry.Manifest = "carry", artifact.Digest{2}
	keys := []domain.RunID{ended.ID}
	if err = db.RecordCapture(ctx, ended.ID, ended.VMGeneration, tree.Wake, keys, artifact.Digest{}, []artifact.Receipt{tree, carry}); err != nil {
		t.Fatal(err)
	}
	if err = db.ReleaseCapture(ctx, ended.ID, ended.VMGeneration, tree.Wake, keys); err != nil {
		t.Fatal(err)
	}
	failure := failedStart(t, e, ended.ID)
	if sandbox := e.sched.Sandbox(ended.ID); sandbox.State != protocol.SandboxNone || !strings.Contains(sandbox.Error, failure) {
		t.Fatalf("after the failed resume: %+v", sandbox)
	}
	if got, found, readErr := db.ReleasedTree(ctx, ended.ID); readErr != nil || !found || got != tree {
		t.Fatalf("the parent's fetch after a failed resume lost the release receipt: %+v, %t, %v", got, found, readErr)
	}
	if err = e.sched.Resume(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, ended.ID)
	if _, found, readErr := db.ReleasedTree(ctx, ended.ID); readErr != nil || found {
		t.Fatalf("release receipt after a successful resume: %t, %v", found, readErr)
	}
}

// After a start that failed, a connection to the session, as a port
// forward that dials again, starts nothing: only a resume tries again.
func TestAConnectionAfterAFailedStartStartsNothing(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	failure := failedStart(t, e, ended.ID)
	waitBuilt(t, e.sched, ended.ID)
	release, err := e.sched.HoldRunAwake(t.Context(), ended.ID)
	if err == nil {
		release()
		t.Fatal("a connection after a failed start built the sandbox")
	}
	if !strings.Contains(err.Error(), "resume the session to try again") || !strings.Contains(err.Error(), failure) {
		t.Fatalf("the connection was refused with %v, want the start error and how to try again", err)
	}
	if sandbox := e.sched.Sandbox(ended.ID); e.rt.byName(string(ended.ID)) != nil || sandbox.State != protocol.SandboxNone || sandbox.Error == "" {
		t.Fatalf("after the connection: sandbox %+v; want none, with the start error", sandbox)
	}
}

// Mail that finds a sleeping Standard VM removed builds no new one when its
// boot would start a shell rather than the agent the mail is for.
func TestMailBuildsNoShellForAVMRemovedWhileAsleep(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	removed := e.container(t, run.ID)
	if !sr.isSaved(removed.id) {
		t.Fatal("the Standard VM was not saved")
	}
	e.rt.mu.Lock()
	delete(e.rt.containers, removed.id)
	e.rt.mu.Unlock()
	if err = e.sched.Wake(t.Context(), run.ID, "you have mail"); err == nil {
		t.Fatal("mail built a sandbox that boots a shell")
	}
	if sandbox := e.sched.Sandbox(run.ID); e.rt.byName(string(run.ID)) != nil || sandbox.State != protocol.SandboxNone {
		t.Fatalf("after the mail: sandbox %+v; want none", sandbox)
	}
}

// A build that fails after its Enhanced agent started keeps the messages
// held for the session, and the start that follows delivers them.
func TestAFailedBuildKeepsItsHeldMessages(t *testing.T) {
	t.Parallel()
	var git *watchFailGit
	e, _ := newACPEnv(t, hostMemoryAvailable(16<<30), func(cfg *Config) {
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
	})
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e, run.ID)
	waitBuilt(t, e.sched, run.ID)
	var d delivery
	m1 := e.sending(t, run.ID, "carry on")
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on", MessageID: m1}, false, d.of("carry on")); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	git.fail.Store(true)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "the diff watch did not start") {
		t.Fatalf("Retry while the watch fails = %v, want its error", err)
	}
	if sent, settled := d.got("carry on"); settled {
		t.Fatalf("the held message was settled by the failed start: %v", sent)
	}
	if got := e.sched.Awaiting(run.ID, m1); got != store.CauseSandbox {
		t.Fatalf("the message is held for %q after the failed start, want the sandbox", got)
	}
	git.fail.Store(false)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	waitFor(t, "the held message settled", func() bool { _, settled := d.got("carry on"); return settled })
	if sent, _ := d.got("carry on"); sent != nil {
		t.Fatalf("the held message was not delivered: %v", sent)
	}
}

// A new sandbox mounts the home the session's row names, not the one its
// record had: a member merge moves the home of an open session with none.
func TestANewSandboxTakesTheHomeTheRowNames(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	ctx := t.Context()
	run := e.idleSession(t)
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.memberID = "mem-absorbed"
	e.sched.mu.Unlock()
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if entry.memberID != e.member.ID {
		t.Fatalf("the new sandbox's home member = %q; want %q, as the row names", entry.memberID, e.member.ID)
	}
}
