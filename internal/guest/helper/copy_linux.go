package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A working copy is copies/<name> on a checkout's disk, beside the checkout
// (engineering/vm-guest.md#working-copies): a clone of every file of the
// checkout, which shares the checkout's blocks until one side writes them.
// The folder is the record; the session sees copies/ at the checkout's
// target with copiesSuffix added.
const (
	copiesDir = "copies"
	// copyingDir holds a copy while it is made and while it is deleted,
	// out of the session's reach.
	copyingDir   = "copying"
	copiesSuffix = "-copies"
	// removingDir, in copies/, holds a copy a removal took out of the
	// session's sight, as <random>-<name>: the session cannot list it, and
	// the copy's owner, as whom git runs, can still reach it.
	removingDir = ".removing"
	// keptCopies is where a checkout keeps a copy's commits it cannot take
	// as its own branch: keptCopies + <copy>/<what the copy held>.
	keptCopies = "refs/cloudfield/copies/"
	// maxCopyRefs bounds the refs and stash entries of a copy one keep reads.
	maxCopyRefs = 1024
)

// errNoClones is the refusal of a copy on a disk whose filesystem cannot
// clone files.
const errNoClones = "this session's checkout disk cannot make cheap copies (it was made before working copies existed); a new session's can"

// errNoRepo is a copy whose .git folder is gone.
var errNoRepo = errors.New("it has no .git folder")

// copyLock serializes the calls on working copies. A call whose context
// ends while it waits gives up, so one long call does not take the time of
// those behind it.
type copyLock struct {
	once sync.Once
	held chan struct{}
}

func (l *copyLock) lock(ctx context.Context) error {
	l.once.Do(func() { l.held = make(chan struct{}, 1) })
	select {
	case l.held <- struct{}{}:
		return nil
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func (l *copyLock) unlock() { <-l.held }

// enterCopies takes the copy lock for key's checkout and puts back what a
// call a restart cut short left: a copy a removal took out of sight
// returns, and a copy half made or half deleted goes.
func (s *gitService) enterCopies(ctx context.Context, key string) (func(), error) {
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	if err := s.copying.lock(ctx); err != nil {
		return nil, err
	}
	disk := filepath.Join(s.disks, key)
	hidden := filepath.Join(disk, copiesDir, removingDir)
	entries, err := os.ReadDir(hidden)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, e := range entries {
		if _, name, ok := strings.Cut(e.Name(), "-"); ok && err == nil {
			err = os.Rename(filepath.Join(hidden, e.Name()), filepath.Join(disk, copiesDir, name))
		}
	}
	if err == nil {
		err = os.RemoveAll(filepath.Join(disk, copyingDir))
	}
	if err != nil {
		s.copying.unlock()
		return nil, status.Errorf(codes.Internal, "put back what an earlier copy call left: %v", err)
	}
	return s.copying.unlock, nil
}

func (s *gitService) CopyAdd(ctx context.Context, req *guestpb.CopyAddRequest) (*guestpb.Copy, error) {
	key, name := req.GetKey(), req.GetName()
	if !guest.ValidCopyName(name) {
		return nil, status.Errorf(codes.InvalidArgument, "copy name %q is not 1 to 32 lowercase letters, digits and -, starting with a letter or digit", name)
	}
	release, err := s.enterCopies(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	disk, main := filepath.Join(s.disks, key), s.target(key)
	if !canClone(disk) {
		return nil, status.Error(codes.FailedPrecondition, errNoClones)
	}
	copies := filepath.Join(disk, copiesDir)
	if _, err = os.Lstat(filepath.Join(copies, name)); err == nil {
		return nil, status.Errorf(codes.AlreadyExists, "copy %q exists", name)
	}
	branch, err := copyBranch(ctx, main, copies, name, req.GetBranch())
	if err != nil {
		return nil, err
	}
	making := filepath.Join(disk, copyingDir)
	if err = os.Mkdir(making, 0o700); err != nil {
		return nil, status.Errorf(codes.Internal, "make room for copy %q: %v", name, err)
	}
	made := filepath.Join(making, name)
	src, err := os.OpenRoot(filepath.Join(disk, gitengine.PreparedDir))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "open the checkout: %v", err)
	}
	err = cloneTree(ctx, src, made, cloneFile)
	_ = src.Close()
	if err == nil {
		// Past this the copy is the session's: a call that ended before it
		// leaves nothing.
		err = ctx.Err()
	}
	if err != nil {
		_ = os.RemoveAll(made)
		switch {
		case errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV):
			return nil, status.Error(codes.FailedPrecondition, errNoClones)
		case ctx.Err() != nil:
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Errorf(codes.Internal, "copy the checkout: %v", err)
	}
	if err = os.Mkdir(copies, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, status.Errorf(codes.Internal, "make the copies folder: %v", err)
	}
	if err = os.Rename(made, filepath.Join(copies, name)); err != nil {
		_ = os.RemoveAll(made)
		return nil, status.Errorf(codes.Internal, "place copy %q: %v", name, err)
	}
	shown := main + copiesSuffix
	if err = s.showCopies(copies, shown); err == nil {
		err = ownerGit(ctx, filepath.Join(shown, name), nil, "switch", "--quiet", "-c", branch)
	}
	if err != nil {
		_ = os.RemoveAll(filepath.Join(copies, name))
		return nil, status.Errorf(codes.Internal, "start branch %s in copy %q: %v", branch, name, err)
	}
	c, err := describeCopy(ctx, copies, shown, name)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read copy %q: %v", name, err)
	}
	return c, nil
}

// copyBranch is the branch a new copy name of the checkout at main starts:
// branch, or else main's branch and name joined by "-", or name on a
// detached HEAD. Neither main nor a copy in copies may be on it.
func copyBranch(ctx context.Context, main, copies, name, branch string) (string, error) {
	if branch == "" {
		branch = name
		if current, err := ownerGitOutput(ctx, main, nil, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(current) + "-" + name
		}
	}
	refused := strings.HasPrefix(branch, "-") || ownerGit(ctx, main, nil, "check-ref-format", "refs/heads/"+branch) != nil
	if err := ctx.Err(); err != nil {
		return "", status.FromContextError(err).Err()
	}
	if refused {
		return "", status.Errorf(codes.InvalidArgument, "%q is not a branch name git takes", branch)
	}
	at, _, err := refAt(ctx, main, "refs/heads/"+branch)
	if err != nil {
		return "", status.Errorf(codes.Internal, "read the checkout's branches: %v", err)
	}
	if at != "" {
		return "", status.Errorf(codes.AlreadyExists, "the checkout has a branch %s already: name another", branch)
	}
	other, err := copyOnBranch(copies, branch)
	if err != nil {
		return "", status.Errorf(codes.Internal, "read the copies' branches: %v", err)
	}
	if other != "" {
		return "", status.Errorf(codes.AlreadyExists, "copy %s is on branch %s already: name another", other, branch)
	}
	return branch, nil
}

// copyOnBranch names the copy in copies whose HEAD is on branch, if any. It
// reads each HEAD as data, beneath copies.
func copyOnBranch(copies, branch string) (string, error) {
	names, err := copyNames(filepath.Dir(copies))
	if err != nil || len(names) == 0 {
		return "", err
	}
	root, err := os.OpenRoot(copies)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	want := "ref: refs/heads/" + branch + "\n"
	for _, name := range names {
		f, err := root.OpenFile(name+"/.git/HEAD", os.O_RDONLY|unix.O_NONBLOCK, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		head := make([]byte, len(want)+1)
		n, _ := io.ReadFull(f, head)
		_ = f.Close()
		if string(head[:n]) == want {
			return name, nil
		}
	}
	return "", nil
}

// canClone reports whether the filesystem of dir is XFS, the one a
// checkout disk that clones files has.
func canClone(dir string) bool {
	var st unix.Statfs_t
	return unix.Statfs(dir, &st) == nil && st.Type == unix.XFS_SUPER_MAGIC
}

func cloneFile(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}

// cloneTree makes dst, which must not exist, hold every directory, symlink
// and regular file under src, with their owners, modes, times and hard
// links; clone gives each regular file its content. A socket, device or
// pipe holds nothing a copy needs and is left out, and so is an entry the
// session removed meanwhile. dst is the guest's own, out of the session's
// reach; src is the session's, read beneath its root. It stops once ctx
// ends.
func cloneTree(ctx context.Context, src *os.Root, dst string, clone func(dst, src *os.File) error) error {
	type dir struct {
		path string
		st   *syscall.Stat_t
	}
	var dirs []dir
	links := map[uint64]string{}
	entry := func(name string, d fs.DirEntry) error {
		to := filepath.Join(dst, name)
		if d.Type().IsRegular() {
			return cloneRegular(src, name, to, links, clone)
		}
		if !d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		if d.IsDir() {
			dirs = append(dirs, dir{to, st})
			return os.Mkdir(to, 0o700)
		}
		target, err := src.Readlink(name)
		if err == nil {
			err = os.Symlink(target, to)
		}
		if err != nil {
			return err
		}
		return keepAttributes(to, st, false)
	}
	err := fs.WalkDir(src.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = entry(name, d)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	// Last and deepest first: an entry made in a directory changes its times.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = keepAttributes(dirs[i].path, dirs[i].st, true); err != nil {
			return err
		}
	}
	return nil
}

func cloneRegular(src *os.Root, name, to string, links map[uint64]string, clone func(dst, src *os.File) error) error {
	// A pipe put in the file's place must not hold the open up.
	in, err := src.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Nlink > 1 {
		if first, ok := links[st.Ino]; ok {
			return os.Link(first, to)
		}
		links[st.Ino] = to
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = clone(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("clone %s: %w", name, err)
	}
	if err = out.Close(); err != nil {
		return err
	}
	return keepAttributes(to, st, true)
}

// keepAttributes gives path the owner, the mode unless mode is false, as
// for a symlink, and the times of st, in that order: a change of owner
// clears set-id bits.
func keepAttributes(path string, st *syscall.Stat_t, mode bool) error {
	if err := unix.Lchown(path, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if mode {
		if err := unix.Chmod(path, st.Mode&0o7777); err != nil {
			return err
		}
	}
	times := []unix.Timespec{{Sec: st.Atim.Sec, Nsec: st.Atim.Nsec}, {Sec: st.Mtim.Sec, Nsec: st.Mtim.Nsec}}
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, times, unix.AT_SYMLINK_NOFOLLOW)
}

// copyNames lists the copies on the checkout disk at disk.
func copyNames(disk string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(disk, copiesDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && guest.ValidCopyName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// describeCopy reads copy name as the session sees it beneath shown, and
// counts its own bytes beneath copies.
func describeCopy(ctx context.Context, copies, shown, name string) (*guestpb.Copy, error) {
	dir := filepath.Join(shown, name)
	c := &guestpb.Copy{Name: name, Path: dir}
	changed, err := copyChanged(ctx, dir)
	if err != nil {
		return nil, err
	}
	c.Uncommitted = changed
	branch, _ := ownerGitOutput(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	head, _ := ownerGitOutput(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD")
	c.Branch, c.Head = strings.TrimSpace(branch), strings.TrimSpace(head)
	root, err := os.OpenRoot(filepath.Join(copies, name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	c.OwnBytes, err = ownBytes(ctx, root)
	return c, err
}

// hasRepo reports whether dir has a .git folder: git run where it has none
// would look for a repository above it.
func hasRepo(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// copyChanged reports whether the copy at dir has files no commit holds,
// ignored files aside.
func copyChanged(ctx context.Context, dir string) (bool, error) {
	if !hasRepo(dir) {
		return false, errNoRepo
	}
	changed, err := ownerGitOutput(ctx, dir, nil, "status", "--porcelain", "--untracked-files=normal")
	return changed != "", err
}

// fsIocFiemap is FS_IOC_FIEMAP, which x/sys/unix does not name.
const fsIocFiemap = 0xc020660b

const (
	// fiemapFlagSync writes the file back first: until then a write over
	// a shared block still maps the shared block.
	fiemapFlagSync     = 0x1
	fiemapExtentLast   = 0x1
	fiemapExtentShared = 0x2000
	fiemapBatch        = 64
)

type fiemapExtent struct {
	Logical, Physical, Length uint64
	_                         [2]uint64
	Flags                     uint32
	_                         [3]uint32
}

type fiemap struct {
	Start, Length                   uint64
	Flags, MappedExtents, ExtentCnt uint32
	_                               uint32
	Extents                         [fiemapBatch]fiemapExtent
}

// ownBytes is how many bytes the regular files under root hold that no
// other file shares: their extents FIEMAP does not flag shared, once for
// each file however many names it has. A file removed meanwhile counts
// nothing. It stops once ctx ends.
func ownBytes(ctx context.Context, root *os.Root) (uint64, error) {
	var total uint64
	counted := map[[2]uint64]bool{}
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if st := info.Sys().(*syscall.Stat_t); st.Nlink > 1 {
			file := [2]uint64{st.Dev, st.Ino}
			if counted[file] {
				return nil
			}
			counted[file] = true
		}
		own, err := unsharedBytes(int(f.Fd()))
		total += own
		if err != nil {
			return fmt.Errorf("map %s: %w", name, err)
		}
		return nil
	})
	return total, err
}

func unsharedBytes(fd int) (uint64, error) {
	var own uint64
	m := fiemap{Length: math.MaxUint64, Flags: fiemapFlagSync, ExtentCnt: fiemapBatch}
	for {
		m.MappedExtents = 0
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), fsIocFiemap, uintptr(unsafe.Pointer(&m))); errno != 0 {
			return own, errno
		}
		if m.MappedExtents == 0 {
			return own, nil
		}
		for _, e := range m.Extents[:m.MappedExtents] {
			if e.Flags&fiemapExtentShared == 0 {
				own += e.Length
			}
			if e.Flags&fiemapExtentLast != 0 {
				return own, nil
			}
		}
		last := m.Extents[m.MappedExtents-1]
		m.Start = last.Logical + last.Length
	}
}

func (s *gitService) CopyList(ctx context.Context, req *guestpb.CopyListRequest) (*guestpb.CopyListReply, error) {
	key := req.GetKey()
	release, err := s.enterCopies(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	disk := filepath.Join(s.disks, key)
	reply := &guestpb.CopyListReply{Clones: canClone(disk)}
	names, err := copyNames(disk)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list the copies: %v", err)
	}
	copies, shown := filepath.Join(disk, copiesDir), s.target(key)+copiesSuffix
	for _, name := range names {
		c := &guestpb.Copy{Name: name, Path: filepath.Join(shown, name)}
		if !req.GetNamesOnly() {
			read, readErr := describeCopy(ctx, copies, shown, name)
			switch {
			case ctx.Err() != nil:
				return nil, status.FromContextError(ctx.Err()).Err()
			case readErr != nil:
				c.Broken = readErr.Error()
			default:
				c = read
			}
		}
		reply.Copies = append(reply.Copies, c)
	}
	return reply, nil
}

func (s *gitService) CopyRemove(ctx context.Context, req *guestpb.CopyRemoveRequest) (*guestpb.CopyRemoveReply, error) {
	key, name := req.GetKey(), req.GetName()
	release, err := s.enterCopies(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	copies := filepath.Join(s.disks, key, copiesDir)
	if !guest.ValidCopyName(name) {
		return nil, status.Errorf(codes.NotFound, "no copy %q", name)
	}
	if _, err = os.Lstat(filepath.Join(copies, name)); err != nil {
		return nil, status.Errorf(codes.NotFound, "no copy %q", name)
	}
	// Out of the session's sight first: nothing it writes by the copy's
	// path after the check below can be deleted with the copy.
	hidden := rand.Text()[:16] + "-" + name
	if err = os.Mkdir(filepath.Join(copies, removingDir), 0o711); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, status.Errorf(codes.Internal, "make room to remove copy %q: %v", name, err)
	}
	if err = os.Rename(filepath.Join(copies, name), filepath.Join(copies, removingDir, hidden)); err != nil {
		return nil, status.Errorf(codes.Internal, "take copy %q out of sight: %v", name, err)
	}
	main := s.target(key)
	kept, err := keepRemoved(ctx, main, filepath.Join(main+copiesSuffix, removingDir, hidden), name, s.copyHomes(key, name), req.GetDiscard())
	if err == nil {
		// What the reply names as kept is on the disk before the copy goes.
		if err = s.syncFS(main); err != nil {
			err = status.Errorf(codes.Internal, "write the kept commits of copy %q to disk: %v", name, err)
		}
	}
	if err != nil {
		if backErr := os.Rename(filepath.Join(copies, removingDir, hidden), filepath.Join(copies, name)); backErr != nil {
			return nil, status.Errorf(codes.Internal, "%v; and put copy %q back: %v", err, name, backErr)
		}
		return nil, err
	}
	// Deleted where the session cannot reach: a delete a restart cuts
	// short is finished by the next call.
	gone := filepath.Join(s.disks, key, copyingDir)
	if err = os.Mkdir(gone, 0o700); err == nil {
		err = os.Rename(filepath.Join(copies, removingDir, hidden), filepath.Join(gone, hidden))
	}
	if err == nil {
		err = os.RemoveAll(gone)
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "delete copy %q: %v", name, err)
	}
	return &guestpb.CopyRemoveReply{Kept: kept}, nil
}

// keepRemoved gives the checkout at main the commits of copy name, now at
// dir and once at homes, refusing a copy with uncommitted files, or with
// work in a linked worktree or a nested repository that no keep carries
// (nestedWork), unless discard is set. Only a copy without a repository,
// which holds no commit, is let go without a keep, and only with discard;
// any other failure keeps the copy.
func keepRemoved(ctx context.Context, main, dir, name string, homes []string, discard bool) ([]*guestpb.KeptBranch, error) {
	if !discard {
		changed, err := copyChanged(ctx, dir)
		var work []string
		if err == nil && !changed {
			work, err = nestedWork(ctx, main, dir, homes)
		}
		switch {
		case errors.Is(err, errNoRepo):
			return nil, status.Errorf(codes.FailedPrecondition, "copy %q has no .git folder, so it holds no commit: remove it with --discard, which deletes its files", name)
		case err != nil:
			return nil, status.Errorf(codes.FailedPrecondition, "copy %q stays, as git cannot read it: %v", name, err)
		case changed:
			return nil, status.Errorf(codes.FailedPrecondition, "copy %q has uncommitted files: commit them, or remove it with --discard", name)
		case len(work) > 0:
			return nil, status.Errorf(codes.FailedPrecondition, "copy %q holds work a removal cannot keep: %s; commit and push it, or remove the copy with --discard, which deletes it", name, strings.Join(work, "; "))
		}
	}
	refs, err := copyRefs(ctx, main, dir)
	switch {
	case errors.Is(err, errNoRepo):
		return nil, nil
	case err != nil:
		return nil, status.Errorf(codes.FailedPrecondition, "copy %q stays, as its commits cannot be listed: %v", name, err)
	}
	kept, err := keepCopy(ctx, main, dir, name, refs)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "copy %q stays: %v", name, err)
	}
	return kept, nil
}

func (s *gitService) CopyCollect(ctx context.Context, req *guestpb.CopyCollectRequest) (*guestpb.CopyCollectReply, error) {
	key := req.GetKey()
	release, err := s.enterCopies(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	names, err := copyNames(filepath.Join(s.disks, key))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list the copies: %v", err)
	}
	main := s.target(key)
	var failed []error
	for _, name := range names {
		dir := filepath.Join(main+copiesSuffix, name)
		err = commitCopy(ctx, dir, req.GetMessage(), req.GetAuthorName(), req.GetAuthorEmail())
		var refs []copyRef
		if err == nil {
			refs, err = copyRefs(ctx, main, dir)
		}
		if err == nil {
			_, err = keepCopy(ctx, main, dir, name, refs)
		}
		var work []string
		if err == nil {
			work, err = nestedWork(ctx, main, dir, s.copyHomes(key, name))
		}
		if err == nil && len(work) > 0 {
			err = fmt.Errorf("it holds work the collect cannot keep: %s", strings.Join(work, "; "))
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("copy %q: %w", name, err))
		}
	}
	if len(names) > 0 {
		if err = s.syncFS(main); err != nil {
			failed = append(failed, fmt.Errorf("write the kept commits to disk: %w", err))
		}
	}
	if err = errors.Join(failed...); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "collect the working copies: %v", err)
	}
	return &guestpb.CopyCollectReply{}, nil
}

// copyHomes are the paths copy name of key's checkout has had while it is
// not being removed: where the session sees it, and where the guest does,
// which git records for a linked worktree when it reaches the copy
// through a link.
func (s *gitService) copyHomes(key, name string) []string {
	return []string{filepath.Join(s.target(key)+copiesSuffix, name), filepath.Join(s.disks, key, copiesDir, name)}
}

// commitCopy commits every file of the copy at dir that no commit holds,
// as the server's final commit of a checkout does, by the author named.
func commitCopy(ctx context.Context, dir, message, name, email string) error {
	changed, err := copyChanged(ctx, dir)
	if err != nil || !changed {
		return err
	}
	if err = ownerGit(ctx, dir, nil, "add", "--all"); err != nil {
		return err
	}
	return ownerGit(ctx, dir, nil, "-c", "user.name="+name, "-c", "user.email="+email, "-c", "commit.gpgsign=false",
		"commit", "--quiet", "--no-verify", "-m", message)
}

// bindCopies binds copies where the session sees them, unless it is bound
// there already.
func bindCopies(copies, shown string) error {
	if mounted, err := isMountPoint(shown); err != nil || mounted {
		return err
	}
	if err := os.Mkdir(shown, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if info, err := os.Lstat(shown); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder: %v", shown, err)
	}
	return unix.Mount(copies, shown, "", unix.MS_BIND, "")
}
