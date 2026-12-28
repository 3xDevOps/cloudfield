//go:build integration

package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestSwitchAtSameCommitSurvivesResume(t *testing.T) {
	ctx := t.Context()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	checkout, backup, err := e.CreateContinuingCheckout(ctx, "ws1", "run1", base, "main", "cloudfield/", "main", "", false)
	if err != nil {
		t.Fatal(err)
	}
	sub := subscribeTypes(t, bus, events.TypeRunDiff)
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	gitc(t, checkout, "switch", "-c", "backports/auth")
	ev, ok := nextEvent(t, sub, 10*time.Second)
	if !ok {
		t.Fatal("switching branches without editing a file did not reach the dashboard")
	}
	p := ev.Payload.(events.RunDiffPayload)
	if p.WorkingBranch != "backports/auth" || p.Head != base {
		t.Fatalf("switch = %+v", p)
	}
	e.StopDiffWatch("run1")
	if err = endCheckout(t, e, ctx); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: backup, BaseCommit: base, BaseBranch: "main", WorkingBranch: p.WorkingBranch}
	if _, err = e.ReopenRunCheckout(ctx, r, nil, false, false, ""); err != nil {
		t.Fatal(err)
	}
	if name := gitc(t, checkout, "branch", "--show-current"); name != "backports/auth" {
		t.Fatalf("resumed on %q instead of the developer's branch", name)
	}
}

// heldRefs lists every branch, owned marker and spare ref of ws1's repository.
func heldRefs(t *testing.T, e *Engine) string {
	t.Helper()
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.git(t.Context(), repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", ownedRefRoot, spareRefRoot)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A name a person gives at launch is the branch, as typed: no prefix, no
// id, case and slashes kept. It is protected by its marker like any
// session branch.
func TestALaunchTakesTheExactBranchName(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")

	if got, err := e.CheckLaunchBranch(ctx, "ws1", "main", "  Team/Login-Fix "); err != nil || got != "Team/Login-Fix" {
		t.Fatalf("CheckLaunchBranch = %q, %v; want Team/Login-Fix", got, err)
	}
	checkout, branch, err := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run-named1", base, "main", " Team/Login-Fix ", "", false)
	if err != nil || branch != "Team/Login-Fix" {
		t.Fatalf("CreateNamedRunCheckoutAt = %q, %v; want Team/Login-Fix", branch, err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/Team/Login-Fix"); got != base {
		t.Fatalf("branch at %s, want the base %s", got, base)
	}
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("the named branch has no owned marker")
	}
	if head := gitc(t, checkout, "symbolic-ref", "--short", "HEAD"); head != branch {
		t.Fatalf("checkout on %q, want %q", head, branch)
	}
	if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run-named1", "wip", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	tip, err := e.PublishRunBranch(ctx, "run-named1")
	if err != nil || bareRevParse(t, e, "ws1", "refs/heads/"+branch) != tip {
		t.Fatalf("PublishRunBranch = %q, %v; want it on %s", tip, err, branch)
	}
	cl := filepath.Join(t.TempDir(), "c")
	gitc(t, filepath.Dir(cl), "clone", "--branch", branch, url("ws1"), "c")
	gitc(t, cl, "commit", "--amend", "--allow-empty", "-m", "rewrite")
	if out := gitcFail(t, cl, "push", "--force", url("ws1"), "HEAD:refs/heads/"+branch); !strings.Contains(out, "owned by the Cloudfield server") {
		t.Fatalf("force-push to the named branch was not refused:\n%s", out)
	}
	if _, branch, err := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run-plain1", base, "main", "fix/Login_2.1", "", false); err != nil || branch != "fix/Login_2.1" {
		t.Fatalf("CreateNamedRunCheckoutAt fix/Login_2.1 = %q, %v", branch, err)
	}
}

// A name the repository cannot give a new session is refused with the
// reason, before and at the reservation, and the refused launch leaves no
// branch, marker, checkout or identity behind.
func TestALaunchNameThatCannotBeHeldIsRefused(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	other, _ := publishRun(t, e, "ws1", "run-other1", "fix login")
	src := filepath.Join(t.TempDir(), "src")
	gitc(t, filepath.Dir(src), "clone", url("ws1"), "src")
	for _, b := range []string{"team/x", "fix", "develop", "release", "Main"} {
		gitc(t, src, "push", url("ws1"), "HEAD:refs/heads/"+b)
	}
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "config", "--local", "cloudfield.mirror.base", "refs/heads/release"); err != nil {
		t.Fatal(err)
	}

	refused := map[string]string{
		other:                       "a branch of that name already exists",
		"team/x":                    "a branch of that name already exists",
		"Main":                      "a branch of that name already exists",
		"main":                      "it is a protected branch name",
		"master":                    "it is a protected branch name",
		"HEAD":                      "it is a protected branch name",
		"HEAD/task":                 "it starts with HEAD/",
		PreparedBranch:              "it is the branch a session VM's checkout is prepared on",
		PreparedBranch + "/x":       "it starts with " + PreparedBranch + "/",
		"develop":                   "it is the session's base branch",
		"release":                   "it is the workspace's mirrored base branch",
		"team":                      "it nests with the branch team/x",
		"fix/deep":                  "it nests with the branch fix",
		"refs/x":                    "it starts with refs/",
		"refs/heads/y":              "it starts with refs/",
		"a..b":                      "git check-ref-format refuses it",
		"-x":                        "it starts with -",
		"x.lock":                    "git check-ref-format refuses it",
		"a b":                       "git check-ref-format refuses it",
		"a@{b":                      "it contains {, which is not allowed in a session branch name",
		"   ":                       "it is empty",
		strings.Repeat("n", 201):    "it is longer than 200 bytes",
		"fix/" + other + "/nested ": "it nests with the branch fix",
		"-x$":                       "it starts with -",
		"a$b..c":                    "it contains $",
	}
	for _, c := range "$`;|&<>()'\"!#{}" {
		name := "feat/a" + string(c) + "b" + string(c)
		refused[name] = fmt.Sprintf("invalid branch name %q: it contains %c, which is not allowed in a session branch name", name, c)
	}
	// Well-formed names that are taken, reserved or in the way of a branch.
	usable := map[string]bool{other: true, "team/x": true, "Main": true, "main": true, "master": true, "HEAD": true, "HEAD/task": true,
		PreparedBranch: true, PreparedBranch + "/x": true, "develop": true, "release": true, "team": true, "fix/deep": true, "fix/" + other + "/nested ": true}
	for name, why := range refused {
		before := heldRefs(t, e)
		_, checkErr := e.CheckLaunchBranch(ctx, "ws1", "develop", name)
		_, branch, err := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run-refused1", base, "develop", name, "", false)
		for _, err := range []error{checkErr, err} {
			if !errors.Is(err, ErrBranchName) || !strings.Contains(err.Error(), why) {
				t.Fatalf("launch named %q = %q, %v; want ErrBranchName saying %q", name, branch, err, why)
			}
			if usable[name] && (strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), "cannot name the branch")) {
				t.Fatalf("launch named %q = %v; want it refused without calling the name invalid", name, err)
			}
		}
		if after := heldRefs(t, e); after != before {
			t.Fatalf("refused launch named %q changed the repository's refs:\n%s\nwant:\n%s", name, after, before)
		}
		checkout, err := e.checkoutPath("run-refused1")
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{checkout, checkout + ".json"} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused launch named %q left %s (%v)", name, path, err)
			}
		}
	}
	// A 200-byte name is long enough.
	long := strings.Repeat("n", 200)
	if _, branch, err := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run-long1", base, "main", long, "", false); err != nil || branch != long {
		t.Fatalf("CreateNamedRunCheckoutAt with 200 bytes = %q, %v", branch, err)
	}
}

// A launch that claims a spare gives it exactly the name the person gave,
// or refuses it and leaves the spare as it was.
func TestASpareTakesTheExactLaunchName(t *testing.T) {
	e, repo, _ := spareRepo(t)
	ctx := t.Context()
	newSpare(t, e, "run-spare1")
	runCheckoutGit(t, repo, "update-ref", "refs/heads/Taken", "refs/heads/main")

	before := heldRefs(t, e)
	for name, why := range map[string]string{
		"Taken":  "a branch of that name already exists",
		"main":   "it is a protected branch name",
		"Taken/": "git check-ref-format refuses it",
	} {
		if branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "fix login", name); !errors.Is(err, ErrBranchName) || !strings.Contains(err.Error(), why) {
			t.Fatalf("NameRunBranch(%q) = %q, %v; want ErrBranchName saying %q", name, branch, err, why)
		}
		if after := heldRefs(t, e); after != before {
			t.Fatalf("refused claim named %q changed the repository's refs:\n%s\nwant:\n%s", name, after, before)
		}
	}

	branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "fix login", "Team/Login")
	if err != nil || branch != "Team/Login" {
		t.Fatalf("NameRunBranch = %q, %v; want Team/Login", branch, err)
	}
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("the claimed branch has no owned marker")
	}
	if refs := runCheckoutGit(t, repo, "for-each-ref", spareRefRoot); refs != "" {
		t.Fatalf("after the claim the spare's ref is still there:\n%s", refs)
	}
}
