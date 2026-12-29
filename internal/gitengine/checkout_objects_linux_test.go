package gitengine

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// readCase replaces target, a path under the checkout's .git, with a link to
// a copy of it outside the checkout: before the operation, or once the
// server runs git in its reader with command.
type readCase struct {
	name, target, command string
}

func TestCommitReadsOnlyInsideTheCheckout(t *testing.T) {
	for _, c := range []readCase{
		{name: "object file", target: ".git/objects/<head>"},
		{name: "object folder during", target: ".git/objects/<head-folder>", command: "rev-parse"},
		{name: "pack folder during", target: ".git/objects/pack", command: "rev-parse"},
		{name: "objects during", target: ".git/objects", command: "rev-parse"},
		{name: "git directory during", target: ".git", command: "rev-parse"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-read", "run-read")
			runCheckoutGit(t, checkout, "repack", "-adq")
			if err := os.WriteFile(filepath.Join(checkout, "own.txt"), []byte("own content\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runCheckoutGit(t, checkout, "add", "own.txt")
			runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
			if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			reads := linkReadCaseOut(t, e, checkout, c, head)
			_, err := e.CommitAll(t.Context(), "run-read", "server commit", domain.GitIdentity{}, nil)
			t.Logf("CommitAll: %v", err)
			if got := reads(); len(got) > 0 {
				t.Fatalf("a commit read outside the checkout: %s", strings.Join(got, ", "))
			}
		})
	}
}

func TestFetchReadsOnlyInsideTheCheckout(t *testing.T) {
	for _, c := range []readCase{
		{name: "pack index", target: ".git/objects/<pack-index>"},
		{name: "pack folder during", target: ".git/objects/pack", command: "cat-file"},
		{name: "objects during", target: ".git/objects", command: "cat-file"},
		{name: "git directory during", target: ".git", command: "cat-file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-read", "run-read")
			runCheckoutGit(t, checkout, "repack", "-adq")
			pushBranch(t, e, "ws-read", 1)
			reads := linkReadCaseOut(t, e, checkout, c, "")
			_, err := e.FetchRunBranch(t.Context(), "ws-read", "feature", "run-read", "refs/remotes/children/c1")
			t.Logf("FetchRunBranch: %v", err)
			if got := reads(); len(got) > 0 {
				t.Fatalf("a fetch read outside the checkout: %s", strings.Join(got, ", "))
			}
		})
	}
}

// linkReadCaseOut sets c up, with head naming the object of "<head>" and
// "<head-folder>", and returns a function that lists the files and folders
// outside the checkout opened since.
func linkReadCaseOut(t *testing.T, e *Engine, checkout string, c readCase, head string) func() []string {
	t.Helper()
	name := c.target
	switch {
	case strings.HasSuffix(name, "<head>"):
		name = strings.ReplaceAll(name, "<head>", head[:2]+"/"+head[2:])
	case strings.HasSuffix(name, "<head-folder>"):
		name = strings.ReplaceAll(name, "<head-folder>", head[:2])
	case strings.HasSuffix(name, "<pack-index>"):
		indexes, err := filepath.Glob(filepath.Join(checkout, ".git", "objects", "pack", "*.idx"))
		if err != nil || len(indexes) == 0 {
			t.Fatalf("no pack index in the checkout: %v", err)
		}
		name = strings.ReplaceAll(name, "<pack-index>", "pack/"+filepath.Base(indexes[0]))
	}
	target := filepath.Join(checkout, filepath.FromSlash(name))
	dest := filepath.Join(t.TempDir(), "copy")
	if out, err := exec.Command("cp", "-a", target, dest).CombinedOutput(); err != nil {
		t.Fatalf("copy %s: %v: %s", target, err, out)
	}
	swap := fmt.Sprintf("mv %s %s && ln -s %s %s", q(target), q(target+"-moved"), q(dest), q(target))
	if c.command == "" {
		if out, err := exec.Command("sh", "-c", swap).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", swap, err, out)
		}
		return watchOpens(t, dest)
	}
	gitBefore(t, e, fmt.Sprintf("*'/reader -c safe.directory=* %s '*", c.command), swap)
	return watchOpens(t, dest)
}

// gitBefore makes e run git through a wrapper that runs action, once, before
// the first git whose arguments, joined by spaces, match the shell case
// pattern; the test fails if none does.
func gitBefore(t *testing.T, e *Engine, pattern, action string) {
	t.Helper()
	mark := filepath.Join(t.TempDir(), "done")
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), fmt.Sprintf("case \"$*\" in %s)\n  if [ ! -e %s ]; then\n    : > %s\n    %s || exit 99\n  fi;;\nesac",
		pattern, q(mark), q(mark), action))
	t.Cleanup(func() {
		if _, err := os.Stat(mark); err != nil {
			t.Errorf("git never ran with arguments matching %s", pattern)
		}
	})
}

// watchOpens watches path, and every folder under it, for opens and reads,
// and returns a function that lists the names opened or read so far.
func watchOpens(t *testing.T, path string) func() []string {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	watched := map[int]string{}
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || (!d.IsDir() && p != path) {
			return err
		}
		wd, err := unix.InotifyAddWatch(fd, p, unix.IN_OPEN|unix.IN_ACCESS)
		watched[wd] = p
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	opens := func() []string {
		var names []string
		buf := make([]byte, 64<<10)
		for {
			n, err := unix.Read(fd, buf)
			if errors.Is(err, unix.EAGAIN) {
				return names
			}
			if err != nil {
				t.Fatal(err)
			}
			for at := 0; at+unix.SizeofInotifyEvent <= n; {
				event := (*unix.InotifyEvent)(unsafe.Pointer(&buf[at]))
				child := strings.TrimRight(string(buf[at+unix.SizeofInotifyEvent:at+unix.SizeofInotifyEvent+int(event.Len)]), "\x00")
				names = append(names, filepath.Join(watched[int(event.Wd)], child))
				at += unix.SizeofInotifyEvent + int(event.Len)
			}
		}
	}
	opens() // the walk above
	return opens
}

func TestCommitTakesNoMultiPackIndex(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-midx", "run-midx")
	runCheckoutGit(t, checkout, "repack", "-adq")
	outside := t.TempDir()
	craftMultiPackIndex(t, checkout, outside)
	if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reads := watchOpens(t, outside)
	if _, err := e.CommitAll(t.Context(), "run-midx", "server commit", domain.GitIdentity{}, nil); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := reads(); len(got) > 0 {
		t.Fatalf("a commit read outside the checkout: %s", strings.Join(got, ", "))
	}
}

// craftMultiPackIndex writes the checkout a multi-pack-index for its one
// pack whose pack name leads, through "..", to a copy of that pack in
// outside.
func craftMultiPackIndex(t *testing.T, checkout, outside string) {
	t.Helper()
	runCheckoutGit(t, checkout, "multi-pack-index", "write")
	pack := filepath.Join(checkout, ".git", "objects", "pack")
	indexes, err := filepath.Glob(filepath.Join(pack, "pack-*.idx"))
	if err != nil || len(indexes) != 1 {
		t.Fatalf("want one pack in the checkout, have %v: %v", indexes, err)
	}
	for _, ext := range []string{".idx", ".pack"} {
		src := strings.TrimSuffix(indexes[0], ".idx") + ext
		if out, cpErr := exec.Command("cp", src, filepath.Join(outside, "p"+ext)).CombinedOutput(); cpErr != nil {
			t.Fatalf("copy %s: %v: %s", src, cpErr, out)
		}
	}
	path := filepath.Join(pack, "multi-pack-index")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	chunks := int(data[6])
	for i := range chunks {
		entry := 12 + 12*i
		if string(data[entry:entry+4]) != "PNAM" {
			continue
		}
		start := int(binary.BigEndian.Uint64(data[entry+4:]))
		end := int(binary.BigEndian.Uint64(data[entry+16:]))
		name := append([]byte(strings.Repeat("../", 64)+strings.TrimPrefix(outside, "/")+"/p.idx"), 0)
		for len(name)%4 != 0 {
			name = append(name, 0)
		}
		crafted := slices.Concat(data[:start], name, data[end:len(data)-sha1.Size])
		for j := i + 1; j <= chunks; j++ {
			at := 12 + 12*j + 4
			binary.BigEndian.PutUint64(crafted[at:], binary.BigEndian.Uint64(crafted[at:])+uint64(len(name)-(end-start)))
		}
		sum := sha1.Sum(crafted)
		if err := os.WriteFile(path, append(crafted, sum[:]...), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("the multi-pack-index has no pack names")
}

// emptyFeature pushes branch feature to workspace ws as a commit with the
// tree of main, so a fetch of it sends no tree.
func emptyFeature(t *testing.T, e *Engine, ws domain.WorkspaceID) {
	t.Helper()
	repo, err := e.repoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "--allow-empty", "-m", "empty")
	gitFileTest(t, work, "push", "-q", "--force", repo, "HEAD:refs/heads/feature")
}

func TestFetchChecksTheCheckoutAsItIsAfterTheInstall(t *testing.T) {
	for _, c := range []struct{ name, pattern, action, want string }{
		{
			name:    "objects removed",
			pattern: "*'/pack -c safe.directory=* index-pack '*",
			action:  "rm -f <objects>/pack/pack-*",
			want:    "cannot read",
		},
		{
			name:    "objects replaced",
			pattern: "*' init '*'/check'",
			action:  "cp -a <objects> <objects>-new && mv <objects> <objects>-old && mv <objects>-new <objects>",
			want:    "replaced",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-check", "run-check")
			runCheckoutGit(t, checkout, "repack", "-adq")
			emptyFeature(t, e, "ws-check")
			gitBefore(t, e, c.pattern, strings.ReplaceAll(c.action, "<objects>", q(filepath.Join(checkout, ".git", "objects"))))
			_, err := e.FetchRunBranch(t.Context(), "ws-check", "feature", "run-check", "refs/remotes/children/c1")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("FetchRunBranch = %v, want an error with %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(checkout, ".git", "refs", "remotes", "children", "c1")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the fetch wrote the ref: %v", err)
			}
		})
	}
}

func TestCommitAcrossARepack(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-repack", "run-repack")
	runCheckoutGit(t, checkout, "repack", "-adq")
	if err := os.WriteFile(filepath.Join(checkout, "own.txt"), []byte("own content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "own.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
	if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repacked := false
	objectLinked = func(name string) {
		if !repacked && strings.HasPrefix(name, "pack-") {
			repacked = true
			runCheckoutGit(t, checkout, "repack", "-adq")
		}
	}
	t.Cleanup(func() { objectLinked = nil })
	commit, err := e.CommitAll(t.Context(), "run-repack", "server commit", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if !repacked {
		t.Fatal("no pack file was linked, so nothing was repacked")
	}
	if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
		t.Fatalf("new.txt in the commit = %q", got)
	}
	runCheckoutGit(t, checkout, "fsck", "--strict", "--no-dangling")
}

// TestACommitChecksObjectsPackedWhileAFolderIsListed repacks the checkout
// after the session-end commit's check opens a loose-object folder and
// before it lists it, so git removes that folder: the session's own objects,
// now packed, are still found and the commit carries them, and an object the
// session does not hold is still refused; in a view, before the check.
func TestACommitChecksObjectsPackedWhileAFolderIsListed(t *testing.T) {
	for _, held := range []bool{true, false} {
		t.Run(map[bool]string{true: "held", false: "not held"}[held], func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-folder", "run-folder")
			repo, err := e.repoPath("ws-folder")
			if err != nil {
				t.Fatal(err)
			}
			putFile(t, filepath.Join(checkout, "own.txt"), "made-up own content "+rand.Text()+"\n")
			runCheckoutGit(t, checkout, "add", "own.txt")
			runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
			own := runCheckoutGit(t, checkout, "rev-parse", "HEAD:own.txt")
			putFile(t, filepath.Join(checkout, "new.txt"), "made-up new content\n")
			var id string
			if !held {
				hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
				hash.Stdin = strings.NewReader("made-up held only by the workspace repository " + rand.Text() + "\n")
				out, hashErr := hash.Output()
				if hashErr != nil {
					t.Fatalf("git hash-object: %v", hashErr)
				}
				id = strings.TrimSpace(string(out))
				putUnder(t, checkout, id, true)
				runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
				runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
			}
			gone := ""
			looseFolderOpened = func(dst string) {
				if gone != "" || !strings.Contains(dst, ".held-") {
					return
				}
				runCheckoutGit(t, checkout, "repack", "-adq")
				if _, statErr := os.Stat(filepath.Join(checkout, ".git", "objects", filepath.Base(dst))); errors.Is(statErr, fs.ErrNotExist) {
					gone = filepath.Base(dst)
				}
			}
			t.Cleanup(func() { looseFolderOpened = nil })
			commit, err := e.CommitAll(t.Context(), "run-folder", "server commit", domain.GitIdentity{}, nil)
			// In a view, git writes the tree reading only the checked reader,
			// which holds nothing under id, so the commit fails there, before
			// the check that lists the folders.
			refusal := "which it does not hold under that id"
			if !held && e.view != nil {
				refusal = "invalid object 100644 " + id
			} else if gone == "" {
				t.Fatal("no loose-object folder the check opened went before it was listed")
			}
			if !held {
				if err == nil || !strings.Contains(err.Error(), refusal) {
					t.Fatalf("CommitAll = %v, want a refusal naming %s", err, id)
				}
				if reached := runCheckoutGit(t, repo, "rev-list", "--objects", "--all"); strings.Contains(reached, id) {
					t.Fatalf("a ref of the workspace repository reaches %s", id)
				}
				return
			}
			if err != nil {
				t.Fatalf("CommitAll: %v", err)
			}
			if got := runCheckoutGit(t, checkout, "rev-parse", commit+":own.txt"); got != own {
				t.Fatalf("own.txt in the commit is %s, want %s", got, own)
			}
			if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "made-up new content" {
				t.Fatalf("new.txt in the commit = %q", got)
			}
			runCheckoutGit(t, checkout, "fsck", "--strict", "--no-dangling")
		})
	}
}

func TestLinkingObjectsStopsWhenCancelled(t *testing.T) {
	_, checkout := writeCheckout(t, "ws-cancel", "run-cancel")
	objects, err := os.OpenRoot(filepath.Join(checkout, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = objects.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := linkCheckoutObjects(ctx, objects, t.TempDir(), &objectCopies{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("linkCheckoutObjects = %v, want %v", err, context.Canceled)
	}
}

func TestLinkingObjectsTakesOnlyObjectFiles(t *testing.T) {
	src := t.TempDir()
	loose := strings.Repeat("1", 38)
	whole, half, going, kept := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	files := []string{
		"ab/" + loose, "ab/" + loose + ".tmp", "AB/" + loose, "info/alternates", "commit-graph",
		"pack/pack-" + whole + ".pack", "pack/pack-" + whole + ".idx", "pack/pack-" + whole + ".rev",
		"pack/pack-" + half + ".pack", "pack/multi-pack-index", "pack/pack-" + whole + ".keep",
		"pack/pack-" + going + ".pack", "pack/pack-" + going + ".idx",
		"pack/loose-" + kept + ".pack", "pack/loose-" + kept + ".idx",
		"pack/import-1-" + half + ".pack", "pack/import-1-" + half + ".idx",
		"pack/.hidden.pack", "pack/.hidden.idx", "pack/" + strings.Repeat("x", 201) + ".pack", "pack/" + strings.Repeat("x", 201) + ".idx",
	}
	for _, name := range files {
		path := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	objectLinked = func(name string) {
		if name == "pack-"+going+".pack" {
			_ = os.Remove(filepath.Join(src, "pack", "pack-"+going+".idx"))
		}
	}
	t.Cleanup(func() { objectLinked = nil })
	objects, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = objects.Close() }()
	dst := t.TempDir()
	if err = linkCheckoutObjects(t.Context(), objects, dst, &objectCopies{}); err != nil {
		t.Fatalf("linkCheckoutObjects: %v", err)
	}
	var got []string
	err = filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dst, path)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ab/" + loose}
	for _, pack := range [][]string{{"pack-" + whole, ".idx", ".pack", ".rev"}, {"loose-" + kept, ".idx", ".pack"}, {"import-1-" + half, ".idx", ".pack"}} {
		sum := sha256.Sum256([]byte(pack[0]))
		for _, ext := range pack[1:] {
			want = append(want, "pack/pack-"+hex.EncodeToString(sum[:])+ext)
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("linked %v, want %v", got, want)
	}
}

func TestCommitFindsHeadInMaintenancePacks(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-maint", "run-maint")
	if err := os.WriteFile(filepath.Join(checkout, "own.txt"), []byte("own content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "own.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	for range 2 {
		runCheckoutGit(t, checkout, "maintenance", "run", "--task=loose-objects")
	}
	if _, err := os.Stat(filepath.Join(checkout, ".git", "objects", head[:2], head[2:])); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("HEAD is still a loose object: %v", err)
	}
	if packs, _ := filepath.Glob(filepath.Join(checkout, ".git", "objects", "pack", "loose-*.idx")); len(packs) == 0 {
		t.Fatal("maintenance wrote no loose-objects pack")
	}
	if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-maint", "server commit", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "log", "-1", "--format=%P", commit); got != head {
		t.Fatalf("parent = %s, want %s", got, head)
	}
	runCheckoutGit(t, checkout, "fsck", "--strict", "--no-dangling")
}

func TestFetchRefusesObjectsReplacedDuringTheCheck(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-swap", "run-swap")
	runCheckoutGit(t, checkout, "repack", "-adq")
	emptyFeature(t, e, "ws-swap")
	objects := filepath.Join(checkout, ".git", "objects")
	before, err := filepath.Glob(filepath.Join(objects, "pack", "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	swapped := false
	objectLinked = func(name string) {
		if swapped || !strings.HasSuffix(name, ".pack") || slices.Contains(before, filepath.Join(objects, "pack", name)) {
			return
		}
		swapped = true
		swap := fmt.Sprintf("cp -a %s %s && mv %s %s && mv %s %s", q(objects), q(objects+"-new"), q(objects), q(objects+"-old"), q(objects+"-new"), q(objects))
		if out, swapErr := exec.Command("sh", "-c", swap).CombinedOutput(); swapErr != nil {
			t.Errorf("%s: %v: %s", swap, swapErr, out)
		}
	}
	t.Cleanup(func() { objectLinked = nil })
	_, err = e.FetchRunBranch(t.Context(), "ws-swap", "feature", "run-swap", "refs/remotes/children/c1")
	if !swapped {
		t.Fatal("the check never linked the fetched pack, so nothing was replaced")
	}
	if err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("FetchRunBranch = %v, want an error saying the objects were replaced", err)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "refs", "remotes", "children", "c1")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the fetch wrote the ref: %v", statErr)
	}
}

func TestFetchKeepsItsPackUntilTheRefIsWritten(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-keep", "run-keep")
	pushBranch(t, e, "ws-keep", 1)
	gitBefore(t, e, "*'/check -c safe.directory=* cat-file '*", "git -C "+q(checkout)+" repack -adq")
	_, err := e.FetchRunBranch(t.Context(), "ws-keep", "feature", "run-keep", "refs/remotes/children/c1")
	if err == nil {
		runCheckoutGit(t, checkout, "cat-file", "-e", "refs/remotes/children/c1^{tree}")
	} else if _, statErr := os.Stat(filepath.Join(checkout, ".git", "refs", "remotes", "children", "c1")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the fetch failed (%v) but wrote the ref: %v", err, statErr)
	}
	if keeps, _ := filepath.Glob(filepath.Join(checkout, ".git", "objects", "pack", "*.keep")); len(keeps) > 0 {
		t.Fatalf("the fetch left %v", keeps)
	}
}

func TestCommitRefusesAGitDirectoryReplacedDuringTheInstall(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-gitswap", "run-gitswap")
	if err := os.WriteFile(filepath.Join(checkout, "new.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	branch := runCheckoutGit(t, checkout, "symbolic-ref", "HEAD")
	tip := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	git := filepath.Join(checkout, ".git")
	gitBefore(t, e, "*' index-pack '*", fmt.Sprintf("cp -a %s %s && mv %s %s && mv %s %s", q(git), q(git+"-new"), q(git), q(git+"-old"), q(git+"-new"), q(git)))
	_, err := e.CommitAll(t.Context(), "run-gitswap", "server commit", domain.GitIdentity{}, nil)
	if err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("CommitAll = %v, want an error saying .git was replaced", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", branch); got != tip {
		t.Fatalf("%s = %s after the refused commit, want %s", branch, got, tip)
	}
}
