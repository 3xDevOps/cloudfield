package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// sweep removes the session repository, as the sweep of an ended session
// does, so the next request rebuilds it.
func (e *env) sweep(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(e.h.repoPath(testRun, testWS)); err != nil {
		t.Fatal(err)
	}
}

// TestRebuiltRepositoryFetchesTheForwardFromTheForge holds that a session
// repository rebuilt after a sweep has the branch at its last forward even
// when only the forge holds that commit, and a push on top of it goes
// through.
func TestRebuiltRepositoryFetchesTheForwardFromTheForge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	head := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	e.sweep(t)
	out, err := e.gitErr(e.work, "ls-remote", "origin", "refs/heads/"+testBranch)
	if err != nil || !strings.HasPrefix(out, head) {
		t.Fatalf("ls-remote after the rebuild = %v:\n%s\nwant %s", err, out, head)
	}
	next := e.commit(t, "b.txt", "b")
	if out, err = e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push after the rebuild: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != next {
		t.Fatalf("the forge's branch is %q, want %s", got, next)
	}
}

// TestRebuiltRepositoryWithoutTheForwardStartsTheBranchAgain holds that a
// session repository rebuilt after a sweep, when no repository holds the
// last forward any more, has no branch, and the session's next push is
// taken as the branch's first.
func TestRebuiltRepositoryWithoutTheForwardStartsTheBranchAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	head := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	hostGit(t, e.f, "", "push", "--quiet", e.f.GitURL(e.fullName), ":refs/heads/"+testBranch)
	e.sweep(t)
	out, err := e.gitErr(e.work, "ls-remote", "origin", "refs/heads/"+testBranch)
	if err != nil || strings.TrimSpace(out) != "" {
		t.Fatalf("ls-remote after the rebuild = %v:\n%s\nwant no branch", err, out)
	}
	if out, err = e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push after the rebuild: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != head {
		t.Fatalf("the forge's branch is %q, want %s", got, head)
	}
}

// TestConcurrentRequestsOpenOneSessionRepository holds that requests that
// reach one session repository at once all open it, whether it is there or
// is rebuilt.
func TestConcurrentRequestsOpenOneSessionRepository(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	run, err := e.store.GetRun(t.Context(), testRun)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := e.store.GetWorkspace(t.Context(), testWS)
	if err != nil {
		t.Fatal(err)
	}
	for round := range 10 {
		if round%2 == 1 {
			e.sweep(t)
		}
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Go(func() {
				if _, err := e.h.ensureRepo(t.Context(), run, ws, testBranch); err != nil {
					errs <- err
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: open the session repository: %v", round, err)
		}
	}
}

// TestRestartSweepsEndedReposWithoutGitTraffic holds that an endpoint
// started over the repositories an earlier server left removes those of
// ended sessions before any session reaches it, and listens on no socket
// for it.
func TestRestartSweepsEndedReposWithoutGitTraffic(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	ended := filepath.Join(e.h.repos, string(testRun))
	if _, err := os.Stat(ended); err != nil {
		t.Fatalf("the session repository is not there before the restart: %v", err)
	}
	e.store.mu.Lock()
	run := e.store.runs[testRun]
	run.Status = domain.RunCompleted
	e.store.runs[testRun] = run
	e.store.mu.Unlock()

	restarted, err := New(e.h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	restarted.Start(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err = os.Stat(ended); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the ended session's repository is still there after the restart: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	restarted.startMu.Lock()
	socket := restarted.socket
	restarted.startMu.Unlock()
	if socket != "" {
		t.Fatalf("the restarted endpoint listens on %s with no session's request", socket)
	}
}
