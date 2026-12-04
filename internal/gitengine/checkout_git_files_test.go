package gitengine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// gitFilesCheckout seeds a workspace and a run checkout and returns the engine
// and the checkout path.
func gitFilesCheckout(t *testing.T, ws domain.WorkspaceID, run domain.RunID) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, ws)
	checkout, _, err := e.CreateRunCheckout(t.Context(), ws, run, "main", "capture", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout
}

// exerciseCheckoutGit runs the paths that read or write a checkout's own Git
// metadata: the file listing, the evidence capture (snapshot), the commit and
// the branch fetch.
func exerciseCheckoutGit(t *testing.T, e *Engine, ws domain.WorkspaceID, run domain.RunID) map[string]error {
	t.Helper()
	_, list := e.FilesTree(t.Context(), ws, run, "", "")
	_, capture := e.CaptureEvidence(t.Context(), run, "packet-"+string(run))
	_, commit := e.CommitAll(t.Context(), run, "server commit", domain.GitIdentity{}, nil)
	_, fetch := e.FetchRunBranch(t.Context(), ws, "main", run, "refs/heads/fetched")
	return map[string]error{"listing": list, "capture": capture, "commit": commit, "fetch": fetch}
}

func TestNormalCheckoutIsListedCapturedAndCommitted(t *testing.T) {
	e, _ := gitFilesCheckout(t, "ws-normal-git", "run-normal-git")
	for path, err := range exerciseCheckoutGit(t, e, "ws-normal-git", "run-normal-git") {
		if err != nil {
			t.Errorf("%s of a normal checkout: %v", path, err)
		}
	}
}

// TestCheckoutGitFilesRefuseALinkOutOfTheCheckout replaces .git, .git/index or
// .git/objects with a symlink to a valid copy outside the checkout. Every path
// must refuse it rather than follow it.
func TestCheckoutGitFilesRefuseALinkOutOfTheCheckout(t *testing.T) {
	cases := []string{".git", ".git/index", ".git/objects"}
	for i, entry := range cases {
		t.Run("symlinked "+entry, func(t *testing.T) {
			ws := domain.WorkspaceID("ws-link" + string(rune('a'+i)))
			run := domain.RunID("run-link" + string(rune('a'+i)))
			e, checkout := gitFilesCheckout(t, ws, run)
			inside := filepath.Join(checkout, entry)
			outside := filepath.Join(t.TempDir(), "target")
			copyPath(t, inside, outside)
			if entry == ".git" {
				writeGitFile(t, filepath.Join(outside, "info", "attributes"), "")
			}
			if err := os.RemoveAll(inside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, inside); err != nil {
				t.Fatal(err)
			}
			for path, err := range exerciseCheckoutGit(t, e, ws, run) {
				if err == nil {
					t.Errorf("%s followed symlinked %s", path, entry)
				}
			}
			if entry == ".git" {
				if _, err := os.Stat(filepath.Join(outside, "info", "attributes")); err != nil {
					t.Errorf("file under the symlinked .git target was removed: %v", err)
				}
			}
		})
	}
}

func TestCheckoutGitFilesRefuseAnAlternatesFile(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-alternates", "run-alternates")
	outside := filepath.Join(t.TempDir(), "objects")
	copyPath(t, filepath.Join(checkout, ".git", "objects"), outside)
	writeGitFile(t, filepath.Join(checkout, ".git", "objects", "info", "alternates"), outside+"\n")
	for path, err := range exerciseCheckoutGit(t, e, "ws-alternates", "run-alternates") {
		if err == nil {
			t.Errorf("%s accepted a checkout with an alternates file", path)
		}
	}
}

func writeGitFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// copyPath copies a file or directory tree to dst.
func copyPath(t *testing.T, src, dst string) {
	t.Helper()
	info, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir() {
		if copyErr := os.CopyFS(dst, os.DirFS(src)); copyErr != nil {
			t.Fatal(copyErr)
		}
		return
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
