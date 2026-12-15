package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runrepo"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// assistantFilesSocket serves the member's assistant tool socket, with
// assistant-access on, in front of this server and a session checkout
// holding files; it returns the socket, the params naming the checkout and
// the checkout's path.
func assistantFilesSocket(t *testing.T, files map[string]string) (string, protocol.FilesTreeParams, string) {
	t.Helper()
	root := t.TempDir()
	engine, err := gitengine.New(gitengine.Config{ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	e := newTestEnv(t, func(c *Config) { c.Services.Files = engine })
	repo, err := engine.InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source")
	workspaceImportGit(t, root, "init", "--initial-branch=main", source)
	workspaceImportCommit(t, source)
	workspaceImportGit(t, source, "push", "-q", repo, "main")
	checkout, _, err := engine.CreateRunCheckout(t.Context(), e.ws.ID, e.run.ID, "main", "upload", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(checkout, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return assistantSocket(t, e, e.member.ID), protocol.FilesTreeParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID)}, checkout
}

// assistantSocket serves member's assistant tool socket, with
// assistant-access on, in front of e's server.
func assistantSocket(t *testing.T, e *testEnv, member domain.MemberID) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: e.srv.AssistantLocal(member), Member: string(member), Access: true, Pictures: func() bool { return true },
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return sock
}

const testPrivateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAAtestonly\n-----END OPENSSH PRIVATE KEY-----\n"

// TestABinaryFileReadsWithoutContentOnTheSocket: files.read of a binary
// file, such as UTF-16 text, returns its size and binary flag on the
// assistant's socket and none of its content.
func TestABinaryFileReadsWithoutContentOnTheSocket(t *testing.T) {
	var utf16 strings.Builder
	for _, r := range "db_password=example-only\n" {
		utf16.WriteString(string(r) + "\x00")
	}
	sock, at, _ := assistantFilesSocket(t, map[string]string{"notes.txt": utf16.String()})
	var read protocol.FilesReadResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: "notes.txt"}, &read); err != nil {
		t.Fatal(err)
	}
	if !read.Binary || read.Size != int64(utf16.Len()) || read.Content != "" {
		t.Fatalf("files.read notes.txt = %+v, want binary, its size and no content", read)
	}
}

// TestReadingACredentialFileIsRefusedOnTheSocket: files.read of a
// credential file, at any depth, or of a file holding a private key, is
// refused on the assistant's socket; another file reads.
func TestReadingACredentialFileIsRefusedOnTheSocket(t *testing.T) {
	refused := []string{".env", "oauth_creds.json", ".ssh/id_ed25519", ".git-credentials", "build/.netrc", "certs/server.key", "notes.txt"}
	files := map[string]string{"README.md": "hello\n"}
	for _, name := range refused {
		files[name] = "TOKEN=x\n"
	}
	files["notes.txt"] = "keep this\n" + testPrivateKey
	sock, at, _ := assistantFilesSocket(t, files)
	for _, name := range refused {
		err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: name}, nil)
		if err == nil || !strings.Contains(err.Error(), "credential file: not read") {
			t.Errorf("files.read %s = %v, want it refused as a credential file", name, err)
		}
	}
	var read protocol.FilesReadResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: "README.md"}, &read); err != nil || read.Content != "hello\n" {
		t.Fatalf("files.read README.md = %+v, %v; want its content", read, err)
	}
}

// TestTreeAndFindLeaveOutCredentialFilesAtAnyDepth: files.tree and
// files.find on the socket list no credential file, at the root or below.
func TestTreeAndFindLeaveOutCredentialFilesAtAnyDepth(t *testing.T) {
	sock, at, _ := assistantFilesSocket(t, map[string]string{
		"README.md": "x", ".env": "x", "build/.netrc": "x", "build/out.txt": "x", "x/.ssh/id_ed25519": "x", "x/.ssh/id_ed25519.pub": "x",
		"certs/server.key": "x", "y/.config/gh/hosts.yml": "x", "y/.config/gh/config.yml": "x",
	})
	var find protocol.FilesFindResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesFind, protocol.FilesFindParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID}, &find); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"README.md", "build/out.txt", "x/.ssh/id_ed25519.pub", "y/.config/gh/config.yml"} {
		if !slices.Contains(find.Paths, want) {
			t.Errorf("files.find = %v, want %s", find.Paths, want)
		}
	}
	for _, p := range find.Paths {
		if p == ".env" || p == "build/.netrc" || p == "x/.ssh/id_ed25519" || p == "certs/server.key" || p == "y/.config/gh/hosts.yml" {
			t.Errorf("files.find lists the credential file %s", p)
		}
	}
	trees := map[string][]string{"": {"README.md"}, "build": {"out.txt"}, "x/.ssh": {"id_ed25519.pub"}, "certs": nil, "y/.config/gh": {"config.yml"}}
	for dir, want := range trees {
		at.Path = dir
		var tree protocol.FilesTreeResult
		if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesTree, at, &tree); err != nil {
			t.Fatalf("files.tree %q: %v", dir, err)
		}
		var names []string
		for _, entry := range tree.Entries {
			if entry.Kind != "dir" {
				names = append(names, entry.Name)
			}
		}
		if !slices.Equal(names, want) {
			t.Errorf("files.tree %q files = %v, want %v", dir, names, want)
		}
	}
}

// TestALinkToACredentialFileIsNotRead: in a checkout where notes.md links
// to .env and keys links to a credential folder, neither is read, listed
// as a file or found on the assistant's socket.
func TestALinkToACredentialFileIsNotRead(t *testing.T) {
	sock, at, checkout := assistantFilesSocket(t, map[string]string{"README.md": "x", ".env": "TOKEN=x\n", "home/.ssh/known_hosts": "TOKEN=x\n"})
	for link, target := range map[string]string{"notes.md": ".env", "keys": filepath.Join("home", ".ssh")} {
		if err := os.Symlink(target, filepath.Join(checkout, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"notes.md", "keys/known_hosts"} {
		var read protocol.FilesReadResult
		err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: name}, &read)
		if err == nil || strings.Contains(read.Content, "TOKEN") {
			t.Errorf("files.read %s = %+v, %v; want it refused", name, read, err)
		}
	}
	for _, dir := range []string{"", "keys"} {
		at.Path = dir
		var tree protocol.FilesTreeResult
		if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesTree, at, &tree); err != nil {
			t.Fatalf("files.tree %q: %v", dir, err)
		}
		for _, entry := range tree.Entries {
			if entry.Name == "notes.md" || entry.Name == "known_hosts" || entry.Name == "keys" {
				t.Errorf("files.tree %q lists %+v", dir, entry)
			}
		}
	}
	var find protocol.FilesFindResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesFind, protocol.FilesFindParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID}, &find); err != nil {
		t.Fatal(err)
	}
	for _, p := range find.Paths {
		if p == "notes.md" || strings.HasPrefix(p, "keys") {
			t.Errorf("files.find lists %s", p)
		}
	}
}

// TestAPathOutsideTheCheckoutIsRefusedByTheServer: an absolute path is
// refused, and a relative path that leaves the checkout passes the
// socket's screen and is refused by the server's handler, which reads
// nothing.
func TestAPathOutsideTheCheckoutIsRefusedByTheServer(t *testing.T) {
	sock, at, _ := assistantFilesSocket(t, map[string]string{"README.md": "x"})
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: "/etc/hostname"}, nil); err == nil {
		t.Error("files.read /etc/hostname = nil, want it refused")
	}
	for _, p := range []string{"../outside.txt", ".git/config", "a/../../outside.txt"} {
		err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: p}, nil)
		var perr *protocol.Error
		if !errors.As(coordtransport.ProtocolError(err), &perr) || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("files.read %q = %v, want the server's invalid params", p, err)
		}
		at.Path = p
		err = coordtransport.Call(t.Context(), sock, protocol.MethodFilesTree, at, nil)
		if !errors.As(coordtransport.ProtocolError(err), &perr) || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("files.tree %q = %v, want the server's invalid params", p, err)
		}
	}
	var raw json.RawMessage
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: at.WorkspaceID, RunID: at.RunID, Path: "README.md"}, &raw); err != nil {
		t.Fatalf("files.read README.md = %v", err)
	}
}

// statusSession is a session whose checkout answers git through exec,
// with the commands it was asked to run.
func statusSession(t *testing.T, exec runrepo.ExecFunc) (*testEnv, func() []string) {
	t.Helper()
	fixture, _ := newNativeRepoFixture(t)
	var mu sync.Mutex
	var commands []string
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		mu.Lock()
		commands = append(commands, strings.Join(argv, " "))
		mu.Unlock()
		if slices.Contains(argv, "gh") {
			return 1, "", "", nil
		}
		return exec(ctx, id, argv, dir)
	})
	e := newTestEnv(t, func(c *Config) { c.Services.RunRepo = fixture })
	return e, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(commands)
	}
}

// TestAssistantGitStatusRunsOnlyGit: run.git.status on the assistant's
// socket answers from git in the session's checkout and runs no gh
// command.
func TestAssistantGitStatusRunsOnlyGit(t *testing.T) {
	e, commands := statusSession(t, repoLocalExec)
	sock := assistantSocket(t, e, e.member.ID)
	var status protocol.RunGitStatusResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunGitStatus, protocol.RunGitStatusParams{RunID: string(e.run.ID)}, &status); err != nil || status.Branch != "main" {
		t.Fatalf("run.git.status = %+v, %v; want branch main", status, err)
	}
	for _, c := range commands() {
		if !strings.Contains(c, " git ") || strings.Contains(c, " gh ") {
			t.Errorf("run.git.status ran %q, want git only", c)
		}
	}
}

// TestAssistantGitStatusTakesNoOptionalLocks: every git command of the
// assistant's run.git.status runs with GIT_OPTIONAL_LOCKS=0, so reading
// the status writes nothing in the session's checkout.
func TestAssistantGitStatusTakesNoOptionalLocks(t *testing.T) {
	e, commands := statusSession(t, repoLocalExec)
	sock := assistantSocket(t, e, e.member.ID)
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunGitStatus, protocol.RunGitStatusParams{RunID: string(e.run.ID)}, nil); err != nil {
		t.Fatal(err)
	}
	ran := commands()
	if len(ran) == 0 {
		t.Fatal("run.git.status ran no command")
	}
	for _, c := range ran {
		if !strings.Contains(c, " GIT_OPTIONAL_LOCKS=0 ") {
			t.Errorf("run.git.status ran %q, want GIT_OPTIONAL_LOCKS=0", c)
		}
	}
}

// TestAssistantGitStatusFailureCarriesNoCommandOutput: when a git command
// of run.git.status fails, the assistant's socket returns which command
// failed and its exit code, without what it printed.
func TestAssistantGitStatusFailureCarriesNoCommandOutput(t *testing.T) {
	e, _ := statusSession(t, func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		if slices.Contains(argv, "remote") {
			return 128, "printed-out", "fatal: bad config line 1 in file .git/config printed-err", nil
		}
		return repoLocalExec(ctx, id, argv, dir)
	})
	var raw json.RawMessage
	err := coordtransport.Call(t.Context(), assistantSocket(t, e, e.member.ID), protocol.MethodRunGitStatus, protocol.RunGitStatusParams{RunID: string(e.run.ID)}, &raw)
	if err == nil || len(raw) != 0 || strings.Contains(err.Error(), "printed") || !strings.Contains(err.Error(), "run.git.status: git exited 128") {
		t.Fatalf("run.git.status = %s, %v; want the exit code without the command's output", raw, err)
	}
}

// TestAssistantGitStatusRefusedMidwayReturnsOnlyTheRefusal: when the
// account share ends between run.git.status's git commands, the
// assistant's socket returns the refusal and no branch, head or change.
func TestAssistantGitStatusRefusedMidwayReturnsOnlyTheRefusal(t *testing.T) {
	var e *testEnv
	var other *domain.Member
	e, _ = statusSession(t, func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		code, out, stderr, err := repoLocalExec(ctx, id, argv, dir)
		if slices.Contains(argv, "status") {
			if _, revokeErr := e.store.RevokeAccountShare(ctx, e.member.ID, other.ID); revokeErr != nil {
				t.Error(revokeErr)
			}
		}
		return code, out, stderr, err
	})
	_, other = addMember(t, e, "Shared reader", domain.RoleCollaborator, false)
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	err := coordtransport.Call(t.Context(), assistantSocket(t, e, other.ID), protocol.MethodRunGitStatus, protocol.RunGitStatusParams{RunID: string(e.run.ID)}, &raw)
	if rpcCode(coordtransport.ProtocolError(err)) != protocol.CodeDenied || len(raw) != 0 {
		t.Fatalf("run.git.status = %s, %v; want only the refusal", raw, err)
	}
}
