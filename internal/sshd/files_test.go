package sshd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"golang.org/x/crypto/ssh"
)

type fakeFiles struct {
	treeErr  error
	read     gitengine.FileRead
	readErr  error
	writeErr error
	diffErr  error
}

func (f *fakeFiles) FilesTree(context.Context, domain.WorkspaceID, domain.RunID, string, string) ([]gitengine.TreeEntry, error) {
	return nil, f.treeErr
}

func (f *fakeFiles) FilesRead(context.Context, domain.WorkspaceID, domain.RunID, string, string, int) (gitengine.FileRead, error) {
	return f.read, f.readErr
}

func (f *fakeFiles) FilesWrite(context.Context, domain.WorkspaceID, domain.RunID, string, string, []byte, string, domain.GitIdentity, []byte) (gitengine.FileRead, error) {
	return gitengine.FileRead{}, f.writeErr
}

func (f *fakeFiles) FilesRename(context.Context, domain.WorkspaceID, domain.RunID, string, string) error {
	return f.writeErr
}

func (f *fakeFiles) FilesRemove(context.Context, domain.WorkspaceID, domain.RunID, string) error {
	return f.writeErr
}

func (f *fakeFiles) FilesFind(context.Context, domain.WorkspaceID, domain.RunID, string) ([]string, bool, error) {
	return nil, false, f.treeErr
}

func (f *fakeFiles) FilesSearch(context.Context, domain.WorkspaceID, domain.RunID, string, gitengine.SearchQuery) ([]gitengine.SearchMatch, bool, error) {
	return nil, false, f.treeErr
}

func (f *fakeFiles) FileDiff(context.Context, domain.RunID, string) (gitengine.Patch, error) {
	return gitengine.Patch{}, f.diffErr
}

func TestFilesReadRejectsUnsafePathAsInvalidParams(t *testing.T) {
	t.Parallel()
	reader := &fakeFiles{}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	c := controlClient(t, e)
	for _, path := range []string{"../x", ".git/config"} {
		err := c.Call(protocol.MethodFilesRead, protocol.FilesReadParams{
			WorkspaceID: string(e.ws.ID),
			Path:        path,
		}, nil)
		pe := wireErrOf(t, err)
		if pe.Code != protocol.CodeInvalidParams {
			t.Errorf("files.read %q code = %d, want %d", path, pe.Code, protocol.CodeInvalidParams)
		}
		if strings.Contains(pe.Message, "/") && strings.Contains(pe.Message, "data") {
			t.Errorf("files.read %q leaked a host path: %q", path, pe.Message)
		}
	}
}

func TestFilesReadDoesNotEchoServicePath(t *testing.T) {
	t.Parallel()
	reader := &fakeFiles{readErr: errors.New("open /var/lib/cloudfield/checkouts/run: permission denied")}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	c := controlClient(t, e)
	err := c.Call(protocol.MethodFilesRead, protocol.FilesReadParams{
		WorkspaceID: string(e.ws.ID),
		Path:        "file.txt",
	}, nil)
	pe := wireErrOf(t, err)
	if pe.Code != protocol.CodeUnavailable {
		t.Fatalf("files.read service failure code = %d, want %d", pe.Code, protocol.CodeUnavailable)
	}
	if strings.Contains(pe.Message, "/var/lib/cloudfield") {
		t.Fatalf("files.read leaked host path: %q", pe.Message)
	}
}

func TestFilesReadFailureInSession(t *testing.T) {
	reader := &fakeFiles{readErr: errors.New("open /var/lib/cloudfield/checkouts/run: permission denied")}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	c := controlClient(t, e)
	params := protocol.FilesReadParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Path: "file.txt"}
	for _, method := range []string{protocol.MethodFilesRead, protocol.MethodFilesDownload} {
		pe := wireErrOf(t, c.Call(method, params, nil))
		if pe.Code != protocol.CodeUnavailable || pe.Message != method+": file could not be read. Try again; if it keeps failing, check the session is running." {
			t.Errorf("%s service failure = %+v", method, pe)
		}
	}
}

func TestFilesDownloadTooLarge(t *testing.T) {
	reader := &fakeFiles{read: gitengine.FileRead{Truncated: true, Size: gitengine.MaxFileBytes + 1}}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	c := controlClient(t, e)
	for run, hint := range map[string]string{
		string(e.run.ID): "For a live session, use cloudfield ssh <session-id> cat <path>.",
		"":               "Read the file from the base branch in your Git clone.",
	} {
		params := protocol.FilesReadParams{WorkspaceID: string(e.ws.ID), RunID: run, Path: "large.bin"}
		pe := wireErrOf(t, c.Call(protocol.MethodFilesDownload, params, nil))
		if pe.Code != protocol.CodeInvalidParams || pe.Message != "files.download: large.bin is 67108865 bytes, over the 64 MiB limit. "+hint {
			t.Errorf("download for run %q = %+v", run, pe)
		}
	}
}

func TestFileDiffStagingLimitDoesNotClaimCheckoutRemoved(t *testing.T) {
	reader := &fakeFiles{diffErr: errors.Join(gitengine.ErrSnapshotStorageLimit, errors.New("private /host/checkout"))}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	err := controlClient(t, e).Call(protocol.MethodFilesDiff, protocol.FilesDiffParams{
		RunID: string(e.run.ID), Path: "file.txt",
	}, nil)
	pe := wireErrOf(t, err)
	if pe.Code != protocol.CodeUnavailable || pe.Message != "files.diff: current diff input exceeds 128 MiB or available disk headroom" {
		t.Fatalf("diff staging refusal = %+v", pe)
	}
}
func TestFilesWriteRequiresRunOrWorkspaceWritePermission(t *testing.T) {
	t.Parallel()
	reader := &fakeFiles{}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	viewerSigner, _ := addMember(t, e, "Viewer", domain.RoleViewer, false)
	viewer := controlAs(t, e, viewerSigner)
	for _, target := range []protocol.FilesWriteParams{
		{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Path: "file.txt", Content: "edit"},
		{WorkspaceID: string(e.ws.ID), Path: "file.txt", Content: "edit"},
	} {
		if pe := wireErrOf(t, viewer.Call(protocol.MethodFilesWrite, target, nil)); pe.Code != protocol.CodeDenied {
			t.Errorf("viewer files.write target %#v code = %d, want %d", target.RunID, pe.Code, protocol.CodeDenied)
		}
	}
}

func TestFileChangesRefuseWhoCannotSteerTheSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
	viewer, _ := addMember(t, e, "Viewer", domain.RoleViewer, false)
	collaborator, _ := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
		t.Fatal(err)
	}
	ws, run := string(e.ws.ID), string(e.run.ID)
	calls := map[string]any{
		protocol.MethodFilesWrite:  protocol.FilesWriteParams{WorkspaceID: ws, RunID: run, Path: "file.txt", Content: "edit"},
		protocol.MethodFilesUpload: protocol.FilesUploadParams{WorkspaceID: ws, RunID: run, Path: "file.txt", Content: []byte{0}, Overwrite: true},
		protocol.MethodFilesRename: protocol.FilesRenameParams{WorkspaceID: ws, RunID: run, From: "file.txt", To: "moved.txt"},
		protocol.MethodFilesRemove: protocol.FilesRemoveParams{WorkspaceID: ws, RunID: run, Path: "file.txt"},
	}
	for who, signer := range map[string]ssh.Signer{"viewer": viewer, "collaborator": collaborator} {
		c := controlAs(t, e, signer)
		for method, params := range calls {
			pe := wireErrOf(t, c.Call(method, params, nil))
			if pe.Code != protocol.CodeDenied || who == "collaborator" && !strings.Contains(pe.Message, "session is protected") {
				t.Errorf("%s %s on a protected session = %+v, want denied", who, method, pe)
			}
		}
	}
}

func TestFilesUploadConflictDuringReplace(t *testing.T) {
	reader := &fakeFiles{writeErr: gitengine.ErrRevisionConflict}
	e := newTestEnv(t, func(c *Config) { c.Services.Files = reader })
	upload := protocol.FilesUploadParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Path: "notes.txt", Overwrite: true}
	pe := wireErrOf(t, controlClient(t, e).Call(protocol.MethodFilesUpload, upload, nil))
	if pe.Code != protocol.CodeConflict || pe.Message != "files.upload: file changed during upload. Check the file and try again." {
		t.Fatalf("replace conflict = %+v", pe)
	}
}

func TestFileOperationsInARunCheckout(t *testing.T) {
	t.Parallel()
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

	c := controlClient(t, e)
	payload := []byte{0x89, 'P', 'N', 'G', 0, 0xff, 0xfe, '\n'}
	upload := protocol.FilesUploadParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Path: "assets/logo.png", Content: payload}
	if err = c.Call(protocol.MethodFilesUpload, upload, nil); err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(filepath.Join(checkout, "assets", "logo.png")); readErr != nil || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded file = %q (%v), want %q", got, readErr, payload)
	}

	var download protocol.FilesDownloadResult
	read := protocol.FilesReadParams{WorkspaceID: upload.WorkspaceID, RunID: upload.RunID, Path: upload.Path}
	if err = c.Call(protocol.MethodFilesDownload, read, &download); err != nil || !bytes.Equal(download.Content, payload) || download.Size != int64(len(payload)) {
		t.Fatalf("download = %q (%d bytes), %v; want %q", download.Content, download.Size, err, payload)
	}

	if pe := wireErrOf(t, c.Call(protocol.MethodFilesUpload, upload, nil)); pe.Code != protocol.CodeConflict || pe.Message != "files.upload: file already exists. Choose another name or set overwrite to true to replace it." {
		t.Errorf("upload over an existing file = %+v, want conflict", pe)
	}
	replaced := []byte{0, 1, 2, 0xff, 'n', 'e', 'w'}
	upload.Content, upload.Overwrite = replaced, true
	if err = c.Call(protocol.MethodFilesUpload, upload, nil); err != nil {
		t.Fatalf("upload replacing a binary file: %v", err)
	}
	if err = c.Call(protocol.MethodFilesDownload, read, &download); err != nil || !bytes.Equal(download.Content, replaced) {
		t.Fatalf("download after the replace = %q, %v; want %q", download.Content, err, replaced)
	}
	rename := protocol.FilesRenameParams{WorkspaceID: upload.WorkspaceID, RunID: upload.RunID, From: "assets", To: "img"}
	if err = c.Call(protocol.MethodFilesRename, rename, nil); err != nil {
		t.Fatalf("rename a folder: %v", err)
	}
	if got, readErr := os.ReadFile(filepath.Join(checkout, "img", "logo.png")); readErr != nil || !bytes.Equal(got, replaced) {
		t.Fatalf("renamed file = %q (%v), want %q", got, readErr, replaced)
	}
	rename.From, rename.To = "img/logo.png", "img"
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesRename, rename, nil)); pe.Code != protocol.CodeConflict || pe.Message != "files.rename: the destination already exists" {
		t.Errorf("rename onto an existing path = %+v, want conflict", pe)
	}
	long := strings.Repeat("n", 300)
	rename.To = long
	renamed := wireErrOf(t, c.Call(protocol.MethodFilesRename, rename, nil))
	written := wireErrOf(t, c.Call(protocol.MethodFilesWrite, protocol.FilesWriteParams{WorkspaceID: upload.WorkspaceID, RunID: upload.RunID, Path: long, Content: "x"}, nil))
	for method, pe := range map[string]*protocol.Error{protocol.MethodFilesRename: renamed, protocol.MethodFilesWrite: written} {
		if pe.Code != protocol.CodeInvalidParams || !strings.Contains(pe.Message, "file name too long") || strings.Contains(pe.Message, checkout) {
			t.Errorf("%s to a 300-character name = %+v, want invalid params naming the cause", method, pe)
		}
	}
	remove := protocol.FilesRemoveParams{WorkspaceID: upload.WorkspaceID, RunID: upload.RunID, Path: "img"}
	if err = c.Call(protocol.MethodFilesRemove, remove, nil); err != nil {
		t.Fatalf("remove a folder: %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(checkout, "img")); !os.IsNotExist(statErr) {
		t.Fatalf("removed folder: %v", statErr)
	}
	for _, method := range []string{protocol.MethodFilesRead, protocol.MethodFilesDownload} {
		if pe := wireErrOf(t, c.Call(method, read, nil)); pe.Code != protocol.CodeNotFound || pe.Message != method+": file not found. Check the path and try again." {
			t.Errorf("missing file = %+v, want file not found", pe)
		}
	}
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesRemove, remove, nil)); pe.Code != protocol.CodeNotFound || pe.Message != "files.remove: the file or folder does not exist" {
		t.Errorf("remove a missing path = %+v, want not found", pe)
	}
	upload.Overwrite = false
	base := upload
	base.RunID, base.Path = "", "base.bin"
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesUpload, base, nil)); pe.Code != protocol.CodeInvalidParams || pe.Message != "run_id is required" {
		t.Errorf("upload without a session = %+v, want run_id is required", pe)
	}
	text := protocol.FilesWriteParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Path: "nul.txt", Content: "a\x00b"}
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesWrite, text, nil)); pe.Code != protocol.CodeInvalidParams {
		t.Errorf("files.write with a NUL byte = %+v, want invalid params", pe)
	}
	if err = os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesRead, read, nil)); pe.Code != protocol.CodeUnavailable || !strings.Contains(pe.Message, "checkout was removed") {
		t.Errorf("read after removal = %+v, want checkout was removed", pe)
	}
	rename.From, rename.To = "a.txt", "b.txt"
	if pe := wireErrOf(t, c.Call(protocol.MethodFilesRename, rename, nil)); pe.Code != protocol.CodeUnavailable || pe.Message != "files.rename: this session's checkout was removed; pull the branch to edit its files" {
		t.Errorf("rename in a removed checkout = %+v, want checkout was removed", pe)
	}
}

// vmFiles is a Files service whose run checkouts live in VMs.
type vmFiles struct{ fakeFiles }

func (*vmFiles) IsVMCheckout(domain.RunID) bool { return true }

func TestFileChangesToAVMCheckoutHoldItsSessionAwake(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &vmFiles{} })
	ws, run := string(e.ws.ID), string(e.run.ID)
	c := controlClient(t, e)
	for method, params := range map[string]any{
		protocol.MethodFilesWrite:  protocol.FilesWriteParams{WorkspaceID: ws, RunID: run, Path: "file.txt", Content: "edit"},
		protocol.MethodFilesRename: protocol.FilesRenameParams{WorkspaceID: ws, RunID: run, From: "file.txt", To: "moved.txt"},
		protocol.MethodFilesRemove: protocol.FilesRemoveParams{WorkspaceID: ws, RunID: run, Path: "moved.txt"},
	} {
		if err := c.Call(method, params, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.held) != 3 || e.runs.held[0] != e.run.ID || e.runs.held[1] != e.run.ID || e.runs.held[2] != e.run.ID {
		t.Fatalf("held awake %v, want the changed run three times", e.runs.held)
	}
}

// A change through Files to a session's checkout on the host is a use of
// the session, as one in a VM is.
func TestFileChangesToAContainerCheckoutAreUse(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
	ws, run := string(e.ws.ID), string(e.run.ID)
	c := controlClient(t, e)
	for method, params := range map[string]any{
		protocol.MethodFilesWrite:  protocol.FilesWriteParams{WorkspaceID: ws, RunID: run, Path: "file.txt", Content: "edit"},
		protocol.MethodFilesRename: protocol.FilesRenameParams{WorkspaceID: ws, RunID: run, From: "file.txt", To: "moved.txt"},
		protocol.MethodFilesRemove: protocol.FilesRemoveParams{WorkspaceID: ws, RunID: run, Path: "moved.txt"},
	} {
		if err := c.Call(method, params, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	if used := e.runs.uses(); !slices.Equal(used, []domain.RunID{e.run.ID, e.run.ID, e.run.ID}) {
		t.Fatalf("used %v, want the changed run three times", used)
	}
}

func TestFindAndSearchAnswerWhomFilesTreeAnswers(t *testing.T) {
	t.Parallel()
	e := newAccessEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
	ws := string(e.wsA.ID)
	owner, outsider := controlAs(t, e.testEnv, e.aKey), controlAs(t, e.testEnv, e.uKey)
	for method, params := range map[string]any{
		protocol.MethodFilesTree:   protocol.FilesTreeParams{WorkspaceID: ws},
		protocol.MethodFilesFind:   protocol.FilesFindParams{WorkspaceID: ws},
		protocol.MethodFilesSearch: protocol.FilesSearchParams{WorkspaceID: ws, Query: "-x"},
	} {
		if err := owner.Call(method, params, nil); err != nil {
			t.Errorf("%s by the workspace owner = %v", method, err)
		}
		wantMissing(t, outsider.Call(method, params, nil), method+" by a member without access")
	}
	for _, query := range []string{"", strings.Repeat("q", 1001), "a\nb", "a\x00b"} {
		pe := wireErrOf(t, owner.Call(protocol.MethodFilesSearch, protocol.FilesSearchParams{WorkspaceID: ws, Query: query}, nil))
		if pe.Code != protocol.CodeInvalidParams || !strings.HasPrefix(pe.Message, "invalid search query: ") {
			t.Errorf("files.search for %q = %+v, want invalid params", query, pe)
		}
	}
}

func TestTreeFindAndSearchErrors(t *testing.T) {
	t.Parallel()
	removed := ": this session's checkout was removed; pull the branch to see its files"
	for _, tc := range []struct {
		err  error
		run  bool
		want string
	}{
		{errors.New("gitengine: git ls-files: exit status 128: fatal: index file corrupt"), true, ": gitengine: git ls-files: exit status 128: fatal: index file corrupt"},
		{fmt.Errorf("%w: run", gitengine.ErrCheckoutNotFound), true, removed},
		{errors.New("gitengine: git ls-tree: exit status 128: fatal: not a tree object"), false, ": gitengine: git ls-tree: exit status 128: fatal: not a tree object"},
		{fmt.Errorf("%w: ws", gitengine.ErrRepoNotFound), false, ": workspace has no repository yet"},
	} {
		e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{treeErr: tc.err} })
		c := controlClient(t, e)
		ws, run := string(e.ws.ID), ""
		if tc.run {
			run = string(e.run.ID)
		}
		for method, params := range map[string]any{
			protocol.MethodFilesFind:   protocol.FilesFindParams{WorkspaceID: ws, RunID: run},
			protocol.MethodFilesSearch: protocol.FilesSearchParams{WorkspaceID: ws, RunID: run, Query: "x"},
		} {
			if pe := wireErrOf(t, c.Call(method, params, nil)); pe.Code != protocol.CodeUnavailable || pe.Message != method+tc.want {
				t.Errorf("%s failing with %v = %+v, want %q", method, tc.err, pe, method+tc.want)
			}
		}
		want := tc.want
		if tc.run {
			want = removed
		}
		pe := wireErrOf(t, c.Call(protocol.MethodFilesTree, protocol.FilesTreeParams{WorkspaceID: ws, RunID: run}, nil))
		if pe.Code != protocol.CodeUnavailable || pe.Message != protocol.MethodFilesTree+want {
			t.Errorf("files.tree failing with %v = %+v, want %q", tc.err, pe, protocol.MethodFilesTree+want)
		}
	}
}
