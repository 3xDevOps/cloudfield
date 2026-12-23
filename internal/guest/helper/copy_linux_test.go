package helper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const copyKey = "run-copies"

// byteCopy stands for FICLONE on a filesystem that cannot clone.
func byteCopy(dst, src *os.File) error {
	_, err := io.Copy(dst, src)
	return err
}

// newCopyService is a git service over one checkout on a disk folder of
// its own, on branch main at one commit, whose copies the session sees
// through a symlink.
func newCopyService(t *testing.T) (*gitService, string) {
	t.Helper()
	disks := filepath.Join(t.TempDir(), "disks")
	main := filepath.Join(disks, copyKey, gitengine.PreparedDir)
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(main, "node_modules", "dep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "node_modules", "dep", "index.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "add", "-A")
	runGit(t, main, "commit", "--quiet", "-m", "first")
	return &gitService{
		disks: disks, targets: map[string]string{copyKey: main}, workspaces: map[string]domain.WorkspaceID{copyKey: "ws"},
		showCopies: linkCopies, syncFS: syncFilesystem,
	}, main
}

// linkCopies shows the copies through a symlink, where the guest binds.
func linkCopies(copies, shown string) error {
	if _, err := os.Lstat(shown); err == nil {
		return nil
	}
	return os.Symlink(copies, shown)
}

// placeCopy makes copy name of the service's checkout, byte by byte, on
// branch, as CopyAdd does on a disk that clones.
func placeCopy(t *testing.T, s *gitService, name, branch string) string {
	return placeCopyOf(t, s, copyKey, name, branch)
}

func placeCopyOf(t *testing.T, s *gitService, key, name, branch string) string {
	t.Helper()
	disk, main := filepath.Join(s.disks, key), s.target(key)
	src, err := os.OpenRoot(main)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if err = os.MkdirAll(filepath.Join(disk, copiesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = cloneTree(t.Context(), src, filepath.Join(disk, copiesDir, name), byteCopy); err != nil {
		t.Fatal(err)
	}
	if err = s.showCopies(filepath.Join(disk, copiesDir), main+copiesSuffix); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(main+copiesSuffix, name)
	runGit(t, dir, "switch", "--quiet", "-c", branch)
	return dir
}

func commitFile(t *testing.T, dir, name, text string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "--quiet", "-m", name)
	return runGit(t, dir, "rev-parse", "HEAD")
}

func TestCopyNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"a": true, "review-2": true, "0": true, strings.Repeat("a", 32): true,
		"": false, strings.Repeat("a", 33): false, "-a": false, "A": false, "a_b": false, "a/b": false, "..": false, "a.b": false,
	} {
		if guest.ValidCopyName(name) != ok {
			t.Errorf("name %q taken = %t, want %t", name, !ok, ok)
		}
	}
}

// The walk recreates directories, symlinks and hard links with their
// owners, modes and times, clones each file once, and leaves out a pipe.
func TestCloneTreeKeepsTheTree(t *testing.T) {
	src := t.TempDir()
	then := time.Date(2020, 1, 2, 3, 4, 5, 6, time.UTC)
	for _, f := range []struct {
		path string
		mode os.FileMode
	}{{"dir/sub/file", 0o640}, {"run.sh", 0o750}} {
		if err := os.MkdirAll(filepath.Join(src, filepath.Dir(f.path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, f.path), []byte(f.path), f.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(src, "run.sh"), filepath.Join(src, "dir", "same.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../run.sh", filepath.Join(src, "dir", "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(src, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "dir", "sub"), 0o710); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"dir/link", "dir/sub/file", "dir/sub", "dir", "."} {
		ts := []unix.Timespec{unix.NsecToTimespec(then.UnixNano()), unix.NsecToTimespec(then.UnixNano())}
		if err := unix.UtimesNanoAt(unix.AT_FDCWD, filepath.Join(src, p), ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	dst := filepath.Join(t.TempDir(), "copy")
	clones := 0
	if err = cloneTree(t.Context(), root, dst, func(out, in *os.File) error { clones++; return byteCopy(out, in) }); err != nil {
		t.Fatal(err)
	}
	if clones != 2 {
		t.Errorf("cloned %d files, want 2: a hard link is linked, not cloned", clones)
	}
	for p, want := range map[string]string{"dir/sub/file": "dir/sub/file", "run.sh": "run.sh", "dir/same.sh": "run.sh"} {
		if got, err := os.ReadFile(filepath.Join(dst, p)); err != nil || string(got) != want {
			t.Errorf("%s holds %q: %v", p, got, err)
		}
	}
	stat := func(p string) *syscall.Stat_t {
		info, err := os.Lstat(filepath.Join(dst, p))
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t)
	}
	if stat("run.sh").Ino != stat("dir/same.sh").Ino || stat("run.sh").Nlink != 2 {
		t.Errorf("the hard links are not one file in the copy")
	}
	for p, mode := range map[string]uint32{"dir/sub/file": 0o640, "run.sh": 0o750, "dir/sub": 0o710, "dir": 0o755} {
		if got := stat(p).Mode & 0o7777; got != mode {
			t.Errorf("%s has mode %o, want %o", p, got, mode)
		}
	}
	for _, p := range []string{"dir/link", "dir/sub/file", "dir/sub", "dir", "."} {
		if got := time.Unix(stat(p).Mtim.Unix()); !got.Equal(then) {
			t.Errorf("%s was modified at %v, want %v", p, got, then)
		}
	}
	if target, err := os.Readlink(filepath.Join(dst, "dir", "link")); err != nil || target != "../run.sh" {
		t.Errorf("the symlink points at %q: %v", target, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "pipe")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the pipe was copied: %v", err)
	}
}

// A filesystem that cannot clone fails the walk at its first file, with
// the error a refusal is told by.
func TestCloneTreeStopsWhereAFileCannotBeCloned(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	err = cloneTree(t.Context(), root, filepath.Join(t.TempDir(), "copy"), func(*os.File, *os.File) error { return unix.EOPNOTSUPP })
	if !errors.Is(err, unix.EOPNOTSUPP) {
		t.Fatalf("the walk answered %v, want EOPNOTSUPP", err)
	}
}

// A checkout disk that cannot clone is refused, in the words the agent
// reads, before anything is made on it.
func TestCopyAddRefusesADiskThatCannotCloneBeforeAnyWrite(t *testing.T) {
	s, _ := newCopyService(t)
	disk := filepath.Join(s.disks, copyKey)
	if canClone(disk) {
		t.Skip("the test's folder is on XFS")
	}
	_, err := s.CopyAdd(testContext(t), &guestpb.CopyAddRequest{Key: copyKey, Name: "review"})
	if st := status.Convert(err); st.Code() != codes.FailedPrecondition || st.Message() != errNoClones {
		t.Fatalf("CopyAdd answered %v", err)
	}
	for _, dir := range []string{copiesDir, copyingDir} {
		if _, statErr := os.Lstat(filepath.Join(disk, dir)); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the refusal left %s: %v", dir, statErr)
		}
	}
}

// A copy's commits reach the checkout: a branch it lacks lands as that
// branch, one it can fast-forward moves, and a diverged branch, the
// checked-out branch and a detached HEAD are kept beside them. What the
// checkout already reaches is left alone.
func TestKeepCopyTakesEveryCommitOfTheCopy(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	runGit(t, main, "branch", "ff")
	runGit(t, main, "branch", "diverged")
	runGit(t, main, "branch", "untouched")
	dir := placeCopy(t, s, "a", "main-a")
	fresh := commitFile(t, dir, "fresh.txt", "fresh")
	runGit(t, dir, "switch", "--quiet", "ff")
	ff := commitFile(t, dir, "ff.txt", "ff")
	runGit(t, dir, "switch", "--quiet", "diverged")
	diverged := commitFile(t, dir, "diverged.txt", "copy")
	runGit(t, dir, "switch", "--quiet", "main")
	ahead := commitFile(t, dir, "ahead.txt", "ahead")
	runGit(t, dir, "switch", "--quiet", "--detach")
	detached := commitFile(t, dir, "detached.txt", "detached")
	runGit(t, main, "switch", "--quiet", "diverged")
	commitFile(t, main, "diverged.txt", "main")
	runGit(t, main, "switch", "--quiet", "main")

	kept := keepAll(t, main, dir, "a")
	got := map[string]string{}
	for _, k := range kept {
		got[k.GetBranch()] = k.GetRef() + " " + k.GetCommit()
	}
	want := map[string]string{
		"main-a":   "refs/heads/main-a " + fresh,
		"ff":       "refs/heads/ff " + ff,
		"diverged": keptCopies + "a/diverged " + diverged,
		"main":     keptCopies + "a/main " + ahead,
		"HEAD":     keptCopies + "a/HEAD " + detached,
	}
	if len(got) != len(want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	for branch, w := range want {
		ref, commit, _ := strings.Cut(w, " ")
		if got[branch] != w || runGit(t, main, "rev-parse", ref) != commit {
			t.Errorf("branch %s kept as %q, want %q", branch, got[branch], w)
		}
	}
	if !copyHeld(ctx, main, dir, []string{dir}) {
		t.Error("the checkout does not hold the copy it took every commit of")
	}
	commitFile(t, dir, "later.txt", "later")
	if copyHeld(ctx, main, dir, []string{dir}) {
		t.Error("a commit made after the keep counts as held")
	}
}

// Remove refuses uncommitted files unless discard, keeps the copy's
// branch, and deletes it; a copy that is not there is not found.
func TestCopyRemoveKeepsTheBranchFirst(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "b", "main-b")
	commit := commitFile(t, dir, "b.txt", "b")
	if err := os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "b"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "--discard") {
		t.Fatalf("remove of a copy with uncommitted files answered %v", err)
	}
	reply, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "b", Discard: true})
	if err != nil {
		t.Fatal(err)
	}
	if kept := reply.GetKept(); len(kept) != 1 || kept[0].GetRef() != "refs/heads/main-b" || runGit(t, main, "rev-parse", "main-b") != commit {
		t.Errorf("remove kept %v", kept)
	}
	if _, err = os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if _, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "b"}); status.Code(err) != codes.NotFound {
		t.Errorf("remove of a removed copy answered %v", err)
	}
}

// The end's collect commits a copy's files on its branch, by the author
// given, and the checkout takes the branch; a copy it cannot collect is
// what Uncarried names.
func TestCopyCollectCommitsAndKeepsEachCopy(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "c", "main-c")
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := placeCopy(t, s, "d", "main-d")
	if err := os.RemoveAll(filepath.Join(broken, ".git")); err != nil {
		t.Fatal(err)
	}
	if found, err := s.uncarriedCopies(ctx, copyKey, false); err != nil || len(found) != 2 {
		t.Fatalf("before the collect Uncarried names %v: %v", found, err)
	}
	_, err := s.CopyCollect(ctx, &guestpb.CopyCollectRequest{Key: copyKey, Message: "wip: a task", AuthorName: "A Member", AuthorEmail: "member@example.test"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `copy "d"`) {
		t.Fatalf("the collect answered %v, want copy d's failure", err)
	}
	if got := runGit(t, main, "log", "-1", "--format=%s %an <%ae>", "main-c"); got != "wip: a task A Member <member@example.test>" {
		t.Errorf("the checkout's main-c is at %q", got)
	}
	if changed := runGit(t, dir, "status", "--porcelain"); changed != "" {
		t.Errorf("the collected copy still has %q", changed)
	}
	found, err := s.uncarriedCopies(ctx, copyKey, false)
	if err != nil || len(found) != 1 || found[0] != (gitengine.UncarriedWork{Kind: gitengine.UncarriedCopy, Name: "d"}) {
		t.Errorf("after the collect Uncarried names %v: %v", found, err)
	}
}

// On an XFS checkout disk a copy clones every file: it holds next to
// nothing of its own until it writes, and what it writes is its alone.
// The session sees it through the bind the guest makes.
func TestAProofNamesACopyWithFilesACommitPassesOver(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, dir string){
		"": func(*testing.T, string) {},
		"an ignored file": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("NOTE=1"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a change the index hides": func(t *testing.T, dir string) {
			runGit(t, dir, "update-index", "--assume-unchanged", ".gitignore")
			if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\n.env\n# edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			s, main := newCopyService(t)
			commitFile(t, main, ".gitignore", "node_modules/\n.env\n")
			dir := placeCopy(t, s, "c", "main-c")
			if err := os.RemoveAll(filepath.Join(dir, "node_modules")); err != nil {
				t.Fatal(err)
			}
			keepAll(t, main, dir, "c")
			change(t, dir)
			if found, err := s.uncarriedCopies(ctx, copyKey, false); err != nil || len(found) != 0 {
				t.Fatalf("an ordinary end's check names %v, %v", found, err)
			}
			found, err := s.uncarriedCopies(ctx, copyKey, true)
			if err != nil || (len(found) == 1 && found[0].Name == "c") != (name != "") {
				t.Fatalf("the proof names %v, %v", found, err)
			}
		})
	}
}

func TestCopiesShareTheCheckoutsBlocksOnXFS(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		t.Skip("needs mkfs.xfs")
	}
	ctx := testContext(t)
	dir := t.TempDir()
	img, disk := filepath.Join(dir, "disk.img"), filepath.Join(dir, "disks", copyKey)
	if err := os.MkdirAll(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("truncate", "-s", "512M", img)
	run("mkfs.xfs", "-q", "-m", "reflink=1", img)
	loop := run("losetup", "--find", "--show", img)
	t.Cleanup(func() { run("losetup", "--detach", loop) })
	run("mount", "-o", "nouuid,discard", loop, disk)
	main := filepath.Join(disk, gitengine.PreparedDir)
	t.Cleanup(func() {
		_ = unix.Unmount(main+copiesSuffix, unix.MNT_DETACH)
		run("umount", disk)
	})
	if err := os.MkdirAll(filepath.Join(main, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 32<<20)
	for i := range big {
		big[i] = byte(i * 7)
	}
	if err := os.WriteFile(filepath.Join(main, "node_modules", "big"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "init", "--quiet", "--initial-branch=main")
	runGit(t, main, "add", "-A")
	runGit(t, main, "commit", "--quiet", "-m", "first")
	s := &gitService{disks: filepath.Dir(disk), targets: map[string]string{copyKey: main}, workspaces: map[string]domain.WorkspaceID{copyKey: "ws"}, showCopies: bindCopies, syncFS: syncFilesystem}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.CopyAdd(ended, &guestpb.CopyAddRequest{Key: copyKey, Name: "ended"}); status.Code(err) != codes.Canceled {
		t.Errorf("an add whose call ended answered %v", err)
	}
	if _, err := os.Lstat(filepath.Join(disk, copiesDir, "ended")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an add whose call ended left its copy: %v", err)
	}
	c, err := s.CopyAdd(ctx, &guestpb.CopyAddRequest{Key: copyKey, Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if c.GetPath() != main+"-copies/one" || c.GetBranch() != "main-one" || c.GetUncommitted() || c.GetOwnBytes() > 1<<20 {
		t.Fatalf("the new copy is %v", c)
	}
	if got, readErr := os.ReadFile(filepath.Join(c.GetPath(), "node_modules", "big")); readErr != nil || string(got) != string(big) {
		t.Fatalf("the copy's ignored file differs: %v", readErr)
	}
	f, err := os.OpenFile(filepath.Join(c.GetPath(), "node_modules", "big"), os.O_WRONLY, 0)
	if err == nil {
		_, err = f.WriteAt(make([]byte, 4<<20), 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.CopyList(ctx, &guestpb.CopyListRequest{Key: copyKey})
	if err != nil {
		t.Fatal(err)
	}
	if !list.GetClones() || len(list.GetCopies()) != 1 || list.GetCopies()[0].GetOwnBytes() < 4<<20 || list.GetCopies()[0].GetOwnBytes() > 8<<20 {
		t.Fatalf("the list is %v, want one copy that holds its 4 MiB alone", list)
	}
	if got, readErr := os.ReadFile(filepath.Join(main, "node_modules", "big")); readErr != nil || string(got) != string(big) {
		t.Fatalf("a write in the copy changed the checkout: %v", readErr)
	}
	for _, again := range []*guestpb.CopyAddRequest{{Key: copyKey, Name: "one"}, {Key: copyKey, Name: "two", Branch: "main"}} {
		if _, err = s.CopyAdd(ctx, again); status.Code(err) != codes.AlreadyExists {
			t.Errorf("CopyAdd %v answered %v", again, err)
		}
	}
	commit := commitFile(t, c.GetPath(), "work.txt", "work")
	reply, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.GetKept()) != 1 || runGit(t, main, "rev-parse", "main-one") != commit {
		t.Errorf("remove kept %v", reply.GetKept())
	}
}

// The end's check names a copy whose work its checkout does not hold, so
// the checkout's disk stays. Once the collect gave the checkout the copy's
// commits, as a branch of its own or kept beside one it has elsewhere, the
// end saves them as it saves any local branch and the disk goes.
func TestAnUncollectedCopyKeepsTheCheckoutDisk(t *testing.T) {
	for _, tc := range []struct {
		name string
		// collect runs the end's collect; taken is the checkout's branch
		// the copy lands on first, so the copy's goes beside it.
		collect, taken bool
		saved          string
	}{
		{name: "not collected"},
		{name: "collected", collect: true, saved: "side-x"},
		{name: "collected beside the checkout's branch", collect: true, taken: true, saved: "cloudfield/copies/x/side-x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disks := t.TempDir()
			p := newGitPairOn(t, func(g *gitService) guestpb.GitServer {
				g.disks, g.showCopies = disks, linkCopies
				return g
			}, nil)
			ctx := testContext(t)
			dir := placeCopyOf(t, p.git, string(testRun), "x", "side-x")
			commitFile(t, dir, "x.txt", "x")
			if err := os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("draft"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.taken {
				runGit(t, p.checkout, "switch", "--quiet", "-c", "side-x")
				commitFile(t, p.checkout, "main.txt", "main")
				runGit(t, p.checkout, "switch", "--quiet", "-")
			}
			if tc.collect {
				if err := p.host.CollectCopies(ctx, testRun, "wip: a task", removalAuthor); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil)
			_, _ = p.host.PublishRunBranch(ctx, testRun)
			_ = p.host.CheckUncarried(ctx, testRun)
			p.gone.Store(true)
			err := p.host.RemoveRunCheckout(context.WithoutCancel(ctx), testRun)
			_, statErr := os.Stat(p.hostDisk())
			if !tc.collect {
				if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), `working copy "x"`) || statErr != nil {
					t.Fatalf("removal = %v with the disk's stat %v; want it kept for the copy", err, statErr)
				}
				return
			}
			if err != nil || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("removal = %v with the disk's stat %v; want it gone", err, statErr)
			}
			saved, err := p.host.SavedBranches(ctx, testWorkspace, testRun)
			if err != nil || !slices.ContainsFunc(saved, func(b gitengine.SavedBranch) bool { return b.Branch == tc.saved }) {
				t.Fatalf("saved branches %v: %v; want %s", saved, err, tc.saved)
			}
		})
	}
}

// keepAll keeps every commit of the copy name at dir in the checkout at
// main, as a removal does.
func keepAll(t *testing.T, main, dir, name string) []*guestpb.KeptBranch {
	t.Helper()
	refs, err := copyRefs(t.Context(), main, dir)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := keepCopy(t.Context(), main, dir, name, refs)
	if err != nil {
		t.Fatal(err)
	}
	return kept
}

// A copy made again under a name whose earlier life left a kept commit
// keeps its own beside it, never over it, unless its commit descends from
// the kept one.
func TestAKeptCommitIsNeverWrittenOver(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	base := runGit(t, main, "rev-parse", "HEAD")
	var heads []string
	for i, from := range []string{base, base, ""} {
		dir := placeCopy(t, s, "a", fmt.Sprintf("life-%d", i))
		if from == "" {
			from = heads[1]
		}
		runGit(t, dir, "switch", "--quiet", "--detach", from)
		heads = append(heads, commitFile(t, dir, "f.txt", strconv.Itoa(i)))
		if _, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "a"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := runGit(t, main, "rev-parse", keptCopies+"a/HEAD", keptCopies+"a/HEAD-2"); got != heads[0]+"\n"+heads[2] {
		t.Errorf("the kept HEADs are %q, want the first life's and the third's, which descends from the second's", got)
	}
}

// A copy's stash entries, tags and other refs reach the checkout, each
// under its own name, and until they do the copy is not held; a stash
// entry the checkout has of its own is not kept again.
func TestACopysStashesAndTagsAreKept(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("node_modules/\nmine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "stash", "--quiet")
	dir := placeCopy(t, s, "s", "main-s")
	tagged := commitFile(t, dir, "tagged.txt", "tagged")
	runGit(t, dir, "tag", "-a", "-m", "a release", "v1")
	runGit(t, dir, "reset", "--quiet", "--hard", "HEAD~1")
	var stashes []string
	for _, text := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(dir, "README"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "stash", "push", "--quiet", "--include-untracked")
		stashes = append([]string{runGit(t, dir, "rev-parse", "refs/stash")}, stashes...)
	}
	if copyHeld(ctx, main, dir, []string{dir}) {
		t.Fatal("a copy whose stash and tag the checkout lacks counts as held")
	}
	if _, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "s"}); err != nil {
		t.Fatal(err)
	}
	want := keptCopies + "s/stash/0 " + stashes[0] + "\n" + keptCopies + "s/stash/1 " + stashes[1] + "\n" + keptCopies + "s/tags/v1 " + tagged
	if got := runGit(t, main, "for-each-ref", "--format=%(refname) %(objectname)", keptCopies); got != want {
		t.Errorf("the checkout keeps\n%s\nwant\n%s", got, want)
	}
}

// A removal takes the copy out of the session's sight before it reads it,
// so a file written by the copy's path meanwhile is refused, not deleted
// with the copy. The clean filter git runs during the removal's check
// writes it.
func TestCopyRemoveTakesTheCopyOutOfSightFirst(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	if err := os.WriteFile(filepath.Join(main, ".gitattributes"), []byte("probe.txt filter=probe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "add", ".gitattributes")
	commitFile(t, main, "probe.txt", "probe")
	dir := placeCopy(t, s, "w", "main-w")
	scratch := t.TempDir()
	out, script := filepath.Join(scratch, "out"), filepath.Join(scratch, "probe")
	probe := "#!/bin/sh\nif echo late > '" + dir + "/late.txt' 2>/dev/null; then echo wrote >> '" + out + "'; else echo refused >> '" + out + "'; fi\nexec cat\n"
	if err := os.WriteFile(script, []byte(probe), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "config", "filter.probe.clean", script)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "probe.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "w"}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || !strings.Contains(string(got), "refused") || strings.Contains(string(got), "wrote") {
		t.Fatalf("a write by the copy's path during the removal: %q, %v; want it refused", got, err)
	}
}

// A copy that cannot be read is listed as broken beside the others,
// refused by a removal without discard, which says why and leaves it, and
// deleted by one with discard.
func TestABrokenCopyIsListedAndRemovedWithDiscard(t *testing.T) {
	ctx := testContext(t)
	s, _ := newCopyService(t)
	placeCopy(t, s, "fine", "main-fine")
	bad := placeCopy(t, s, "bad", "main-bad")
	if err := os.RemoveAll(filepath.Join(bad, ".git")); err != nil {
		t.Fatal(err)
	}
	list, err := s.CopyList(ctx, &guestpb.CopyListRequest{Key: copyKey})
	if err != nil {
		t.Fatal(err)
	}
	if c := list.GetCopies(); len(c) != 2 || c[0].GetName() != "bad" || c[0].GetBroken() != errNoRepo.Error() {
		t.Fatalf("the list is %v, want the broken copy beside the other", c)
	} else if c[1].GetBroken() != "" {
		t.Skipf("this filesystem cannot count own bytes: %s", c[1].GetBroken())
	}
	_, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "bad"})
	if msg := status.Convert(err).Message(); status.Code(err) != codes.FailedPrecondition || !strings.Contains(msg, "no .git folder") || !strings.Contains(msg, "--discard") {
		t.Fatalf("remove of a broken copy answered %v", err)
	}
	if _, err = os.Lstat(bad); err != nil {
		t.Fatalf("the refused removal did not put the copy back: %v", err)
	}
	if _, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "bad", Discard: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the broken copy is still there: %v", err)
	}
}

// Two copies are never on one branch.
func TestACopysBranchIsItsOwn(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	placeCopy(t, s, "a", "shared")
	copies := filepath.Join(s.disks, copyKey, copiesDir)
	if _, err := copyBranch(ctx, main, copies, "b", "shared"); status.Code(err) != codes.AlreadyExists || !strings.Contains(err.Error(), "copy a is on branch shared") {
		t.Errorf("a second copy on the first's branch: %v", err)
	}
	if branch, err := copyBranch(ctx, main, copies, "b", ""); err != nil || branch != "main-b" {
		t.Errorf("a copy on a branch of its own: %q, %v", branch, err)
	}
}

// A file with several names counts its bytes once.
func TestOwnBytesCountAFileOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 64<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "f"), filepath.Join(dir, "g")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	own, err := ownBytes(t.Context(), root)
	if errors.Is(err, unix.EOPNOTSUPP) {
		t.Skip("this filesystem has no FIEMAP")
	}
	if err != nil || own != 64<<10 {
		t.Fatalf("own bytes %d, %v; want the file's 65536 once", own, err)
	}
}

// A call that ends stops its walk, and one that waits for another call on
// the copies gives up when it ends.
func TestCopyCallsStopWhenTheyEnd(t *testing.T) {
	s, main := newCopyService(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	root, err := os.OpenRoot(main)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err = cloneTree(ended, root, filepath.Join(t.TempDir(), "copy"), byteCopy); !errors.Is(err, context.Canceled) {
		t.Errorf("the clone walk of an ended call: %v", err)
	}
	if _, err = ownBytes(ended, root); !errors.Is(err, context.Canceled) {
		t.Errorf("the own bytes walk of an ended call: %v", err)
	}
	if err = s.copying.lock(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.copying.unlock()
	waiting, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if _, err = s.CopyList(waiting, &guestpb.CopyListRequest{Key: copyKey}); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("a list behind a running call answered %v", err)
	}
}

// manyTags tags the commit at in the repository at dir n times.
func manyTags(t *testing.T, dir, at string, n int) {
	t.Helper()
	var lines strings.Builder
	for i := range n {
		fmt.Fprintf(&lines, "create refs/tags/t%d %s\n", i, at)
	}
	cmd := exec.Command("git", "-C", dir, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(lines.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tag: %v: %s", err, out)
	}
}

// A discard of a copy git can read keeps its commits: an unborn branch,
// as after git switch --orphan, holds none, and every other ref is kept.
// Only a copy without a repository is let go without a keep; any other
// failure to keep leaves the copy, here more refs than one keep takes.
func TestADiscardKeepsTheCommitsOfACopyItCanRead(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "o", "main-o")
	made := commitFile(t, dir, "o.txt", "o")
	runGit(t, dir, "checkout", "--quiet", "--orphan", "docs")
	reply, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "o", Discard: true})
	if err != nil {
		t.Fatal(err)
	}
	if kept := reply.GetKept(); len(kept) != 1 || kept[0].GetRef() != "refs/heads/main-o" || runGit(t, main, "rev-parse", "main-o") != made {
		t.Fatalf("the discard kept %v, want main-o at %s", kept, made)
	}
	dir = placeCopy(t, s, "m", "main-m")
	manyTags(t, dir, commitFile(t, dir, "m.txt", "m"), maxCopyRefs+1)
	if _, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "m", Discard: true}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "stays") {
		t.Fatalf("a discard that cannot keep answered %v", err)
	}
	if _, err = os.Lstat(dir); err != nil {
		t.Fatalf("the copy that could not be kept is gone: %v", err)
	}
}

// What origin has, as the copy's own remote-tracking refs of origin say,
// is neither kept nor counted: a fetch in a copy brings every tag.
func TestTagsOriginHasAreNotKept(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "t", "main-t")
	fetched := commitFile(t, dir, "upstream.txt", "upstream")
	runGit(t, dir, "update-ref", "refs/remotes/origin/main", fetched)
	runGit(t, dir, "reset", "--quiet", "--hard", "HEAD~1")
	manyTags(t, dir, fetched, maxCopyRefs+1)
	if !copyHeld(ctx, main, dir, []string{dir}) {
		t.Fatal("a copy whose tags only origin's commits has counts as not held")
	}
	reply, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "t"})
	if err != nil || len(reply.GetKept()) != 0 {
		t.Fatalf("remove kept %v: %v; want nothing", reply.GetKept(), err)
	}
	if got := runGit(t, main, "for-each-ref", keptCopies); got != "" {
		t.Errorf("the checkout keeps %s", got)
	}
}

// A call that ended before the branch is named is answered as ended, not
// as a name git refuses.
func TestAnEndedCallIsNotABadBranchName(t *testing.T) {
	s, main := newCopyService(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := copyBranch(ended, main, filepath.Join(s.disks, copyKey, copiesDir), "x", ""); status.Code(err) != codes.Canceled {
		t.Fatalf("copyBranch of an ended call: %v", err)
	}
}

// A removal writes the checkout's filesystem to disk after the keep and
// before it deletes the copy, and puts the copy back when it cannot; the
// end's collect writes it too.
func TestCopiesWriteTheKeepToDisk(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "d", "main-d")
	made := commitFile(t, dir, "d.txt", "d")
	var synced []string
	s.syncFS = func(at string) error {
		_, statErr := os.Lstat(filepath.Join(s.disks, copyKey, copiesDir, removingDir))
		synced = append(synced, fmt.Sprintf("%s kept=%t hidden=%t", at, runGitQuiet(main, "rev-parse", "main-d") == made, statErr == nil))
		return errors.New("disk gone")
	}
	if _, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "d"}); err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("a removal whose keep cannot reach the disk answered %v", err)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("the copy is gone though its keep is not on disk: %v", err)
	}
	if _, err := s.CopyCollect(ctx, &guestpb.CopyCollectRequest{Key: copyKey, Message: "wip", AuthorName: "A", AuthorEmail: "a@example.test"}); err == nil {
		t.Fatal("a collect whose keep cannot reach the disk succeeded")
	}
	if len(synced) != 2 || synced[0] != main+" kept=true hidden=true" || !strings.HasPrefix(synced[1], main+" kept=true") {
		t.Fatalf("synced %q, want the checkout after each keep, the copy not yet deleted", synced)
	}
}

// A copy whose submodule holds a commit of its own, recorded in the copy,
// keeps that commit only in the copy's .git/modules: neither a removal nor
// the end's collect counts it as kept, and --discard deletes the copy as
// asked.
func TestACopysSubmoduleCommitIsNotLetGo(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	upstream := t.TempDir()
	runGit(t, upstream, "init", "--quiet", "--initial-branch=main")
	commitFile(t, upstream, "a.txt", "a")
	runGit(t, main, "-c", "protocol.file.allow=always", "submodule", "add", "--quiet", upstream, "sub")
	runGit(t, main, "commit", "--quiet", "-m", "sub")
	dir := placeCopy(t, s, "s", "main-s")
	commitFile(t, filepath.Join(dir, "sub"), "b.txt", "b")
	runGit(t, dir, "add", "sub")
	runGit(t, dir, "commit", "--quiet", "-m", "record sub")
	if copyHeld(ctx, main, dir, s.copyHomes(copyKey, "s")) {
		t.Error("the end counts a copy whose submodule commit is in it alone as held")
	}
	if _, err := s.CopyCollect(ctx, &guestpb.CopyCollectRequest{Key: copyKey, Message: "wip", AuthorName: "A", AuthorEmail: "a@example.test"}); err == nil || !strings.Contains(err.Error(), `nested repository "sub" holds commits`) {
		t.Errorf("the collect of the copy answered %v", err)
	}
	_, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "s"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `nested repository "sub" holds commits`) {
		t.Fatalf("remove of a copy whose submodule holds a commit answered %v", err)
	}
	if _, err = os.Lstat(filepath.Join(dir, "sub", "b.txt")); err != nil {
		t.Fatalf("the refused removal did not put the copy back: %v", err)
	}
	if _, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "s", Discard: true}); err != nil {
		t.Fatal(err)
	}
}

// A linked worktree in a copy, here under an ignored folder, with a
// commit on a detached HEAD and a file no commit holds, is work a
// removal refuses to delete and the end does not count as held.
func TestACopysLinkedWorktreeIsNotLetGo(t *testing.T) {
	ctx := testContext(t)
	s, main := newCopyService(t)
	dir := placeCopy(t, s, "w", "main-w")
	runGit(t, dir, "worktree", "add", "--quiet", "--detach", "node_modules/wt")
	tree := filepath.Join(dir, "node_modules", "wt")
	made := commitFile(t, tree, "w.txt", "w")
	if err := os.WriteFile(filepath.Join(tree, "draft.txt"), []byte("draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	if copyHeld(ctx, main, dir, s.copyHomes(copyKey, "w")) {
		t.Error("the end counts a copy whose linked worktree holds work as held")
	}
	_, err := s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "w"})
	msg := status.Convert(err).Message()
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(msg, `linked worktree "wt" at `+made) || !strings.Contains(msg, `linked worktree "wt" has uncommitted files`) {
		t.Fatalf("remove of a copy whose linked worktree holds work answered %v", err)
	}
	if _, err = os.Lstat(filepath.Join(tree, "draft.txt")); err != nil {
		t.Fatalf("the refused removal did not put the copy back: %v", err)
	}
	if _, err = s.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: copyKey, Name: "w", Discard: true}); err != nil {
		t.Fatal(err)
	}
}
