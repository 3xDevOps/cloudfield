package endpoint

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/forgetest"
)

// TestEndpointReceiveGateWalk walks the push rules in order; each refuses
// the push before the forge's branch moves.
func TestEndpointReceiveGateWalk(t *testing.T) {
	t.Parallel()
	t.Run("push option", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefusePushOption, msgPushOption, "-o", "ci.skip", "origin", "HEAD:"+testBranch)
	})
	t.Run("tag", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.commit(t, "a.txt", "a")
		e.git(t, e.work, "tag", "v1")
		e.mustRefuse(t, carry.RefuseTag, msgTagRefused, "origin", "v1")
	})
	t.Run("another branch", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefuseRef, msgRefOnly(testBranch, "refs/heads/other"), "origin", "HEAD:other")
	})
	t.Run("delete", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.forwarded(t, e.base)
		e.mustRefuse(t, carry.RefuseDelete, msgDelete(testBranch), "origin", ":"+testBranch)
	})
	t.Run("rewrite", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.forwarded(t, e.base)
		e.git(t, e.work, "checkout", "--quiet", "--orphan", "unrelated")
		orphan := e.commit(t, "b.txt", "b")
		e.mustRefuse(t, carry.RefuseRewrite, "has been asked to allow this force push", "--force", "origin", "HEAD:"+testBranch)
		raised := e.carry.raised()
		if len(raised) != 1 || raised[0].Kind != carry.RequestForcePush || raised[0].Old != e.base || raised[0].New != orphan {
			t.Fatalf("raised %+v, want one force-push request %s..%s", raised, e.base, orphan)
		}
	})
	t.Run("default branch", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		run, _ := e.store.GetRun(t.Context(), testRun)
		run.Branch = "main"
		e.store.setRun(*run)
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefuseDefaultBranch, msgDefaultBranch("main", e.fullName), "origin", "HEAD:main")
	})
	t.Run("workflow", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.commit(t, ".github/workflows/ci.yml", "on: push\n")
		e.mustRefuse(t, carry.RefuseWorkflow, "A carried session cannot push a change to a file under `.github/workflows/`. Changed: .github/workflows/ci.yml.", "origin", "HEAD:"+testBranch)
	})
}

// TestEndpointAtomicRefusal holds that a push of the session's branch with
// another ref is refused whole: neither ref moves.
func TestEndpointAtomicRefusal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	head := e.commit(t, "a.txt", "a")
	e.mustRefuse(t, carry.RefuseRef, "not refs/heads/other", "origin", "HEAD:"+testBranch, "HEAD:other")
	out := e.git(t, e.work, "ls-remote", "origin")
	if strings.Contains(out, head) {
		t.Fatalf("the session repository took a ref of the refused push:\n%s", out)
	}
	e.noForgeWrite(t)
}

func TestEndpointUnconfinedSourceRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.carry.mu.Lock()
	e.carry.confined[testRun] = false
	e.carry.mu.Unlock()
	out, err := e.gitErr(e.work, "ls-remote", "origin")
	if err == nil || !strings.Contains(out, "403") {
		t.Fatalf("ls-remote from an unconfined sandbox = %v:\n%s", err, out)
	}
	e.noForgeWrite(t)
}

func TestEndpointRefusesOtherWorkspace(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	resp, err := http.Get(e.srv.URL + "/ws-other.git/info/refs?service=git-upload-pack")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("another workspace's repository answered %s, want 403", resp.Status)
	}
	e.noForgeWrite(t)
}

func TestEndpointRefusesLFSAndAPI(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/ws-app.git/info/lfs/objects/batch"},
		{http.MethodGet, "/repos/acme/app"},
		{http.MethodGet, "/ws-app.git/HEAD"},
		{http.MethodPost, "/github.com/acme/app.git/git-receive-pack"},
	} {
		req, err := http.NewRequest(c.method, e.srv.URL+c.path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s answered %s, want 403", c.method, c.path, resp.Status)
		}
	}
	e.noForgeWrite(t)
}

func TestEndpointFetchPassthroughAddsCredentialOnlyForOwnRepository(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.f.CreateRepo("acme/lib", forgetest.RepoOptions{})
	e.git(t, e.work, "fetch", "--quiet", "origin")
	e.git(t, "", "ls-remote", e.srv.URL+"/github.com/acme/lib.git")
	own, public := 0, 0
	for _, r := range e.f.Requests() {
		switch {
		case strings.HasPrefix(r.Path, "/acme/app.git/"):
			own++
			if r.Authorization != forgetest.BasicAuth(forgetest.Token) {
				t.Fatalf("a fetch of the session's own repository went with %q", r.Authorization)
			}
		case strings.HasPrefix(r.Path, "/acme/lib.git/"):
			public++
			if r.Authorization != "" {
				t.Fatalf("a public fetch went with %q", r.Authorization)
			}
		default:
			t.Fatalf("unexpected forge request %s %s", r.Method, r.Path)
		}
	}
	if own == 0 || public == 0 {
		t.Fatalf("own fetches %d, public fetches %d; want both", own, public)
	}
}

func TestEndpointPublicPassthroughSendsNoCredential(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.f.CreateRepo("acme/private", forgetest.RepoOptions{Private: true})
	if out, err := e.gitErr("", "ls-remote", e.srv.URL+"/github.com/acme/private.git"); err == nil {
		t.Fatalf("a private repository was read by the public route:\n%s", out)
	}
	out, err := e.gitErr("", "ls-remote", e.srv.URL+"/github.com/acme/app.git")
	if err == nil || !strings.Contains(out, "403") {
		t.Fatalf("the session's own repository by the public route = %v:\n%s", err, out)
	}
	for _, r := range e.f.Requests() {
		if strings.HasPrefix(r.Path, "/acme/private.git/") && r.Authorization != "" {
			t.Fatalf("the public route sent %q to %s", r.Authorization, r.Path)
		}
	}
}

// TestEndpointConcurrentPushWaits holds that a second push of a session's
// repository waits for the first and is refused only when the wait runs out.
func TestEndpointConcurrentPushWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.commit(t, "a.txt", "a")
	path := e.h.repoPath(testRun, testWS)
	e.h.lockWait = 200 * time.Millisecond
	unlock, ok := e.h.lock(context.Background(), path)
	if !ok {
		t.Fatal("take the push slot")
	}
	if out, err := e.push("origin", "HEAD:"+testBranch); err == nil {
		t.Fatalf("a push went through while another held the slot:\n%s", out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != "" {
		t.Fatalf("the forge's branch is %s after a busy push", got)
	}
	e.h.lockWait = time.Minute
	done := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		unlock()
		close(done)
	}()
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("a push that waited for the slot failed: %v\n%s", err, out)
	}
	<-done
}

// TestFirstPushAndStaleOldRef holds that a push with no old id goes through
// only for a branch the forge does not have or the server forwarded, and
// that every forward is leased on the tip the server expects.
func TestFirstPushAndStaleOldRef(t *testing.T) {
	t.Parallel()
	t.Run("absent on the forge", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		head := e.commit(t, "a.txt", "a")
		if out, err := e.push("origin", "HEAD:"+testBranch); err != nil || !strings.Contains(out, "forwarded "+testBranch) {
			t.Fatalf("first push = %v:\n%s", err, out)
		}
		if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != head {
			t.Fatalf("the forge's branch is %q, want %s", got, head)
		}
		fwd, err := e.store.GetCarryForward(t.Context(), testRun, testWS, testBranch)
		if err != nil || fwd.Head != head || fwd.Repository != e.fullName {
			t.Fatalf("recorded forward %+v, %v", fwd, err)
		}
		e.bus.mu.Lock()
		defer e.bus.mu.Unlock()
		if !slices.ContainsFunc(e.bus.events, func(ev events.Event) bool {
			p, ok := ev.Payload.(events.TimelinePayload)
			return ok && p.AgentNamed && strings.Contains(p.Message, testBranch)
		}) {
			t.Fatalf("the push's notes %+v, want one marked as naming what the agent chose", e.bus.events)
		}
	})
	t.Run("present and not the session's", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.forgeCommit(t, testBranch, map[string]string{"other.txt": "o"})
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefuseForeignBranch, msgForeign(testBranch, e.fullName), "origin", "HEAD:"+testBranch)
	})
	t.Run("forge moved since the last forward", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		first := e.commit(t, "a.txt", "a")
		if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
			t.Fatalf("first push: %v\n%s", err, out)
		}
		other := e.forgeCommit(t, testBranch, map[string]string{"other.txt": "o"})
		e.commit(t, "b.txt", "b")
		out, err := e.push("origin", "HEAD:"+testBranch)
		if err == nil {
			t.Fatalf("a push over another person's commit went through:\n%s", out)
		}
		if got := e.carry.lastRefusal(t).Kind; got != carry.RefuseForgeRefused {
			t.Fatalf("recorded %q, want %q:\n%s", got, carry.RefuseForgeRefused, out)
		}
		if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != other {
			t.Fatalf("the forge's branch is %q, want the other person's %s (first forward %s)", got, other, first)
		}
	})
}

func TestEndpointAllowedForcePushReachesForge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.forwarded(t, e.base)
	e.git(t, e.work, "checkout", "--quiet", "--orphan", "unrelated")
	orphan := e.commit(t, "b.txt", "b")
	e.carry.allow(e.fullName, e.base, orphan)
	if out, err := e.push("--force", "origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("allowed force push: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != orphan {
		t.Fatalf("the forge's branch is %q, want %s", got, orphan)
	}
	if raised := e.carry.raised(); len(raised) != 0 {
		t.Fatalf("raised %+v, want no request for an allowed force push", raised)
	}
	if got := e.carry.forcePushed(); len(got) != 1 {
		t.Fatalf("force pushes used %v, want the one allowed", got)
	}
}

// TestDroppedPushThenAmendIsNotForwardedAsRewrite holds that a push must
// descend from the branch's last recorded forward, whatever the session
// repository's branch holds, or it is a force push that needs a request.
func TestDroppedPushThenAmendIsNotForwardedAsRewrite(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	first := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	second := e.commit(t, "b.txt", "b")
	e.forwarded(t, second)
	e.git(t, e.work, "commit", "--quiet", "--amend", "-m", "amended")
	amended := e.git(t, e.work, "rev-parse", "HEAD")
	if parent := e.git(t, e.work, "rev-parse", "HEAD^"); parent != first {
		t.Fatalf("the amended commit's parent is %s, want %s", parent, first)
	}
	e.mustRefuse(t, carry.RefuseRewrite, "has been asked to allow this force push", "origin", "HEAD:"+testBranch)
	raised := e.carry.raised()
	if len(raised) != 1 || raised[0].Kind != carry.RequestForcePush || raised[0].Old != second || raised[0].New != amended {
		t.Fatalf("raised %+v, want one force-push request %s..%s", raised, second, amended)
	}
}

// TestQueuedStaleOldCannotRewriteForward holds that of two pushes that
// both saw one tip, the one whose turn comes second is refused before
// anything reaches the forge: its old commit is no longer the branch's tip.
func TestQueuedStaleOldCannotRewriteForward(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	tip := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("first push: %v\n%s", err, out)
	}
	other := filepath.Join(t.TempDir(), "other")
	e.git(t, "", "clone", "--quiet", "--branch", testBranch, e.srv.URL+"/"+string(testWS)+".git", other)
	if got := e.git(t, other, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("the second checkout is at %s, want %s", got, tip)
	}
	mine := e.commit(t, "b.txt", "b")
	e.git(t, other, "commit", "--quiet", "--allow-empty", "-m", "sibling")
	theirs := e.git(t, other, "rev-parse", "HEAD")

	e.h.lockWait = time.Minute
	unlock, ok := e.h.lock(context.Background(), e.h.repoPath(testRun, testWS))
	if !ok {
		t.Fatal("take the push slot")
	}
	e.posts.Store(0)
	errs := make(chan error, 2)
	for _, dir := range []string{e.work, other} {
		go func() {
			out, err := e.gitErr(dir, "push", "origin", "HEAD:"+testBranch)
			if err != nil {
				err = fmt.Errorf("%w: %s", err, out)
			}
			errs <- err
		}()
	}
	deadline := time.Now().Add(30 * time.Second)
	for e.posts.Load() < 2 {
		if time.Now().After(deadline) {
			unlock()
			t.Fatal("the two pushes did not both reach the endpoint")
		}
		time.Sleep(10 * time.Millisecond)
	}
	unlock()
	var failed int
	for range 2 {
		if err := <-errs; err != nil {
			failed++
			if !strings.Contains(err.Error(), msgStale(testBranch)) {
				t.Errorf("the refused push said: %v", err)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("%d pushes refused, want one", failed)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != mine && got != theirs {
		t.Fatalf("the forge's branch is %q, want one of %s and %s", got, mine, theirs)
	}
	if got := e.carry.lastRefusal(t).Kind; got != carry.RefuseStale {
		t.Fatalf("recorded %q, want %q", got, carry.RefuseStale)
	}
	if raised := e.carry.raised(); len(raised) != 0 {
		t.Fatalf("raised %+v, want no request for a stale push", raised)
	}
}

// TestNamedExistingBranchRewriteRetry holds that the session sees the
// forge's tip of a branch named at launch before its first push, a push
// that does not descend from it asks for a force push, and once allowed
// the same push replaces the forge's branch.
func TestNamedExistingBranchRewriteRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{launch: true})
	theirs := e.forgeCommit(t, testBranch, map[string]string{"other.txt": "o"})
	mine := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err == nil || !strings.Contains(out, "non-fast-forward") && !strings.Contains(out, "fetch first") {
		t.Fatalf("a push that does not descend from the forge's tip: %v\n%s", err, out)
	}
	e.mustRefuse(t, carry.RefuseRewrite, "has been asked to allow this force push", "--force", "origin", "HEAD:"+testBranch)
	if raised := e.carry.raised(); len(raised) != 1 || raised[0].Old != theirs || raised[0].New != mine {
		t.Fatalf("raised %+v, want one force-push request %s..%s", raised, theirs, mine)
	}
	e.carry.allow(e.fullName, theirs, mine)
	if out, err := e.push("--force", "origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("allowed force push: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != mine {
		t.Fatalf("the forge's branch is %q, want %s", got, mine)
	}
}

// TestLaunchRewriteAllowanceDoesNotFollowOrigin holds that a force push
// allowed for one repository is no allowance for the workspace's
// repository: the push is refused and asked for again, naming the
// workspace's repository.
func TestLaunchRewriteAllowanceDoesNotFollowOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{launch: true})
	theirs := e.forgeCommit(t, testBranch, map[string]string{"other.txt": "o"})
	mine := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err == nil {
		t.Fatalf("a push that does not descend from the forge's tip went through\n%s", out)
	}
	e.carry.allow("fork/app", theirs, mine)
	e.mustRefuse(t, carry.RefuseRewrite, "has been asked to allow this force push", "--force", "origin", "HEAD:"+testBranch)
	if raised := e.carry.raised(); len(raised) != 1 || raised[0].Repository != e.fullName {
		t.Fatalf("raised %+v, want one force-push request naming %s", raised, e.fullName)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != theirs {
		t.Fatalf("the forge's branch is %q, want it kept at %s", got, theirs)
	}
}

// TestAllowedForcePushSurvivesUnreachableForge holds that an allowed force
// push is used only by the push that reaches the forge.
func TestAllowedForcePushSurvivesUnreachableForge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.forwarded(t, e.base)
	e.git(t, e.work, "checkout", "--quiet", "--orphan", "unrelated")
	orphan := e.commit(t, "b.txt", "b")
	e.carry.allow(e.fullName, e.base, orphan)
	rules := "/repos/" + e.fullName + "/rules/branches/" + testBranch
	e.f.Fail(http.MethodGet, rules, http.StatusBadGateway)
	e.mustRefuse(t, carry.RefuseForgeUnreachable, "could not be read", "--force", "origin", "HEAD:"+testBranch)
	if got := e.carry.forcePushed(); len(got) != 0 {
		t.Fatalf("a refused push used the allowed force push: %v", got)
	}
	e.f.Fail(http.MethodGet, rules, 0)
	if out, err := e.push("--force", "origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("allowed force push after the forge answered again: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != orphan {
		t.Fatalf("the forge's branch is %q, want %s", got, orphan)
	}
	if got := e.carry.forcePushed(); len(got) != 1 {
		t.Fatalf("force pushes used %v, want the one allowed", got)
	}
	if raised := e.carry.raised(); len(raised) != 0 {
		t.Fatalf("raised %+v, want no request for an allowed force push", raised)
	}
}

func TestEndpointForeignBranchAllowedForLaunchNamedBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{launch: true})
	e.forgeCommit(t, testBranch, map[string]string{"other.txt": "o"})
	e.git(t, e.work, "fetch", "--quiet", "origin", testBranch)
	e.git(t, e.work, "reset", "--quiet", "--hard", "FETCH_HEAD")
	head := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push of the branch named at launch: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != head {
		t.Fatalf("the forge's branch is %q, want %s", got, head)
	}
}

func TestEndpointRenameMovesTheAllowedRef(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	head := e.commit(t, "a.txt", "a")
	run, _ := e.store.GetRun(t.Context(), testRun)
	run.Branch = "cloudfield/renamed"
	e.store.setRun(*run)
	e.mustRefuse(t, carry.RefuseRef, msgRefOnly("cloudfield/renamed", "refs/heads/"+testBranch), "origin", "HEAD:"+testBranch)
	if out, err := e.push("origin", "HEAD:cloudfield/renamed"); err != nil {
		t.Fatalf("push of the new name: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/cloudfield/renamed"); got != head {
		t.Fatalf("the forge's renamed branch is %q, want %s", got, head)
	}
}

func TestEndpointWorkflowChangeAllowedWhenSameAsForgeBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	const workflow = "on: pull_request\n"
	e.forgeCommit(t, "main", map[string]string{".github/workflows/ci.yml": workflow})
	head := e.commit(t, ".github/workflows/ci.yml", workflow)
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push of the base's own workflow: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != head {
		t.Fatalf("the forge's branch is %q, want %s", got, head)
	}
	e.commit(t, ".github/workflows/ci.yml", "on: push\n")
	e.mustRefuse(t, carry.RefuseWorkflow, ".github/workflows/ci.yml", "origin", "HEAD:"+testBranch)
}

func TestEndpointWorkflowAddDeleteRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{files: map[string]string{".github/workflows/ci.yml": "on: push\n"}})
	e.git(t, e.work, "rm", "--quiet", ".github/workflows/ci.yml")
	e.git(t, e.work, "commit", "--quiet", "-m", "drop the workflow")
	e.mustRefuse(t, carry.RefuseWorkflow, ".github/workflows/ci.yml", "origin", "HEAD:"+testBranch)
	e.git(t, e.work, "reset", "--quiet", "--hard", "HEAD~1")
	e.commit(t, ".github/workflows/new.yml", "on: push\n")
	e.mustRefuse(t, carry.RefuseWorkflow, ".github/workflows/new.yml", "origin", "HEAD:"+testBranch)
}

// TestProtectedDestinationIsRefused holds that the forge's rules for the
// destination are read at every forward: a protected branch is refused
// with a request to publish it, and an unreadable answer refuses the push.
func TestProtectedDestinationIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("protected", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{repo: forgetest.RepoOptions{Protected: []string{testBranch}}})
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefuseForgeRefused, "is protected on github.com/"+e.fullName, "origin", "HEAD:"+testBranch)
		raised := e.carry.raised()
		if len(raised) != 1 || raised[0].Kind != carry.RequestProtected || raised[0].Repository != e.fullName {
			t.Fatalf("raised %+v, want one protected-branch request for %s", raised, e.fullName)
		}
		for _, r := range e.f.Requests() {
			if strings.HasSuffix(r.Path, "/git-receive-pack") {
				t.Fatalf("the forge received a push of a protected branch: %s", r.Path)
			}
		}
	})
	t.Run("rules unread", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, envOptions{})
		e.f.Fail(http.MethodGet, "/repos/"+e.fullName+"/rules/branches/"+testBranch, http.StatusInternalServerError)
		e.commit(t, "a.txt", "a")
		e.mustRefuse(t, carry.RefuseForgeUnreachable, "could not be read", "origin", "HEAD:"+testBranch)
		out := e.carry.lastRefusal(t).Message
		if strings.Contains(out, forgetest.Token) || strings.Contains(out, forgetest.BasicAuth(forgetest.Token)) {
			t.Fatalf("the refusal holds the login: %s", out)
		}
	})
}

// TestKeptBranchPublicationReachesOwner holds that a push for a workspace
// whose origin is not GitHub is kept on the server and asks the session
// tree's owner to publish it, with nothing sent to any forge.
func TestKeptBranchPublicationReachesOwner(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{origin: "https://git.example.test/acme/app.git"})
	head := e.commit(t, "a.txt", "a")
	out, err := e.push("origin", "HEAD:"+testBranch)
	if err != nil || !strings.Contains(out, "kept in Cloudfield") || !strings.Contains(out, "Ada has been asked to publish it") {
		t.Fatalf("push of a kept branch = %v:\n%s", err, out)
	}
	raised := e.carry.raised()
	if len(raised) != 1 || raised[0].Kind != carry.RequestPublish || raised[0].Ref != "refs/heads/"+testBranch || raised[0].New != head {
		t.Fatalf("raised %+v, want one publish request of %s at %s", raised, testBranch, head)
	}
	if got := e.git(t, "", "--git-dir", e.h.repoPath(testRun, testWS), "rev-parse", "refs/heads/"+testBranch); got != head {
		t.Fatalf("the session repository has %q, want %s", got, head)
	}
	e.noForgeWrite(t)
}

func TestEndpointNoLoginRaisesLoginRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.creds.mu.Lock()
	e.creds.token, e.creds.err = "", errNoLogin
	e.creds.mu.Unlock()
	e.commit(t, "a.txt", "a")
	e.mustRefuse(t, carry.RefuseNoLogin, "has no working GitHub login", "origin", "HEAD:"+testBranch)
	e.carry.mu.Lock()
	logins := append([]domain.Run(nil), e.carry.logins...)
	e.carry.mu.Unlock()
	if len(logins) != 1 || logins[0].Branch != testBranch || logins[0].WorkspaceID != testWS {
		t.Fatalf("login requests %+v, want one for %s", logins, testBranch)
	}
}

// TestEndpointExtraRepositoryOwnBranch holds that each repository of a
// session takes only that repository's own branch.
func TestEndpointExtraRepositoryOwnBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	const libWS domain.WorkspaceID = "ws-lib"
	const libBranch = "cloudfield/lib-fix"
	libBase := e.f.CreateRepo("acme/lib", forgetest.RepoOptions{})
	libRepo := filepath.Join(t.TempDir(), "lib.git")
	hostGit(t, e.f, "", "clone", "--quiet", "--bare", e.f.GitURL("acme/lib"), libRepo)
	e.repos[libWS] = libRepo
	e.store.mu.Lock()
	e.store.wss[libWS] = domain.Workspace{ID: libWS, Name: "lib", Origin: "https://github.com/acme/lib.git"}
	e.store.mu.Unlock()
	run, _ := e.store.GetRun(t.Context(), testRun)
	run.Extras = []domain.RunRepo{{WorkspaceID: libWS, Name: "lib", Branch: libBranch, BaseBranch: "main", BaseCommit: libBase}}
	e.store.setRun(*run)

	lib := filepath.Join(t.TempDir(), "lib")
	e.git(t, "", "clone", "--quiet", e.srv.URL+"/"+string(libWS)+".git", lib)
	if err := os.WriteFile(filepath.Join(lib, "lib.txt"), []byte("lib"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.git(t, lib, "add", "-A")
	e.git(t, lib, "commit", "--quiet", "-m", "lib change")
	head := e.git(t, lib, "rev-parse", "HEAD")
	out, err := e.gitErr(lib, "push", "origin", "HEAD:"+testBranch)
	if err == nil || !strings.Contains(out, msgRefOnly(libBranch, "refs/heads/"+testBranch)) {
		t.Fatalf("push of the primary's branch to the extra repository = %v:\n%s", err, out)
	}
	if out, err = e.gitErr(lib, "push", "origin", "HEAD:"+libBranch); err != nil {
		t.Fatalf("push of the extra repository's own branch: %v\n%s", err, out)
	}
	if got := e.f.Ref("acme/lib", "refs/heads/"+libBranch); got != head {
		t.Fatalf("the forge's lib branch is %q, want %s", got, head)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+libBranch); got != "" {
		t.Fatalf("the primary repository took the lib branch at %s", got)
	}
}

// TestCarryOriginChangeInvalidatesForwardAndTap holds that a forward
// recorded for one repository counts as none once the workspace's origin
// names another.
func TestCarryOriginChangeInvalidatesForwardAndTap(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push to the first origin: %v\n%s", err, out)
	}
	const moved = "acme/moved"
	e.f.CreateRepo(moved, forgetest.RepoOptions{})
	e.store.setOrigin(testWS, "https://github.com/"+moved+".git")
	head := e.commit(t, "b.txt", "b")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push to the new origin: %v\n%s", err, out)
	}
	if got := e.f.Ref(moved, "refs/heads/"+testBranch); got != head {
		t.Fatalf("the new origin's branch is %q, want %s", got, head)
	}
	fwd, err := e.store.GetCarryForward(t.Context(), testRun, testWS, testBranch)
	if err != nil || fwd.Repository != moved || fwd.Head != head {
		t.Fatalf("recorded forward %+v, %v; want %s at %s", fwd, err, moved, head)
	}
}

// TestCarryOffLongDataDir holds that the endpoint creates nothing and
// listens on nothing until a carried session first reaches it, and that a
// data directory too long for a unix socket path still serves pushes.
func TestCarryOffLongDataDir(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), strings.Repeat("long-data-directory-", 8))
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	idle, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	idle.Start(t.Context())
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 {
		t.Fatalf("the data directory holds %v (err %v) before any carried session reached the endpoint", entries, err)
	}
	e := newEnv(t, envOptions{state: state})
	head := e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push with a long data directory: %v\n%s", err, out)
	}
	if got := e.f.Ref(e.fullName, "refs/heads/"+testBranch); got != head {
		t.Fatalf("the forge's branch is %q, want %s", got, head)
	}
}

// TestCarriedForgeCallsUseTheTreeOwnersLogin holds that a push of a session
// whose home member is not the owner of its session tree reads the forge,
// forwards and records a working login with the tree owner's login.
func TestCarriedForgeCallsUseTheTreeOwnersLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	e.store.mu.Lock()
	run := e.store.runs[testRun]
	run.HomeMemberID = "member-home"
	e.store.runs[testRun] = run
	e.store.mu.Unlock()
	e.carry.mu.Lock()
	e.carry.owner = "owner-1"
	e.carry.mu.Unlock()
	e.creds.mu.Lock()
	e.creds.read = nil
	e.creds.mu.Unlock()
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil || !strings.Contains(out, "forwarded "+testBranch) {
		t.Fatalf("push = %v:\n%s", err, out)
	}
	e.creds.mu.Lock()
	read := append([]domain.MemberID(nil), e.creds.read...)
	e.creds.mu.Unlock()
	if len(read) == 0 {
		t.Fatal("the push read no forge login")
	}
	for _, m := range read {
		if m != "owner-1" {
			t.Fatalf("forge logins read for %v, want only the tree owner owner-1", read)
		}
	}
	e.carry.mu.Lock()
	worked := append([]domain.MemberID(nil), e.carry.worked...)
	e.carry.mu.Unlock()
	if len(worked) != 1 || worked[0] != "owner-1" {
		t.Fatalf("working logins recorded for %v, want owner-1", worked)
	}
}
