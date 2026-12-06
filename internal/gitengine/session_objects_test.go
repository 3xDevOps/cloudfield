package gitengine

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestCommitPublishAndEvidenceRefuseAnObjectTheSessionDoesNotHold commits,
// publishes and captures as evidence a checkout whose index names a blob
// only the workspace repository holds: the checkout lacks it, holds other
// content under its id loose or in a pack, or also holds, under the id of a
// folder of its fork point, a tree that lists it. Each move is refused; the
// checkout's objects do not hold that blob's content, and no ref of the
// workspace repository reaches it.
func TestCommitPublishAndEvidenceRefuseAnObjectTheSessionDoesNotHold(t *testing.T) {
	puts := []struct {
		name string
		put  func(t *testing.T, checkout, id string)
	}{
		{"absent", func(*testing.T, string, string) {}},
		{"loose", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, false) }},
		{"packed", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, true) }},
		{"fork-point folder", func(t *testing.T, checkout, id string) {
			putTreeUnder(t, checkout, runCheckoutGit(t, checkout, "rev-parse", "HEAD:sub"), id)
			putUnder(t, checkout, id, false)
		}},
	}
	for _, step := range []string{"commit", "publish", "evidence"} {
		for _, c := range puts {
			t.Run(step+"/"+c.name, func(t *testing.T) {
				e := newUnitEngine(t)
				seedEvidenceWorkspace(t, e, "ws-held")
				repo, err := e.repoPath("ws-held")
				if err != nil {
					t.Fatal(err)
				}
				work := t.TempDir()
				gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
				putFile(t, filepath.Join(work, "sub", "a.txt"), "made-up a\n")
				gitFileTest(t, work, "add", "-A")
				gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "sub")
				gitFileTest(t, work, "push", "-q", repo, "HEAD:refs/heads/main")
				checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-held", "run-held", "main", "write", "")
				if err != nil {
					t.Fatal(err)
				}
				hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
				marker := "made-up held only by the workspace repository " + rand.Text() + "\n"
				hash.Stdin = strings.NewReader(marker)
				out, err := hash.Output()
				if err != nil {
					t.Fatalf("git hash-object: %v", err)
				}
				id := strings.TrimSpace(string(out))
				c.put(t, checkout, id)
				runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
				runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
				ctx := t.Context()
				switch step {
				case "commit":
					_, err = e.CommitAll(ctx, "run-held", "made-up", domain.GitIdentity{}, nil)
				case "publish":
					tree := runCheckoutGit(t, checkout, "write-tree", "--missing-ok")
					commit := runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit-tree", tree, "-p", "HEAD", "-m", "made-up")
					runCheckoutGit(t, checkout, "update-ref", "HEAD", commit)
					_, err = e.PublishRunBranch(ctx, "run-held")
				default:
					_, err = e.CaptureEvidence(ctx, "run-held", "packet-held")
				}
				t.Logf("%s: %v", step, err)
				if err == nil {
					t.Fatalf("%s took a %s naming %s", step, c.name, id)
				}
				if reached := runCheckoutGit(t, repo, "rev-list", "--objects", "--all"); strings.Contains(reached, id) {
					t.Fatalf("a ref of the workspace repository reaches %s", id)
				}
				held, err := exec.Command("git", "--git-dir", filepath.Join(checkout, ".git"), "cat-file", "--batch-all-objects", "--batch").Output()
				if err != nil {
					t.Fatalf("read the checkout's objects: %v", err)
				}
				if strings.Contains(string(held), marker) {
					t.Fatalf("the checkout's objects hold the content of %s", id)
				}
			})
		}
	}
}

// putTreeUnder makes the checkout hold, in a pack whose index lists it
// under id, a made-up tree listing blob as file.txt.
func putTreeUnder(t *testing.T, checkout, id, blob string) {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	mktree := exec.Command("git", "-C", other, "mktree", "--missing")
	mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	mktree.Stdin = strings.NewReader("100644 blob " + blob + "\tfile.txt\n")
	out, err := mktree.Output()
	if err != nil {
		t.Fatalf("git mktree: %v", err)
	}
	putPackUnder(t, checkout, other, strings.TrimSpace(string(out)), id)
}

// putUnder makes the checkout hold a made-up blob under id: as a loose
// object file, or in a pack whose index lists it under id.
func putUnder(t *testing.T, checkout, id string, packed bool) {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "other.txt"), "made-up other content\n")
	blob := runCheckoutGit(t, other, "hash-object", "-w", "other.txt")
	objects := filepath.Join(checkout, ".git", "objects")
	if !packed {
		data, err := os.ReadFile(filepath.Join(other, ".git", "objects", blob[:2], blob[2:]))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(filepath.Join(objects, id[:2]), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(objects, id[:2], id[2:]), data, 0o444); err != nil {
			t.Fatal(err)
		}
		return
	}
	putPackUnder(t, checkout, other, blob, id)
}

// putPackUnder puts into the checkout a pack of object, from the
// repository at other, whose index lists it under id.
func putPackUnder(t *testing.T, checkout, other, object, id string) {
	t.Helper()
	pack := exec.Command("git", "-C", other, "pack-objects", "-q", filepath.Join(other, "one"))
	pack.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	pack.Stdin = strings.NewReader(object + "\n")
	out, err := pack.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	name := strings.TrimSpace(string(out))
	data, err := os.ReadFile(filepath.Join(other, "one-"+name+".pack"))
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(other, "one-"+name+".idx"))
	if err != nil {
		t.Fatal(err)
	}
	// A version 2 index of one object: a header, a fan-out table counting
	// it from its id's first byte on, then its id.
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 256 {
		var count uint32
		if i >= int(raw[0]) {
			count = 1
		}
		binary.BigEndian.PutUint32(index[8+4*i:], count)
	}
	copy(index[8+4*256:], raw)
	objects := filepath.Join(checkout, ".git", "objects")
	for ext, content := range map[string][]byte{".pack": data, ".idx": index} {
		if err = os.WriteFile(filepath.Join(objects, "pack", "pack-"+name+ext), content, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCommitOfContentTheWorkspaceGainedLater commits a file whose content
// the workspace repository gained after the checkout was made, as when
// another session published the same file: the commit succeeds and the
// checkout holds the blob.
func TestCommitOfContentTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-later", "run-later")
	repo, err := e.repoPath("ws-later")
	if err != nil {
		t.Fatal(err)
	}
	content := "made-up content another session published " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	putFile(t, filepath.Join(checkout, "same.txt"), content)
	commit, err := e.CommitAll(t.Context(), "run-later", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", commit+":same.txt"); got != id {
		t.Fatalf("same.txt is %s in the commit, want %s", got, id)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", id)
}

// TestCommitOfALinkTheWorkspaceGainedLater commits a new link whose target
// the workspace repository holds as a blob, as when another session
// published the same link: the commit succeeds.
func TestCommitOfALinkTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-link", "run-link")
	repo, err := e.repoPath("ws-link")
	if err != nil {
		t.Fatal(err)
	}
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader("AGENTS.md")
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	if err = os.Symlink("AGENTS.md", filepath.Join(checkout, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-link", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "ls-tree", commit, "CLAUDE.md"); got != "120000 blob "+id+"\tCLAUDE.md" {
		t.Fatalf("CLAUDE.md in the commit is %q, want a link to blob %s", got, id)
	}
}

// TestASessionsOwnWorkMovesWhereItWasGiven merges a branch a member pushed
// and the session fetched, reverts a change, commits a link and a file
// another session published, then publishes, captures evidence and
// removes the checkout: each succeeds, and the removed checkout's history
// borrows the workspace repository's objects for the fork point.
func TestASessionsOwnWorkMovesWhereItWasGiven(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-own", "run-own")
	ctx := t.Context()
	repo, err := e.repoPath("ws-own")
	if err != nil {
		t.Fatal(err)
	}
	identity := []string{"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "core.hooksPath=/dev/null"}
	pushBranch(t, e, "ws-own", 2)
	if _, err = e.FetchRunBranch(ctx, "ws-own", "feature", "run-own", "refs/remotes/origin/feature"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	putFile(t, filepath.Join(checkout, "own.txt"), "made-up own work\n")
	if _, err = e.CommitAll(ctx, "run-own", "own work", domain.GitIdentity{}, nil); err != nil {
		t.Fatalf("commit: %v", err)
	}
	runCheckoutGit(t, checkout, append(identity, "merge", "-q", "--no-ff", "-m", "merge feature", "refs/remotes/origin/feature")...)
	putFile(t, filepath.Join(checkout, "file.txt"), "changed\n")
	changed, err := e.CommitAll(ctx, "run-own", "change", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit a change: %v", err)
	}
	runCheckoutGit(t, checkout, append(identity, "revert", "--no-edit", changed)...)
	content := "made-up content another session published " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(content)
	if _, err = hash.Output(); err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	putFile(t, filepath.Join(checkout, "same.txt"), content)
	if err = os.Symlink("own.txt", filepath.Join(checkout, "link.txt")); err != nil {
		t.Fatal(err)
	}
	head, err := e.CommitAll(ctx, "run-own", "more", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit after the revert: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "show", head+":file.txt"); got != "one\ntwo" {
		t.Fatalf("file.txt after the revert is %q", got)
	}
	published, err := e.PublishRunBranch(ctx, "run-own")
	if err != nil || published != head {
		t.Fatalf("publish: %s, %v; want %s", published, err, head)
	}
	if _, err = e.CaptureEvidence(ctx, "run-own", "packet-own"); err != nil {
		t.Fatalf("evidence: %v", err)
	}
	if _, err = e.writeWatchSnapshot(sameContext(ctx), "run-own", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = e.RemoveRunCheckout(ctx, "run-own"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	store, err := e.snapshotStorePath("run-own")
	if err != nil {
		t.Fatal(err)
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != repo {
		t.Fatalf("the history borrows %q (%v), not the workspace repository", borrowed, borrowErr)
	}
	patch, err := e.recordedPatch(ctx, "run-own", "", 1<<20)
	if err != nil || !strings.Contains(patch.Text, "made-up own work") {
		t.Fatalf("the history's patch: %v\n%s", err, patch.Text)
	}
}

// TestCommitOfAFolderTheWorkspaceGainedLater commits a folder, with a
// folder in it, whose files another session published the same: the
// commit succeeds and the checkout holds the folder's tree.
func TestCommitOfAFolderTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-folder", "run-folder")
	repo, err := e.repoPath("ws-folder")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"gen/a.txt":     "made-up a " + rand.Text() + "\n",
		"gen/b.txt":     "made-up b " + rand.Text() + "\n",
		"gen/sub/c.txt": "made-up c " + rand.Text() + "\n",
	}
	other := t.TempDir()
	gitFileTest(t, other, "clone", "-q", "--branch", "main", repo, ".")
	for name, content := range files {
		putFile(t, filepath.Join(other, name), content)
		putFile(t, filepath.Join(checkout, name), content)
	}
	gitFileTest(t, other, "add", "-A")
	gitFileTest(t, other, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "gen")
	gitFileTest(t, other, "push", "-q", repo, "HEAD:refs/heads/other")
	folder := runCheckoutGit(t, repo, "--git-dir", repo, "rev-parse", "refs/heads/other:gen")
	commit, err := e.CommitAll(t.Context(), "run-folder", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", commit+":gen"); got != folder {
		t.Fatalf("gen is %s in the commit, want %s", got, folder)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", folder)
}
