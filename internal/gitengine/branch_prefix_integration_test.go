//go:build integration

package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A prefix is refused, with the reason, unless it is empty or a short
// start of a branch name the repository can hold now.
func TestCheckBranchPrefixRefusals(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"team", "a/b"} {
		if _, err = e.git(t.Context(), repo, "update-ref", "refs/heads/"+b, "refs/heads/main"); err != nil {
			t.Fatal(err)
		}
	}
	prefixes := map[string]string{
		"team":                        "it must end in / or -",
		"-x/":                         "it starts with -",
		"refs/heads/x/":               "it starts with refs/",
		"refs/cloudfield/":            "it starts with refs/",
		strings.Repeat("p", 32):       "it must end in / or -",
		strings.Repeat("p", 33):       "it is longer than 32 bytes",
		"a..b/":                       "git check-ref-format refuses names under it",
		"x.lock/":                     "git check-ref-format refuses names under it",
		"a b/":                        "git check-ref-format refuses names under it",
		"x//":                         "git check-ref-format refuses names under it",
		"/":                           "git check-ref-format refuses names under it",
		"team/":                       "the branch team is in the way",
		"a/b/c/":                      "the branch a/b is in the way",
		"HEAD/":                       "it starts with HEAD/, which nests with origin/HEAD",
		"HEAD/x-":                     "it starts with HEAD/, which nests with origin/HEAD",
		PreparedBranch + "/":          "it starts with " + PreparedBranch + "/, which nests with the branch a session VM's checkout is prepared on",
		PreparedBranch + "/x/":        "it starts with " + PreparedBranch + "/",
		"HEAD-":                       "",
		PreparedBranch + "-":          "",
		"a/b-":                        "",
		"Team-":                       "",
		"":                            "",
		strings.Repeat("p", 31) + "/": "",
		"Fix_2.1/":                    "",
		"-x$/":                        "it starts with -",
		"a$b..c/":                     "it contains $",
	}
	for _, c := range "$`;|&<>()'\"!#{}" {
		prefix := "x" + string(c) + "y" + string(c) + "/"
		prefixes[prefix] = fmt.Sprintf("invalid session branch prefix %q: it contains %c, which is not allowed in a session branch prefix", prefix, c)
	}
	for prefix, why := range prefixes {
		err := e.CheckBranchPrefix(t.Context(), "ws1", prefix)
		if why == "" {
			if err != nil {
				t.Errorf("CheckBranchPrefix(%q) = %v, want nil", prefix, err)
			}
			continue
		}
		if !errors.Is(err, ErrBranchPrefix) || !strings.Contains(err.Error(), why) {
			t.Errorf("CheckBranchPrefix(%q) = %v, want ErrBranchPrefix saying %q", prefix, err, why)
		}
	}
}

// Under a custom prefix, a launch, a spare's claim and an agent's name all
// take it, each branch made with its owned marker; a session made before
// the prefix changed keeps its branch and publishes to it.
func TestSessionBranchesTakeTheWorkspacePrefix(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	before, _ := publishRun(t, e, "ws1", "run-before1", "fix login")
	if before != "cloudfield/fix-login" {
		t.Fatalf("branch under the default prefix = %q", before)
	}

	_, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-team1", base, "main", "Team/", "fix login", "", false)
	if err != nil || branch != "Team/fix-login" {
		t.Fatalf("CreateRunCheckoutAt under Team/ = %q, %v", branch, err)
	}
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("the launch's branch has no owned marker")
	}
	if renamed, renameErr := e.RenameRunBranch(ctx, "run-team1", "Team/", "auth/redirect", false, renameInCheckout(t, e, "run-team1")); renameErr != nil || renamed != "Team/auth/redirect" {
		t.Fatalf("RenameRunBranch under Team/ = %q, %v", renamed, renameErr)
	}
	if !ownedMarkerExists(t, e, "ws1", "Team/auth/redirect") {
		t.Fatal("the renamed branch has no owned marker")
	}
	if _, _, err = e.CreateSpareCheckoutAt(ctx, "ws1", "run-spare1", base, "main", "team-", "", false); err != nil {
		t.Fatal(err)
	}
	claimed, err := e.NameRunBranch(ctx, "run-spare1", "pr-", "add tests", "")
	if err != nil || claimed != "pr-add-tests" || !ownedMarkerExists(t, e, "ws1", claimed) {
		t.Fatalf("NameRunBranch under pr- = %q, %v", claimed, err)
	}

	beforeCheckout, err := e.checkoutPath("run-before1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(beforeCheckout, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run-before1", "more", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	tip, err := e.PublishRunBranch(ctx, "run-before1")
	if err != nil || bareRevParse(t, e, "ws1", "refs/heads/"+before) != tip {
		t.Fatalf("a session from before the change published %q, %v; want it on %s", tip, err, before)
	}
	cl := filepath.Join(t.TempDir(), "c")
	gitc(t, filepath.Dir(cl), "clone", "--branch", "Team/auth/redirect", url("ws1"), "c")
	gitc(t, cl, "commit", "--amend", "--allow-empty", "-m", "rewrite")
	if out := gitcFail(t, cl, "push", "--force", url("ws1"), "HEAD:refs/heads/Team/auth/redirect"); !strings.Contains(out, "owned by the Cloudfield server") {
		t.Fatalf("force-push to a branch under the prefix was not refused:\n%s", out)
	}
}

// With no prefix, names are at the top level: a launch whose slug is a
// protected name or an existing branch takes the id form, never that
// branch, and an agent's name of main is refused while an automatic one
// takes the id form too.
func TestSessionBranchesWithNoPrefix(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"develop", "shared"} {
		if _, err = e.git(ctx, repo, "update-ref", "refs/heads/"+b, base); err != nil {
			t.Fatal(err)
		}
	}

	for run, task := range map[domain.RunID]string{"run-aaaa1": "main", "run-bbbb2": "master", "run-cccc3": "develop"} {
		_, branch, launchErr := e.CreateRunCheckoutAt(ctx, "ws1", run, base, "main", "", task, "", false)
		if want := task + "-" + shortID(run); launchErr != nil || branch != want {
			t.Fatalf("launch of %q with no prefix = %q, %v; want %q", task, branch, launchErr, want)
		}
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/develop"); got != base {
		t.Fatalf("develop moved to %s", got)
	}
	_, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-dddd4", base, "main", "", "fix login", "", false)
	if err != nil || branch != "fix-login" || !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatalf("launch with no prefix = %q, %v", branch, err)
	}
	for name, why := range map[string]string{"main": "it is a protected branch name", "refs/cloudfield/x": "it starts with refs/"} {
		renamed, renameErr := e.RenameRunBranch(ctx, "run-dddd4", "", name, false, renameInCheckout(t, e, "run-dddd4"))
		if !errors.Is(renameErr, ErrBranchName) || !strings.Contains(renameErr.Error(), why) {
			t.Fatalf("RenameRunBranch to %q with no prefix = %q, %v; want ErrBranchName saying %q", name, renamed, renameErr, why)
		}
		if want := `cannot name the branch "` + name + `": `; !strings.Contains(renameErr.Error(), want) || strings.Contains(renameErr.Error(), "invalid") {
			t.Fatalf("RenameRunBranch to %q with no prefix = %v; want %q, the name not called invalid", name, renameErr, want)
		}
	}
	// With no prefix an agent may not take a name teams keep for a
	// long-lived branch, in any case; a person's name at launch may.
	for name, want := range map[string]string{"release": "release", "Trunk": "trunk", "STAGING": "staging"} {
		renamed, renameErr := e.RenameRunBranch(ctx, "run-dddd4", "", name, false, renameInCheckout(t, e, "run-dddd4"))
		if refusal := `cannot name the branch "` + want + `": it is a protected branch name. Choose another name.`; !errors.Is(renameErr, ErrBranchName) || !strings.Contains(renameErr.Error(), refusal) {
			t.Fatalf("RenameRunBranch to %q with no prefix = %q, %v; want %q", name, renamed, renameErr, refusal)
		}
	}
	if _, branch, launchErr := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run-ffff6", base, "main", "production", "", false); launchErr != nil || branch != "production" {
		t.Fatalf("launch named production with no prefix = %q, %v; want the name as given", branch, launchErr)
	}
	renamed, err := e.RenameRunBranch(ctx, "run-dddd4", "", "shared", false, renameInCheckout(t, e, "run-dddd4"))
	if err != nil || renamed != "shared-dddd4" {
		t.Fatalf("RenameRunBranch to an existing branch = %q, %v; want shared-dddd4", renamed, err)
	}
	renamed, err = e.RenameRunBranch(ctx, "run-dddd4", "", "main", true, renameInCheckout(t, e, "run-dddd4"))
	if err != nil || renamed != "main-dddd4" {
		t.Fatalf("automatic RenameRunBranch to main = %q, %v; want main-dddd4", renamed, err)
	}
}

// A prefix the repository can no longer hold, once a branch took its
// directory's name, gives new sessions cloudfield/run- names.
func TestAnUnusablePrefixFallsBack(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", "refs/heads/team", base); err != nil {
		t.Fatal(err)
	}
	_, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-team1", base, "main", "team/x-", "fix login", "", false)
	if err != nil || branch != "cloudfield/run-fix-login" || !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatalf("launch under a blocked prefix = %q, %v; want cloudfield/run-fix-login", branch, err)
	}
	renamed, err := e.RenameRunBranch(ctx, "run-team1", "team/", "auth", false, renameInCheckout(t, e, "run-team1"))
	if err != nil || renamed != "cloudfield/run-auth" {
		t.Fatalf("rename under a blocked prefix = %q, %v; want cloudfield/run-auth", renamed, err)
	}
}

// When the branch that blocks a prefix blocks cloudfield/run- too, new
// sessions' names take no prefix.
func TestABlockedFallbackPrefixGivesNoPrefix(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.git(ctx, repo, "update-ref", "refs/heads/cloudfield", base); err != nil {
		t.Fatal(err)
	}
	_, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-blocked", base, "main", "cloudfield/", "fix login", "", false)
	if err != nil || branch != "fix-login" || !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatalf("launch under a blocked prefix and fallback = %q, %v; want fix-login", branch, err)
	}
	renamed, err := e.RenameRunBranch(ctx, "run-blocked", "cloudfield/", "auth", false, renameInCheckout(t, e, "run-blocked"))
	if err != nil || renamed != "auth" {
		t.Fatalf("rename under a blocked prefix and fallback = %q, %v; want auth", renamed, err)
	}
}
