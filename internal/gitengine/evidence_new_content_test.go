package gitengine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// bigFile is size bytes that compress well, distinct per seed.
func bigFile(t *testing.T, path string, seed int, size int) {
	t.Helper()
	data := bytes.Repeat([]byte(fmt.Sprintf("%08d", seed)), size/8)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitBigMain commits files of 10 MiB each, totalling at least size
// bytes, on main in a clone of from, and returns the clone.
func commitBigMain(t *testing.T, from string, size int) string {
	t.Helper()
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", from, ".")
	gitOutput(t, src, "config", "user.name", "Main Author")
	gitOutput(t, src, "config", "user.email", "main@example.test")
	for i := range size/(10<<20) + 1 {
		bigFile(t, filepath.Join(src, fmt.Sprintf("research-%d.csv", i)), i, 10<<20)
	}
	gitOutput(t, src, "add", "-A")
	gitOutput(t, src, "commit", "-q", "-m", "research data lands on main")
	return src
}

func newContentSession(t *testing.T, ws domain.WorkspaceID, run domain.RunID, mainBytes int) (*Engine, string, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, ws)
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	if mainBytes > 0 {
		gitOutput(t, commitBigMain(t, repo, mainBytes), "push", "-q", "origin", "main")
	}
	checkout, _, err := e.CreateRunCheckout(t.Context(), ws, run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "config", "user.name", "Agent")
	gitOutput(t, checkout, "config", "user.email", "agent@example.test")
	return e, repo, checkout
}

func TestCaptureEvidenceCountsOnlyNewContent(t *testing.T) {
	t.Run("a session cut from a main over the limit reports", func(t *testing.T) {
		e, _, _ := newContentSession(t, "ws-fresh", "run-fresh", MaxEvidenceInputBytes+1)
		if _, err := e.CaptureEvidence(t.Context(), "run-fresh", "packet-fresh"); err != nil {
			t.Fatalf("capture of an unchanged session = %v", err)
		}
	})

	t.Run("touching every tracked file counts nothing", func(t *testing.T) {
		e, _, checkout := newContentSession(t, "ws-touch", "run-touch", MaxEvidenceInputBytes+1)
		later := time.Now().Add(time.Hour)
		for _, path := range strings.Split(gitOutput(t, checkout, "ls-files"), "\n") {
			if err := os.Chtimes(filepath.Join(checkout, path), later, later); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.CaptureEvidence(t.Context(), "run-touch", "packet-touch"); err != nil {
			t.Fatalf("capture after touching every file = %v", err)
		}
	})

	t.Run("a merge of a newer main over both limits reports", func(t *testing.T) {
		e, repo, checkout := newContentSession(t, "ws-merge", "run-merge", 0)
		if err := os.WriteFile(filepath.Join(checkout, "fix.txt"), []byte("the session's own work\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, checkout, "add", "fix.txt")
		gitOutput(t, checkout, "commit", "-q", "-m", "fix")
		gitOutput(t, commitBigMain(t, repo, MaxSnapshotInputBytes+1), "push", "-q", "origin", "main")
		gitOutput(t, checkout, "fetch", "-q", repo, "main:refs/remotes/up/main")
		gitOutput(t, checkout, "merge", "-q", "--no-edit", "up/main")
		if _, err := e.writeSnapshotTreeLocked(t.Context(), "run-merge", checkout); err != nil {
			t.Fatalf("snapshot after merging main = %v", err)
		}
		if _, err := e.CaptureEvidence(t.Context(), "run-merge", "packet-merge"); err != nil {
			t.Fatalf("capture after merging main = %v", err)
		}
	})

	t.Run("new content over the limit is refused", func(t *testing.T) {
		e, _, checkout := newContentSession(t, "ws-new", "run-new", 0)
		bigFile(t, filepath.Join(checkout, "results.bin"), 1, MaxEvidenceInputBytes+8)
		_, err := e.CaptureEvidence(t.Context(), "run-new", "packet-untracked")
		if !errors.Is(err, ErrEvidenceStorageLimit) {
			t.Fatalf("capture of an untracked new file = %v, want ErrEvidenceStorageLimit", err)
		}
		for _, want := range []string{
			fmt.Sprintf("holds at least %d bytes, counting only files changed since the last snapshot,", MaxEvidenceInputBytes+8),
			fmt.Sprintf("limit of %d bytes", MaxEvidenceInputBytes),
			`"results.bin"`, "The work is not lost",
			"Move these files out of the checkout or delete them",
			"`git push cloudfield main`",
			"`cloudfield workspace mirror configure --workspace ws-new --source <upstream-url> --branch main --auth github`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal %q does not say %q", err, want)
			}
		}
		gitOutput(t, checkout, "add", "results.bin")
		gitOutput(t, checkout, "commit", "-q", "-m", "results")
		if _, err = e.CaptureEvidence(t.Context(), "run-new", "packet-committed"); !errors.Is(err, ErrEvidenceStorageLimit) {
			t.Fatalf("capture of a committed new file = %v, want ErrEvidenceStorageLimit", err)
		}
	})

	// The preflight and the regular-file count pass a file of exactly the
	// limit; the symlink's blob takes the evidence copy over it.
	t.Run("a new file at the limit plus a symlink to it is refused before any ref", func(t *testing.T) {
		e, repo, checkout := newContentSession(t, "ws-symlink", "run-symlink", 0)
		if _, err := e.writeSnapshotTreeLocked(t.Context(), "run-symlink", checkout); err != nil {
			t.Fatal(err)
		}
		store, err := e.snapshotStorePath("run-symlink")
		if err != nil {
			t.Fatal(err)
		}
		bigFile(t, filepath.Join(checkout, "results.bin"), 4, MaxEvidenceInputBytes)
		if err = os.Symlink("results.bin", filepath.Join(checkout, "latest")); err != nil {
			t.Fatal(err)
		}
		refs := func() string {
			return gitOutput(t, store, "--git-dir", store, "for-each-ref", "refs/cloudfield") + "\n" +
				gitOutput(t, repo, "--git-dir", repo, "for-each-ref", "refs/cloudfield")
		}
		before := refs()
		_, err = e.CaptureEvidence(t.Context(), "run-symlink", "packet-symlink")
		if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), fmt.Sprintf("holds %d bytes", MaxEvidenceInputBytes+len("results.bin"))) {
			t.Fatalf("capture of a file at the limit and a symlink to it = %v, want a refusal of %d bytes", err, MaxEvidenceInputBytes+len("results.bin"))
		}
		if after := refs(); after != before {
			t.Fatalf("the refused capture changed refs/cloudfield from\n%s\nto\n%s", before, after)
		}
	})

	t.Run("upstream the workspace repository lacks counts", func(t *testing.T) {
		e, repo, checkout := newContentSession(t, "ws-upstream", "run-upstream", 0)
		upstream := commitBigMain(t, repo, MaxEvidenceInputBytes+1)
		gitOutput(t, checkout, "fetch", "-q", upstream, "main:refs/remotes/up/main")
		gitOutput(t, checkout, "merge", "-q", "--ff-only", "up/main")
		if _, err := e.CaptureEvidence(t.Context(), "run-upstream", "packet-upstream"); !errors.Is(err, ErrEvidenceStorageLimit) {
			t.Fatalf("capture of upstream the workspace lacks = %v, want ErrEvidenceStorageLimit", err)
		}
	})

	t.Run("the checkout's alternates do not exempt content", func(t *testing.T) {
		e, _, checkout := newContentSession(t, "ws-alternates", "run-alternates", 0)
		other := t.TempDir()
		gitOutput(t, other, "init", "-q", "--bare")
		path := filepath.Join(checkout, "results.bin")
		bigFile(t, path, 2, MaxEvidenceInputBytes+8)
		gitOutput(t, other, "hash-object", "-w", path)
		alternates := filepath.Join(checkout, ".git", "objects", "info", "alternates")
		if err := os.WriteFile(alternates, []byte(filepath.Join(other, "objects")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := e.CaptureEvidence(t.Context(), "run-alternates", "packet-alternates"); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("capture with the blob behind checkout alternates = %v, want ErrInvalidPath", err)
		}
	})

	t.Run("a pushed replace ref does not exempt content", func(t *testing.T) {
		e, repo, checkout := newContentSession(t, "ws-replace", "run-replace", 0)
		path := filepath.Join(checkout, "results.bin")
		bigFile(t, path, 3, MaxEvidenceInputBytes+8)
		fresh := gitOutput(t, checkout, "hash-object", path)
		held := gitOutput(t, repo, "rev-parse", "main:file.txt")
		pusher := t.TempDir()
		gitOutput(t, pusher, "clone", "-q", repo, ".")
		gitOutput(t, pusher, "update-ref", "refs/replace/"+fresh, held)
		gitOutput(t, pusher, "push", "-q", "origin", "refs/replace/"+fresh)
		if _, err := e.CaptureEvidence(t.Context(), "run-replace", "packet-replace"); !errors.Is(err, ErrEvidenceStorageLimit) {
			t.Fatalf("capture with a replace ref for the new blob = %v, want ErrEvidenceStorageLimit", err)
		}
	})
}
