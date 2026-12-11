package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// gitFailure stands in for git's own error text.
const gitFailure = "gitengine: git update-ref: exit status 128: fatal: cannot lock ref 'refs/heads/b': Unable to create 'refs/heads/b.lock': File exists."

// Each path that makes a session's final commit and publish keeps a failed
// commit, or a failed publish of the commit it made, as the session's row
// with git's error once the session has ended.
func TestEveryFinalCommitPathRecordsAFailure(t *testing.T) {
	t.Parallel()
	paths := []struct {
		name string
		end  func(t *testing.T, e *testEnv) domain.RunID
	}{
		{"exit", func(t *testing.T, e *testEnv) domain.RunID {
			run, c := e.launchFake(t, "exits")
			c.exitNow(1)
			e.waitStoreStatus(t, run.ID, domain.RunFailed)
			return run.ID
		}},
		{"close", func(t *testing.T, e *testEnv) domain.RunID {
			run, _ := e.launchFake(t, "closed")
			if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
			return run.ID
		}},
		{"kill", func(t *testing.T, e *testEnv) domain.RunID {
			run, _ := e.launchFake(t, "killed before recovery")
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			if err := e.newScheduler(t, e.rt, newFakePTY()).Kill(t.Context(), run.ID, e.member.ID); err != nil {
				t.Fatalf("Kill: %v", err)
			}
			return run.ID
		}},
		{"recovery", func(t *testing.T, e *testEnv) domain.RunID {
			run, _ := e.launchFake(t, "lost to the reboot")
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			startScheduler(t, e.newScheduler(t, newFakeRuntime(), newFakePTY()))
			return run.ID
		}},
		{"provisioning", func(t *testing.T, e *testEnv) domain.RunID {
			sub := e.subscribe(t)
			provisioning, release := make(chan struct{}), make(chan struct{})
			e.rt.createHook = func() {
				close(provisioning)
				<-release
			}
			done := make(chan error, 1)
			go func() {
				_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "slow image pull", "fake", domain.LaunchTUI)
				done <- err
			}()
			<-provisioning
			run := waitStatusEvent(t, sub, "", domain.RunProvisioning).RunID
			if err := e.sched.Kill(t.Context(), run, e.member.ID); err != nil {
				t.Fatalf("Kill: %v", err)
			}
			close(release)
			<-done
			return run
		}},
	}
	for _, failing := range []domain.PublishOutcome{domain.PublishCommitFailed, domain.PublishFailed} {
		for _, path := range paths {
			t.Run(string(failing)+"/"+path.name, func(t *testing.T) {
				t.Parallel()
				e := newTestEnv(t, nil)
				e.git.mu.Lock()
				if failing == domain.PublishCommitFailed {
					e.git.commitFail = errors.New(gitFailure)
				} else {
					e.git.publishErr = errors.New(gitFailure)
				}
				e.git.mu.Unlock()
				run := path.end(t, e)
				var rows []domain.PublishRefusal
				waitFor(t, "the failure's row", func() bool {
					rows = e.refusals(t, run)
					return len(rows) == 1
				})
				r, err := e.db.GetRun(t.Context(), run)
				if err != nil || !r.Status.Terminal() {
					t.Fatalf("session = %+v, %v; want it ended", r, err)
				}
				want := domain.PublishRefusal{Run: run, Key: run, Workspace: e.ws.ID, Branch: r.Branch, Outcome: failing, Failure: gitFailure}
				if failing == domain.PublishFailed {
					want.Head = "commit-1"
				}
				got := rows[0]
				got.UpdatedAt = time.Time{}
				if got != want {
					t.Fatalf("row %+v, want %+v", got, want)
				}
				shown := e.sched.PublishRefusals(t.Context(), r)
				if len(shown) != 1 || shown[0].Outcome != string(failing) || shown[0].Branch != r.Branch || shown[0].Head != want.Head || shown[0].Error != gitFailure {
					t.Fatalf("the session's publish_refusals send %+v, want the %s of %s with git's error", shown, failing, r.Branch)
				}
			})
		}
	}
}

// A slow final commit leaves the publish after it its whole budget.
func TestASlowFinalCommitLeavesThePublishItsBudget(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, c := e.launchFake(t, "slow commit")
	e.git.mu.Lock()
	e.git.commitHook = func(domain.RunID, string) { time.Sleep(5 * time.Second) }
	e.git.mu.Unlock()
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if left := e.git.lastPublishBudget(); left < finalPublishTimeout-2*time.Second {
		t.Fatalf("the final publish had %s of its %s budget left after a 5s commit, want nearly all of it", left, finalPublishTimeout)
	}
}

// A kill whose caller goes away during the final commit still makes the
// commit and the publish and keeps the publish's failure; the kill itself
// ends as the caller's context does.
func TestAKillWhoseCallerLeavesStillCommitsAndKeepsTheFailure(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "caller leaves")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	ctx, cancel := context.WithCancel(t.Context())
	e.git.mu.Lock()
	e.git.publishErr = errors.New(gitFailure)
	e.git.commitHook = func(domain.RunID, string) { cancel() }
	e.git.mu.Unlock()
	err := s2.Kill(ctx, run.ID, e.member.ID)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "wip: caller leaves" {
		t.Fatalf("Kill = %v with commits %v, want the kill's commit", err, got)
	}
	s2.publishRefusedMu.Lock()
	kept := slices.Clone(s2.publishRefused[run.ID])
	s2.publishRefusedMu.Unlock()
	if len(kept) != 1 || kept[0].Outcome != domain.PublishFailed || kept[0].Failure != gitFailure {
		t.Fatalf("Kill = %v keeps %+v, want the failed publish", err, kept)
	}
	if r, getErr := e.db.GetRun(t.Context(), run.ID); !errors.Is(err, context.Canceled) || getErr != nil || r.Status.Terminal() {
		t.Fatalf("Kill = %v, session %+v, %v; want the caller's cancellation and the session running", err, r, getErr)
	}
}

// A parent's stop of a child not yet taken back that its check refuses
// answers with the refusal, as a fast stop does, and starts nothing: no
// final commit, no note, the child still running.
func TestARefusedParentStopStartsNoFinalCommit(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "refused stop")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	held, entered := make(chan struct{}), make(chan struct{}, 1)
	e.git.mu.Lock()
	e.git.commitHook = func(domain.RunID, string) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-held
	}
	e.git.mu.Unlock()
	t.Cleanup(func() { close(held) })
	refused := errors.New("the subsession is no longer attached")
	err := s2.StopForParent(t.Context(), run.ID, "parent", func() error { return refused })
	if !errors.Is(err, refused) {
		t.Fatalf("StopForParent = %v, want the refusal", err)
	}
	if r, getErr := e.db.GetRun(t.Context(), run.ID); getErr != nil || r.Status.Terminal() {
		t.Fatalf("after the refusal the session is %+v, %v; want it running", r, getErr)
	}
	select {
	case <-entered:
		t.Fatal("a refused stop started the final commit")
	case <-time.After(300 * time.Millisecond):
	}
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && p.Kind == events.TimelineNote {
				t.Fatalf("a refused stop noted %q", p.Message)
			}
			continue
		default:
		}
		break
	}
}

// A failed final publish of a real repository keeps git's error and the
// commit the final commit made. The retry publishes only that commit: never
// one the checkout made after it, and the row goes once it does.
func TestAFailedFinalPublishIsRetriedAtTheRecordedHead(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	sub := e.subscribe(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "locked branch", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(bare, "refs", "heads", run.Branch+".lock")
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	rows := e.refusals(t, run.ID)
	head := runGit(t, run.Worktree, "rev-parse", "HEAD")
	if len(rows) != 1 || rows[0].Outcome != domain.PublishFailed || rows[0].Head != head || !strings.Contains(rows[0].Failure, ".lock") {
		t.Fatalf("rows %+v, want the failed publish of %s with git's error", rows, head)
	}
	t.Logf("git's error: %s", rows[0].Failure)
	waitTimelineNote(t, sub, run.ID, rows[0].Failure)
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	runGit(t, run.Worktree, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "after the end")
	e.retryNow(t, run.ID)
	if rows = e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishFailed || rows[0].Head != head ||
		!strings.Contains(rows[0].Failure, "HEAD moved") || runGit(t, bare, "rev-parse", run.Branch) == runGit(t, run.Worktree, "rev-parse", "HEAD") {
		t.Fatalf("a retry over a checkout that moved on left rows %+v, want the recorded commit unpublished with the new error", rows)
	}
	runGit(t, run.Worktree, "reset", "--quiet", "--hard", head)
	e.retryNow(t, run.ID)
	if got := runGit(t, bare, "rev-parse", run.Branch); got != head {
		t.Fatalf("the retry moved %s to %s, want the recorded %s", run.Branch, got, head)
	}
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the retry %+v, want none", rows)
	}
}

// A person's retry publishes now what the hourly one would, and answers
// what is still unpublished: the failed publish with git's new error while
// the ref stays locked, then nothing once the branch holds the commit.
func TestAPersonsRetryPublishesAFailedFinalPublishNow(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "locked branch", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(bare, "refs", "heads", run.Branch+".lock")
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	ended, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	head := runGit(t, run.Worktree, "rev-parse", "HEAD")
	// An older error in the row, so the answer shows the try's own.
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 {
		t.Fatalf("rows %+v, want the failed publish", rows)
	}
	rows[0].Failure = "an older error"
	if err = e.db.SetPublishRefusal(t.Context(), rows[0]); err != nil {
		t.Fatal(err)
	}
	shown, err := e.sched.RetryPublish(t.Context(), ended)
	if err != nil || len(shown) != 1 || shown[0].Outcome != string(domain.PublishFailed) || shown[0].Head != head || !strings.Contains(shown[0].Error, ".lock") {
		t.Fatalf("RetryPublish with the ref locked = %+v, %v; want the failed publish of %s with git's error", shown, err, head)
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if shown, err = e.sched.RetryPublish(t.Context(), ended); err != nil || len(shown) != 0 {
		t.Fatalf("RetryPublish once the lock is gone = %+v, %v; want nothing unpublished", shown, err)
	}
	if got := runGit(t, bare, "rev-parse", run.Branch); got != head {
		t.Fatalf("the retry moved %s to %s, want %s", run.Branch, got, head)
	}
}

// endedWithFailedPublish is a closed session of e with a failed publish
// row.
func endedWithFailedPublish(t *testing.T, e *testEnv, task string) *domain.Run {
	t.Helper()
	run, _ := e.launchFake(t, task)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	ended, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	row := domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: e.ws.ID, Branch: run.Branch, Head: "h1", Outcome: domain.PublishFailed,
		Failure: gitFailure, UpdatedAt: time.Now().UTC()}
	if err = e.db.SetPublishRefusal(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	return ended
}

// A person's retry of one session does not wait for another session's
// retry, however long that one takes.
func TestAPersonsRetryDoesNotWaitForAnotherSessionsRetry(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	slow, mine := endedWithFailedPublish(t, e, "slow"), endedWithFailedPublish(t, e, "mine")
	entered, release := make(chan struct{}), make(chan struct{})
	e.git.mu.Lock()
	e.git.publishHook = func(run domain.RunID) {
		if run == slow.ID {
			close(entered)
			<-release
		}
	}
	e.git.mu.Unlock()
	hourly := make(chan error, 1)
	go func() { hourly <- e.sched.retryHeldPublishes(t.Context(), slow.ID, nil) }()
	<-entered
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.RetryPublish(t.Context(), mine)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RetryPublish of %s: %v", mine.ID, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("RetryPublish of %s waited 10s for the retry of %s", mine.ID, slow.ID)
	}
	close(release)
	if err := <-hourly; err != nil {
		t.Fatal(err)
	}
}

// A session reopened while a person's retry ran answers that it runs, not
// the rows it had while ended.
func TestAPersonsRetryOfASessionReopenedMeanwhileIsRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ended := endedWithFailedPublish(t, e, "reopened")
	e.git.mu.Lock()
	e.git.publishErr = errors.New(gitFailure)
	e.git.publishHook = func(domain.RunID) {
		r, err := e.db.GetRun(context.Background(), ended.ID)
		if err == nil {
			r.Status = domain.RunRunning
			err = e.db.UpdateRun(context.Background(), r)
		}
		if err != nil {
			t.Error(err)
		}
	}
	e.git.mu.Unlock()
	shown, err := e.sched.RetryPublish(t.Context(), ended)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("RetryPublish of a session reopened meanwhile = %+v, %v; want an invalid-state refusal", shown, err)
	}
}

// listFailingStore fails ListPublishRefusals while fail is set.
type listFailingStore struct {
	store.Store
	fail atomic.Bool
}

func (s *listFailingStore) ListPublishRefusals(ctx context.Context, run domain.RunID) ([]domain.PublishRefusal, error) {
	if s.fail.Load() {
		return nil, errors.New("database is locked")
	}
	return s.Store.ListPublishRefusals(ctx, run)
}

// A person's retry that cannot read what is still unpublished says so,
// rather than answering that nothing is.
func TestAPersonsRetryThatCannotReadTheRowsAfterItFails(t *testing.T) {
	t.Parallel()
	var failing *listFailingStore
	e := newTestEnv(t, func(cfg *Config) {
		failing = &listFailingStore{Store: cfg.Store}
		cfg.Store = failing
	})
	ended := endedWithFailedPublish(t, e, "unreadable")
	e.git.mu.Lock()
	e.git.publishErr = errors.New(gitFailure)
	e.git.publishHook = func(domain.RunID) { failing.fail.Store(true) }
	e.git.mu.Unlock()
	if shown, err := e.sched.RetryPublish(t.Context(), ended); err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("RetryPublish that cannot read the rows after the try = %+v, %v; want the store's error", shown, err)
	}
}

// Each unpublished branch says whether Publish again tries it: a session
// VM's failed commit and a kept checkout are not tried, so they say why,
// and a person's retry leaves them as they were; a failed commit on the
// server is tried.
func TestEachUnpublishedBranchSaysWhetherPublishAgainTriesIt(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "vm session")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	ended, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	extra := domain.RepoKey(run.ID, 1)
	for _, row := range []domain.PublishRefusal{
		{Run: run.ID, Key: run.ID, Workspace: e.ws.ID, Branch: run.Branch, Outcome: domain.PublishCommitFailed, Failure: "error: pre-commit hook failed", UpdatedAt: time.Now().UTC()},
		{Run: run.ID, Key: extra, Workspace: e.ws.ID, Branch: run.Branch + "-api", Outcome: domain.PublishCheckoutKept, Failure: keptError(extra).Error(), UpdatedAt: time.Now().UTC()},
	} {
		if err = e.db.SetPublishRefusal(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	e.git.mu.Lock()
	e.git.vm = true
	e.git.mu.Unlock()
	commits, published := len(e.git.commitsFor(run.ID)), e.git.publishedCount(extra)
	shown, err := e.sched.RetryPublish(t.Context(), ended)
	if err != nil || len(shown) != 2 ||
		shown[0].Outcome != string(domain.PublishCommitFailed) || shown[0].Retry || !strings.Contains(shown[0].RetryReason, "VM's disk") || !strings.Contains(shown[0].RetryReason, "cfd reopen") ||
		shown[1].Outcome != string(domain.PublishCheckoutKept) || shown[1].Retry || !strings.Contains(shown[1].RetryReason, "keeps the session's checkout") ||
		shown[1].Error != keptError(extra).Error() {
		t.Fatalf("RetryPublish of a VM's failed commit and a kept checkout = %+v, %v; want both, neither tried, each saying why", shown, err)
	}
	if len(e.git.commitsFor(run.ID)) != commits || e.git.publishedCount(extra) != published {
		t.Fatal("RetryPublish committed or published a branch it says it does not try")
	}
	e.git.mu.Lock()
	e.git.vm = false
	e.git.mu.Unlock()
	if shown = e.sched.PublishRefusals(t.Context(), ended); len(shown) != 2 || !shown[0].Retry || shown[0].RetryReason != "" || shown[1].Retry {
		t.Fatalf("on the server's own checkout the session shows %+v; want its failed commit tried and its kept checkout not", shown)
	}
}

// A retry of a failed final publish leaves a branch a member moved or
// deleted meanwhile, as the bound's retry does.
func TestAFailedFinalPublishRetryLeavesAMovedOrDeletedBranch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		move func(t *testing.T, bare, branch string)
		want domain.PublishOutcome
	}{
		{"deleted", func(t *testing.T, bare, branch string) {
			runGit(t, bare, "update-ref", "-d", "refs/heads/"+branch)
		}, domain.PublishBranchDeleted},
		{"moved", func(t *testing.T, bare, branch string) {
			tree := runGit(t, bare, "rev-parse", "refs/heads/main^{tree}")
			other := runGit(t, bare, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit-tree", tree, "-p", "refs/heads/main", "-m", "member")
			runGit(t, bare, "update-ref", "refs/heads/"+branch, other)
		}, domain.PublishBranchMoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, seed := realGitEnv(t)
			bare := seed(e.ws.ID)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "member moves", "fake", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(bare, "refs", "heads", run.Branch+".lock")
			if err = os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
			if err = os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			tc.move(t, bare, run.Branch)
			before, _ := exec.Command("git", "-C", bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+run.Branch).Output()
			e.retryNow(t, run.ID)
			rows := e.refusals(t, run.ID)
			if len(rows) != 1 || rows[0].Outcome != tc.want || rows[0].Bound <= 0 || rows[0].Failure != "" {
				t.Fatalf("rows after the retry %+v, want one %s", rows, tc.want)
			}
			if after, _ := exec.Command("git", "-C", bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+run.Branch).Output(); string(after) != string(before) {
				t.Fatalf("the retry moved %s from %q to %q", run.Branch, before, after)
			}
		})
	}
}

// A failed final commit of a real checkout keeps git's error; the retry
// commits and publishes the work while the checkout is on the server.
func TestAFailedFinalCommitIsRetriedWhileTheCheckoutIsKept(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	sub := e.subscribe(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "locked checkout", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := runGit(t, run.Worktree, "rev-parse", "--absolute-git-dir")
	lock := filepath.Join(gitDir, "refs", "heads", run.Branch+".lock")
	if err = os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	base := runGit(t, bare, "rev-parse", run.Branch)
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 || rows[0].Outcome != domain.PublishCommitFailed || rows[0].Failure == "" {
		t.Fatalf("rows %+v, want the failed commit with git's error", rows)
	}
	t.Logf("git's error: %s", rows[0].Failure)
	waitTimelineNote(t, sub, run.ID, rows[0].Failure)
	e.retryNow(t, run.ID)
	if again := e.refusals(t, run.ID); len(again) != 1 || again[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows after a retry whose commit failed again %+v, want the failed commit", again)
	}
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && p.Kind == events.TimelineNote {
				t.Fatalf("a retry whose commit failed again noted %q", p.Message)
			}
		case <-time.After(time.Second):
			drained = true
		}
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	e.retryNow(t, run.ID)
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the retry %+v, want none", rows)
	}
	if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "work.txt"); got != "work.txt" || runGit(t, bare, "rev-parse", run.Branch) == base {
		t.Fatalf("%s lacks the work after the retry", run.Branch)
	}
}

// A retry of a failed final commit whose commit succeeds but whose publish
// the bound refuses leaves the refusal as the row, never a note that the
// branch was published.
func TestAFailedFinalCommitRetryRefusedAtTheBoundKeepsTheRefusal(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	sub := e.subscribe(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "locked big checkout", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	writeBig(t, run.Worktree)
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	lock := filepath.Join(runGit(t, run.Worktree, "rev-parse", "--absolute-git-dir"), "refs", "heads", run.Branch+".lock")
	if err = os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows %+v, want the failed commit", rows)
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	e.retryNow(t, run.ID)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishRefused {
		t.Fatalf("rows after the retry %+v, want the bound's refusal", rows)
	}
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && p.Kind == events.TimelineNote && strings.Contains(p.Message, "Cloudfield published branch") {
				t.Fatalf("a retry refused at the bound noted %q", p.Message)
			}
		case <-time.After(time.Second):
			drained = true
		}
	}
}

// A failed final publish of a checkout whose work its agent committed
// itself keeps the checkout's HEAD as the commit to publish.
func TestAFailedFinalPublishOfACleanCheckoutKeepsItsHead(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "committed itself", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, run.Worktree, "add", "work.txt")
	runGit(t, run.Worktree, "commit", "-q", "-m", "the agent's commit")
	head := runGit(t, run.Worktree, "rev-parse", "HEAD")
	if err = os.WriteFile(filepath.Join(bare, "refs", "heads", run.Branch+".lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishFailed || rows[0].Head != head {
		t.Fatalf("rows %+v, want the failed publish of HEAD %s", rows, head)
	}
}

// An extra repository's failed final publish is kept under its own key and
// branch and retried there; the main repository is published and has no
// row.
func TestAnExtraRepositorysFailedPublishIsKeptAndRetriedUnderItsOwnKey(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	primaryBare := seed(e.ws.ID)
	api := &domain.Workspace{Name: "api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	apiBare := seed(api.ID)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "two repositories", "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}})
	if err != nil {
		t.Fatal(err)
	}
	extra := run.Extras[0]
	for _, dir := range []string{run.Worktree, extra.Worktree} {
		if err = os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lock := filepath.Join(apiBare, "refs", "heads", extra.Branch+".lock")
	if err = os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	key := domain.RepoKey(run.ID, 1)
	head := runGit(t, extra.Worktree, "rev-parse", "HEAD")
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 || rows[0].Key != key || rows[0].Branch != extra.Branch || rows[0].Outcome != domain.PublishFailed || rows[0].Head != head {
		t.Fatalf("rows %+v, want the api repository's failed publish of %s on %s", rows, head, extra.Branch)
	}
	if got := runGit(t, primaryBare, "ls-tree", "--name-only", run.Branch, "work.txt"); got != "work.txt" {
		t.Fatalf("%s lacks the main repository's work", run.Branch)
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	e.retryNow(t, run.ID)
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the retry %+v, want none", rows)
	}
	if got := runGit(t, apiBare, "rev-parse", extra.Branch); got != head {
		t.Fatalf("%s is at %s after the retry, want %s", extra.Branch, got, head)
	}
}

// launchTwoRepos launches a session over e.ws and a second workspace, with
// work in both checkouts, and returns the second's bare repository.
func launchTwoRepos(t *testing.T, e *testEnv, seed func(domain.WorkspaceID) string, task string) (*domain.Run, string) {
	t.Helper()
	seed(e.ws.ID)
	api := &domain.Workspace{Name: "api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	apiBare := seed(api.ID)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{run.Worktree, run.Extras[0].Worktree} {
		if err = os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return run, apiBare
}

// holdLock creates the lock file path and returns its removal.
func holdLock(t *testing.T, path string) func() {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// notesHolding counts the timeline notes on run that hold text until a
// second passes without one.
func notesHolding(sub events.Subscription, run domain.RunID, text string) int {
	n := 0
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && p.Kind == events.TimelineNote && strings.Contains(p.Message, text) {
				n++
			}
		case <-time.After(time.Second):
			return n
		}
	}
}

// A retry whose recommit of the main repository also publishes an extra
// repository's failed publish says once that the extra's branch was
// published.
func TestARetriedCommitThatPublishesAnExtraNotesItOnce(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	run, apiBare := launchTwoRepos(t, e, seed, "commit and extra fail")
	extra := run.Extras[0]
	releaseCommit := holdLock(t, filepath.Join(runGit(t, run.Worktree, "rev-parse", "--absolute-git-dir"), "refs", "heads", run.Branch+".lock"))
	releasePublish := holdLock(t, filepath.Join(apiBare, "refs", "heads", extra.Branch+".lock"))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	rows := e.refusals(t, run.ID)
	if len(rows) != 2 || rows[0].Outcome != domain.PublishCommitFailed || rows[1].Outcome != domain.PublishFailed {
		t.Fatalf("rows %+v, want the main repository's failed commit and the extra's failed publish", rows)
	}
	releaseCommit()
	releasePublish()
	sub := e.subscribe(t)
	e.retryNow(t, run.ID)
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the retry %+v, want none", rows)
	}
	if n := notesHolding(sub, run.ID, "Cloudfield published branch "+extra.Branch+","); n != 1 {
		t.Fatalf("the retry noted %d times that %s was published, want once", n, extra.Branch)
	}
}

// A failed final commit whose checkout is gone is no longer tried: the row
// goes with a note that says so. Checkout cleanup keeps one after a failed
// commit, so the test removes the folder.
func TestAFailedFinalCommitOfAGoneCheckoutIsDropped(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "checkout goes", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	holdLock(t, filepath.Join(runGit(t, run.Worktree, "rev-parse", "--absolute-git-dir"), "refs", "heads", run.Branch+".lock"))
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows %+v, want the failed commit", rows)
	}
	if err = os.RemoveAll(run.Worktree); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	e.retryNow(t, run.ID)
	if rows := e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the checkout went = %+v, want none", rows)
	}
	if note := timelineNote(t, sub, run.ID, run.Branch); !strings.HasPrefix(note, "Cloudfield no longer tries to publish branch ") {
		t.Fatalf("the timeline says %q, want that the branch is no longer tried", note)
	}
}

// An extra repository's failed publish is kept with that repository's
// workspace, so a retry after checkout cleanup published the commit and
// removed the checkout finds it on the extra's branch.
func TestAnExtraRepositorysFailedPublishKeepsItsOwnWorkspace(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	run, apiBare := launchTwoRepos(t, e, seed, "extra publish fails")
	extra := run.Extras[0]
	release := holdLock(t, filepath.Join(apiBare, "refs", "heads", extra.Branch+".lock"))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 || rows[0].Workspace != extra.WorkspaceID {
		t.Fatalf("rows %+v, want the extra's failed publish in workspace %s", rows, extra.WorkspaceID)
	}
	release()
	runGit(t, apiBare, "fetch", "--quiet", extra.Worktree, "HEAD:refs/heads/"+extra.Branch)
	if err := e.sched.cfg.Git.RemoveRunCheckout(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	e.retryNow(t, run.ID)
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the retry %+v, want none", rows)
	}
	if note := timelineNote(t, sub, run.ID, extra.Branch); !strings.HasPrefix(note, "Cloudfield published branch ") {
		t.Fatalf("the timeline says %q, want that %s was published", note, extra.Branch)
	}
}

// waitTimelineNote waits for a timeline note on run that holds text.
func waitTimelineNote(t *testing.T, sub events.Subscription, run domain.RunID, text string) {
	t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && p.Kind == events.TimelineNote && strings.Contains(p.Message, text) {
				return
			}
		case <-deadline:
			t.Fatalf("no timeline note on %s holding %q", run, text)
		}
	}
}
