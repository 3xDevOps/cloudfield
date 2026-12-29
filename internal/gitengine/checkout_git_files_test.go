package gitengine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
// files: the file listing, the single-file diff, the evidence capture
// (snapshot), the commit and the branch fetch.
func exerciseCheckoutGit(t *testing.T, e *Engine, ws domain.WorkspaceID, run domain.RunID) map[string]error {
	t.Helper()
	_, list := e.FilesTree(t.Context(), ws, run, "", "")
	_, diff := e.FileDiff(t.Context(), run, "file.txt")
	_, capture := e.CaptureEvidence(t.Context(), run, "packet-"+string(run))
	_, commit := e.CommitAll(t.Context(), run, "server commit", domain.GitIdentity{}, nil)
	_, fetch := e.FetchRunBranch(t.Context(), ws, "main", run, "refs/heads/fetched")
	return map[string]error{"listing": list, "diff": diff, "capture": capture, "commit": commit, "fetch": fetch}
}

func TestNormalCheckoutIsListedCapturedAndCommitted(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-normal-git", "run-normal-git")
	if _, err := os.Lstat(filepath.Join(checkout, ".git", "commondir")); !os.IsNotExist(err) {
		t.Fatalf("a new checkout has .git/commondir: %v", err)
	}
	writeGitFile(t, filepath.Join(checkout, "file.txt"), "changed\n")
	for path, err := range exerciseCheckoutGit(t, e, "ws-normal-git", "run-normal-git") {
		if err != nil {
			t.Errorf("%s of a normal checkout: %v", path, err)
		}
	}
	show := exec.Command("git", "-C", checkout, "show", "HEAD:file.txt")
	show.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := show.CombinedOutput(); err != nil || string(out) != "changed\n" {
		t.Errorf("committed file.txt = %q, %v; want the changed contents", out, err)
	}
}

func TestCheckoutGitReadsNoUserAttributeOrIgnoreFile(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-user-files", "run-user-files")
	user := t.TempDir()
	for _, config := range []string{filepath.Join(user, ".config"), filepath.Join(user, "xdg")} {
		writeGitFile(t, filepath.Join(config, "git", "ignore"), "*\n")
		writeGitFile(t, filepath.Join(config, "git", "attributes"), "* -diff text\n")
	}
	t.Setenv("TMPDIR", user)
	t.Setenv("HOME", user)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(user, "xdg"))
	writeGitFile(t, filepath.Join(checkout, "file.txt"), "changed\r\n")
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")

	diff, err := e.FileDiff(t.Context(), "run-user-files", "file.txt")
	if err != nil {
		t.Fatalf("FileDiff: %v", err)
	}
	if !strings.Contains(diff.Text, "+changed\r\n") {
		t.Errorf("diff of file.txt = %q, want the changed line with its CRLF", diff.Text)
	}
	if _, err = e.CommitAll(t.Context(), "run-user-files", "server commit", domain.GitIdentity{}, nil); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	for path, want := range map[string]string{"file.txt": "changed\r\n", "new.txt": "new\n"} {
		show := exec.Command("git", "-C", checkout, "cat-file", "blob", "HEAD:"+path)
		show.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		if out, showErr := show.CombinedOutput(); showErr != nil || string(out) != want {
			t.Errorf("committed %s = %q, %v; want %q", path, out, showErr, want)
		}
	}
}

// snapshotRange records two snapshots of a changed file.txt and returns their
// trees.
func snapshotRange(t *testing.T, e *Engine, run domain.RunID, checkout string) (from, to string) {
	t.Helper()
	for i, body := range []string{"one\n", "one\ntwo\n"} {
		writeGitFile(t, filepath.Join(checkout, "file.txt"), body)
		tree, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			from = tree
		} else {
			to = tree
		}
	}
	return from, to
}

func TestHistoricalRangeReadsOnlyInsideTheCheckout(t *testing.T) {
	t.Run("a normal range renders", func(t *testing.T) {
		e, checkout := gitFilesCheckout(t, "ws-range-normal", "run-range-normal")
		from, to := snapshotRange(t, e, "run-range-normal", checkout)
		patch, err := e.RunPatch(t.Context(), "run-range-normal", PatchRequest{From: from, To: to})
		if err != nil || !strings.Contains(patch.Text, "+two") {
			t.Fatalf("range = %q, %v; want the second edit", patch.Text, err)
		}
	})
	t.Run("a linked .git/objects is refused", func(t *testing.T) {
		e, checkout := gitFilesCheckout(t, "ws-range-link", "run-range-link")
		from, to := snapshotRange(t, e, "run-range-link", checkout)
		inside := filepath.Join(checkout, ".git", "objects")
		outside := filepath.Join(t.TempDir(), "objects")
		copyPath(t, inside, outside)
		if err := os.RemoveAll(inside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, inside); err != nil {
			t.Fatal(err)
		}
		if _, err := e.RunPatch(t.Context(), "run-range-link", PatchRequest{From: from, To: to}); err == nil {
			t.Fatal("range followed a linked .git/objects")
		}
	})
	t.Run("a detached store renders", func(t *testing.T) {
		e, checkout := gitFilesCheckout(t, "ws-range-detached", "run-range-detached")
		from, to := snapshotRange(t, e, "run-range-detached", checkout)
		if err := e.RemoveRunCheckout(t.Context(), "run-range-detached"); err != nil {
			t.Fatal(err)
		}
		patch, err := e.RunPatch(t.Context(), "run-range-detached", PatchRequest{From: from, To: to})
		if err != nil || !strings.Contains(patch.Text, "+two") {
			t.Fatalf("range = %q, %v; want the second edit", patch.Text, err)
		}
	})
}

// objectFolder returns the first two-hex object folder in a checkout.
func objectFolder(t *testing.T, checkout string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(checkout, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if len(entry.Name()) == 2 {
			return ".git/objects/" + entry.Name()
		}
	}
	t.Fatal("checkout has no loose object folder")
	return ""
}

// TestCheckoutGitFilesRefuseALinkOutOfTheCheckout replaces a part of .git with
// a symlink to a valid copy outside the checkout. Every path must refuse it
// rather than follow it, and the commit must not remove a file through it.
func TestCheckoutGitFilesRefuseALinkOutOfTheCheckout(t *testing.T) {
	cases := []string{".git", ".git/index", ".git/info", ".git/objects", ".git/objects/info", ".git/objects/pack", "object folder"}
	for i, name := range cases {
		t.Run("symlinked "+name, func(t *testing.T) {
			ws := domain.WorkspaceID("ws-link" + string(rune('a'+i)))
			run := domain.RunID("run-link" + string(rune('a'+i)))
			e, checkout := gitFilesCheckout(t, ws, run)
			entry := name
			if name == "object folder" {
				entry = objectFolder(t, checkout)
			}
			inside := filepath.Join(checkout, entry)
			outside := filepath.Join(t.TempDir(), "target")
			copyPath(t, inside, outside)
			attributes := map[string]string{".git": "info/attributes", ".git/info": "attributes"}[entry]
			if attributes != "" {
				writeGitFile(t, filepath.Join(outside, attributes), "")
			}
			if err := os.RemoveAll(inside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, inside); err != nil {
				t.Fatal(err)
			}
			for path, err := range exerciseCheckoutGit(t, e, ws, run) {
				if err == nil {
					t.Errorf("%s followed symlinked %s", path, name)
				} else if strings.Contains(err.Error(), "alternates") {
					t.Errorf("%s names the alternates file for symlinked %s: %v", path, name, err)
				}
			}
			if attributes != "" {
				if _, err := os.Stat(filepath.Join(outside, attributes)); err != nil {
					t.Errorf("file under the symlinked %s target was removed: %v", name, err)
				}
			}
		})
	}
}

func TestCheckoutGitFilesRefuseAnotherRepository(t *testing.T) {
	cases := map[string]string{
		"an alternates file": "objects/info/alternates",
		"a commondir file":   "commondir",
	}
	for name, file := range cases {
		t.Run(name, func(t *testing.T) {
			ws := domain.WorkspaceID("ws-" + strings.ReplaceAll(filepath.Base(file), ".", "-"))
			run := domain.RunID("run-" + strings.ReplaceAll(filepath.Base(file), ".", "-"))
			e, checkout := gitFilesCheckout(t, ws, run)
			outside := filepath.Join(t.TempDir(), "git")
			copyPath(t, filepath.Join(checkout, ".git"), outside)
			target := outside
			if file == "objects/info/alternates" {
				target = filepath.Join(outside, "objects")
			}
			writeGitFile(t, filepath.Join(checkout, ".git", file), target+"\n")
			for path, err := range exerciseCheckoutGit(t, e, ws, run) {
				if err == nil {
					t.Errorf("%s accepted a checkout with %s", path, name)
				} else if !strings.Contains(err.Error(), ".git/"+file) {
					t.Errorf("%s error does not name .git/%s: %v", path, file, err)
				}
			}
		})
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

func TestAnOversizedIndexIsRefusedWithoutBeingRead(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-big-index", "run-big-index")
	index := filepath.Join(checkout, ".git", "index")
	if err := os.Truncate(index, 64<<30); err != nil {
		t.Fatal(err)
	}
	_, list := e.FilesTree(t.Context(), "ws-big-index", "run-big-index", "", "")
	_, diff := e.FileDiff(t.Context(), "run-big-index", "file.txt")
	_, capture := e.CaptureEvidence(t.Context(), "run-big-index", "packet-big-index")
	for path, err := range map[string]error{"listing": list, "diff": diff, "capture": capture} {
		if !errors.Is(err, ErrSnapshotStorageLimit) {
			t.Errorf("%s of a checkout with an oversized index = %v, want ErrSnapshotStorageLimit", path, err)
		}
	}
}

// TestRemovingACheckoutWithARefusedGitShape removes checkouts whose .git the
// server refuses to read, or whose snapshot store recorded nothing. The
// removal goes on and takes the store with it. A checkout whose .git is only
// too large to copy keeps its recorded history.
func TestRemovingACheckoutWithARefusedGitShape(t *testing.T) {
	cases := []struct {
		name        string
		listingOnly bool
		keepsStore  bool
		plant       func(t *testing.T, checkout string)
	}{
		{name: "a commondir file", plant: func(t *testing.T, checkout string) {
			writeGitFile(t, filepath.Join(checkout, ".git", "commondir"), "../other\n")
		}},
		{name: "a linked .git/info", plant: func(t *testing.T, checkout string) {
			linkOut(t, filepath.Join(checkout, ".git", "info"))
		}},
		{name: "a linked .git/objects/pack", plant: func(t *testing.T, checkout string) {
			linkOut(t, filepath.Join(checkout, ".git", "objects", "pack"))
		}},
		{name: "a linked .git/objects", plant: func(t *testing.T, checkout string) {
			linkOut(t, filepath.Join(checkout, ".git", "objects"))
		}},
		{name: ".git as a file", plant: func(t *testing.T, checkout string) {
			if err := os.RemoveAll(filepath.Join(checkout, ".git")); err != nil {
				t.Fatal(err)
			}
			writeGitFile(t, filepath.Join(checkout, ".git"), "gitdir: ../elsewhere\n")
		}},
		{name: "an oversized index", keepsStore: true, plant: func(t *testing.T, checkout string) {
			if err := os.Truncate(filepath.Join(checkout, ".git", "index"), 64<<30); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a listing-only store", listingOnly: true, plant: func(*testing.T, string) {}},
		{name: "a listing-only store and a linked .git/info", listingOnly: true, plant: func(t *testing.T, checkout string) {
			linkOut(t, filepath.Join(checkout, ".git", "info"))
		}},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws := domain.WorkspaceID("ws-remove" + string(rune('a'+i)))
			run := domain.RunID("run-remove" + string(rune('a'+i)))
			e, checkout := gitFilesCheckout(t, ws, run)
			var from, to string
			if c.listingOnly {
				if _, err := e.FilesTree(t.Context(), ws, run, "", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				from, to = snapshotRange(t, e, run, checkout)
			}
			store, err := e.snapshotStorePath(run)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(store, "HEAD")); err != nil {
				t.Fatalf("no snapshot store before removal: %v", err)
			}
			c.plant(t, checkout)
			if err = e.RemoveRunCheckout(t.Context(), run); err != nil {
				t.Fatalf("remove checkout: %v", err)
			}
			if _, err = os.Lstat(checkout); !os.IsNotExist(err) {
				t.Fatalf("checkout still present: %v", err)
			}
			if _, err = os.Lstat(store); c.keepsStore == os.IsNotExist(err) {
				t.Fatalf("snapshot store after removal: %v; want kept %v", err, c.keepsStore)
			}
			if c.keepsStore {
				patch, patchErr := e.RunPatch(t.Context(), run, PatchRequest{From: from, To: to})
				if patchErr != nil || !strings.Contains(patch.Text, "+two") {
					t.Fatalf("range after removal = %q, %v; want the second edit", patch.Text, patchErr)
				}
			}
		})
	}
}

// linkOut replaces dir with a symlink to a copy of it outside the checkout.
func linkOut(t *testing.T, dir string) {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "copy")
	copyPath(t, dir, outside)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
}

func TestASplitIndexCheckoutIsListed(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-split-index", "run-split-index")
	writeGitFile(t, filepath.Join(checkout, "added.txt"), "added\n")
	for _, args := range [][]string{{"update-index", "--split-index"}, {"-c", "splitIndex.maxPercentChange=100", "add", "added.txt"}} {
		git := exec.Command("git", append([]string{"-C", checkout}, args...)...)
		git.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if shared, _ := filepath.Glob(filepath.Join(checkout, ".git", "sharedindex.*")); len(shared) == 0 {
		t.Fatalf("shared index files = %v, want one or more", shared)
	}
	entries, err := e.FilesTree(t.Context(), "ws-split-index", "run-split-index", "", "")
	if err != nil {
		t.Fatalf("listing a split-index checkout: %v", err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	if !slices.Contains(names, "file.txt") || !slices.Contains(names, "added.txt") {
		t.Fatalf("listing = %v, want file.txt and added.txt", names)
	}
	writeGitFile(t, filepath.Join(checkout, "file.txt"), "changed\n")
	if _, err = e.FileDiff(t.Context(), "run-split-index", "file.txt"); err != nil {
		t.Errorf("diff of a split-index checkout: %v", err)
	}
	if _, err = e.CaptureEvidence(t.Context(), "run-split-index", "packet-split-index"); err != nil {
		t.Errorf("capture of a split-index checkout: %v", err)
	}
}
