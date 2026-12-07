package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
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
				if shown := e.sched.PublishRefusals(t.Context(), r); len(shown) != 0 {
					t.Fatalf("the session's publish_refusals send %+v, want none until the dashboard shows this outcome", shown)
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

// slowCommit holds every CommitAll of e until release, or the test's end.
func slowCommit(t *testing.T, e *testEnv) (release func()) {
	held := make(chan struct{})
	e.git.mu.Lock()
	e.git.commitHook = func(domain.RunID, string) { <-held }
	e.git.mu.Unlock()
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	return release
}

// A kill answers while the final commit and publish it started still run,
// with a note on the timeline. The session ends once they do, with the
// commit made and the publish's failure as its row, and no second kill.
func TestAKillAnswersBeforeASlowFinalCommitEnds(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "slow commit")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	s2.cfg.captureAnswer = 200 * time.Millisecond
	e.git.mu.Lock()
	e.git.publishErr = errors.New(gitFailure)
	e.git.mu.Unlock()
	release := slowCommit(t, e)
	answered := time.Now()
	if err := s2.Kill(t.Context(), run.ID, e.member.ID); err != nil || time.Since(answered) > 5*time.Second {
		t.Fatalf("Kill during a slow commit = %v after %s, want it answered at once", err, time.Since(answered))
	}
	waitTimelineNote(t, sub, run.ID, endingNote)
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status.Terminal() || len(e.git.commitsFor(run.ID)) != 0 {
		t.Fatalf("before the commit ends the session is %+v, %v with commits %v; want it still running, uncommitted", r, err, e.git.commitsFor(run.ID))
	}
	release()
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "wip: slow commit" {
		t.Fatalf("commits %v, want the kill's alone", got)
	}
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishFailed || rows[0].Failure != gitFailure {
		t.Fatalf("rows %+v, want the failed publish", rows)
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
	s2.cfg.captureAnswer = 200 * time.Millisecond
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

// A parent's stop that answered while the child's final commit ran ends
// the child once the commit does, though the call it answered is over.
func TestAParentStopAnsweredDuringASlowCommitEndsTheChild(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "stopped child")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	s2.cfg.captureAnswer = 200 * time.Millisecond
	release := slowCommit(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	if err := s2.StopForParent(ctx, run.ID, "parent", ctx.Err); err != nil {
		t.Fatalf("StopForParent during a slow commit = %v, want it answered", err)
	}
	cancel()
	release()
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if got := e.git.commitsFor(run.ID); len(got) != 1 {
		t.Fatalf("commits %v, want the stop's alone", got)
	}
}

// A close of a terminal session answers while its final commit still runs,
// with the session's container left paused, never resumed; the close ends
// it once the commit does.
func TestATUICloseAnswersBeforeASlowFinalCommitEnds(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.cfg.captureAnswer = 200 * time.Millisecond
	run, c := e.launchFake(t, "slow close")
	release := slowCommit(t, e)
	answered := time.Now()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil || time.Since(answered) > 5*time.Second {
		t.Fatalf("CloseRun during a slow commit = %v after %s, want it answered at once", err, time.Since(answered))
	}
	if got := c.currentState(); got != "paused" {
		t.Fatalf("after the close answered the container is %q, want it paused", got)
	}
	time.Sleep(300 * time.Millisecond)
	if got := c.currentState(); got == "running" {
		t.Fatal("the closed session's container was resumed while its commit ran")
	}
	release()
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "wip: slow close" {
		t.Fatalf("commits %v, want the close's alone", got)
	}
	if got := c.currentState(); got == "running" {
		t.Fatalf("the closed session's container is %q", got)
	}
}

// A close whose every commit outlasts the wait still ends the session
// after the one final commit it started, with one note.
func TestACloseEndsAfterOneCommitThatIsAlwaysSlow(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.cfg.captureAnswer = 200 * time.Millisecond
	run, _ := e.launchFake(t, "always slow")
	sub := e.subscribe(t)
	e.git.mu.Lock()
	e.git.commitHook = func(domain.RunID, string) { time.Sleep(500 * time.Millisecond) }
	e.git.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if got := e.git.commitsFor(run.ID); len(got) != 1 {
		t.Fatalf("commits %v, want the close's alone", got)
	}
	notes := 0
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && p.Kind == events.TimelineNote && p.Message == endingNote {
				notes++
			}
		case <-time.After(time.Second):
			drained = true
		}
	}
	if notes != 1 {
		t.Fatalf("%d ending notes, want 1", notes)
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
