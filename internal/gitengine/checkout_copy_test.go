package gitengine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// objectFiles seeds workspace ws1 with a pack and one loose object and returns
// the bare repo with the loose object and pack paths in it.
func objectFiles(t *testing.T, e *Engine) (repo, loose, pack string) {
	t.Helper()
	if _, err := e.InitWorkspaceRepo(t.Context(), "ws1"); err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "repack", "-ad")
	id := runCheckoutGit(t, repo, "hash-object", "-w", "--stdin")
	if id == "" {
		t.Fatal("hash-object wrote no object")
	}
	objects := filepath.Join(repo, "objects")
	loose = filepath.Join(objects, id[:2], id[2:])
	packs, err := filepath.Glob(filepath.Join(objects, "pack", "*.pack"))
	if err != nil || len(packs) == 0 {
		t.Fatalf("no pack in %s: %v", objects, err)
	}
	return repo, loose, packs[0]
}

func TestCreateRunCheckoutAtCopiesObjectFiles(t *testing.T) {
	e := newUnitEngine(t)
	repo, loose, pack := objectFiles(t, e)
	base := runCheckoutGit(t, repo, "rev-parse", "--verify", "refs/heads/main")

	checkout, _, err := e.CreateRunCheckoutAt(t.Context(), "ws1", "run-copy", base, "main", domain.DefaultBranchPrefix, "copy", "", true)
	if err != nil {
		t.Fatalf("CreateRunCheckoutAt: %v", err)
	}
	objects := filepath.Join(checkout, ".git", "objects")
	copied := filepath.Join(objects, filepath.Base(filepath.Dir(loose)), filepath.Base(loose))
	copiedPack := filepath.Join(objects, "pack", filepath.Base(pack))
	for _, pair := range [][2]string{{loose, copied}, {pack, copiedPack}} {
		shared, sErr := sameFile(pair[0], pair[1])
		if sErr != nil {
			t.Fatal(sErr)
		}
		if shared {
			t.Errorf("%s is the same file as %s, want a copy", pair[1], pair[0])
		}
	}

	before, err := os.ReadFile(loose)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(copied, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(copied, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("changed"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(loose)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("writing the checkout's object file changed the workspace repository's")
	}
}

func TestCreateRunCheckoutAtLinksObjectFilesWithoutCopyObjects(t *testing.T) {
	e := newUnitEngine(t)
	repo, loose, _ := objectFiles(t, e)
	base := runCheckoutGit(t, repo, "rev-parse", "--verify", "refs/heads/main")

	checkout, _, err := e.CreateRunCheckoutAt(t.Context(), "ws1", "run-link", base, "main", domain.DefaultBranchPrefix, "link", "", false)
	if err != nil {
		t.Fatalf("CreateRunCheckoutAt: %v", err)
	}
	linked := filepath.Join(checkout, ".git", "objects", filepath.Base(filepath.Dir(loose)), filepath.Base(loose))
	shared, err := sameFile(loose, linked)
	if err != nil {
		t.Fatal(err)
	}
	if !shared {
		t.Errorf("%s is not the same file as %s, want a hard link", linked, loose)
	}
}

func sameFile(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}
