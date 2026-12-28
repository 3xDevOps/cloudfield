package localgw

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// sshShim makes ssh:// git URLs resolve to local paths, so a test push
// really moves objects without dialing anything. Same trick as the pull
// test: the shim runs the wrapped git-receive-pack itself.
func sshShim(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("test ssh shim is a POSIX shell script")
	}
	shim := filepath.Join(t.TempDir(), "fake-ssh")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nfor last; do :; done\neval \"$last\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", shim)
	// An unknown GIT_SSH_COMMAND defaults to the "simple" variant, which
	// refuses the URL's port; declare the OpenSSH argv convention.
	t.Setenv("GIT_SSH_VARIANT", "ssh")
}

// pushGateway wires a gateway whose linked repo holds one commit on
// branch and an `cloudfield` remote pointing, through the ssh shim, at a
// bare repo standing in for the workspace. The server reports that one
// workspace with that base branch. It returns the gateway, the bare
// remote's path, and the workspace ID the remote URL carries.
func pushGateway(t *testing.T, branch string) (*Gateway, string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	sshShim(t)

	// The bare directory carries a .git suffix so the ssh URL's path
	// resolves to it verbatim.
	remote := filepath.Join(t.TempDir(), "wsp_1.git")
	localGit(t, t.TempDir(), "init", "--bare", "-b", branch, remote)
	wsID := strings.TrimSuffix(strings.TrimPrefix(remote, "/"), ".git")

	local := t.TempDir()
	localGit(t, local, "init", "-b", branch)
	if err := os.WriteFile(filepath.Join(local, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	localGit(t, local, "add", "README.md")
	localGit(t, local, "commit", "-m", "seed")
	localGit(t, local, "remote", "add", "cloudfield", cli.GitURL("alice", "host:2222", wsID))

	list, err := json.Marshal(protocol.WorkspaceListResult{
		Workspaces: []protocol.Workspace{{ID: wsID, Name: "myproject", BaseBranch: branch}},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := &verbStubBackend{apiStubBackend: apiStubBackend{
		results: map[string]json.RawMessage{protocol.MethodWorkspaceList: list},
	}}
	g := newVerbGateway(t, backend, cli.Config{Addr: "host:2222", User: "alice", Repo: local})
	return g, remote, wsID
}

// pushBody is one repo.push request naming a workspace.
func pushBody(t *testing.T, wsID string) string {
	t.Helper()
	body, err := json.Marshal(struct {
		WorkspaceID string `json:"workspace_id"`
	}{wsID})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// The seeding push runs the user's base branch, not a hardcoded main.
func TestLocalRepoPush(t *testing.T) {
	g, remote, wsID := pushGateway(t, "trunk")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Branch          string `json:"branch"`
		Remote          string `json:"remote"`
		State           string `json:"state"`
		WorkspaceCommit string `json:"workspace_commit"`
		Ahead           int    `json:"ahead"`
		Behind          int    `json:"behind"`
		Output          string `json:"output"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// A workspace whose repository has no such branch yet is the fresh
	// case the comparison lets straight through to the push. There was
	// nothing to count against, so both counts stay zero.
	if got.Branch != "trunk" || got.Remote != "cloudfield" || got.State != "pushed" {
		t.Fatalf("repo.push = %+v", got)
	}
	if got.WorkspaceCommit != "" || got.Ahead != 0 || got.Behind != 0 {
		t.Fatalf("repo.push = %+v, want no workspace tip and no counts", got)
	}
	if !strings.Contains(got.Output, "trunk") {
		t.Fatalf("output does not mention the branch: %q", got.Output)
	}
	if localGit(t, remote, "rev-parse", "trunk") == "" {
		t.Fatal("remote has no trunk")
	}
}

// A rejected push is the server's word, not the gateway's; the handler
// answers with git's own text so branch protection reads as itself.
func TestLocalRepoPushSurfacesGitRefusal(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'main is protected' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if perr := decodeError(t, rec.Body.Bytes()); !strings.Contains(perr.Message, "main is protected") {
		t.Fatalf("message = %q", perr.Message)
	}
}

// A repository the user has not committed in yet is theirs to fix, so it
// answers invalid state with the next step rather than a git failure.
func TestLocalRepoPushRefusesAnEmptyRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	local := t.TempDir()
	localGit(t, local, "init", "-b", "main")
	list, err := json.Marshal(protocol.WorkspaceListResult{
		Workspaces: []protocol.Workspace{{ID: "wsp_1", Name: "myproject", BaseBranch: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := &verbStubBackend{apiStubBackend: apiStubBackend{
		results: map[string]json.RawMessage{protocol.MethodWorkspaceList: list},
	}}
	g := newVerbGateway(t, backend, cli.Config{Addr: "host:2222", User: "alice", Repo: local})

	rec := do(g, http.MethodPost, "/local/v1/repo.push", `{}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "no commits yet") {
		t.Fatalf("error = %+v", perr)
	}
}

// A clone without the cloudfield remote is told the link command of the
// profile the gateway serves, with its own repository and workspace.
func TestLocalRepoPushNamesTheLinkThatAddsTheRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	local := t.TempDir()
	localGit(t, local, "init", "-b", "main")
	localGit(t, local, "commit", "--allow-empty", "-m", "first")
	list, err := json.Marshal(protocol.WorkspaceListResult{
		Workspaces: []protocol.Workspace{{ID: "wsp_1", Name: "myproject", BaseBranch: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := &verbStubBackend{apiStubBackend: apiStubBackend{
		results: map[string]json.RawMessage{protocol.MethodWorkspaceList: list},
	}}
	g := newVerbGateway(t, backend, cli.Config{Addr: "host:2222", User: "alice", Repo: local, Active: "prod"})
	for _, verb := range []string{"repo.push", "repo.fast-forward"} {
		rec := do(g, http.MethodPost, "/local/v1/"+verb, `{}`, true)
		perr := decodeError(t, rec.Body.Bytes())
		if want := "has no cloudfield or cloudfield remote for this server; add one with the Add remote button or `" + cli.SelfCommand() + " link host:2222 --name prod --repo " + shellquote.Quote(local) + " --workspace wsp_1`"; perr.Code != protocol.CodeInvalidState || !strings.HasSuffix(perr.Message, want) {
			t.Errorf("%s: error = %+v, want it to end with %s", verb, perr, want)
		}
	}
}

// A gateway started with no link names no server, so its hint carries a
// placeholder for one instead of an empty argument.
func TestLocalRepoPushWithNoLinkHintsAServerPlaceholder(t *testing.T) {
	g := newVerbGateway(t, &verbStubBackend{}, cli.Config{})
	rec := do(g, http.MethodPost, "/local/v1/repo.push", `{}`, true)
	perr := decodeError(t, rec.Body.Bytes())
	if want := "`cloudfield link <server-id> --repo <path> --workspace <name-or-id>`"; perr.Code != protocol.CodeInvalidState || !strings.HasSuffix(perr.Message, want) {
		t.Fatalf("error = %+v, want it to end with %s", perr, want)
	}
}

func TestLocalRepoPushRequiresLinkedRepo(t *testing.T) {
	g := newVerbGateway(t, &verbStubBackend{}, cli.Config{Addr: "host:2222"})
	rec := do(g, http.MethodPost, "/local/v1/repo.push", `{}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "no linked repo") {
		t.Fatalf("error = %+v", perr)
	}
}

// The base branch comes from the named workspace, the push lands wherever
// the `cloudfield` remote points. When those are two different workspaces the
// verb refuses instead of reporting a seed it did not perform.
func TestLocalRepoPushRefusesAWorkspaceTheRemoteDoesNotServe(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	// link.repo has since re-pointed the remote at another workspace.
	other := cli.GitURL("alice", "host:2222", "wsp_other")
	localGit(t, g.local.snapshot().Repo, "remote", "set-url", "cloudfield", other)

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, other) {
		t.Fatalf("error = %+v", perr)
	}
	if refs := localGit(t, remote, "for-each-ref"); refs != "" {
		t.Fatalf("the refused push still wrote refs: %s", refs)
	}
}

// The workspace check reads the repository before the push does, so a
// linked folder the user has since moved must still answer with the
// preflight's own words, not a bare git exit status from the check.
func TestLocalRepoPushRefusesALinkedFolderThatIsNotARepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	gone := t.TempDir()
	list, err := json.Marshal(protocol.WorkspaceListResult{
		Workspaces: []protocol.Workspace{{ID: "wsp_1", Name: "myproject", BaseBranch: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := &verbStubBackend{apiStubBackend: apiStubBackend{
		results: map[string]json.RawMessage{protocol.MethodWorkspaceList: list},
	}}
	g := newVerbGateway(t, backend, cli.Config{Addr: "host:2222", User: "alice", Repo: gone})

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, "wsp_1"), true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState {
		t.Fatalf("code = %d, want %d", perr.Code, protocol.CodeInvalidState)
	}
	if !strings.Contains(perr.Message, gone) || !strings.Contains(perr.Message, "not a git repository") {
		t.Fatalf("message = %q", perr.Message)
	}
}

// behindGateway is the second member's situation: a workspace another
// member already seeded and then pushed a further commit to, and a clone
// still sitting on the commit it started from. It returns the gateway,
// the bare workspace repo, and the workspace ID.
func behindGateway(t *testing.T) (*Gateway, string, string) {
	t.Helper()
	g, remote, wsID := pushGateway(t, "main")
	refspec := "refs/heads/main:refs/heads/main"
	localGit(t, g.local.snapshot().Repo, "push", "cloudfield", refspec)

	// A second clone stands in for the member who seeded the workspace
	// and kept working in it.
	work := filepath.Join(t.TempDir(), "work")
	localGit(t, t.TempDir(), "clone", "--branch", "main", remote, work)
	if err := os.WriteFile(filepath.Join(work, "server.txt"), []byte("from the workspace\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	localGit(t, work, "add", "server.txt")
	localGit(t, work, "commit", "-m", "workspace update")
	localGit(t, work, "push", "origin", refspec)
	return g, remote, wsID
}

// pushState is the repo.push answer: the comparison it made, and what it
// did about it.
type pushState struct {
	State           string `json:"state"`
	LocalCommit     string `json:"local_commit"`
	WorkspaceCommit string `json:"workspace_commit"`
	Ahead           int    `json:"ahead"`
	Behind          int    `json:"behind"`
	Output          string `json:"output"`
}

func decodePushState(t *testing.T, body []byte) pushState {
	t.Helper()
	var got pushState
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// Pressing Push now on a workspace a teammate already seeded used to
// answer nothing but git's "fetch first" rejection.
// It now reports how far behind the clone is and leaves the workspace
// branch alone, so the caller can offer a fast-forward.
func TestLocalRepoPushReportsAWorkspaceAheadOfTheClone(t *testing.T) {
	g, remote, wsID := behindGateway(t)
	before := localGit(t, remote, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	got := decodePushState(t, rec.Body.Bytes())
	if got.State != "behind" || got.Ahead != 0 || got.Behind != 1 {
		t.Fatalf("repo.push = %+v, want behind by one", got)
	}
	if got.WorkspaceCommit != before || got.LocalCommit == before {
		t.Fatalf("commits = %+v, want the workspace at %s and the clone elsewhere", got, before)
	}
	if after := localGit(t, remote, "rev-parse", "main"); after != before {
		t.Fatalf("the workspace branch moved: %s -> %s", before, after)
	}
}

func TestLocalRepoPushReportsAnAlreadySeededWorkspace(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	localGit(t, g.local.snapshot().Repo, "push", "cloudfield", "refs/heads/main:refs/heads/main")
	tip := localGit(t, remote, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	got := decodePushState(t, rec.Body.Bytes())
	if got.State != "up-to-date" || got.LocalCommit != tip || got.WorkspaceCommit != tip {
		t.Fatalf("repo.push = %+v, want up-to-date at %s", got, tip)
	}
	// The tips match, so the counts were never measured.
	if got.Ahead != 0 || got.Behind != 0 {
		t.Fatalf("repo.push = %+v, want no counts", got)
	}
}

// Both sides moved on. Nothing is pushed and nothing is forced: the
// member resolves it in their own repository.
func TestLocalRepoPushReportsDivergence(t *testing.T) {
	g, remote, wsID := behindGateway(t)
	localGit(t, g.local.snapshot().Repo, "commit", "--allow-empty", "-m", "my work")
	before := localGit(t, remote, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	got := decodePushState(t, rec.Body.Bytes())
	if got.State != "diverged" || got.Ahead != 1 || got.Behind != 1 {
		t.Fatalf("repo.push = %+v, want diverged one for one", got)
	}
	if after := localGit(t, remote, "rev-parse", "main"); after != before {
		t.Fatalf("the workspace branch moved: %s -> %s", before, after)
	}
}

func TestLocalRepoFastForward(t *testing.T) {
	g, remote, wsID := behindGateway(t)
	local := g.local.snapshot().Repo
	tip := localGit(t, remote, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.fast-forward", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.fast-forward = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Branch  string `json:"branch"`
		Commit  string `json:"commit"`
		Current bool   `json:"current"`
		Dirty   bool   `json:"dirty"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Branch != "main" || got.Commit != tip || !got.Current || got.Dirty {
		t.Fatalf("repo.fast-forward = %+v, want main at %s, current and clean", got, tip)
	}
	if head := localGit(t, local, "rev-parse", "HEAD"); head != tip {
		t.Fatalf("HEAD = %s, want %s", head, tip)
	}
	if merges := localGit(t, local, "rev-list", "--merges", "--count", "HEAD"); merges != "0" {
		t.Fatalf("the fast-forward merged: %s merge commits", merges)
	}
}

func TestLocalRepoFastForwardRefusesDivergence(t *testing.T) {
	g, _, wsID := behindGateway(t)
	local := g.local.snapshot().Repo
	localGit(t, local, "commit", "--allow-empty", "-m", "my work")
	mine := localGit(t, local, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.fast-forward", pushBody(t, wsID), true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "cloudfield/main") {
		t.Fatalf("error = %+v", perr)
	}
	if after := localGit(t, local, "rev-parse", "main"); after != mine {
		t.Fatalf("the refused fast-forward moved main to %s, want %s", after, mine)
	}
}

func TestLocalRepoFastForwardRequiresLinkedRepo(t *testing.T) {
	g := newVerbGateway(t, &verbStubBackend{}, cli.Config{Addr: "host:2222"})
	rec := do(g, http.MethodPost, "/local/v1/repo.fast-forward", `{}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "no linked repo") {
		t.Fatalf("error = %+v", perr)
	}
}

// An uncommitted change the fast-forward would overwrite is the member's
// to resolve in their own repository, so it answers the locally-fixable
// refusal rather than an internal error - carrying git's own words.
func TestLocalRepoFastForwardRefusesAnEditItWouldOverwrite(t *testing.T) {
	g, _, wsID := behindGateway(t)
	local := g.local.snapshot().Repo
	if err := os.WriteFile(filepath.Join(local, "server.txt"), []byte("my edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := localGit(t, local, "rev-parse", "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.fast-forward", pushBody(t, wsID), true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState {
		t.Fatalf("code = %d, want %d", perr.Code, protocol.CodeInvalidState)
	}
	if !strings.Contains(perr.Message, "would be overwritten by merge") {
		t.Fatalf("message drops git's own words: %q", perr.Message)
	}
	if after := localGit(t, local, "rev-parse", "main"); after != before {
		t.Fatalf("the refused fast-forward moved main to %s, want %s", after, before)
	}
}

// The base branch checked out in a second worktree is a local state the
// member resolves in their own repository, so it answers the same
// invalid-state refusal as a dirty checkout rather than an internal error.
func TestLocalRepoFastForwardRefusesABranchHeldByAnotherWorktree(t *testing.T) {
	g, _, wsID := behindGateway(t)
	local := g.local.snapshot().Repo
	before := localGit(t, local, "rev-parse", "main")
	localGit(t, local, "switch", "-c", "feature")
	held := filepath.Join(t.TempDir(), "held")
	localGit(t, local, "worktree", "add", held, "main")

	rec := do(g, http.MethodPost, "/local/v1/repo.fast-forward", pushBody(t, wsID), true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body)
	}
	perr := decodeError(t, rec.Body.Bytes())
	if perr.Code != protocol.CodeInvalidState {
		t.Fatalf("code = %d, want %d", perr.Code, protocol.CodeInvalidState)
	}
	if !strings.Contains(perr.Message, held) || !strings.Contains(perr.Message, "merge --ff-only") {
		t.Fatalf("message does not name the worktree and the fix: %q", perr.Message)
	}
	if after := localGit(t, local, "rev-parse", "main"); after != before {
		t.Fatalf("the refused fast-forward moved main to %s, want %s", after, before)
	}
}

// raceShim replaces the ssh shim with one that runs advance once, just
// before the first git-receive-pack. The compare only ever runs
// upload-pack, so the workspace branch moves in exactly the window
// between the compare and the push.
func raceShim(t *testing.T, advance string) {
	t.Helper()
	dir := t.TempDir()
	armed := filepath.Join(dir, "armed")
	if err := os.WriteFile(armed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "racing-ssh")
	body := "#!/bin/sh\nfor last; do :; done\n" +
		"case \"$last\" in git-receive-pack*)\n" +
		"  if [ -f " + armed + " ]; then rm -f " + armed + "; " + advance + " >/dev/null 2>&1; fi ;;\n" +
		"esac\neval \"$last\"\n"
	if err := os.WriteFile(shim, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", shim)
}

// Another member advancing the workspace branch between the compare and
// the push. Git rejects the push as a non-fast-forward, which is the very
// failure the compare exists to replace, so the answer is the state the
// second compare found and not an error.
func TestLocalRepoPushComparesAgainWhenTheWorkspaceMovedFirst(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	local := g.local.snapshot().Repo
	refspec := "refs/heads/main:refs/heads/main"
	localGit(t, local, "push", "cloudfield", refspec)
	localGit(t, local, "commit", "--allow-empty", "-m", "my work")
	mine := localGit(t, local, "rev-parse", "main")

	work := filepath.Join(t.TempDir(), "work")
	localGit(t, t.TempDir(), "clone", "--branch", "main", remote, work)
	localGit(t, work, "commit", "--allow-empty", "-m", "workspace update")
	theirs := localGit(t, work, "rev-parse", "main")
	raceShim(t, "git -C "+work+" push origin "+refspec)

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	got := decodePushState(t, rec.Body.Bytes())
	if got.State != "diverged" || got.Ahead != 1 || got.Behind != 1 {
		t.Fatalf("repo.push = %+v, want diverged one for one", got)
	}
	if got.LocalCommit != mine || got.WorkspaceCommit != theirs {
		t.Fatalf("repo.push = %+v, want %s against %s", got, mine, theirs)
	}
	// Both attempts are on the record: git's rejection and the second
	// compare's fetch.
	if !strings.Contains(got.Output, "[rejected]") {
		t.Fatalf("output drops the rejection git printed: %q", got.Output)
	}
	if after := localGit(t, remote, "rev-parse", "main"); after != theirs {
		t.Fatalf("the workspace branch moved to %s, want %s", after, theirs)
	}
}

// The same window on a workspace that had no branch at all: someone else
// seeds it first, leaving this clone behind rather than diverged.
func TestLocalRepoPushComparesAgainWhenTheWorkspaceWasSeededFirst(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	local := g.local.snapshot().Repo
	mine := localGit(t, local, "rev-parse", "main")

	work := filepath.Join(t.TempDir(), "work")
	localGit(t, t.TempDir(), "clone", local, work)
	localGit(t, work, "commit", "--allow-empty", "-m", "workspace update")
	theirs := localGit(t, work, "rev-parse", "main")
	localGit(t, work, "remote", "add", "workspace", remote)
	raceShim(t, "git -C "+work+" push workspace refs/heads/main:refs/heads/main")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	got := decodePushState(t, rec.Body.Bytes())
	if got.State != "behind" || got.Ahead != 0 || got.Behind != 1 {
		t.Fatalf("repo.push = %+v, want behind by one", got)
	}
	if got.LocalCommit != mine || got.WorkspaceCommit != theirs {
		t.Fatalf("repo.push = %+v, want %s against %s", got, mine, theirs)
	}
}

// A clone whose remote was renamed to cloudfield, by hand or by a later
// release, pushes, compares and fast-forwards through it, and the
// answer names it.
func TestLocalRepoVerbsUseACloudfieldRemoteOnTheServersHost(t *testing.T) {
	g, remote, wsID := behindGateway(t)
	local := g.local.snapshot().Repo
	localGit(t, local, "remote", "rename", "cloudfield", "cloudfield")

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Remote string `json:"remote"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Remote != "cloudfield" || got.State != "behind" {
		t.Fatalf("repo.push = %+v, want behind through cloudfield", got)
	}
	tip := localGit(t, remote, "rev-parse", "main")
	if fetched := localGit(t, local, "rev-parse", "refs/remotes/cloudfield/main"); fetched != tip {
		t.Fatalf("refs/remotes/cloudfield/main = %s, want %s", fetched, tip)
	}
	rec = do(g, http.MethodPost, "/local/v1/repo.fast-forward", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.fast-forward = %d: %s", rec.Code, rec.Body)
	}
	if head := localGit(t, local, "rev-parse", "HEAD"); head != tip {
		t.Fatalf("HEAD = %s, want %s", head, tip)
	}
}

// A cloudfield remote that is not on the server's host is the member's
// own, such as a contributor's upstream: the seeding push goes to the
// cloudfield remote and never there.
func TestLocalRepoPushLeavesAForeignCloudfieldRemoteAlone(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	local := g.local.snapshot().Repo
	foreign := filepath.Join(t.TempDir(), "upstream.git")
	localGit(t, t.TempDir(), "init", "--bare", "-b", "main", foreign)
	localGit(t, local, "remote", "add", "cloudfield", "ssh://git@elsewhere:22"+foreign)

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	if got := decodePushState(t, rec.Body.Bytes()); got.State != "pushed" {
		t.Fatalf("repo.push = %+v, want pushed", got)
	}
	if localGit(t, remote, "rev-parse", "main") == "" {
		t.Fatal("the workspace has no main")
	}
	if refs := localGit(t, foreign, "for-each-ref"); refs != "" {
		t.Fatalf("the push reached the foreign cloudfield remote: %s", refs)
	}
}

// A clone with an cloudfield remote pushes through it, as before, whether a
// cloudfield remote beside it names the same workspace or another one on
// the same server.
func TestLocalRepoPushUsesCloudfieldBesideACloudfieldRemote(t *testing.T) {
	for _, same := range []bool{true, false} {
		g, remote, wsID := pushGateway(t, "main")
		local := g.local.snapshot().Repo
		other := filepath.Join(t.TempDir(), "wsp_2.git")
		localGit(t, t.TempDir(), "init", "--bare", "-b", "main", other)
		cloudfield := cli.GitURL("alice", "host:2222", strings.TrimSuffix(strings.TrimPrefix(other, "/"), ".git"))
		if same {
			cloudfield = cli.GitURL("alice", "host:2222", wsID)
		}
		localGit(t, local, "remote", "add", "cloudfield", cloudfield)

		rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
		if rec.Code != http.StatusOK {
			t.Fatalf("same URL %v: repo.push = %d: %s", same, rec.Code, rec.Body)
		}
		var got struct {
			Remote string `json:"remote"`
			State  string `json:"state"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Remote != "cloudfield" || got.State != "pushed" {
			t.Fatalf("same URL %v: repo.push = %+v, want pushed through cloudfield", same, got)
		}
		if localGit(t, remote, "rev-parse", "main") == "" {
			t.Fatalf("same URL %v: the workspace has no main", same)
		}
		if refs := localGit(t, other, "for-each-ref"); refs != "" {
			t.Fatalf("same URL %v: the push reached the cloudfield remote's workspace: %s", same, refs)
		}
		if upstream := localGit(t, local, "rev-parse", "--abbrev-ref", "main@{upstream}"); upstream != "cloudfield/main" {
			t.Fatalf("same URL %v: upstream = %q, want cloudfield/main", same, upstream)
		}
	}
}

// A cloudfield remote that is the clone's only remote but points elsewhere is
// not used: the push refuses with the missing-remote message, as with no
// remote at all.
func TestLocalRepoPushRefusesWhenTheOnlyCloudfieldRemoteIsElsewhere(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	local := g.local.snapshot().Repo
	foreign := filepath.Join(t.TempDir(), "upstream.git")
	localGit(t, t.TempDir(), "init", "--bare", "-b", "main", foreign)
	localGit(t, local, "remote", "rename", "cloudfield", "cloudfield")
	localGit(t, local, "remote", "set-url", "cloudfield", "ssh://git@elsewhere:22"+foreign)

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), local+" has no cloudfield or cloudfield remote for this server; add one with the Add remote button") {
		t.Fatalf("repo.push = %d: %s; want the missing-remote refusal", rec.Code, rec.Body)
	}
	if refs := localGit(t, foreign, "for-each-ref"); refs != "" {
		t.Fatalf("the push reached the foreign cloudfield remote: %s", refs)
	}
	if refs := localGit(t, remote, "for-each-ref"); refs != "" {
		t.Fatalf("the workspace got refs: %s", refs)
	}
}

// A pull into a clone with both remotes lands under cloudfield and tracks it, as
// before, even when cloudfield names another workspace on the server.
func TestLocalPullUsesCloudfieldBesideACloudfieldRemote(t *testing.T) {
	g, _, local, _ := pullGateway(t)
	localGit(t, local, "remote", "add", "cloudfield", cli.GitURL("alice", "host:2222", "ws_other"))

	rec := do(g, http.MethodPost, `/local/v1/pull`, `{"run_id":"run_1"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Ref != "refs/remotes/cloudfield/cloudfield/run_1" {
		t.Fatalf("pull ref = %q", got.Ref)
	}
	if upstream := localGit(t, local, "rev-parse", "--abbrev-ref", "cloudfield/run_1@{upstream}"); upstream != "cloudfield/cloudfield/run_1" {
		t.Fatalf("upstream = %q", upstream)
	}
}

// The workspace check compares host, port and workspace, not the user: the
// server ignores the user, and a renamed clone may say cloudfield@.
func TestLocalRepoPushAcceptsARemoteWithAnotherUser(t *testing.T) {
	g, remote, wsID := pushGateway(t, "main")
	localGit(t, g.local.snapshot().Repo, "remote", "set-url", "cloudfield", cli.GitURL("cloudfield", "host:2222", wsID))

	rec := do(g, http.MethodPost, "/local/v1/repo.push", pushBody(t, wsID), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("repo.push = %d: %s", rec.Code, rec.Body)
	}
	if localGit(t, remote, "rev-parse", "main") == "" {
		t.Fatal("the workspace has no main")
	}
}

func TestLocalPullLandsUnderACloudfieldRemote(t *testing.T) {
	g, _, local, remote := pullGateway(t)
	localGit(t, local, "remote", "remove", "cloudfield")
	wsID := strings.TrimSuffix(strings.TrimPrefix(remote, "/"), ".git")
	localGit(t, local, "remote", "add", "cloudfield", cli.GitURL("alice", "host:2222", wsID))

	rec := do(g, http.MethodPost, `/local/v1/pull`, `{"run_id":"run_1"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Ref != "refs/remotes/cloudfield/cloudfield/run_1" {
		t.Fatalf("pull ref = %q", got.Ref)
	}
	if upstream := localGit(t, local, "rev-parse", "--abbrev-ref", "cloudfield/run_1@{upstream}"); upstream != "cloudfield/cloudfield/run_1" {
		t.Fatalf("upstream = %q", upstream)
	}
}
