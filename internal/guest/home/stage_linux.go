package home

import (
	"crypto/rand"
	"errors"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// maxStaged bounds a stage: a pinned file larger is written in place, and
// no change takes a stage past it.
const maxStaged = 64 << 20

// stagedMark is the extended attribute a publication sets on its file
// before naming it, so sweep removes only files the service made.
const stagedMark = "user.cloudfield.staged"

// stage is one VM's version of a pinned file while the VM has it open for
// writing: an unnamed file in the pinned file's directory that every handle
// of the VM writing the file, and every one opened while the stage holds an
// unpublished change, reads and writes. It stands for the file until its
// last write handle closes; readers that share it keep it until they close.
type stage struct {
	s  *server
	sh *share
	fd int
	// users counts the handles bound to the stage, and writers those that
	// write, under s.stageMu; writers drops under mu too.
	users, writers int
	// mu is held by every change to the stage and every publication, so a
	// publication copies the state it looked at, and a change by path sees
	// a closing writer either before its publication or gone. It is taken
	// before s.stageMu. dirty is whether the stage changed since the last
	// publication.
	mu    sync.Mutex
	dirty atomic.Bool
}

// pinnedDir opens the directory of sh's pinned file, resolved by name as
// every request resolves the file.
func pinnedDir(sh *share, flags int) (int, error) {
	return unix.Openat2(sh.fd, path.Dir(sh.Subpath), &unix.OpenHow{
		Flags: uint64(flags | unix.O_DIRECTORY | unix.O_CLOEXEC), Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS,
	})
}

// writer is a write handle's hold on its stage. Only a writer reaches the
// pinned file, by its handle's Fsync and Release; only Open makes one.
type writer struct{ st *stage }

// stageFor returns the writer a write handle of sh holds: on the VM's
// current stage, or a new one.
func (s *server) stageFor(sh *share, trunc bool) *writer {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	st := s.stages[sh.index]
	if st == nil {
		if st = s.newStage(sh, trunc); st == nil {
			return nil
		}
		s.stages[sh.index] = st
	}
	st.users++
	st.writers++
	return &writer{st: st}
}

// newStage makes a stage of sh's file holding its content, none with trunc.
// It returns nil, for a change in place, when sh's file is not a regular
// file of at most maxStaged bytes, when the data filesystem is below its
// reserve, and when the filesystem has no unnamed files.
func (s *server) newStage(sh *share, trunc bool) *stage {
	if s.space.low() != 0 {
		return nil
	}
	dir, err := pinnedDir(sh, unix.O_PATH)
	if err != nil {
		return nil
	}
	defer func() { _ = unix.Close(dir) }()
	obj, err := unix.Openat(dir, path.Base(sh.Subpath), unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	src, errno := reopen(obj, unix.O_RDONLY|unix.O_NONBLOCK)
	_ = unix.Close(obj)
	if errno != 0 {
		return nil
	}
	defer func() { _ = src.Close() }()
	target, errno := statFD(int(src.Fd()))
	if errno != 0 || target.Mode&unix.S_IFMT != unix.S_IFREG || target.Size > maxStaged {
		return nil
	}
	fd, err := unix.Openat(dir, ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil
	}
	if !trunc && copyFile(fd, int(src.Fd())) != 0 ||
		unix.Fchown(fd, int(target.Uid), int(target.Gid)) != nil || unix.Fchmod(fd, uint32(target.Mode)&0o1777) != nil {
		_ = unix.Close(fd)
		return nil
	}
	return &stage{s: s, sh: sh, fd: fd}
}

// stageOf returns, with a reference, sh's stage, if any; with dirty only
// one holding a change not yet published.
func (s *server) stageOf(sh *share, dirty bool) *stage {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	st := s.stages[sh.index]
	if st == nil || dirty && !st.dirty.Load() {
		return nil
	}
	st.users++
	return st
}

// change runs fn, a change to the stage, and marks the stage changed once
// the change is in.
func (st *stage) change(fn func() syscall.Errno) syscall.Errno {
	st.mu.Lock()
	defer st.mu.Unlock()
	errno := fn()
	st.dirty.Store(true)
	return errno
}

// fits is EFBIG when a write of n bytes at off through fd, at its end when
// fd appends, would take the stage past maxStaged.
func fits(fd int, off, n int64) syscall.Errno {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return errnoOf(err)
	}
	if flags&unix.O_APPEND != 0 {
		st, errno := statFD(fd)
		if errno != 0 {
			return errno
		}
		off = int64(st.Size)
	}
	if off > maxStaged-n {
		return unix.EFBIG
	}
	return 0
}

// setattrStaged is setattrFD on a stage, refusing a size past maxStaged.
func setattrStaged(fd int, sp *space, req *guestpb.HomeSetattrRequest) (unix.Statx_t, syscall.Errno) {
	if req.Size != nil && req.GetSize() > maxStaged {
		return unix.Statx_t{}, unix.EFBIG
	}
	return setattrFD(fd, sp, req)
}

// setattr applies req, sent by path, to the stage while a writer holds it,
// and reports whether one did.
func (st *stage) setattr(sp *space, req *guestpb.HomeSetattrRequest) (unix.Statx_t, syscall.Errno, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.stageMu.Lock()
	held := st.writers > 0
	st.s.stageMu.Unlock()
	if !held {
		return unix.Statx_t{}, 0, false
	}
	attr, errno := setattrStaged(st.fd, sp, req)
	st.dirty.Store(true)
	return attr, errno, true
}

// release drops a reader's reference.
func (st *stage) release() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.drop(false)
}

// close drops w, after publishing its stage when publish, as one step.
func (w *writer) close(publish bool) syscall.Errno {
	w.st.mu.Lock()
	defer w.st.mu.Unlock()
	var errno syscall.Errno
	if publish {
		errno = w.publishLocked(true)
	}
	w.st.drop(true)
	return errno
}

// drop drops a reference, a writer's with writer; st.mu is held. Once no
// writer holds the stage, the VM's next handle binds to the file again; the
// last reference discards what is unpublished.
func (st *stage) drop(writer bool) {
	st.s.stageMu.Lock()
	if writer {
		st.writers--
	}
	st.users--
	if (st.writers == 0 || st.users == 0) && st.s.stages[st.sh.index] == st {
		delete(st.s.stages, st.sh.index)
	}
	last := st.users == 0
	st.s.stageMu.Unlock()
	if last {
		_ = unix.Close(st.fd)
		st.fd = -1
	}
}

func copyFile(dst, src int) syscall.Errno {
	var off int64
	for {
		n, err := unix.CopyFileRange(src, &off, dst, nil, maxIO, 0)
		if err != nil || n == 0 {
			return errnoOf(err)
		}
	}
}

// publish is w's handle's Fsync.
func (w *writer) publish() syscall.Errno {
	w.st.mu.Lock()
	defer w.st.mu.Unlock()
	return w.publishLocked(false)
}

// publishLocked renames a copy of w's stage, with its owner, mode and
// times, over the pinned file when the stage changed since it last did. A
// name that is no longer a regular file is not replaced. On a write
// handle's release, an empty stage is not published: a writer killed
// between its truncate and its write leaves the file as it was, and only an
// Fsync publishes an empty file. st.mu is held.
func (w *writer) publishLocked(release bool) syscall.Errno {
	st := w.st
	if st.fd < 0 || !st.dirty.Load() {
		return 0
	}
	if release {
		if size, errno := statFD(st.fd); errno != 0 || size.Size == 0 {
			return errno
		}
	}
	if st.s.publishing != nil {
		st.s.publishing()
	}
	if errno := w.link(); errno != 0 {
		return errno
	}
	st.dirty.Store(false)
	return 0
}

func (w *writer) link() syscall.Errno {
	st := w.st
	// The copy takes new space until the rename frees the old version.
	if errno := st.s.space.low(); errno != 0 {
		return errno
	}
	staged, errno := statFD(st.fd)
	if errno != 0 {
		return errno
	}
	dir, err := pinnedDir(st.sh, unix.O_PATH)
	if err != nil {
		return errnoOf(err)
	}
	defer func() { _ = unix.Close(dir) }()
	fd, err := unix.Openat(dir, ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return errnoOf(err)
	}
	defer func() { _ = unix.Close(fd) }()
	// Held until fd closes, after the rename, so sweep leaves the name.
	if err = unix.FcntlFlock(uintptr(fd), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != nil {
		return errnoOf(err)
	}
	if errno = copyFile(fd, st.fd); errno != 0 {
		return errno
	}
	ts := []unix.Timespec{unix.NsecToTimespec(nanos(staged.Atime)), unix.NsecToTimespec(nanos(staged.Mtime))}
	if err = unix.Fchown(fd, int(staged.Uid), int(staged.Gid)); err == nil {
		err = unix.Fchmod(fd, uint32(staged.Mode)&0o1777)
	}
	if err == nil {
		err = unix.UtimesNanoAt(unix.AT_FDCWD, procPath(fd), ts, 0)
	}
	if err == nil {
		err = unix.Fsetxattr(fd, stagedMark, nil, 0)
		if errors.Is(err, unix.EOPNOTSUPP) {
			err = nil
		}
	}
	if err == nil {
		err = unix.Fsync(fd)
	}
	if err != nil {
		return errnoOf(err)
	}
	name := publishPrefix + rand.Text()
	if err = unix.Linkat(unix.AT_FDCWD, procPath(fd), dir, name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return errnoOf(err)
	}
	var target unix.Statx_t
	err = unix.Statx(dir, path.Base(st.sh.Subpath), unix.AT_SYMLINK_NOFOLLOW, unix.STATX_TYPE, &target)
	if errors.Is(err, unix.ENOENT) || err == nil && target.Mode&unix.S_IFMT != unix.S_IFREG {
		err = unix.ESTALE
	}
	if err == nil {
		err = unix.Renameat(dir, name, dir, path.Base(st.sh.Subpath))
	}
	if err != nil {
		_ = unix.Unlinkat(dir, name, 0)
		return errnoOf(err)
	}
	_ = unix.Fremovexattr(fd, stagedMark)
	return 0
}

// sweep removes from the directory of sh's pinned file every staged version
// a service that died between link and rename left: a name publishPrefix
// starts that no live service holds locked, a file with one link, owned as
// the directory is, with stagedMark where the filesystem keeps it.
func sweep(sh *share) {
	fd, err := pinnedDir(sh, unix.O_RDONLY)
	if err != nil {
		return
	}
	dir := os.NewFile(uintptr(fd), "home")
	defer func() { _ = dir.Close() }()
	owner, errno := statFD(fd)
	if errno != 0 {
		return
	}
	for {
		names, err := dir.Readdirnames(readdirBatch)
		if err != nil {
			return
		}
		for _, name := range names {
			rest, ok := strings.CutPrefix(name, publishPrefix)
			if !ok || len(rest) != 26 || strings.Trim(rest, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
				continue
			}
			obj, err := unix.Openat(fd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				continue
			}
			f, errno := reopen(obj, unix.O_RDONLY|unix.O_NONBLOCK)
			_ = unix.Close(obj)
			if errno != 0 {
				continue
			}
			st, errno := statFD(int(f.Fd()))
			_, err = unix.Fgetxattr(int(f.Fd()), stagedMark, nil)
			if errno == 0 && st.Nlink == 1 && st.Uid == owner.Uid && (err == nil || errors.Is(err, unix.EOPNOTSUPP)) &&
				unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_RDLCK}) == nil {
				_ = unix.Unlinkat(fd, name, 0)
			}
			_ = f.Close()
		}
	}
}
