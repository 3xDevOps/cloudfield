package sshd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproc"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

type homeEnv struct {
	*testEnv
	client *protocol.Client
	home   string
}

func newHomeEnv(t *testing.T) homeEnv {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes = homes })
	home, err := homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	return homeEnv{testEnv: e, client: controlClient(t, e), home: home}
}

func (e homeEnv) seed(t *testing.T, rel, content string) {
	t.Helper()
	dest := filepath.Join(e.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e homeEnv) tree(t *testing.T, rel string) map[string]protocol.HomeTreeEntry {
	t.Helper()
	var result protocol.HomeTreeResult
	if err := e.client.Call(protocol.MethodHomeTree, protocol.HomePathParams{Path: rel}, &result); err != nil {
		t.Fatalf("home.tree %q: %v", rel, err)
	}
	out := make(map[string]protocol.HomeTreeEntry, len(result.Entries))
	for i, entry := range result.Entries {
		if i > 0 && result.Entries[i-1].Name >= entry.Name {
			t.Fatalf("home.tree %q is not sorted: %+v", rel, result.Entries)
		}
		out[entry.Name] = entry
	}
	return out
}

func wantHomeError(t *testing.T, err error, code int, message string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != code || pe.Message != message {
		t.Fatalf("error = %v, want code %d %q", err, code, message)
	}
}

func TestHomeRPCFileLifecycle(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	c := e.client
	binary := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}

	if err := c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: "notes/img/logo.png", Content: binary}, nil); err != nil {
		t.Fatalf("home.upload: %v", err)
	}
	err := c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: "notes/img/logo.png", Content: []byte("new")}, nil)
	wantHomeError(t, err, protocol.CodeConflict, "notes/img/logo.png already exists")
	var download protocol.HomeDownloadResult
	if err = c.Call(protocol.MethodHomeDownload, protocol.HomePathParams{Path: "notes/img/logo.png"}, &download); err != nil {
		t.Fatalf("home.download: %v", err)
	}
	if string(download.Content) != string(binary) || download.Size != int64(len(binary)) {
		t.Fatalf("home.download = %+v", download)
	}
	if err = c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: "notes/img/logo.png", Content: []byte("new"), Overwrite: true}, nil); err != nil {
		t.Fatalf("home.upload overwrite: %v", err)
	}
	e.seed(t, "big.bin", "")
	if err = os.Truncate(filepath.Join(e.home, "big.bin"), memberhome.ConfigMaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	err = c.Call(protocol.MethodHomeDownload, protocol.HomePathParams{Path: "big.bin"}, nil)
	wantHomeError(t, err, protocol.CodeInvalidParams, "big.bin is over the 64 MiB limit")
	if err = c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: "big.bin"}, nil); err != nil {
		t.Fatalf("home.remove big.bin: %v", err)
	}

	var read protocol.ConfigFileReadResult
	if err = c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "notes/todo.md", Content: "one\n"}, &read); err != nil {
		t.Fatalf("home.write create: %v", err)
	}
	err = c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "notes/todo.md", Content: "again\n"}, nil)
	wantHomeError(t, err, protocol.CodeConflict, "notes/todo.md already exists")
	err = c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "notes/todo.md", Content: "again\n", Revision: "stale"}, nil)
	wantHomeError(t, err, protocol.CodeConflict, "notes/todo.md changed on the server; reload it and try again")
	if err = c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "notes/todo.md", Content: "two\n", Revision: read.Revision}, &read); err != nil {
		t.Fatalf("home.write save: %v", err)
	}
	if err = c.Call(protocol.MethodHomeRead, protocol.HomePathParams{Path: "notes/todo.md"}, &read); err != nil || read.Content != "two\n" || !read.Writable {
		t.Fatalf("home.read = %+v, %v", read, err)
	}

	if err = c.Call(protocol.MethodHomeMkdir, protocol.HomePathParams{Path: "notes/archive"}, nil); err != nil {
		t.Fatalf("home.mkdir: %v", err)
	}
	err = c.Call(protocol.MethodHomeMkdir, protocol.HomePathParams{Path: "notes/archive"}, nil)
	wantHomeError(t, err, protocol.CodeConflict, "notes/archive already exists")
	err = c.Call(protocol.MethodHomeMkdir, protocol.HomePathParams{Path: "missing/child"}, nil)
	wantHomeError(t, err, protocol.CodeNotFound, "missing was not found")

	err = c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: "notes/todo.md", To: "notes/img/logo.png"}, nil)
	wantHomeError(t, err, protocol.CodeConflict, "notes/img/logo.png already exists")
	err = c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: "notes", To: "notes/archive/notes"}, nil)
	wantHomeError(t, err, protocol.CodeDenied, "notes cannot be moved into itself")
	err = c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: "notes/gone", To: "notes/here"}, nil)
	wantHomeError(t, err, protocol.CodeNotFound, "notes/gone was not found")
	if err = c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: "notes/todo.md", To: "notes/archive/done.md"}, nil); err != nil {
		t.Fatalf("home.rename: %v", err)
	}
	if got := e.tree(t, "notes/archive"); len(got) != 1 || got["done.md"].Kind != "file" {
		t.Fatalf("notes/archive = %+v", got)
	}

	err = c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: "."}, nil)
	wantHomeError(t, err, protocol.CodeDenied, "the home itself cannot be deleted")
	if err = c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: "notes"}, nil); err != nil {
		t.Fatalf("home.remove: %v", err)
	}
	if got := e.tree(t, ""); len(got) != 0 {
		t.Fatalf("home after remove = %+v", got)
	}
	err = c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: "notes"}, nil)
	wantHomeError(t, err, protocol.CodeNotFound, "notes was not found")

	for _, bad := range []string{"/etc/passwd", "../other", "a//b", "a/./b", `a\b`, "a\x00b"} {
		var pe *protocol.Error
		if err = c.Call(protocol.MethodHomeRead, protocol.HomePathParams{Path: bad}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
			t.Errorf("home.read %q = %v, want CodeDenied", bad, err)
		}
	}
}

func TestHomeRPCListsButNeverReadsCredentials(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	c := e.client
	locked := []string{
		".claude/.credentials.json", ".codex/auth.json", ".config/gh/hosts.yml",
		".git-credentials", ".netrc", ".ssh/id_ed25519", ".ssh/config", "keys/server.pem",
		"project/.env", "project/.env.local",
	}
	for _, rel := range locked {
		e.seed(t, rel, "secret")
	}
	e.seed(t, ".ssh/id_ed25519.pub", "ssh-ed25519 public")
	e.seed(t, ".claude/projects/session.jsonl", "{}")

	for _, rel := range locked {
		dir, name := filepath.Split(rel)
		if entry := e.tree(t, strings.TrimSuffix(dir, "/"))[name]; entry.Kind != "file" || !entry.Locked {
			t.Errorf("home.tree entry for %s = %+v, want a locked file", rel, entry)
		}
		wantHomeError(t, c.Call(protocol.MethodHomeRead, protocol.HomePathParams{Path: rel}, nil),
			protocol.CodeDenied, ""+rel+" is a credential file; read it in the Environment terminal")
		wantHomeError(t, c.Call(protocol.MethodHomeDownload, protocol.HomePathParams{Path: rel}, nil),
			protocol.CodeDenied, ""+rel+" is a credential file; read it in the Environment terminal")
		wantHomeError(t, c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: rel, Content: "x"}, nil),
			protocol.CodeDenied, ""+rel+" is a credential file; edit it in the Environment terminal")
	}
	if entry := e.tree(t, ".ssh")["id_ed25519.pub"]; entry.Locked {
		t.Fatalf("public key is locked: %+v", entry)
	}
	if entry := e.tree(t, ".claude/projects")["session.jsonl"]; entry.Kind != "file" || entry.Locked {
		t.Fatalf("runtime file = %+v, want listed and readable", entry)
	}

	if err := c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: ".netrc", Content: []byte("replaced"), Overwrite: true}, nil); err != nil {
		t.Fatalf("home.upload over a credential: %v", err)
	}
	// A rename would turn a credential into a file home.read serves.
	wantHomeError(t, c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: ".netrc", To: "notes.txt"}, nil),
		protocol.CodeDenied, ".netrc is a credential file; rename or move it in the Environment terminal")
	wantHomeError(t, c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: ".config", To: "moved"}, nil),
		protocol.CodeDenied, ".config holds a login that sessions use; Files cannot rename or move it, as that would move a running session onto another login. Stop the sessions that use it, then rename or move it in the Environment terminal")
	for _, dir := range []string{".ssh", ".config/gh"} {
		wantHomeError(t, c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: dir, To: "moved"}, nil),
			protocol.CodeDenied, dir+" holds credential files; rename or move it in the Environment terminal")
	}
	if err := c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: ".git-credentials"}, nil); err != nil {
		t.Fatalf("home.remove a credential: %v", err)
	}
}

func TestHomeRPCKeepsLoginFilesSessionsMount(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	homes.GuardLoginPaths([]string{".aider/auth.json"})
	te := newTestEnv(t, func(c *Config) { c.Homes = homes })
	home, err := homes.Path(te.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	e := homeEnv{testEnv: te, client: controlClient(t, te), home: home}
	c := e.client
	pinned := []string{".claude/.credentials.json", ".claude/.claude.json", ".claude/.config.json", ".gemini/oauth_creds.json", ".codex/auth.json", ".aider/auth.json"}
	before := map[string]os.FileInfo{}
	for _, rel := range pinned {
		e.seed(t, rel, `{"made":"up"}`)
		info, err := os.Stat(filepath.Join(e.home, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		before[rel] = info
	}

	// The Environment terminal mounts these over themselves, so deleting or
	// renaming one, or deleting the folder holding one, fails there too.
	terminalPinned := map[string]string{".claude/.credentials.json": "claude", ".claude/.claude.json": "claude", ".claude/.config.json": "claude", ".gemini/oauth_creds.json": "gemini", ".claude": "claude", ".gemini": "gemini"}
	step := func(verb, agent string) string {
		switch agent {
		case "claude":
			return "Files cannot " + verb + " it, as that would move a running session onto another login. To change that login, run cloudfield agent login claude"
		case "gemini":
			return "Files cannot " + verb + " it, as that would move a running session onto another login"
		}
		return "Files cannot " + verb + " it, as that would move a running session onto another login. Stop the sessions that use it, then " + verb + " it in the Environment terminal"
	}
	for _, rel := range pinned {
		wantHomeError(t, c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: rel, Content: []byte("{}"), Overwrite: true}, nil),
			protocol.CodeDenied, rel+" is a login that sessions use; "+step("replace", ""))
		wantHomeError(t, c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: rel}, nil),
			protocol.CodeDenied, rel+" is a login that sessions use; "+step("delete", terminalPinned[rel]))
	}
	wantHomeError(t, c.Call(protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: ".claude/.config.json", Content: "{}"}, nil),
		protocol.CodeDenied, ".claude/.config.json is a login that sessions use; "+step("edit", ""))
	for _, rel := range []string{".claude/.config.json", ".codex/auth.json"} {
		wantHomeError(t, c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: rel, To: "moved.json"}, nil),
			protocol.CodeDenied, rel+" is a login that sessions use; "+step("rename or move", terminalPinned[rel]))
	}
	var read protocol.ConfigFileReadResult
	if err := c.Call(protocol.MethodHomeRead, protocol.HomePathParams{Path: ".claude/.config.json"}, &read); err != nil || read.Writable {
		t.Fatalf("home.read .claude/.config.json = %+v, %v; want read-only", read, err)
	}
	e.seed(t, ".config/anthropic/profile.json", "{}")
	wantHomeError(t, c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: ".config/anthropic"}, nil),
		protocol.CodeDenied, ".config/anthropic is a login that sessions use; "+step("delete", ""))
	for _, dir := range []string{".claude", ".gemini", ".codex", ".aider"} {
		wantHomeError(t, c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: dir, To: "moved"}, nil),
			protocol.CodeDenied, dir+" holds a login that sessions use; "+step("rename or move", ""))
		wantHomeError(t, c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: dir}, nil),
			protocol.CodeDenied, dir+" holds a login that sessions use; "+step("delete", terminalPinned[dir]))
	}

	for _, rel := range pinned {
		after, err := os.Stat(filepath.Join(e.home, filepath.FromSlash(rel)))
		if err != nil || !os.SameFile(before[rel], after) {
			t.Errorf("%s was replaced or removed: %v", rel, err)
		}
	}
	if err := c.Call(protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: ".claude/settings.json", Content: []byte("{}"), Overwrite: true}, nil); err != nil {
		t.Fatalf("home.upload beside a login file: %v", err)
	}
}

func TestHomeRPCNeverFollowsLinks(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	c := e.client
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.seed(t, "real.txt", "inside")
	for name, target := range map[string]string{"file-link": secret, "dir-link": outside} {
		if err := os.Symlink(target, filepath.Join(e.home, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(e.home, "real.txt"), filepath.Join(e.home, "hard.txt")); err != nil {
		t.Fatal(err)
	}

	root := e.tree(t, "")
	if root["file-link"].Kind != "link" || root["dir-link"].Kind != "link" || root["hard.txt"].Kind != "file" {
		t.Fatalf("home.tree = %+v", root)
	}
	for _, call := range []struct {
		method string
		params any
	}{
		{protocol.MethodHomeRead, protocol.HomePathParams{Path: "file-link"}},
		{protocol.MethodHomeRead, protocol.HomePathParams{Path: "hard.txt"}},
		{protocol.MethodHomeRead, protocol.HomePathParams{Path: "dir-link/secret.txt"}},
		{protocol.MethodHomeDownload, protocol.HomePathParams{Path: "file-link"}},
		{protocol.MethodHomeDownload, protocol.HomePathParams{Path: "dir-link/secret.txt"}},
		{protocol.MethodHomeTree, protocol.HomePathParams{Path: "dir-link"}},
		{protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "file-link", Content: "x"}},
		{protocol.MethodHomeWrite, protocol.HomeWriteParams{Path: "dir-link/new.txt", Content: "x"}},
		{protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: "file-link", Content: []byte("x"), Overwrite: true}},
		{protocol.MethodHomeUpload, protocol.HomeUploadParams{Path: "dir-link/new.txt", Content: []byte("x")}},
		{protocol.MethodHomeMkdir, protocol.HomePathParams{Path: "dir-link/new"}},
		{protocol.MethodHomeRemove, protocol.HomePathParams{Path: "dir-link/secret.txt"}},
		{protocol.MethodHomeRename, protocol.HomeRenameParams{From: "real.txt", To: "dir-link/real.txt"}},
	} {
		var pe *protocol.Error
		if err := c.Call(call.method, call.params, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
			t.Errorf("%s %+v = %v, want CodeDenied", call.method, call.params, err)
		}
	}

	if err := c.Call(protocol.MethodHomeRename, protocol.HomeRenameParams{From: "file-link", To: "moved-link"}, nil); err != nil {
		t.Fatalf("home.rename a symlink: %v", err)
	}
	for _, name := range []string{"moved-link", "dir-link"} {
		if err := c.Call(protocol.MethodHomeRemove, protocol.HomePathParams{Path: name}, nil); err != nil {
			t.Fatalf("home.remove symlink %s: %v", name, err)
		}
	}
	if content, err := os.ReadFile(secret); err != nil || string(content) != "outside" {
		t.Fatalf("symlink target = %q, %v; want it untouched", content, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("outside directory = %v, %v; want only the secret", entries, err)
	}
}

func TestHomeRPCRequiresLaunchAndOwnHome(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	bobSigner, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	bobHome, err := e.srv.cfg.Homes.Path(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bobHome, "bob.txt"), []byte("bob"), 0o600); err != nil {
		t.Fatal(err)
	}

	err = e.client.Call(protocol.MethodHomeRead, map[string]any{"member_id": bob.ID, "path": "bob.txt"}, nil)
	wantHomeError(t, err, protocol.CodeNotFound, "bob.txt was not found")
	var read protocol.ConfigFileReadResult
	if err = controlAs(t, e.testEnv, bobSigner).Call(protocol.MethodHomeRead, protocol.HomePathParams{Path: "bob.txt"}, &read); err != nil || read.Content != "bob" {
		t.Fatalf("Bob's own home.read = %+v, %v", read, err)
	}

	viewerSigner, _ := addMember(t, e.testEnv, "Viewer", domain.RoleViewer, false)
	viewer := controlAs(t, e.testEnv, viewerSigner)
	for _, method := range []string{
		protocol.MethodHomeTree, protocol.MethodHomeRead, protocol.MethodHomeWrite, protocol.MethodHomeMkdir,
		protocol.MethodHomeRename, protocol.MethodHomeRemove, protocol.MethodHomeUpload, protocol.MethodHomeDownload,
		protocol.MethodHomeLocks, protocol.MethodEnvDraft,
	} {
		var pe *protocol.Error
		if err := viewer.Call(method, struct{}{}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
			t.Errorf("viewer %s = %v, want CodeDenied", method, err)
		}
	}
}

func TestEnvDraftWritesTheRecipeOnlyWhenThereIsNone(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	recipe := filepath.Join(e.home, filepath.FromSlash(protocol.EnvRecipePath))
	want := "#!/bin/sh\nset -e\n# drafted for " + string(e.member.ID) + "\n"
	var got protocol.EnvDraftResult
	if err := e.client.Call(protocol.MethodEnvDraft, protocol.EnvDraftParams{}, &got); err != nil || !got.Written || got.Draft != want {
		t.Fatalf("env.draft = %+v, %v, want %q written", got, err, want)
	}
	if info, err := os.Stat(recipe); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("recipe = %v, %v, want mode 0755", info, err)
	}

	e.seed(t, protocol.EnvRecipePath, "#!/bin/sh\nmine\n")
	if err := e.client.Call(protocol.MethodEnvDraft, protocol.EnvDraftParams{}, &got); err != nil || got.Written || got.Draft != want {
		t.Fatalf("env.draft over a recipe = %+v, %v, want the draft, not written", got, err)
	}
	if content, err := os.ReadFile(recipe); err != nil || string(content) != "#!/bin/sh\nmine\n" {
		t.Fatalf("recipe after a refused draft = %q, %v, want it unchanged", content, err)
	}
	if err := e.client.Call(protocol.MethodEnvDraft, protocol.EnvDraftParams{Overwrite: true}, &got); err != nil || !got.Written {
		t.Fatalf("env.draft --overwrite = %+v, %v", got, err)
	}
	if content, err := os.ReadFile(recipe); err != nil || string(content) != want {
		t.Fatalf("recipe after overwrite = %q, %v, want the draft", content, err)
	}
}

func TestHomeLocksNamesHoldersByTheirCurrentOwner(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	ctx := t.Context()
	_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	newRunOf := func(owner, home, account domain.MemberID, branch, title string, status domain.RunStatus) domain.RunID {
		t.Helper()
		run := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: owner, HomeMemberID: home, AccountMemberID: account, Task: "task", Harness: "claude",
			Mode: domain.LaunchTUI, Status: status, Branch: branch,
		}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := e.store.SetRunTitle(ctx, run.ID, title); err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	newRun := func(owner domain.MemberID, branch, title string, status domain.RunStatus) domain.RunID {
		t.Helper()
		return newRunOf(owner, e.member.ID, owner, branch, title, status)
	}
	// Bob's own session on Bob's home, run on the caller's account.
	onAccount := newRunOf(bob.ID, bob.ID, e.member.ID, "cloudfield/run-account", "On the account", domain.RunRunning)
	// Bob's own session on his home and account: unrelated to the caller.
	unrelated := newRunOf(bob.ID, bob.ID, bob.ID, "cloudfield/run-unrelated", "Unrelated", domain.RunRunning)
	own := newRun(e.member.ID, "cloudfield/run-own", "Fix the login", domain.RunRunning)
	// Launched by the caller on their home, then handed to Bob.
	handed := newRun(bob.ID, "cloudfield/run-handed", "Bob's title", domain.RunRunning)
	closed := newRun(e.member.ID, "cloudfield/run-closed", "Closed", domain.RunMerged)
	e.seed(t, ".claude/history.db", "db")
	e.runs.mu.Lock()
	e.runs.homeLocks = []scheduler.HomeLock{
		{Lock: hostproc.Lock{Kind: "fcntl", Write: true, Start: 0, End: 9}, Run: own, State: "frozen"},
		{Lock: hostproc.Lock{Kind: "flock", Start: 0, End: -1}, Run: handed, State: "asleep"},
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 100, End: -1}, Run: handed, State: "asleep"},
		// A session that ended during the lookup has its stored status.
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 300, End: 300}, Run: own},
		// A session that closed after the scheduler read it paused.
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 400, End: 400}, Run: closed, State: "paused"},
		{Lock: hostproc.Lock{Kind: "flock", Write: true, Start: 0, End: -1}, Run: "run-not-in-the-store", State: "running"},
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 100, End: -1}, State: "running"},
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 500, End: 500}, Run: onAccount, State: "running"},
		// Named by the mechanism, but unrelated to the caller.
		{Lock: hostproc.Lock{Kind: "fcntl", Start: 600, End: 600}, Run: unrelated, State: "running"},
	}
	e.runs.homeLocksUnknown = []hostproc.Lock{{Kind: "fcntl", Start: 124, End: 124}}
	e.runs.mu.Unlock()

	var got protocol.HomeLocksResult
	if err := e.client.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: ".claude/history.db"}, &got); err != nil {
		t.Fatalf("home.locks: %v", err)
	}
	r := func(kind, mode string, start, end int64) protocol.HomeLockRange {
		return protocol.HomeLockRange{Kind: kind, Mode: mode, Start: start, End: end}
	}
	want := protocol.HomeLocksResult{
		Locks: []protocol.HomeLock{
			{HomeLockRange: r("fcntl", "write", 0, 9), Holder: "session", RunID: string(own), Title: "Fix the login", State: "frozen"},
			{HomeLockRange: r("flock", "read", 0, -1), Holder: "session", RunID: string(handed), MemberName: "Bob", State: "asleep"},
			{HomeLockRange: r("fcntl", "read", 100, -1), Holder: "session", RunID: string(handed), MemberName: "Bob", State: "asleep"},
			{HomeLockRange: r("fcntl", "read", 300, 300), Holder: "session", RunID: string(own), Title: "Fix the login", State: "running"},
			{HomeLockRange: r("fcntl", "read", 400, 400), Holder: "session", RunID: string(closed), Title: "Closed", State: "merged"},
			{HomeLockRange: r("fcntl", "read", 100, -1), Holder: "terminal", State: "running"},
			{HomeLockRange: r("fcntl", "read", 500, 500), Holder: "session", RunID: string(onAccount), MemberName: "Bob", State: "running"},
		},
		Unknown: []protocol.HomeLockRange{r("fcntl", "read", 124, 124), r("flock", "write", 0, -1), r("fcntl", "read", 600, 600)},
	}
	if !slices.Equal(got.Locks, want.Locks) || !slices.Equal(got.Unknown, want.Unknown) {
		t.Fatalf("home.locks = %+v, want %+v", got, want)
	}
}

// Not parallel: it sets beforeHomeLockWait, which every home.locks call runs.
func TestHomeLocksRunsAMembersLookupsOneAtATime(t *testing.T) {
	e := newHomeEnv(t)
	e.seed(t, "db", "db")
	gate, entered, waiting := make(chan struct{}), make(chan struct{}, 2), make(chan struct{}, 2)
	e.runs.mu.Lock()
	e.runs.homeLockGate, e.runs.homeLockEntered = gate, entered
	e.runs.mu.Unlock()
	beforeHomeLockWait = func() { waiting <- struct{}{} }
	t.Cleanup(func() {
		beforeHomeLockWait = func() {}
		close(gate)
	})
	await := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatalf("no %s within 30 s", what)
		}
	}
	done := make(chan error, 2)
	call := func() {
		c := controlClient(t, e.testEnv)
		go func() { done <- c.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: "db"}, nil) }()
	}
	finish := func() {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("home.locks: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("home.locks did not answer within 30 s")
		}
	}
	call()
	await(waiting, "first caller")
	await(entered, "first lookup")
	call()
	await(waiting, "second caller")
	// Let in, the second lookup would start now, beside the first.
	select {
	case <-entered:
		t.Fatal("a member's second lookup ran beside the first")
	case <-time.After(200 * time.Millisecond):
	}
	gate <- struct{}{}
	finish()
	await(entered, "second lookup")
	gate <- struct{}{}
	finish()
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.homeLockAsks) != 2 {
		t.Fatalf("asks = %v; want each caller asking for its own file", e.runs.homeLockAsks)
	}
}

func TestHomeLocksWaitsForRecovery(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes, c.Recovered = homes, make(chan struct{}) })
	wantHomeError(t, controlClient(t, e).Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: "x"}, nil),
		protocol.CodeUnavailable, "the server is still taking up the sessions it ran before it restarted; ask again in a moment")
}

// A host kernel too old to name lock holders is told to the caller with
// the kernel found; any other failure to read the host's locks stays in
// the server log.
func TestHomeLocksNamesAnOldHostKernel(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	e.seed(t, ".claude/history.db", "db")
	for _, tc := range []struct {
		err     error
		code    int
		message string
	}{
		{fmt.Errorf("wrapped: %w", &hostproc.OldKernelError{Release: "5.10.0-test"}), protocol.CodeDenied,
			"home.locks needs a host kernel of Linux 5.14 or newer; this host runs Linux 5.10.0-test"},
		{&hostproc.OldKernelError{}, protocol.CodeDenied,
			"home.locks needs a host kernel of Linux 5.14 or newer; this host's kernel release could not be read"},
		{errors.New("hostproc: open /proc/locks: permission denied"), protocol.CodeInternal,
			"could not read the host's locks; the server log has the cause"},
	} {
		e.runs.mu.Lock()
		e.runs.homeLocksErr = tc.err
		e.runs.mu.Unlock()
		wantHomeError(t, e.client.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: ".claude/history.db"}, nil), tc.code, tc.message)
	}
}

func TestHomeLocksRefusesOutsideHome(t *testing.T) {
	t.Parallel()
	e := newHomeEnv(t)
	_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	bobHome, err := e.srv.cfg.Homes.Path(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bobHome, "bob.txt"), []byte("bob"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.seed(t, ".claude/history.db", "db")
	var got protocol.HomeLocksResult
	if err = e.client.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: ".claude/history.db"}, &got); err != nil || len(got.Locks) != 0 || len(got.Unknown) != 0 {
		t.Fatalf("home.locks = %+v, %v; want no locks", got, err)
	}

	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err = os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(e.home, "file-link")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Dir(outside), filepath.Join(e.home, "dir-link")); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(filepath.Join(e.home, ".claude/history.db"), filepath.Join(e.home, "hard.db")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/etc/passwd", "../" + string(bob.ID) + "/bob.txt", "file-link", "dir-link/secret.txt", "hard.db", ".claude", ""} {
		var pe *protocol.Error
		if err = e.client.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: bad}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
			t.Errorf("home.locks %q = %v, want CodeDenied", bad, err)
		}
	}
	wantHomeError(t, e.client.Call(protocol.MethodHomeLocks, map[string]any{"member_id": bob.ID, "path": "bob.txt"}, nil),
		protocol.CodeNotFound, "bob.txt was not found")
	e.runs.mu.Lock()
	asks := slices.Clone(e.runs.homeLockAsks)
	e.runs.mu.Unlock()
	if want := []string{string(e.member.ID) + ":history.db"}; !slices.Equal(asks, want) {
		t.Fatalf("the scheduler was asked about %q, want only %q", asks, want)
	}
}
