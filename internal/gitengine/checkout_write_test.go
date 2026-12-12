package gitengine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// writeCase replaces target, a path under the checkout's .git, with a link
// to a directory or file outside the checkout: before the operation, or once
// the server's git is run with an argument matching during, a shell case
// pattern.
type writeCase struct {
	name, target, during string
}

func TestCommitWritesOnlyInsideTheCheckout(t *testing.T) {
	for _, c := range []writeCase{
		{name: "git directory", target: ".git"},
		{name: "index", target: ".git/index"},
		{name: "object folder", target: ".git/objects/<new>"},
		{name: "git directory during", target: ".git", during: "add"},
		{name: "index during", target: ".git/index", during: "add"},
		{name: "object folder during", target: ".git/objects/<new>", during: "add"},
		{name: "ref folder during", target: ".git/refs", during: "add"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-commit", "run-commit")
			if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			blob := runCheckoutGit(t, checkout, "hash-object", "new.txt")
			if err := os.WriteFile(filepath.Join(checkout, ".git", "info", "attributes"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			outside := linkCaseOut(t, e, checkout, c, blob)
			before := treeState(t, outside)
			_, err := e.CommitAll(t.Context(), "run-commit", "server commit", domain.GitIdentity{}, nil)
			t.Logf("CommitAll: %v", err)
			if after := treeState(t, outside); after != before {
				t.Fatalf("a commit changed files outside the checkout:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

func TestFetchWritesOnlyInsideTheCheckout(t *testing.T) {
	for _, c := range []writeCase{
		{name: "git directory", target: ".git"},
		{name: "object folder", target: ".git/objects/<new>"},
		{name: "pack folder", target: ".git/objects/pack"},
		{name: "git directory during", target: ".git", during: "fetch|pack-objects"},
		{name: "pack folder during", target: ".git/objects/pack", during: "fetch|pack-objects"},
		{name: "ref folder during", target: ".git/refs", during: "fetch|pack-objects"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-fetch", "run-fetch")
			files := 1
			if strings.HasSuffix(c.target, "pack") {
				files = 120 // past git's fetch.unpackLimit, so the fetch keeps a pack
			}
			commit := pushBranch(t, e, "ws-fetch", files)
			outside := linkCaseOut(t, e, checkout, c, commit)
			before := treeState(t, outside)
			_, err := e.FetchRunBranch(t.Context(), "ws-fetch", "feature", "run-fetch", "refs/remotes/children/c1")
			t.Logf("FetchRunBranch: %v", err)
			if after := treeState(t, outside); after != before {
				t.Fatalf("a fetch changed files outside the checkout:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

func TestCommitAndFetchIntoANormalCheckout(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-normal", "run-normal")
	branch := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD")
	if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "staged.txt"), []byte("staged by the session\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An old file is not racily clean, so staging trusts the index for it.
	past := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(checkout, "staged.txt"), past, past); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "staged.txt")
	author := domain.GitIdentity{Name: "Member One", Email: "member@example.test"}
	commit, err := e.CommitAll(t.Context(), "run-normal", "wip: server commit  \n\n\nbody  \n", author, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "refs/heads/"+branch); got != commit {
		t.Fatalf("branch %s = %s, want %s", branch, got, commit)
	}
	if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%an <%ae>|%cn <%ce>|%B"); got != "Member One <member@example.test>|Cloudfield <cloudfield@localhost>|wip: server commit\n\nbody" {
		t.Fatalf("commit = %q", got)
	}
	if got := runCheckoutGit(t, checkout, "show", commit+":staged.txt"); got != "staged by the session" {
		t.Fatalf("staged.txt in the commit = %q", got)
	}
	if got := runCheckoutGit(t, checkout, "status", "--porcelain"); got != "" {
		t.Fatalf("status after the commit = %q, want clean", got)
	}
	runCheckoutGit(t, checkout, "fsck", "--strict", "--no-dangling")
	if again, err := e.CommitAll(t.Context(), "run-normal", "nothing", domain.GitIdentity{}, nil); err != nil || again != "" {
		t.Fatalf("CommitAll of a clean checkout = %q, %v", again, err)
	}
	for _, files := range []int{1, 120} {
		want := pushBranch(t, e, "ws-normal", files)
		got, err := e.FetchRunBranch(t.Context(), "ws-normal", "feature", "run-normal", "refs/remotes/children/c1")
		if err != nil || got != want {
			t.Fatalf("FetchRunBranch = %s, %v; want %s", got, err, want)
		}
		if ref := runCheckoutGit(t, checkout, "rev-parse", "refs/remotes/children/c1"); ref != want {
			t.Fatalf("fetched ref = %s, want %s", ref, want)
		}
		runCheckoutGit(t, checkout, "fsck", "--strict", "--no-dangling")
	}
	if _, err := os.Stat(filepath.Join(checkout, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Fatalf("index.lock left behind: %v", err)
	}
}

func writeCheckout(t *testing.T, ws domain.WorkspaceID, run domain.RunID) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, ws)
	checkout, _, err := e.CreateRunCheckout(t.Context(), ws, run, "main", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout
}

// pushBranch pushes branch feature to workspace ws as one commit on main adding
// files new files, and returns the commit.
func pushBranch(t *testing.T, e *Engine, ws domain.WorkspaceID, files int) string {
	t.Helper()
	repo, err := e.repoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
	for i := range files {
		name := fmt.Sprintf("pushed-%d-%d.txt", files, i)
		if err := os.WriteFile(filepath.Join(work, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitFileTest(t, work, "add", "-A")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "pushed")
	gitFileTest(t, work, "push", "-q", "--force", repo, "HEAD:refs/heads/feature")
	return runCheckoutGit(t, work, "rev-parse", "HEAD")
}

// linkCaseOut sets c up and returns the directory outside the checkout that the
// link leads to. In "<new>", id names the object folder a new object goes to.
func linkCaseOut(t *testing.T, e *Engine, checkout string, c writeCase, id string) string {
	t.Helper()
	target := filepath.Join(checkout, filepath.FromSlash(strings.ReplaceAll(c.target, "<new>", id[:2])))
	outside := t.TempDir()
	dest := filepath.Join(outside, "copy")
	var swap string
	switch {
	case strings.HasSuffix(c.target, "<new>") || strings.HasSuffix(c.target, "pack"):
		// An empty folder: whatever git writes there is new.
		swap = fmt.Sprintf("mkdir -p %s && rm -rf %s && ln -s %s %s", q(dest), q(target), q(dest), q(target))
	default:
		swap = fmt.Sprintf("cp -a %s %s && mv %s %s && ln -s %s %s", q(target), q(dest), q(target), q(target+"-moved"), q(dest), q(target))
	}
	if c.during == "" {
		if out, err := exec.Command("sh", "-c", swap).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", swap, err, out)
		}
		return outside
	}
	// Copies are made before the operation so they are part of the state the
	// operation must leave alone; the wrapper only swaps the link in.
	if !strings.HasSuffix(c.target, "<new>") && !strings.HasSuffix(c.target, "pack") {
		if out, err := exec.Command("cp", "-a", target, dest).CombinedOutput(); err != nil {
			t.Fatalf("copy %s: %v: %s", target, err, out)
		}
		swap = fmt.Sprintf("mv %s %s && ln -s %s %s", q(target), q(target+"-moved"), q(dest), q(target))
	} else if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "swapped")
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), fmt.Sprintf("for a in \"$@\"; do\n  case \"$a\" in %s)\n    if [ ! -e %s ]; then\n      : > %s\n      ( PATH=/usr/bin:/bin; %s ) || exit 99\n    fi\n    break;;\n  esac\ndone",
		c.during, q(mark), q(mark), swap))
	t.Cleanup(func() {
		if _, err := os.Stat(mark); err != nil {
			t.Errorf("git was never run with %q, so nothing was swapped", c.during)
		}
		// The swap moved target aside, or, for a new folder, left a link.
		if _, err := os.Lstat(target + "-moved"); err != nil {
			if info, linkErr := os.Lstat(target); linkErr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("%s was not swapped for a link: %v", target, err)
			}
		}
	})
	return outside
}

func q(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// treeState lists every file and folder under dir with its mode and, for a
// file, its content hash.
func treeState(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		b.WriteString(rel + " " + info.Mode().String() + " " + strconv.FormatInt(info.Size(), 10))
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			b.WriteString(" " + hex.EncodeToString(sum[:]))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCommitRecordsAPendingMerge(t *testing.T) {
	for _, c := range []struct{ name, flag string }{{"no fast-forward", "--no-ff"}, {"diverged", "--ff"}} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-merge", "run-merge")
			head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			commitIn := func(name string) string {
				if err := os.WriteFile(filepath.Join(checkout, name), []byte(name+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				runCheckoutGit(t, checkout, "add", name)
				runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", name)
				return runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			}
			runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
			side := commitIn("side.txt")
			runCheckoutGit(t, checkout, "checkout", "-q", "-")
			if c.flag == "--ff" {
				head = commitIn("ours.txt")
			}
			runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "merge", "-q", "--no-commit", c.flag, "side")
			commit, err := e.CommitAll(t.Context(), "run-merge", "wip: merge", domain.GitIdentity{}, nil)
			if err != nil {
				t.Fatalf("CommitAll: %v", err)
			}
			if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%P", commit); got != head+" "+side {
				t.Fatalf("parents = %q, want %s %s", got, head, side)
			}
			for _, name := range []string{"MERGE_HEAD", "MERGE_MSG", "MERGE_MODE"} {
				if _, err := os.Lstat(filepath.Join(checkout, ".git", name)); !os.IsNotExist(err) {
					t.Errorf(".git/%s after the commit: %v", name, err)
				}
			}
		})
	}
}

// TestCommitAndFetchLeaveExistingObjectFilesAlone gives the checkout loose
// objects of its own, then commits and fetches content git already holds
// there. No object file the checkout
// had, other than those it shares with the workspace repository through
// clone --local, may get a new modification time.
func TestCommitAndFetchLeaveExistingObjectFilesAlone(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-times", "run-times")
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(checkout, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repo, err := e.repoPath("ws-times")
	if err != nil {
		t.Fatal(err)
	}
	// The test's own git must not start background maintenance in either
	// repository while their object files are walked.
	for _, dir := range []string{checkout, repo} {
		gitFileTest(t, dir, "config", "maintenance.auto", "false")
		gitFileTest(t, dir, "config", "gc.auto", "0")
	}
	write("dir/sub.txt", "sub\n")
	write("own.txt", "own content\n")
	runCheckoutGit(t, checkout, "add", "-A")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own objects")
	shared := sharedFiles(t, filepath.Join(repo, "objects"))
	old := time.Date(2001, 1, 1, 0, 0, 0, 123456789, time.UTC)
	dirs := []string{filepath.Join(checkout, ".git", "objects")}
	var before []string
	age := func() {
		t.Helper()
		before = nil
		for _, dir := range dirs {
			for path := range objectTimes(t, dir, shared) {
				if err := os.Chtimes(path, old, old); err != nil {
					t.Fatal(err)
				}
				before = append(before, path)
			}
		}
	}
	unchanged := func(step string) {
		t.Helper()
		for _, path := range before {
			info, err := os.Stat(path)
			if err != nil {
				t.Errorf("%s: %v", step, err)
			} else if !info.ModTime().Equal(old) {
				t.Errorf("%s changed the modification time of %s", step, path)
			}
		}
	}
	age()
	write("file.txt", "changed\n")
	write("copy.txt", "sub\n")
	write("own-again.txt", "own content\n")
	if _, err := e.CommitAll(t.Context(), "run-times", "wip: times", domain.GitIdentity{}, nil); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	unchanged("CommitAll")
	age()
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
	if err := os.WriteFile(filepath.Join(work, "fetched.txt"), []byte("own content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, work, "add", "-A")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "fetched")
	gitFileTest(t, work, "push", "-q", repo, "HEAD:refs/heads/feature")
	if _, err := e.FetchRunBranch(t.Context(), "ws-times", "feature", "run-times", "refs/remotes/children/c1"); err != nil {
		t.Fatalf("FetchRunBranch: %v", err)
	}
	unchanged("FetchRunBranch")
}

// objectTimes lists the modification time of every file under dir that is
// not one of shared and not a git lock file. A file that goes away during
// the walk is left out.
func objectTimes(t *testing.T, dir string, shared []os.FileInfo) map[string]time.Time {
	t.Helper()
	times := map[string]time.Time{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".lock") {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, s := range shared {
			if os.SameFile(info, s) {
				return nil
			}
		}
		times[path] = info.ModTime()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return times
}

func sharedFiles(t *testing.T, dir string) []os.FileInfo {
	t.Helper()
	var files []os.FileInfo
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			files = append(files, info)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestCommitKeepsStagedBlobIDsOffTheCommandLine stages files whose blobs
// only the checkout holds and checks, through a git wrapper, that no git
// command the commit runs takes them as arguments.
func TestCommitKeepsStagedBlobIDsOffTheCommandLine(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-argv", "run-argv")
	past := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	const files = 300
	for i := range files {
		path := filepath.Join(checkout, fmt.Sprintf("staged-%d.txt", i))
		if err := os.WriteFile(path, []byte(fmt.Sprintf("staged %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	runCheckoutGit(t, checkout, "add", "-A")
	counts := filepath.Join(t.TempDir(), "counts")
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), "echo \"$#\" >> "+q(counts))
	commit, err := e.CommitAll(t.Context(), "run-argv", "wip: staged", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "show", fmt.Sprintf("%s:staged-%d.txt", commit, files-1)); got != fmt.Sprintf("staged %d", files-1) {
		t.Fatalf("last staged file in the commit = %q", got)
	}
	data, err := os.ReadFile(counts)
	if err != nil {
		t.Fatal(err)
	}
	for count := range strings.FieldsSeq(string(data)) {
		if n, _ := strconv.Atoi(count); n >= files {
			t.Fatalf("a git command took %d arguments", n)
		}
	}
}

func TestCommitRecordsAResolvedCherryPick(t *testing.T) {
	for _, c := range []struct {
		name   string
		author domain.GitIdentity
		date   string
		want   string
	}{
		{"picked author", domain.GitIdentity{}, "1000000000 +0200", "Picked One <picked@example.test> 1000000000 +0200"},
		{"given author", domain.GitIdentity{Name: "Member One", Email: "member@example.test"}, "1000000000 +0200", "Member One <member@example.test> 1000000000 +0200"},
		{"epoch", domain.GitIdentity{}, "@0 +0000", "Picked One <picked@example.test> 0 +0000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-pick", "run-pick")
			pickConflict(t, checkout, c.date)
			commit, err := e.CommitAll(t.Context(), "run-pick", "wip: pick", c.author, nil)
			if err != nil {
				t.Fatalf("CommitAll: %v", err)
			}
			if got := runCheckoutGit(t, checkout, "log", "-1", "--date=raw", "--format=%an <%ae> %ad", commit); got != c.want {
				t.Fatalf("author = %q, want %q", got, c.want)
			}
			for _, name := range []string{"CHERRY_PICK_HEAD", "AUTO_MERGE", "MERGE_MSG"} {
				if _, err := os.Lstat(filepath.Join(checkout, ".git", name)); !os.IsNotExist(err) {
					t.Errorf(".git/%s after the commit: %v", name, err)
				}
			}
		})
	}
}

// A signed commit is authored only by the author it is given, or Cloudfield
// without one, never by the commit the checkout's cherry-pick took.
func TestASignedCherryPickCommitIsNotAuthoredByThePick(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not on PATH")
	}
	keyPath := filepath.Join(t.TempDir(), "signing")
	gen := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", keyPath)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	e, checkout := writeCheckout(t, "ws-signed-pick", "run-signed-pick")
	pickConflict(t, checkout, "1000000000 +0200")
	commit, err := e.CommitAll(t.Context(), "run-signed-pick", "wip: pick", domain.GitIdentity{}, key)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%an <%ae>", commit); got != committerName+" <"+committerEmail+">" {
		t.Fatalf("author = %q, want %s <%s>", got, committerName, committerEmail)
	}
	if raw := runCheckoutGit(t, checkout, "cat-file", "commit", commit); !strings.Contains(raw, "\ngpgsig ") {
		t.Fatalf("commit is not signed:\n%s", raw)
	}
}

// pickConflict leaves the checkout in a cherry-pick of a commit by Picked
// One at date that conflicted and has been resolved in the worktree.
func pickConflict(t *testing.T, checkout, date string) {
	t.Helper()
	edit := func(content string) {
		if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
	edit("side\n")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-a", "-m", "side",
		"--author=Picked One <picked@example.test>", "--date="+date)
	runCheckoutGit(t, checkout, "checkout", "-q", "-")
	edit("ours\n")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-a", "-m", "ours")
	pick := exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.test", "cherry-pick", "side")
	pick.Dir = checkout
	pick.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := pick.CombinedOutput(); err == nil {
		t.Fatalf("cherry-pick did not conflict: %s", out)
	}
	edit("resolved\n")
}

func TestCommitRefusesAnUnfinishedOperation(t *testing.T) {
	for _, c := range []struct{ name, plant string }{
		{"several picks", "sequencer"},
		{"merge with stashed changes", "MERGE_AUTOSTASH"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-unfinished", "run-unfinished")
			pickConflict(t, checkout, "1000000000 +0200")
			plant := filepath.Join(checkout, ".git", c.plant)
			var err error
			if c.plant == "sequencer" {
				err = os.Mkdir(plant, 0o755)
			} else {
				err = os.WriteFile(plant, []byte("0000000000000000000000000000000000000000\n"), 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
			head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			index, err := os.ReadFile(filepath.Join(checkout, ".git", "index"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.CommitAll(t.Context(), "run-unfinished", "wip", domain.GitIdentity{}, nil); err == nil || !strings.Contains(err.Error(), c.plant) {
				t.Fatalf("CommitAll = %v, want a refusal naming %s", err, c.plant)
			}
			if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != head {
				t.Fatalf("HEAD moved to %s", got)
			}
			if after, _ := os.ReadFile(filepath.Join(checkout, ".git", "index")); string(after) != string(index) {
				t.Fatal("the index changed")
			}
			for _, name := range []string{"CHERRY_PICK_HEAD", c.plant} {
				if _, err := os.Lstat(filepath.Join(checkout, ".git", name)); err != nil {
					t.Errorf(".git/%s after the refusal: %v", name, err)
				}
			}
		})
	}
}

func TestCommitPeelsATagInMERGE_HEAD(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-tag", "run-tag")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
	if err := os.WriteFile(filepath.Join(checkout, "side.txt"), []byte("side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "side.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "side")
	side := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "tag", "-a", "-m", "tag", "side-tag")
	tag := runCheckoutGit(t, checkout, "rev-parse", "side-tag")
	runCheckoutGit(t, checkout, "checkout", "-q", "-")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "merge", "-q", "--no-commit", "--no-ff", "side")
	mergeHead := filepath.Join(checkout, ".git", "MERGE_HEAD")
	if err := os.WriteFile(mergeHead, []byte("1111111111111111111111111111111111111111\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CommitAll(t.Context(), "run-tag", "wip: merge", domain.GitIdentity{}, nil); err == nil {
		t.Fatal("CommitAll accepted a MERGE_HEAD the checkout does not hold")
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD moved to %s", got)
	}
	if err := os.WriteFile(mergeHead, []byte(tag+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-tag", "wip: merge", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%P", commit); got != head+" "+side {
		t.Fatalf("parents = %q, want %s %s", got, head, side)
	}
}

// TestFetchSendsOnlyWhatTheRefLacks fetches a branch, fetches it again
// unchanged, then after one more commit: the second fetch installs no pack
// and the third one holding only that commit's objects.
func TestFetchSendsOnlyWhatTheRefLacks(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-refetch", "run-refetch")
	repo, err := e.repoPath("ws-refetch")
	if err != nil {
		t.Fatal(err)
	}
	pushBranch(t, e, "ws-refetch", 3)
	packDir := filepath.Join(checkout, ".git", "objects", "pack")
	fetch := func() []string {
		t.Helper()
		before, globErr := filepath.Glob(filepath.Join(packDir, "*.idx"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		if _, fetchErr := e.FetchRunBranch(t.Context(), "ws-refetch", "feature", "run-refetch", "refs/remotes/children/c1"); fetchErr != nil {
			t.Fatalf("FetchRunBranch: %v", fetchErr)
		}
		after, globErr := filepath.Glob(filepath.Join(packDir, "*.idx"))
		if globErr != nil {
			t.Fatal(globErr)
		}
		var added []string
		for _, idx := range after {
			if !slices.Contains(before, idx) {
				added = append(added, idx)
			}
		}
		return added
	}
	if added := fetch(); len(added) != 1 {
		t.Fatalf("first fetch added %d packs, want 1", len(added))
	}
	if added := fetch(); len(added) != 0 {
		t.Fatalf("an unchanged fetch added %d packs", len(added))
	}
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "feature", repo, ".")
	if err = os.WriteFile(filepath.Join(work, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, work, "add", "more.txt")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "more")
	gitFileTest(t, work, "push", "-q", repo, "HEAD:refs/heads/feature")
	added := fetch()
	if len(added) != 1 {
		t.Fatalf("fetch after one commit added %d packs, want 1", len(added))
	}
	idx, err := os.Open(added[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	show := exec.Command("git", "show-index")
	show.Stdin = idx
	out, err := show.Output()
	if err != nil {
		t.Fatal(err)
	}
	// The commit, its tree and the one new blob.
	if n := strings.Count(string(out), "\n"); n != 3 {
		t.Fatalf("the pack holds %d objects, want 3", n)
	}
}

func TestCommitOnABranchWithALongName(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-long", "run-long")
	branch := strings.Repeat("a", 100) + "/" + strings.Repeat("b", 100) + "/" + strings.Repeat("c", 100)
	runCheckoutGit(t, checkout, "checkout", "-q", "-b", branch)
	if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte("long\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-long", "wip: long", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "refs/heads/"+branch); got != commit {
		t.Fatalf("branch = %s, want %s", got, commit)
	}
}

func TestCommitWithASequencerAloneCommits(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-sequencer", "run-sequencer")
	if err := os.Mkdir(filepath.Join(checkout, ".git", "sequencer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if commit, err := e.CommitAll(t.Context(), "run-sequencer", "wip", domain.GitIdentity{}, nil); err != nil || commit == "" {
		t.Fatalf("CommitAll = %q, %v", commit, err)
	}
}

// TestCommitKeepsAStagedCRLFBlob stages a CRLF file under text=auto, as
// git leaves it when the index already holds it with CRLF, then edits it
// again: the commit keeps CRLF, as git commit does.
func TestCommitKeepsAStagedCRLFBlob(t *testing.T) {
	e := newUnitEngine(t)
	repo, err := e.InitWorkspaceRepo(t.Context(), "ws-crlf")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	if err = os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("* text=auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, source, "add", ".gitattributes")
	gitFileTest(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "attributes")
	gitFileTest(t, source, "push", "-q", repo, "main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-crlf", "run-crlf", "main", "crlf", "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(checkout, "crlf.txt")
	if err = os.WriteFile(path, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	blob := runCheckoutGit(t, checkout, "hash-object", "-w", "--no-filters", "crlf.txt")
	runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "100644,"+blob+",crlf.txt")
	if err = os.WriteFile(path, []byte("a\r\nb\r\nc\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-crlf", "wip: crlf", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	cmd := exec.Command("git", "cat-file", "blob", commit+":crlf.txt")
	cmd.Dir = checkout
	got, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a\r\nb\r\nc\r\n" {
		t.Fatalf("committed crlf.txt = %q, want CRLF kept", got)
	}
}

// TestCommitOnAShallowCheckout commits on a tip whose parent the checkout
// does not hold, as a --depth=1 fetch leaves it.
func TestCommitOnAShallowCheckout(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-shallow", "run-shallow")
	commitFile := func(content string) string {
		if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-a", "-m", content)
		return runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	}
	parent := commitFile("parent\n")
	tip := commitFile("tip\n")
	if err := os.WriteFile(filepath.Join(checkout, ".git", "shallow"), []byte(tip+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(checkout, ".git", "objects", parent[:2], parent[2:])); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "file.txt"), []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-shallow", "wip: shallow", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%P", commit); got != tip {
		t.Fatalf("parent = %q, want %s", got, tip)
	}
}

// TestFetchAfterTheWorkspaceDroppedTheForkPoint fetches into a checkout
// whose fork point the workspace repository no longer holds.
func TestFetchAfterTheWorkspaceDroppedTheForkPoint(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-pruned", "run-pruned")
	repo, err := e.repoPath("ws-pruned")
	if err != nil {
		t.Fatal(err)
	}
	base := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	branch := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD")
	work := t.TempDir()
	gitFileTest(t, work, "init", "-q", "-b", "main")
	if err = os.WriteFile(filepath.Join(work, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, work, "add", "new.txt")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "unrelated")
	gitFileTest(t, work, "push", "-q", "--force", repo, "main:main", "main:feature")
	gitFileTest(t, repo, "update-ref", "-d", "refs/heads/"+branch)
	gitFileTest(t, repo, "update-ref", "-d", ownedRef("refs/heads/"+branch))
	gitFileTest(t, repo, "reflog", "expire", "--expire=now", "--all")
	gitFileTest(t, repo, "gc", "-q", "--prune=now")
	if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", base).CombinedOutput(); err == nil {
		t.Fatalf("the workspace repository still holds the fork point: %s", out)
	}
	want := runCheckoutGit(t, work, "rev-parse", "HEAD")
	if got, err := e.FetchRunBranch(t.Context(), "ws-pruned", "feature", "run-pruned", "refs/remotes/children/c1"); err != nil || got != want {
		t.Fatalf("FetchRunBranch = %s, %v; want %s", got, err, want)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", want+":new.txt")
}

func TestUnchangedFetchLeavesTheRefAlone(t *testing.T) {
	for _, c := range []string{"packed", "locked"} {
		t.Run(c, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-same", "run-same")
			want := pushBranch(t, e, "ws-same", 1)
			const ref = "refs/remotes/children/c1"
			if _, err := e.FetchRunBranch(t.Context(), "ws-same", "feature", "run-same", ref); err != nil {
				t.Fatal(err)
			}
			loose := filepath.Join(checkout, ".git", "refs", "remotes", "children", "c1")
			if c == "packed" {
				runCheckoutGit(t, checkout, "pack-refs", "--all")
			} else if err := os.WriteFile(loose+".lock", nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if got, err := e.FetchRunBranch(t.Context(), "ws-same", "feature", "run-same", ref); err != nil || got != want {
				t.Fatalf("FetchRunBranch = %s, %v; want %s", got, err, want)
			}
			if _, err := os.Stat(loose); c == "packed" && !os.IsNotExist(err) {
				t.Fatalf("a loose ref appeared: %v", err)
			}
		})
	}
}

// TestCommitGivesTheIndexTheTimeItsEntriesWereChecked commits a checkout
// with nothing to stage whose index is older than now: the server checks
// every entry against its file, so the index git sees afterwards has the
// time of that check, through the scratch copy and back.
func TestCommitGivesTheIndexTheTimeItsEntriesWereChecked(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-index-time", "run-index-time")
	entries := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(checkout, "file.txt"), entries, entries); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "update-index", "--refresh")
	index := filepath.Join(checkout, ".git", "index")
	old := time.Date(2001, 1, 1, 0, 0, 0, 123456789, time.UTC)
	if err := os.Chtimes(index, old, old); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)
	if commit, err := e.CommitAll(t.Context(), "run-index-time", "wip", domain.GitIdentity{}, nil); err != nil || commit != "" {
		t.Fatalf("CommitAll = %q, %v; want nothing to commit", commit, err)
	}
	info, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Before(start) {
		t.Fatalf("index time = %v, want the commit's check at %v or later", info.ModTime(), start)
	}
}

// TestFetchIntoAShallowCheckout fetches a commit behind a shallow checkout's
// boundary, which the checkout has never held.
func TestFetchIntoAShallowCheckout(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-shallow-fetch", "run-shallow-fetch")
	repo, err := e.repoPath("ws-shallow-fetch")
	if err != nil {
		t.Fatal(err)
	}
	ancestor := pushBranch(t, e, "ws-shallow-fetch", 1)
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "feature", repo, ".")
	if err = os.WriteFile(filepath.Join(work, "next.txt"), []byte("next\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, work, "add", "next.txt")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "next")
	gitFileTest(t, work, "push", "-q", repo, "HEAD:refs/heads/feature")
	const ref = "refs/remotes/children/c1"
	runCheckoutGit(t, checkout, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "fetch", "-q", "--depth=1", repo, "feature:"+ref)
	if out, catErr := exec.Command("git", "-C", checkout, "cat-file", "-e", ancestor).CombinedOutput(); catErr == nil {
		t.Fatalf("the checkout already holds %s: %s", ancestor, out)
	}
	gitFileTest(t, repo, "update-ref", "refs/heads/feature", ancestor)
	if got, err := e.FetchRunBranch(t.Context(), "ws-shallow-fetch", "feature", "run-shallow-fetch", ref); err != nil || got != ancestor {
		t.Fatalf("FetchRunBranch = %s, %v; want %s", got, err, ancestor)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", ancestor+"^{tree}")
	runCheckoutGit(t, checkout, "ls-tree", "-r", ref)
}

// TestUnchangedFetchCreatesNothing fetches a branch the checkout's ref
// already names, before anything else has used the session's store.
func TestUnchangedFetchCreatesNothing(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-noop", "run-noop")
	want := pushBranch(t, e, "ws-noop", 1)
	const ref = "refs/remotes/children/c1"
	repo, err := e.repoPath("ws-noop")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "fetch", "-q", repo, "feature:"+ref)
	store, err := e.snapshotStorePath("run-noop")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	if got, fetchErr := e.FetchRunBranch(t.Context(), "ws-noop", "feature", "run-noop", ref); fetchErr != nil || got != want {
		t.Fatalf("FetchRunBranch = %s, %v; want %s", got, fetchErr, want)
	}
	if _, err = os.Lstat(store); !os.IsNotExist(err) {
		t.Fatalf("store stat = %v, want none", err)
	}
}

func TestCheckoutPackHoldsObjectsOnlyUnderTheirOwnIDs(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-ids", "run-ids")
	src := t.TempDir()
	runCheckoutGit(t, src, "init", "-q")
	if err := os.WriteFile(filepath.Join(src, "named.txt"), []byte("made-up named content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "held.txt"), []byte("made-up held content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	named := runCheckoutGit(t, src, "hash-object", "named.txt")
	held := runCheckoutGit(t, src, "hash-object", "-w", "held.txt")
	loose := filepath.Join(src, ".git", "objects")
	data, err := os.ReadFile(filepath.Join(loose, held[:2], held[2:]))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(loose, named[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(loose, named[:2], named[2:]), data, 0o444); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, src, "update-index", "--add", "--cacheinfo", "100644,"+named+",named.txt")
	tree := runCheckoutGit(t, src, "write-tree")
	commit := runCheckoutGit(t, src, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit-tree", tree, "-m", "made-up")
	objects, err := os.OpenRoot(filepath.Join(checkout, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = objects.Close() }()
	before := treeState(t, objects.Name())
	release, err := e.installPack(t.Context(), objects, filepath.Join(t.TempDir(), "pack"), src, []string{commit}, nil)
	release()
	if err == nil || !strings.Contains(err.Error(), named) {
		t.Fatalf("installPack = %v, want a refusal naming %s", err, named)
	}
	if after := treeState(t, objects.Name()); after != before {
		t.Fatalf("a refused pack changed the checkout's objects:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
