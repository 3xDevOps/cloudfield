package home

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// Every bound keeps a VM, any process of which can call the service, from
// growing the host's memory: requests are no larger than one write, at most
// maxStreams are in flight, and a listing is read a batch at a time.
const (
	// maxHandles bounds the files one VM keeps open on the host.
	maxHandles = 16384
	// maxIO bounds one read or write; the kernel sends at most 1 MiB.
	maxIO      = 1 << 20
	maxRequest = maxIO + 64<<10
	maxStreams = 128
	// maxMessage bounds a reply; a directory listing past maxListing fails
	// with EOVERFLOW.
	maxMessage   = 16 << 20
	maxListing   = 12 << 20
	readdirBatch = 1024
)

// Serve answers the service for one VM on l until l is closed. It runs as
// root on the host and trusts nothing the VM sends: every path is resolved
// beneath its share without following a symlink, nothing but regular files
// and directories is opened, a read-only share is never written, device
// nodes are never created, and new files get cfg's owner and no set-ID bits.
// While the data filesystem is below reserve, no file takes more space than
// it has held. Unless held is "", the file held says whether the VM holds
// a lock, until Serve returns and removes it.
func Serve(l net.Listener, cfg Config, reserve Reserve, held string) error {
	s := newServer(cfg, reserve)
	defer s.close()
	if held != "" {
		s.mark(held)
	}
	ticks := time.NewTicker(leaseTick)
	defer ticks.Stop()
	stop := make(chan struct{})
	defer close(stop)
	go s.lease(ticks.C, stop, time.Now)
	k := newKept()
	return newGRPC(s, k, s.gate(k.service), k.intercept).Serve(l)
}

// newGRPC serves s through k and interceptors, the first outermost.
func newGRPC(s *server, k *kept, interceptors ...grpc.UnaryServerInterceptor) *grpc.Server {
	g := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxRequest), grpc.MaxSendMsgSize(maxMessage), grpc.MaxConcurrentStreams(maxStreams),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second, PermitWithoutStream: true}),
		grpc.StatsHandler(k), grpc.ChainUnaryInterceptor(interceptors...),
	)
	guestpb.RegisterHomeServer(g, s)
	return g
}

type server struct {
	guestpb.UnimplementedHomeServer
	shares   []share
	uid, gid int
	started  time.Time
	space    space

	// mu guards both what each handle id names and every lock, so a lock
	// call sees one binding of its handle and retiring an open file ends
	// all of its locks.
	mu      sync.Mutex
	handles map[uint64]*openFile
	locks   locks
	marker  marker
	// markerGap is the constant markerGap; tests shorten it.
	markerGap time.Duration

	// waitSlice bounds one waiting Lock call; waiting counts them.
	waitSlice time.Duration
	waiting   atomic.Int32
	// lockSeq numbers the lock calls in the order they ran under mu.
	lockSeq uint64
	// lockGen counts from 1 and goes up at each lapse of the lease; silent
	// is the leaseTicks since the last lock call, lastTick when the last
	// one was counted, and notBefore the end of the grace after a stall
	// of the service itself.
	lockGen             uint64
	silent              int
	lastTick, notBefore time.Time
	// genMu is held for reading by each call the gate lets through while
	// it runs, and for writing by a lapse, which alone moves lockGen; it is
	// taken before mu.
	genMu sync.RWMutex
}

// share holds its source open from the start, as a bind mount would. A
// source that could not be opened fails every request for it with errno.
type share struct {
	Share
	fd     int
	errno  syscall.Errno
	index  uint32
	hidden []string
}

// hides reports whether rel, a clean path relative to the share's root,
// names one of its hidden paths or a path beneath one.
func (s *share) hides(rel string) bool {
	if len(s.hidden) == 0 || rel == "" {
		return false
	}
	full := path.Join(s.Subpath, rel)
	for _, h := range s.hidden {
		if full == h || strings.HasPrefix(full, h+"/") {
			return true
		}
	}
	return false
}

// holdsHidden reports whether rel is a directory on the way to one of the
// share's hidden paths.
func (s *share) holdsHidden(rel string) bool {
	full := path.Join(s.Subpath, rel)
	for _, h := range s.hidden {
		if strings.HasPrefix(h, full+"/") {
			return true
		}
	}
	return false
}

func newServer(cfg Config, reserve Reserve) *server {
	s := &server{
		uid: int(cfg.UID), gid: int(cfg.GID), started: time.Now(), handles: map[uint64]*openFile{}, waitSlice: 10 * time.Second, lockGen: 1, markerGap: markerGap,
		space: space{reserve: reserve, measure: disk.Filesystem, held: map[uint64]int64{}},
		locks: locks{records: map[recordKey]*record{}, flocks: map[*openFile]*flockHeld{}, memfds: map[uint64]*memfd{}},
	}
	for i, sh := range cfg.Shares {
		fd, err := unix.Open(sh.Source, unix.O_PATH|unix.O_CLOEXEC, 0)
		opened := share{Share: sh, fd: fd, errno: errnoOf(err), index: uint32(i)}
		if sh.Hidden != "" {
			opened.hidden = strings.Split(sh.Hidden, "\n")
		}
		// A list the service cannot hide by serves nothing of the share.
		if opened.errno == 0 && slices.ContainsFunc(opened.hidden, func(h string) bool {
			return h == "." || !filepath.IsLocal(h) || path.Clean(h) != h
		}) {
			_ = unix.Close(fd)
			opened.errno = unix.EINVAL
		}
		s.shares = append(s.shares, opened)
	}
	return s
}

func (s *server) close() {
	for _, sh := range s.shares {
		if sh.errno == 0 {
			_ = unix.Close(sh.fd)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locks.close()
	s.unmark()
	for id, f := range s.handles {
		_ = f.Close()
		delete(s.handles, id)
	}
}

func errnoOf(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}
	return unix.EIO
}

// entry is one file a request names: name in the directory dir, or for a
// share's root, which no directory of the share holds, dir -1 and root.
type entry struct {
	share *share
	root  int
	dir   int
	name  string
	owned []int
}

func (e *entry) close() {
	for _, fd := range e.owned {
		_ = unix.Close(fd)
	}
}

func (e *entry) isRoot() bool { return e.dir < 0 }

// resolve opens the directories leading to p's file. The service root,
// which only lists the shares, is never an entry.
func (s *server) resolve(p string) (*entry, syscall.Errno) {
	i, rel, ok := split(p, len(s.shares))
	if !ok {
		return nil, unix.ENOENT
	}
	if i < 0 {
		return nil, unix.EPERM
	}
	sh := &s.shares[i]
	if sh.errno != 0 {
		return nil, sh.errno
	}
	if sh.hides(rel) {
		return nil, unix.ENOENT
	}
	e := &entry{share: sh, root: sh.fd, dir: -1}
	if sh.Subpath != "" {
		resolve := uint64(unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS)
		if sh.NoSymlinks {
			resolve |= unix.RESOLVE_NO_SYMLINKS
		}
		fd, err := unix.Openat2(sh.fd, sh.Subpath, &unix.OpenHow{
			Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: resolve,
		})
		if err != nil {
			return nil, errnoOf(err)
		}
		e.root = fd
		e.owned = append(e.owned, fd)
	}
	if rel == "" {
		return e, 0
	}
	dir, name := path.Split(rel)
	e.dir, e.name = e.root, name
	if dir != "" {
		fd, err := unix.Openat2(e.root, path.Clean(dir), &unix.OpenHow{
			Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
		})
		if err != nil {
			e.close()
			return nil, errnoOf(err)
		}
		e.dir = fd
		e.owned = append(e.owned, fd)
	}
	return e, 0
}

// object opens the entry's file itself as O_PATH, never through a symlink.
func (e *entry) object() (int, syscall.Errno) {
	if e.isRoot() {
		fd, err := unix.Dup(e.root)
		return fd, errnoOf(err)
	}
	fd, err := unix.Openat(e.dir, e.name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return fd, errnoOf(err)
}

func statFD(fd int) (unix.Statx_t, syscall.Errno) {
	var st unix.Statx_t
	err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st)
	return st, errnoOf(err)
}

func (e *entry) stat() (unix.Statx_t, syscall.Errno) {
	if e.isRoot() {
		return statFD(e.root)
	}
	var st unix.Statx_t
	err := unix.Statx(e.dir, e.name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st)
	return st, errnoOf(err)
}

func procPath(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }

// reopen opens an O_PATH descriptor's file for I/O. Only regular files and
// directories are opened: a device node in a home would reach the host's
// devices, and a FIFO would block.
func reopen(opath int, flags int) (*os.File, syscall.Errno) {
	st, errno := statFD(opath)
	if errno != 0 {
		return nil, errno
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG, unix.S_IFDIR:
	case unix.S_IFLNK:
		return nil, unix.ELOOP
	default:
		return nil, unix.ENXIO
	}
	fd, err := unix.Open(procPath(opath), flags|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errnoOf(err)
	}
	return os.NewFile(uintptr(fd), "home"), 0
}

// nodeID tells host files apart across filesystems, and an inode number
// reused after a delete by its birth time.
func nodeID(st *unix.Statx_t) uint64 {
	var b [40]byte
	binary.LittleEndian.PutUint32(b[0:], st.Dev_major)
	binary.LittleEndian.PutUint32(b[4:], st.Dev_minor)
	binary.LittleEndian.PutUint64(b[8:], st.Ino)
	if st.Mask&unix.STATX_BTIME != 0 {
		binary.LittleEndian.PutUint64(b[16:], uint64(st.Btime.Sec))
		binary.LittleEndian.PutUint32(b[24:], st.Btime.Nsec)
	}
	h := fnv.New64a()
	_, _ = h.Write(b[:])
	return h.Sum64()
}

func nanos(t unix.StatxTimestamp) int64 { return t.Sec*1e9 + int64(t.Nsec) }

func (s *server) attr(st *unix.Statx_t) *guestpb.HomeAttr {
	return &guestpb.HomeAttr{
		Node: nodeID(st), Mode: uint32(st.Mode), Size: st.Size, Blocks: st.Blocks, Nlink: st.Nlink,
		Uid: uint32(s.uid), Gid: uint32(s.gid),
		AtimeNs: nanos(st.Atime), MtimeNs: nanos(st.Mtime), CtimeNs: nanos(st.Ctime),
	}
}

func (s *server) rootAttr() *guestpb.HomeAttr {
	t := s.started.UnixNano()
	return &guestpb.HomeAttr{Node: 1, Mode: unix.S_IFDIR | 0o555, Nlink: 2, AtimeNs: t, MtimeNs: t, CtimeNs: t}
}

func (s *server) entryReply(st unix.Statx_t, errno syscall.Errno) *guestpb.HomeEntryReply {
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}
	}
	return &guestpb.HomeEntryReply{Attr: s.attr(&st)}
}

func (s *server) Lookup(_ context.Context, req *guestpb.HomeNodeRequest) (*guestpb.HomeEntryReply, error) {
	return s.getattr(req.GetPath(), nil), nil
}

func (s *server) Getattr(_ context.Context, req *guestpb.HomeNodeRequest) (*guestpb.HomeEntryReply, error) {
	return s.getattr(req.GetPath(), req.GetHandle()), nil
}

func (s *server) getattr(p string, h *guestpb.HomeHandle) *guestpb.HomeEntryReply {
	if h == nil && p == "" {
		return &guestpb.HomeEntryReply{Attr: s.rootAttr()}
	}
	if h != nil {
		f, errno := s.handle(p, h)
		if errno != 0 {
			return &guestpb.HomeEntryReply{Errno: int32(errno)}
		}
		var st unix.Statx_t
		errno = withFD(f, func(fd int) syscall.Errno { st, errno = statFD(fd); return errno })
		return s.entryReply(st, errno)
	}
	e, errno := s.resolve(p)
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}
	}
	defer e.close()
	return s.entryReply(e.stat())
}

// withFD runs fn on f's descriptor, which stays open meanwhile even if a
// concurrent Release closes f.
func withFD(f *os.File, fn func(fd int) syscall.Errno) syscall.Errno {
	rc, err := f.SyscallConn()
	if err != nil {
		return errnoOf(err)
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) { errno = fn(int(fd)) }); err != nil {
		if errors.Is(err, os.ErrClosed) {
			return unix.EBADF
		}
		return errnoOf(err)
	}
	return errno
}

func (s *server) writable(e *entry) syscall.Errno {
	if e.share.ReadOnly {
		return unix.EROFS
	}
	return 0
}

func (s *server) Setattr(_ context.Context, req *guestpb.HomeSetattrRequest) (*guestpb.HomeEntryReply, error) {
	switch f, errno := s.known(req.GetHandle()); {
	case errno != 0:
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	case f != nil:
		return s.entryReply(f.setattr(&s.space, req)), nil
	}
	if req.GetPath() == "" {
		return &guestpb.HomeEntryReply{Errno: int32(unix.EPERM)}, nil
	}
	e, errno := s.resolve(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	if errno = s.writable(e); errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	}
	return s.entryReply(e.statAfter(e.setattr(&s.space, req))), nil
}

// statAfter returns e's attributes after an operation that ended in errno.
func (e *entry) statAfter(errno syscall.Errno) (unix.Statx_t, syscall.Errno) {
	if errno != 0 {
		return unix.Statx_t{}, errno
	}
	return e.stat()
}

// times is a setattr's new access and modification times, nil for none.
func times(req *guestpb.HomeSetattrRequest) []unix.Timespec {
	if req.AtimeNs == nil && req.MtimeNs == nil && !req.GetAtimeNow() && !req.GetMtimeNow() {
		return nil
	}
	ts := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, {Nsec: unix.UTIME_OMIT}}
	for i, set := range []struct {
		value *int64
		now   bool
	}{{req.AtimeNs, req.GetAtimeNow()}, {req.MtimeNs, req.GetMtimeNow()}} {
		switch {
		case set.now:
			ts[i] = unix.Timespec{Nsec: unix.UTIME_NOW}
		case set.value != nil:
			ts[i] = unix.NsecToTimespec(*set.value)
		}
	}
	return ts
}

func (e *entry) setattr(sp *space, req *guestpb.HomeSetattrRequest) syscall.Errno {
	obj, errno := e.object()
	if errno != 0 {
		return errno
	}
	defer func() { _ = unix.Close(obj) }()
	st, errno := statFD(obj)
	if errno != 0 {
		return errno
	}
	link := st.Mode&unix.S_IFMT == unix.S_IFLNK
	if req.Size != nil {
		f, errno := reopen(obj, unix.O_WRONLY|unix.O_NONBLOCK)
		if errno != 0 {
			return errno
		}
		errno = withFD(f, func(fd int) syscall.Errno { return sp.truncate(fd, int64(req.GetSize())) })
		_ = f.Close()
		if errno != 0 {
			return errno
		}
	}
	if req.Mode != nil && !link {
		if err := unix.Fchmodat(unix.AT_FDCWD, procPath(obj), req.GetMode()&0o1777, 0); err != nil {
			return errnoOf(err)
		}
	}
	ts := times(req)
	switch {
	case ts == nil:
		return 0
	case link:
		return errnoOf(unix.UtimesNanoAt(e.dir, e.name, ts, unix.AT_SYMLINK_NOFOLLOW))
	}
	return errnoOf(unix.UtimesNanoAt(unix.AT_FDCWD, procPath(obj), ts, 0))
}

func (s *server) Readlink(_ context.Context, req *guestpb.HomeNodeRequest) (*guestpb.HomeReadlinkReply, error) {
	e, errno := s.resolve(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeReadlinkReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	if e.isRoot() {
		return &guestpb.HomeReadlinkReply{Errno: int32(unix.EINVAL)}, nil
	}
	buf := make([]byte, maxPath)
	n, err := unix.Readlinkat(e.dir, e.name, buf)
	if err != nil {
		return &guestpb.HomeReadlinkReply{Errno: int32(errnoOf(err))}, nil
	}
	return &guestpb.HomeReadlinkReply{Target: buf[:n]}, nil
}

func (s *server) Readdir(_ context.Context, req *guestpb.HomeNodeRequest) (*guestpb.HomeReaddirReply, error) {
	if req.GetPath() == "" {
		reply := &guestpb.HomeReaddirReply{}
		for i := range s.shares {
			entry := &guestpb.HomeDirEntry{Name: strconv.Itoa(i)}
			if attr := s.getattr(entry.Name, nil).GetAttr(); attr != nil {
				entry.Mode, entry.Node = attr.GetMode()&unix.S_IFMT, attr.GetNode()
			}
			reply.Entries = append(reply.Entries, entry)
		}
		return reply, nil
	}
	e, errno := s.resolve(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeReaddirReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	obj, errno := e.object()
	if errno != 0 {
		return &guestpb.HomeReaddirReply{Errno: int32(errno)}, nil
	}
	dir, errno := reopen(obj, unix.O_RDONLY|unix.O_DIRECTORY)
	_ = unix.Close(obj)
	if errno != 0 {
		return &guestpb.HomeReaddirReply{Errno: int32(errno)}, nil
	}
	defer func() { _ = dir.Close() }()
	_, dirRel, _ := split(req.GetPath(), len(s.shares))
	reply := &guestpb.HomeReaddirReply{}
	size := 0
	for {
		names, err := dir.Readdirnames(readdirBatch)
		if errors.Is(err, io.EOF) {
			return reply, nil
		}
		if err != nil {
			return &guestpb.HomeReaddirReply{Errno: int32(errnoOf(err))}, nil
		}
		errno = withFD(dir, func(fd int) syscall.Errno {
			for _, name := range names {
				if e.share.hides(path.Join(dirRel, name)) {
					continue
				}
				var st unix.Statx_t
				if err := unix.Statx(fd, name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_TYPE|unix.STATX_INO|unix.STATX_BTIME, &st); err != nil {
					continue
				}
				if size += len(name) + 32; size > maxListing {
					return unix.EOVERFLOW
				}
				reply.Entries = append(reply.Entries, &guestpb.HomeDirEntry{Name: name, Mode: uint32(st.Mode) & unix.S_IFMT, Node: nodeID(&st)})
			}
			return 0
		})
		if errno != 0 {
			return &guestpb.HomeReaddirReply{Errno: int32(errno)}, nil
		}
	}
}

// created gives a new file the configured owner and the mode the guest
// asked for, without set-ID bits, through a descriptor of the file itself,
// so a symlink swapped in after the create is never followed.
func (s *server) created(e *entry, mode uint32) syscall.Errno {
	obj, errno := e.object()
	if errno != 0 {
		return errno
	}
	defer func() { _ = unix.Close(obj) }()
	if err := unix.Fchownat(obj, "", s.uid, s.gid, unix.AT_EMPTY_PATH); err != nil {
		return errnoOf(err)
	}
	st, errno := statFD(obj)
	if errno != 0 || st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return errno
	}
	return errnoOf(unix.Fchmodat(unix.AT_FDCWD, procPath(obj), mode&0o1777, 0))
}

// holdsPin reports whether rel in sh is a directory that holds another
// share's pinned subpath under the same source, which no request may rename
// or remove: the login share is served beneath the home, so its directory is
// reachable through the home share's own binds, past the pin on the file.
func (s *server) holdsPin(sh *share, rel string) bool {
	full := path.Join(sh.Subpath, rel)
	for i := range s.shares {
		o := &s.shares[i]
		if o == sh || o.Subpath == "" || o.Source != sh.Source {
			continue
		}
		if strings.HasPrefix(o.Subpath, full+"/") {
			return true
		}
	}
	return false
}

// mutable resolves a path whose directory entry a request changes.
func (s *server) mutable(p string) (*entry, syscall.Errno) {
	e, errno := s.resolve(p)
	if errno != 0 {
		return nil, errno
	}
	if e.isRoot() {
		e.close()
		return nil, unix.EBUSY
	}
	if errno = s.writable(e); errno != 0 {
		e.close()
		return nil, errno
	}
	_, rel, _ := split(p, len(s.shares))
	if s.holdsPin(e.share, rel) {
		e.close()
		return nil, unix.EBUSY
	}
	return e, 0
}

// renamable is mutable for a request that renames, removes or links a
// path, which a directory on the way to a hidden path never is: under
// another name, or with a symlink in its place, what it holds would no
// longer be hidden.
func (s *server) renamable(p string) (*entry, syscall.Errno) {
	e, errno := s.mutable(p)
	if errno != 0 {
		return nil, errno
	}
	if _, rel, _ := split(p, len(s.shares)); e.share.holdsHidden(rel) {
		e.close()
		return nil, unix.EBUSY
	}
	return e, 0
}

func (s *server) Mknod(_ context.Context, req *guestpb.HomeMknodRequest) (*guestpb.HomeEntryReply, error) {
	e, errno := s.mutable(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	mode := req.GetMode()
	var err error
	switch mode & unix.S_IFMT {
	case unix.S_IFDIR:
		err = unix.Mkdirat(e.dir, e.name, 0o700)
	case unix.S_IFREG, unix.S_IFIFO, unix.S_IFSOCK:
		err = unix.Mknodat(e.dir, e.name, mode&unix.S_IFMT|0o600, 0)
	default:
		err = unix.EPERM
	}
	if err != nil {
		return &guestpb.HomeEntryReply{Errno: int32(errnoOf(err))}, nil
	}
	return s.entryReply(e.statAfter(s.created(e, mode))), nil
}

func (s *server) Symlink(_ context.Context, req *guestpb.HomeSymlinkRequest) (*guestpb.HomeEntryReply, error) {
	e, errno := s.renamable(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	target := string(req.GetTarget())
	if target == "" || len(target) >= maxPath {
		return &guestpb.HomeEntryReply{Errno: int32(unix.EINVAL)}, nil
	}
	if err := unix.Symlinkat(target, e.dir, e.name); err != nil {
		return &guestpb.HomeEntryReply{Errno: int32(errnoOf(err))}, nil
	}
	return s.entryReply(e.statAfter(s.created(e, 0))), nil
}

// pair resolves two paths of one share, for a link or a rename.
func (s *server) pair(from, to string) (*entry, *entry, syscall.Errno) {
	i, _, okFrom := split(from, len(s.shares))
	j, _, okTo := split(to, len(s.shares))
	if okFrom && okTo && i != j {
		return nil, nil, unix.EXDEV
	}
	a, errno := s.renamable(from)
	if errno != 0 {
		return nil, nil, errno
	}
	b, errno := s.renamable(to)
	if errno != 0 {
		a.close()
		return nil, nil, errno
	}
	return a, b, 0
}

func (s *server) Link(_ context.Context, req *guestpb.HomeLinkRequest) (*guestpb.HomeEntryReply, error) {
	old, e, errno := s.pair(req.GetPath(), req.GetNewPath())
	if errno != 0 {
		return &guestpb.HomeEntryReply{Errno: int32(errno)}, nil
	}
	defer old.close()
	defer e.close()
	if err := unix.Linkat(old.dir, old.name, e.dir, e.name, 0); err != nil {
		return &guestpb.HomeEntryReply{Errno: int32(errnoOf(err))}, nil
	}
	return s.entryReply(e.stat()), nil
}

func (s *server) Remove(_ context.Context, req *guestpb.HomeRemoveRequest) (*guestpb.HomeErrnoReply, error) {
	e, errno := s.renamable(req.GetPath())
	if errno != 0 {
		return &guestpb.HomeErrnoReply{Errno: int32(errno)}, nil
	}
	defer e.close()
	flags := 0
	if req.GetDir() {
		flags = unix.AT_REMOVEDIR
	}
	return &guestpb.HomeErrnoReply{Errno: int32(errnoOf(unix.Unlinkat(e.dir, e.name, flags)))}, nil
}

func (s *server) Rename(_ context.Context, req *guestpb.HomeRenameRequest) (*guestpb.HomeErrnoReply, error) {
	if req.GetFlags()&^(unix.RENAME_NOREPLACE|unix.RENAME_EXCHANGE) != 0 {
		return &guestpb.HomeErrnoReply{Errno: int32(unix.EINVAL)}, nil
	}
	old, e, errno := s.pair(req.GetPath(), req.GetNewPath())
	if errno != 0 {
		return &guestpb.HomeErrnoReply{Errno: int32(errno)}, nil
	}
	defer old.close()
	defer e.close()
	err := unix.Renameat2(old.dir, old.name, e.dir, e.name, uint(req.GetFlags()))
	return &guestpb.HomeErrnoReply{Errno: int32(errnoOf(err))}, nil
}
