//go:build integration

package gitengine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

func renameInCheckout(t *testing.T, e *Engine, run domain.RunID) func(old, renamed string) error {
	t.Helper()
	checkout, err := e.checkoutPath(run)
	if err != nil {
		t.Fatal(err)
	}
	return func(old, renamed string) error {
		_, err := e.git(t.Context(), checkout, "branch", "-m", old, renamed)
		return err
	}
}

func TestRenameMovesTheBranchWithItsMarker(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	old, tip := publishRun(t, e, "ws1", "run1", "artifact")

	branch, err := e.RenameRunBranch(ctx, "run1", domain.DefaultBranchPrefix, "Fix-Login", false, renameInCheckout(t, e, "run1"))
	if err != nil || branch != "cloudfield/fix-login" {
		t.Fatalf("RenameRunBranch = %q, %v, want cloudfield/fix-login", branch, err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/"+branch); got != tip {
		t.Fatalf("renamed branch at %s, want the old tip %s", got, tip)
	}
	if ownedMarkerExists(t, e, "ws1", old) || !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("the owned marker did not move with the branch")
	}
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if held, err := e.branchExists(ctx, repo, old); err != nil || held {
		t.Fatalf("old branch %s still held (%v)", old, err)
	}
	cl := filepath.Join(t.TempDir(), "c")
	gitc(t, filepath.Dir(cl), "clone", "--branch", branch, url("ws1"), "c")
	gitc(t, cl, "commit", "--amend", "--allow-empty", "-m", "rewrite")
	if out := gitcFail(t, cl, "push", "--force", url("ws1"), "HEAD:refs/heads/"+branch); !strings.Contains(out, "owned by the Cloudfield server") {
		t.Fatalf("force-push to the renamed branch was not refused by its marker:\n%s", out)
	}

	// The next publish moves the new name and never brings the old one back.
	checkout, err := e.checkoutPath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run1", "more", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	next, err := e.PublishRunBranch(ctx, "run1")
	if err != nil {
		t.Fatalf("PublishRunBranch after the rename: %v", err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/"+branch); got != next {
		t.Fatalf("renamed branch at %s after the publish, want %s", got, next)
	}
	if held, err := e.branchExists(ctx, repo, old); err != nil || held {
		t.Fatalf("a publish after the rename brought back %s (%v)", old, err)
	}
}

func TestRenameToATakenNameAddsTheSessionID(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	first, _ := publishRun(t, e, "ws1", "run-aaaa1", "fix login")
	second, _ := publishRun(t, e, "ws1", "run-bbbb2", "fix login")
	if first != "cloudfield/fix-login" || second != "cloudfield/fix-login-bbbb2" {
		t.Fatalf("launch names %q, %q", first, second)
	}

	// Naming the task's own name keeps the branch the session already has.
	branch, err := e.RenameRunBranch(ctx, "run-bbbb2", domain.DefaultBranchPrefix, "fix-login", false, renameInCheckout(t, e, "run-bbbb2"))
	if err != nil || branch != second {
		t.Fatalf("RenameRunBranch to its own task = %q, %v, want %q kept", branch, err, second)
	}

	branch, err = e.RenameRunBranch(ctx, "run-aaaa1", domain.DefaultBranchPrefix, "fix-login-bbbb2", false, renameInCheckout(t, e, "run-aaaa1"))
	if err != nil || branch != "cloudfield/fix-login-bbbb2-aaaa1" {
		t.Fatalf("RenameRunBranch to another session's name = %q, %v, want the id added", branch, err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/"+second); got == "" {
		t.Fatalf("the other session's branch %s moved", second)
	}
}

func TestRenameRefusesANameThatCannotBeHeld(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	old, _ := publishRun(t, e, "ws1", "run1", "fix")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", "refs/heads/cloudfield/team", "refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fix/login", "team/login", "Not a name!"} {
		branch, err := e.RenameRunBranch(ctx, "run1", domain.DefaultBranchPrefix, name, false, renameInCheckout(t, e, "run1"))
		if !errors.Is(err, ErrBranchName) {
			t.Fatalf("RenameRunBranch(%q) = %q, %v, want ErrBranchName", name, branch, err)
		}
		if name == "fix/login" && !strings.Contains(err.Error(), "nests with the session's branch") {
			t.Fatalf("RenameRunBranch(%q) = %v, want it to say the name nests with the session's branch", name, err)
		}
	}
	meta, err := e.readRunMeta("run1")
	if err != nil || meta.Branch != old || meta.Rename != "" {
		t.Fatalf("identity after refused renames = %+v, %v, want %s with nothing pending", meta, err, old)
	}
}

// A server that stopped between the ref transaction and the identity's
// write settles the rename when it starts again.
func TestRenameSettlesAfterAStoppedServer(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	old, tip := publishRun(t, e, "ws1", "run1", "artifact")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	const renamed = "cloudfield/fix-login"
	meta.Rename = renamed
	if err = e.writeRunMeta("run1", meta); err != nil {
		t.Fatal(err)
	}
	marker, err := e.markerObject(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	lines := append(createRefLines("refs/heads/"+renamed, tip, marker), deleteRefLines("refs/heads/"+old, tip)...)
	if err = e.updateRefs(ctx, repo, "", lines...); err != nil {
		t.Fatal(err)
	}

	// The restarted server settles it before another session can take the
	// old name, which the session would otherwise keep as its own.
	if branches := e.SettleRenames(ctx); branches["run1"] != renamed {
		t.Fatalf("SettleRenames gave run1 %q, want %s for the store", branches["run1"], renamed)
	}
	if other, _ := publishRun(t, e, "ws1", "run2", "artifact"); other != old {
		t.Fatalf("a new session with the same task got %s, want the freed name %s", other, old)
	}
	branch, err := e.RunBranch(ctx, "run1")
	if err != nil || branch != renamed {
		t.Fatalf("RunBranch = %q, %v, want %s", branch, err, renamed)
	}
	if meta, err = e.readRunMeta("run1"); err != nil || meta.Branch != renamed || meta.Rename != "" {
		t.Fatalf("identity = %+v, %v, want %s settled", meta, err, renamed)
	}
}

// A publish that read the branch before a rename moved it is refused
// before it moves any ref, so publishRunBranch can retry under the new name.
func TestAPublishUnderTheOldNameIsRefusedAfterARename(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	old, tip := publishRun(t, e, "ws1", "run1", "artifact")
	if _, err := e.RenameRunBranch(ctx, "run1", domain.DefaultBranchPrefix, "fix-login", false, renameInCheckout(t, e, "run1")); err != nil {
		t.Fatal(err)
	}
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.publishPack(ctx, "run1", "ws1", repo, repo, "refs/heads/"+old, tip, tip, 0, true, packFromCheckout)
	if !errors.Is(err, errBranchMoved) {
		t.Fatalf("publishPack under the old name = %v, want errBranchMoved", err)
	}
	if held, err := e.branchExists(ctx, repo, old); err != nil || held {
		t.Fatalf("the refused publish brought back %s (%v)", old, err)
	}
}

// A branch named below a task's name does not stop a later launch of that
// task: it takes the name with the session's id.
func TestALaunchUnderANestedBranchTakesTheIDName(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	publishRun(t, e, "ws1", "run-aaaa1", "artifact")
	if _, err := e.RenameRunBranch(ctx, "run-aaaa1", domain.DefaultBranchPrefix, "auth/login", false, renameInCheckout(t, e, "run-aaaa1")); err != nil {
		t.Fatal(err)
	}
	if branch, _ := publishRun(t, e, "ws1", "run-bbbb2", "auth"); branch != "cloudfield/auth-bbbb2" {
		t.Fatalf("launch of task auth beside cloudfield/auth/login got %q, want cloudfield/auth-bbbb2", branch)
	}
}

// A checkout that cannot take the new name keeps the old one, and so does
// the repository.
func TestRenameThatTheCheckoutRefusesMovesBack(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	old, tip := publishRun(t, e, "ws1", "run1", "artifact")
	checkout, err := e.checkoutPath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, checkout, "branch", "cloudfield/redirect"); err != nil {
		t.Fatal(err)
	}
	branch, err := e.RenameRunBranch(ctx, "run1", domain.DefaultBranchPrefix, "redirect", false, renameInCheckout(t, e, "run1"))
	if err == nil || branch != "" {
		t.Fatalf("RenameRunBranch with the name taken in the checkout = %q, %v, want an error and no name", branch, err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/"+old); got != tip || !ownedMarkerExists(t, e, "ws1", old) {
		t.Fatalf("branch %s at %q after the failed rename, want it back at %s with its marker", old, got, tip)
	}
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if held, err := e.branchExists(ctx, repo, "cloudfield/redirect"); err != nil || held || ownedMarkerExists(t, e, "ws1", "cloudfield/redirect") {
		t.Fatalf("cloudfield/redirect left in the repository (%v)", err)
	}
	if meta, err := e.readRunMeta("run1"); err != nil || meta.Branch != old || meta.Rename != "" {
		t.Fatalf("identity = %+v, %v, want %s with nothing pending", meta, err, old)
	}
}

// An edit saved while a rename has the diff watch stopped still reaches a
// snapshot.
func TestAnEditDuringARenameReachesASnapshot(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	const run = "run-rename-watch"
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", run, "main", "artifact", "")
	if err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	if err = e.StartDiffWatch(t.Context(), "ws1", run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch(run) })
	note := filepath.Join(checkout, "note.txt")
	if err = os.WriteFile(note, []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+first")
	inCheckout := func(old, renamed string) error {
		if err := renameInCheckout(t, e, run)(old, renamed); err != nil {
			return err
		}
		return os.WriteFile(note, []byte("first\nduring the rename\n"), 0o600)
	}
	if _, err = e.RenameRunBranch(t.Context(), run, domain.DefaultBranchPrefix, "fix-login", false, inCheckout); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+during the rename")
}

// A workspace with a branch named cloudfield names its sessions under
// cloudfield/run-, as its launches do.
func TestRenameInAWorkspaceWithACloudfieldBranch(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(t.Context(), repo, "update-ref", "refs/heads/cloudfield", "refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	publishRun(t, e, "ws1", "run1", "artifact")
	branch, err := e.RenameRunBranch(t.Context(), "run1", domain.DefaultBranchPrefix, "fix-login", false, renameInCheckout(t, e, "run1"))
	if err != nil || branch != "cloudfield/run-fix-login" {
		t.Fatalf("RenameRunBranch = %q, %v, want cloudfield/run-fix-login", branch, err)
	}
}
