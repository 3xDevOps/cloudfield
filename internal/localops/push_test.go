package localops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
)

// seedRepos builds a bare "server" repo wired as the `cloudfield` remote of a
// local clone holding one commit on branch, returning (local, remote).
func seedRepos(t *testing.T, branch string) (string, string) {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "wsp_1.git")
	git(t, t.TempDir(), "init", "--bare", "-b", branch, remote)

	local := t.TempDir()
	git(t, local, "init", "-b", branch)
	if err := os.WriteFile(filepath.Join(local, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, local, "add", "README.md")
	git(t, local, "commit", "-m", "seed")
	git(t, local, "remote", "add", "cloudfield", remote)
	return local, remote
}

func TestPushSeedsTheRemoteBranch(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "trunk")

	output, err := Push(cli.Config{}, local, "trunk")
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if !strings.Contains(output, "trunk") {
		t.Fatalf("output does not mention the branch: %q", output)
	}
	want := git(t, local, "rev-parse", "trunk")
	if got := git(t, remote, "rev-parse", "trunk"); got != want {
		t.Fatalf("remote trunk = %s, want %s", got, want)
	}
	// -u leaves the branch tracking the remote, so later pushes need no
	// arguments.
	if got := git(t, local, "rev-parse", "--abbrev-ref", "trunk@{upstream}"); got != "cloudfield/trunk" {
		t.Fatalf("upstream = %q", got)
	}
}

func TestPushRefusesWithoutCommits(t *testing.T) {
	requireGit(t)
	local := t.TempDir()
	git(t, local, "init", "-b", "main")
	git(t, local, "remote", "add", "cloudfield", t.TempDir())

	_, err := Push(cli.Config{}, local, "main")
	if !errors.Is(err, ErrPushPrecondition) {
		t.Fatalf("err = %v, want a precondition refusal", err)
	}
	if !strings.Contains(err.Error(), "no commits yet") {
		t.Fatalf("message = %q", err)
	}
}

func TestPushRefusesMissingBranchAndNamesTheCurrentOne(t *testing.T) {
	requireGit(t)
	local, _ := seedRepos(t, "dev")

	_, err := Push(cli.Config{}, local, "main")
	if !errors.Is(err, ErrPushPrecondition) {
		t.Fatalf("err = %v, want a precondition refusal", err)
	}
	// The fix is one of the two names, so both appear.
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "dev") {
		t.Fatalf("message names neither branch: %q", err)
	}
}

func TestPushRefusesWithoutTheCloudfieldRemote(t *testing.T) {
	requireGit(t)
	local := t.TempDir()
	git(t, local, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(local, "f.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, local, "add", "f.txt")
	git(t, local, "commit", "-m", "seed")

	_, err := Push(cli.Config{}, local, "main")
	if !errors.Is(err, ErrPushPrecondition) {
		t.Fatalf("err = %v, want a precondition refusal", err)
	}
	want := local + " has no cloudfield or cloudfield remote for this server; add one with the Add remote button or `" + cli.SelfCommand() + " link <server-id> --repo <path> --workspace <name-or-id>`"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err, want)
	}
}

func TestPushRejectionCarriesGitOutput(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "main")
	// A server-side hook is how branch protection refuses in the real
	// deployment; the user must see the server's own words.
	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'main is protected' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	output, err := Push(cli.Config{}, local, "main")
	if err == nil {
		t.Fatal("Push succeeded against a rejecting remote")
	}
	if !strings.Contains(err.Error(), "main is protected") {
		t.Fatalf("error drops git's message: %v", err)
	}
	if !strings.Contains(output, "main is protected") {
		t.Fatalf("output drops git's message: %q", output)
	}
}

func TestPushRejectsUnusableBranchNames(t *testing.T) {
	if _, err := Push(cli.Config{}, t.TempDir(), ""); err == nil {
		t.Fatal("Push accepted an empty branch")
	}
	// A leading dash would reach git as a flag rather than a ref, a `+`
	// would force, and a colon would split the refspec in two.
	for _, branch := range []string{"--force", "+main", "main:refs/heads/evil", "main evil"} {
		if _, err := Push(cli.Config{}, t.TempDir(), branch); err == nil {
			t.Fatalf("Push accepted the branch name %q", branch)
		}
	}
}

// The seeding push carries the base branch and nothing else, even for a
// user whose git is configured to send tags along with every push.
func TestPushLeavesTagsBehind(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "main")
	git(t, local, "config", "push.followTags", "true")
	git(t, local, "tag", "-a", "v1", "-m", "release")

	if _, err := Push(cli.Config{}, local, "main"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if refs := git(t, remote, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "refs/tags/") {
		t.Fatalf("the push carried tags: %s", refs)
	}
}

// A `+` prefix in a bare refspec means force. Git accepts such a branch
// name, so the qualified refspec is what keeps the push non-forcing.
func TestPushDoesNotForceAPlusPrefixedBranch(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "main")
	// Both sides get a branch named +main, diverged: a forced push would
	// overwrite the remote's commit, an honest one is refused.
	git(t, local, "branch", "+main")
	git(t, local, "push", "cloudfield", "refs/heads/+main:refs/heads/+main")
	before := git(t, remote, "rev-parse", "+main")
	git(t, local, "commit", "--allow-empty", "-m", "local only")
	git(t, local, "branch", "-f", "+main", "HEAD")

	if _, err := Push(cli.Config{}, local, "+main"); err == nil {
		t.Fatal("Push accepted a branch name that would read as a force refspec")
	}
	if after := git(t, remote, "rev-parse", "+main"); after != before {
		t.Fatalf("the remote branch moved: %s -> %s", before, after)
	}
}

// An unqualified ref is ambiguous when a tag shares the branch's name;
// the qualified refspec names the branch beyond doubt.
func TestPushSeedsABranchThatSharesATagName(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "release")
	git(t, local, "tag", "release")

	if _, err := Push(cli.Config{}, local, "release"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	want := git(t, local, "rev-parse", "refs/heads/release")
	if got := git(t, remote, "rev-parse", "refs/heads/release"); got != want {
		t.Fatalf("remote release = %s, want %s", got, want)
	}
}

func TestCheckoutRemoteReportsWhereTheRepoPoints(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "main")

	got, err := CheckoutRemote(cli.Config{}, local)
	if err != nil {
		t.Fatalf("CheckoutRemote: %v", err)
	}
	if got != (Remote{Name: "cloudfield", URL: remote}) {
		t.Fatalf("CheckoutRemote = %+v, want cloudfield at %q", got, remote)
	}

	// No remote is not an error: the caller refuses with its own message.
	bare := t.TempDir()
	git(t, bare, "init", "-b", "main")
	if got, err = CheckoutRemote(cli.Config{}, bare); err != nil || got != (Remote{}) {
		t.Fatalf("CheckoutRemote = %+v, %v; want none and no error", got, err)
	}
}

// Git pushes to remote.cloudfield.pushurl when it is set, so that is the URL
// a caller must compare against - not the fetch URL.
func TestCheckoutRemoteReportsThePushURL(t *testing.T) {
	requireGit(t)
	local, remote := seedRepos(t, "main")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	git(t, local, "remote", "set-url", "--push", "cloudfield", elsewhere)

	got, err := CheckoutRemote(cli.Config{}, local)
	if err != nil {
		t.Fatalf("CheckoutRemote: %v", err)
	}
	if got.URL == remote {
		t.Fatal("CheckoutRemote reported the fetch URL; a push would land elsewhere")
	}
	if got.URL != elsewhere {
		t.Fatalf("url = %q, want %q", got.URL, elsewhere)
	}
}

// A clone renamed by hand, or by a later release, has a cloudfield remote;
// a contributor's clone may have a cloudfield remote that is their own
// upstream. An cloudfield remote is used wherever it points, as before; with
// none, only a cloudfield remote on the link's git host is the server's.
func TestCheckoutRemotePicksTheRemoteOnTheLinksHost(t *testing.T) {
	requireGit(t)
	direct := cli.Config{Addr: "host:2222"}
	edge := cli.Config{ServerID: testServerID}
	onHost := "ssh://cloudfield@host:2222/ws_1.git"
	onEdge := "ssh://cloudfield@" + testServerID + ".edge.cloudfield.invalid/ws_1.git"
	onNewEdge := "ssh://cloudfield@" + testServerID + ".edge.cloudfield.invalid/ws_1.git"
	upstream := "git@github.com:acme/cloudfield.git"
	for _, tc := range []struct {
		name    string
		cfg     cli.Config
		remotes [][2]string
		want    Remote
	}{
		{"cloudfield only", direct, [][2]string{{"cloudfield", onHost}}, Remote{"cloudfield", onHost}},
		{"cloudfield only", direct, [][2]string{{"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}}, Remote{"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}},
		{"both, one URL", direct, [][2]string{{"cloudfield", onHost}, {"cloudfield", onHost}}, Remote{"cloudfield", onHost}},
		{"both, two workspaces", direct, [][2]string{{"cloudfield", onHost}, {"cloudfield", "ssh://cloudfield@host:2222/ws_2.git"}}, Remote{"cloudfield", onHost}},
		{"cloudfield elsewhere, cloudfield on the host", direct, [][2]string{{"cloudfield", "ssh://cloudfield@other:2222/ws_1.git"}, {"cloudfield", onHost}}, Remote{"cloudfield", "ssh://cloudfield@other:2222/ws_1.git"}},
		{"cloudfield elsewhere", direct, [][2]string{{"cloudfield", onHost}, {"cloudfield", upstream}}, Remote{"cloudfield", onHost}},
		{"only a cloudfield elsewhere", direct, [][2]string{{"cloudfield", upstream}}, Remote{}},
		{"cloudfield on another port", direct, [][2]string{{"cloudfield", "ssh://cloudfield@host:2223/ws_1.git"}}, Remote{}},
		{"cloudfield elsewhere, as before", direct, [][2]string{{"cloudfield", "ssh://cloudfield@other:2222/ws_1.git"}, {"cloudfield", upstream}}, Remote{"cloudfield", "ssh://cloudfield@other:2222/ws_1.git"}},
		{"edge link, old domain", edge, [][2]string{{"cloudfield", upstream}, {"cloudfield", onEdge}}, Remote{"cloudfield", onEdge}},
		{"edge link, both domains", edge, [][2]string{{"cloudfield", onEdge}, {"cloudfield", onNewEdge}}, Remote{"cloudfield", onEdge}},
		{"edge link, new domain", edge, [][2]string{{"cloudfield", onNewEdge}}, Remote{"cloudfield", onNewEdge}},
		{"edge link, the direct address", edge, [][2]string{{"cloudfield", onHost}}, Remote{}},
	} {
		repo := t.TempDir()
		git(t, repo, "init", "-b", "main")
		for _, r := range tc.remotes {
			git(t, repo, "remote", "add", r[0], r[1])
		}
		got, err := CheckoutRemote(tc.cfg, repo)
		if err != nil || got != tc.want {
			t.Errorf("%s: CheckoutRemote = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

// A linked folder that is no longer a git repository is an ordinary
// thing - the user moved it. Git's own words say so; an exit status
// alone does not.
func TestPushRefusesAFolderThatIsNotARepository(t *testing.T) {
	requireGit(t)
	gone := t.TempDir()

	_, err := Push(cli.Config{}, gone, "main")
	if !errors.Is(err, ErrPushPrecondition) {
		t.Fatalf("err = %v, want a precondition refusal", err)
	}
	if !strings.Contains(err.Error(), gone) || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("message = %q", err)
	}

	// The same failure reached through the remote read carries git's
	// stderr rather than a bare exit status.
	if _, err = CheckoutRemote(cli.Config{}, gone); err == nil {
		t.Fatal("CheckoutRemote succeeded outside a repository")
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("error drops git's stderr: %v", err)
	}
}

// The push the compare said was safe, running after the workspace branch
// moved on. Git rejects it as a non-fast-forward, and that rejection is
// the caller's cue to compare again rather than a failure to report.
func TestPushReportsANonFastForwardRejection(t *testing.T) {
	requireGit(t)
	clone, remote, _ := seededClone(t)
	advance(t, remote)

	_, err := Push(cli.Config{}, clone, "main")
	if !errors.Is(err, ErrPushRejected) {
		t.Fatalf("err = %v, want a non-fast-forward rejection", err)
	}
	// It is not a state the repository could have refused up front.
	if errors.Is(err, ErrPushPrecondition) {
		t.Fatalf("err = %v, want it kept apart from the local preconditions", err)
	}
	if !strings.Contains(err.Error(), "git push") || !strings.Contains(err.Error(), "[rejected]") {
		t.Fatalf("error drops git's own words: %v", err)
	}

	// The reason is on the ref status line, so a member who turned git's
	// hints off is classified the same way.
	git(t, clone, "config", "advice.pushNonFastForward", "false")
	git(t, clone, "config", "advice.pushUpdateRejected", "false")
	git(t, clone, "config", "advice.pushFetchFirst", "false")
	if _, err = Push(cli.Config{}, clone, "main"); !errors.Is(err, ErrPushRejected) {
		t.Fatalf("err = %v with git's hints off, want a non-fast-forward rejection", err)
	}
}
