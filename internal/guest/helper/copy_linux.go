package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
	// copyingDir holds a copy while it is made, out of the session's sight.
	copyingDir   = "copying"
	copiesSuffix = "-copies"
	// keptCopies is where a checkout takes a copy's branch it has
	// elsewhere: keptCopies + <copy>/<branch>.
	keptCopies = "refs/cloudfield/copies/"
	// maxCopyBranches bounds the branches of a copy one keep reads.
	maxCopyBranches = 1024
)

var copyName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// errNoClones is the refusal of a copy on a disk whose filesystem cannot
// clone files.
const errNoClones = "this session's checkout disk cannot make cheap copies (it was made before working copies existed); a new session's can"

func (s *gitService) CopyAdd(ctx context.Context, req *guestpb.CopyAddRequest) (*guestpb.Copy, error) {
	key, name := req.GetKey(), req.GetName()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	if !copyName.MatchString(name) {
		return nil, status.Errorf(codes.InvalidArgument, "copy name %q is not 1 to 32 lowercase letters, digits and -, starting with a letter or digit", name)
	}
	s.copying.Lock()
	defer s.copying.Unlock()
	disk, main := filepath.Join(s.disks, key), s.target(key)
	if !canClone(disk) {
		return nil, status.Error(codes.FailedPrecondition, errNoClones)
	}
	copies := filepath.Join(disk, copiesDir)
	if _, err := os.Lstat(filepath.Join(copies, name)); err == nil {
		return nil, status.Errorf(codes.AlreadyExists, "copy %q exists", name)
	}
	branch, err := copyBranch(ctx, main, name, req.GetBranch())
	if err != nil {
		return nil, err
	}
	// What a call that ended early left is out of the session's sight.
	making := filepath.Join(disk, copyingDir)
	if err = os.RemoveAll(making); err == nil {
		err = os.Mkdir(making, 0o700)
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "make room for copy %q: %v", name, err)
	}
	made := filepath.Join(making, name)
	src, err := os.OpenRoot(filepath.Join(disk, gitengine.PreparedDir))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "open the checkout: %v", err)
	}
	err = cloneTree(src, made, cloneFile)
	_ = src.Close()
	if err != nil {
		_ = os.RemoveAll(made)
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV) {
			return nil, status.Error(codes.FailedPrecondition, errNoClones)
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
// detached HEAD. main must not have it.
func copyBranch(ctx context.Context, main, name, branch string) (string, error) {
	if branch == "" {
		branch = name
		if current, err := ownerGitOutput(ctx, main, nil, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(current) + "-" + name
		}
	}
	if strings.HasPrefix(branch, "-") || ownerGit(ctx, main, nil, "check-ref-format", "refs/heads/"+branch) != nil {
		return "", status.Errorf(codes.InvalidArgument, "%q is not a branch name git takes", branch)
	}
	at, _, err := refAt(ctx, main, "refs/heads/"+branch)
	if err != nil {
		return "", status.Errorf(codes.Internal, "read the checkout's branches: %v", err)
	}
	if at != "" {
		return "", status.Errorf(codes.AlreadyExists, "the checkout has a branch %s already: name another", branch)
	}
	return branch, nil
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
// reach; src is the session's, read beneath its root.
func cloneTree(src *os.Root, dst string, clone func(dst, src *os.File) error) error {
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
		if e.IsDir() && copyName.MatchString(e.Name()) {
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
	if hasRepo(dir) {
		branch, _ := ownerGitOutput(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
		head, _ := ownerGitOutput(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD")
		c.Branch, c.Head = strings.TrimSpace(branch), strings.TrimSpace(head)
	}
	root, err := os.OpenRoot(filepath.Join(copies, name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	c.OwnBytes, err = ownBytes(root)
	return c, err
}

// hasRepo reports whether dir has a .git folder: git run where it has none
// would look for a repository above it.
func hasRepo(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// copyChanged reports whether the copy at dir has files no commit holds,
// ignored files aside. A copy without its .git folder holds nothing else.
func copyChanged(ctx context.Context, dir string) (bool, error) {
	if !hasRepo(dir) {
		return true, nil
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
// other file shares: their extents FIEMAP does not flag shared. A file
// removed meanwhile counts nothing.
func ownBytes(root *os.Root) (uint64, error) {
	var total uint64
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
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
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	s.copying.Lock()
	defer s.copying.Unlock()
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
			if c, err = describeCopy(ctx, copies, shown, name); err != nil {
				return nil, status.Errorf(codes.Internal, "read copy %q: %v", name, err)
			}
		}
		reply.Copies = append(reply.Copies, c)
	}
	return reply, nil
}

func (s *gitService) CopyRemove(ctx context.Context, req *guestpb.CopyRemoveRequest) (*guestpb.CopyRemoveReply, error) {
	key, name := req.GetKey(), req.GetName()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	s.copying.Lock()
	defer s.copying.Unlock()
	placed := filepath.Join(s.disks, key, copiesDir, name)
	if !copyName.MatchString(name) {
		return nil, status.Errorf(codes.NotFound, "no copy %q", name)
	}
	if _, err := os.Lstat(placed); err != nil {
		return nil, status.Errorf(codes.NotFound, "no copy %q", name)
	}
	dir := filepath.Join(s.target(key)+copiesSuffix, name)
	if !req.GetDiscard() {
		changed, err := copyChanged(ctx, dir)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "read copy %q: %v", name, err)
		}
		if changed {
			return nil, status.Errorf(codes.FailedPrecondition, "copy %q has uncommitted files: commit them, or remove it with --discard", name)
		}
	}
	kept, err := keepCopy(ctx, s.target(key), dir, name)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "copy %q stays: %v", name, err)
	}
	if err = os.RemoveAll(placed); err != nil {
		return nil, status.Errorf(codes.Internal, "delete copy %q: %v", name, err)
	}
	return &guestpb.CopyRemoveReply{Kept: kept}, nil
}

func (s *gitService) CopyCollect(ctx context.Context, req *guestpb.CopyCollectRequest) (*guestpb.CopyCollectReply, error) {
	key := req.GetKey()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	s.copying.Lock()
	defer s.copying.Unlock()
	names, err := copyNames(filepath.Join(s.disks, key))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list the copies: %v", err)
	}
	main := s.target(key)
	var failed []error
	for _, name := range names {
		dir := filepath.Join(main+copiesSuffix, name)
		err = commitCopy(ctx, dir, req.GetMessage(), req.GetAuthorName(), req.GetAuthorEmail())
		if err == nil {
			_, err = keepCopy(ctx, main, dir, name)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("copy %q: %w", name, err))
		}
	}
	if err = errors.Join(failed...); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "collect the working copies: %v", err)
	}
	return &guestpb.CopyCollectReply{}, nil
}

// commitCopy commits every file of the copy at dir that no commit holds,
// as the server's final commit of a checkout does, by the author named.
func commitCopy(ctx context.Context, dir, message, name, email string) error {
	changed, err := copyChanged(ctx, dir)
	if err != nil || !changed {
		return err
	}
	if !hasRepo(dir) {
		return errors.New("it has no .git folder")
	}
	if err = ownerGit(ctx, dir, nil, "add", "--all"); err != nil {
		return err
	}
	return ownerGit(ctx, dir, nil, "-c", "user.name="+name, "-c", "user.email="+email, "-c", "commit.gpgsign=false",
		"commit", "--quiet", "--no-verify", "-m", message)
}

// copyHead is a commit of a copy a keep looks at: a local branch's, or a
// detached HEAD's, named HEAD.
type copyHead struct{ branch, ref, commit string }

func copyHeads(ctx context.Context, dir string) ([]copyHead, error) {
	if !hasRepo(dir) {
		return nil, nil
	}
	out, err := ownerGitOutput(ctx, dir, nil, "for-each-ref", "--count="+strconv.Itoa(maxCopyBranches+1), "--format=%(objectname) %(refname)", "refs/heads")
	if err != nil {
		return nil, err
	}
	var heads []copyHead
	for line := range strings.Lines(out) {
		commit, ref, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			return nil, fmt.Errorf("git listed the branch %q", line)
		}
		heads = append(heads, copyHead{strings.TrimPrefix(ref, "refs/heads/"), ref, commit})
	}
	if len(heads) > maxCopyBranches {
		return nil, fmt.Errorf("it has more than %d branches", maxCopyBranches)
	}
	at, err := ownerGitOutput(ctx, dir, nil, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil || strings.TrimSpace(at) != "HEAD" {
		return heads, err
	}
	head, err := ownerGitOutput(ctx, dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
	return append(heads, copyHead{"HEAD", "HEAD", strings.TrimSpace(head)}), err
}

// reached reports whether a branch of the checkout at main, or a ref it
// keeps a copy's branch in, holds commit.
func reached(ctx context.Context, main, commit string) bool {
	out, err := ownerGitOutput(ctx, main, nil, "rev-list", "-n1", commit, "--not", "--branches", "--glob="+keptCopies)
	return err == nil && strings.TrimSpace(out) == ""
}

// keepCopy gives the checkout at main every commit of the copy name at dir
// that main does not hold: each branch as main's branch of that name where
// main has none or can fast-forward it, else, as a detached HEAD, under
// keptCopies. git refuses to move a branch main has checked out.
func keepCopy(ctx context.Context, main, dir, name string) ([]*guestpb.KeptBranch, error) {
	heads, err := copyHeads(ctx, dir)
	if err != nil {
		return nil, err
	}
	var kept []*guestpb.KeptBranch
	for _, h := range heads {
		if reached(ctx, main, h.commit) {
			continue
		}
		to := "refs/heads/" + h.branch
		if h.ref == "HEAD" || fetchInto(ctx, main, dir, h.ref+":"+to) != nil {
			to = keptCopies + name + "/" + h.branch
			if err = fetchInto(ctx, main, dir, "+"+h.ref+":"+to); err != nil {
				return kept, fmt.Errorf("keep branch %s: %w", h.branch, err)
			}
		}
		kept = append(kept, &guestpb.KeptBranch{Branch: h.branch, Ref: to, Commit: h.commit})
	}
	return kept, nil
}

func fetchInto(ctx context.Context, main, dir, refspec string) error {
	return ownerGit(ctx, main, nil, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-gc",
		"--end-of-options", dir, refspec)
}

// uncarriedCopies names each copy on key's disk whose work its checkout
// does not hold: files no commit holds, or a commit no branch of the
// checkout reaches. A copy that cannot be read is named too.
func (s *gitService) uncarriedCopies(ctx context.Context, key string) ([]gitengine.UncarriedWork, error) {
	s.copying.Lock()
	defer s.copying.Unlock()
	names, err := copyNames(filepath.Join(s.disks, key))
	if err != nil {
		return nil, err
	}
	main := s.target(key)
	var found []gitengine.UncarriedWork
	for _, name := range names {
		if !copyHeld(ctx, main, filepath.Join(main+copiesSuffix, name)) {
			found = append(found, gitengine.UncarriedWork{Kind: gitengine.UncarriedCopy, Name: name})
		}
	}
	return found, nil
}

func copyHeld(ctx context.Context, main, dir string) bool {
	changed, err := copyChanged(ctx, dir)
	if err != nil || changed {
		return false
	}
	heads, err := copyHeads(ctx, dir)
	if err != nil {
		return false
	}
	for _, h := range heads {
		if !reached(ctx, main, h.commit) {
			return false
		}
	}
	return true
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
