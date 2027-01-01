package home

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

const (
	// cacheTTL is how long the guest trusts what it learned of a name or a
	// file's attributes, so another VM's change shows in them within it.
	cacheTTL = time.Second
	// callTimeout bounds one operation, including waiting for the service
	// to come back after a restore.
	callTimeout = 2 * time.Minute
	// retries covers a connection cut under a call, as a save does.
	retries = 3
	// readAheadKiB replaces the kernel's 128 KiB in sysfs, as the mount's
	// MaxReadAhead can only lower it. From 1 MiB on, a session that fills
	// its memory can thrash for minutes on refaults of its own program
	// instead of being killed (TestKVMSessionThatFillsTheVMIsKilled).
	readAheadKiB = 512
)

// Mount mounts the service at dir and serves it from this process until the
// VM powers off. dial connects to the service; it runs again whenever the
// connection drops, as it does across a save and restore. pinned are the
// shares that are one file each mounted over its own path, readOnly those the
// guest cannot write.
func Mount(dir string, dial func(context.Context) (net.Conn, error), pinned, readOnly []int) error {
	return mount(dir, dial, false, pinned, readOnly)
}

// mount with locks forwards the programs' flock and fcntl locks to the
// service; without, the guest kernel holds them, inside the VM only.
func mount(dir string, dial func(context.Context) (net.Conn, error), locks bool, pinned, readOnly []int) error {
	o, err := newOps()
	if err != nil {
		return err
	}
	fsys := &filesystem{ops: o, pins: newPins(pinned), readOnly: readOnly}
	if locks {
		o.locks, o.runs = newLockTable(), map[string]bool{}
		fsys.lockOn(o.locks)
		fsys.writeBack = func(f *file) syscall.Errno { return f.inode.NotifyContent(0, 0) }
		go fsys.recoverLosses()
	}
	conn, err := grpc.NewClient("passthrough:///home",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return dial(ctx) }),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: 20 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: 500 * time.Millisecond},
			MinConnectTimeout: 5 * time.Second,
		}),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 10 * time.Second, Timeout: 5 * time.Second, PermitWithoutStream: true}),
		grpc.WithDefaultCallOptions(grpc.WaitForReady(true), grpc.MaxCallRecvMsgSize(maxMessage), grpc.MaxCallSendMsgSize(maxRequest)),
		grpc.WithUnaryInterceptor(o.hear),
	)
	if err != nil {
		return err
	}
	ttl := cacheTTL
	fsys.api = guestpb.NewHomeClient(conn)
	opts := &fs.Options{
		EntryTimeout: &ttl, AttrTimeout: &ttl, NegativeTimeout: &ttl,
		MountOptions: fuse.MountOptions{
			FsName: "cloudfield-home", Name: "cloudfield", AllowOther: true,
			DirectMount: true, DirectMountStrict: true,
			Options:  []string{"default_permissions"},
			MaxWrite: maxIO, MaxBackground: 64, DisableReadDirPlus: true,
			// Read returns bytes, which go-fuse cannot splice; each try
			// costs a pipe write.
			DisableSplice: true,
			// Requests in flight live in PID 1, outside the session's
			// memory cap; the kernel queues the rest.
			MaxInflightRequestBytes: 8 << 20,
			EnableLocks:             locks,
		},
	}
	raw := fs.NewNodeFS(&node{fsys: fsys, share: -1}, opts)
	if locks {
		raw = rawHooks{RawFileSystem: raw, fsys: fsys}
	}
	// go-fuse's direct mount opens /dev/fuse without O_CLOEXEC; ForkLock
	// keeps a spawn of this process from starting before it is marked.
	syscall.ForkLock.RLock()
	server, err := fuse.NewServer(raw, dir, &opts.MountOptions)
	if err == nil {
		err = fuseDevicesCloseOnExec()
	}
	syscall.ForkLock.RUnlock()
	if err == nil {
		go server.Serve()
		err = server.WaitMount()
	}
	if err != nil {
		_ = conn.Close()
		return err
	}
	var st unix.Stat_t
	if err = unix.Stat(dir, &st); err != nil {
		return fmt.Errorf("stat the home: %w", err)
	}
	bdi := fmt.Sprintf("/sys/class/bdi/%d:%d/read_ahead_kb", unix.Major(st.Dev), unix.Minor(st.Dev))
	if err = os.WriteFile(bdi, []byte(strconv.Itoa(readAheadKiB)), 0); err != nil {
		return fmt.Errorf("set the home's read-ahead: %w", err)
	}
	return nil
}

// fuseDevice is /dev/fuse: misc major 10, FUSE_MINOR 229.
var fuseDevice = unix.Mkdev(10, 229)

// fuseDevicesCloseOnExec marks every descriptor of this process that is open
// on the FUSE device close-on-exec.
func fuseDevicesCloseOnExec() error {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return fmt.Errorf("list the descriptors: %w", err)
	}
	for _, e := range entries {
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			return fmt.Errorf("list the descriptors: %w", err)
		}
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Rdev != fuseDevice {
			continue
		}
		if _, err = unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return fmt.Errorf("mark descriptor %d close-on-exec: %w", fd, err)
		}
	}
	return nil
}

type filesystem struct {
	api     guestpb.HomeClient
	handles atomic.Uint64
	ops     *ops
	pins    *pins
	// readOnly are the indexes of the shares the guest cannot write.
	readOnly []int
	// locks is nil on a mount without locks.
	locks *lockTable
	// flushing maps each FLUSH in flight to its lock owner, writebacks
	// holds each writeback WRITE in flight (rawHooks).
	flushing, writebacks sync.Map
	// With locks, others holds a slot for each call in flight but a waiting
	// lock call's slice, waiting one for each slice, and writingBack one for
	// each lock call waiting for its writeback; blocked counts the blocking
	// lock requests (lockcall_linux.go).
	others, waiting, writingBack chan struct{}
	blocked                      atomic.Int32
	// writeBack drops a file's cached pages, writing the dirty ones back.
	writeBack func(*file) syscall.Errno
	// With locks, files maps each handle id from its Open to the end of its
	// Release to its *file, for the recovery to reopen and name it;
	// sliceCancels holds the cancel of each wait slice's attempt out.
	files, sliceCancels sync.Map
}

func (fsys *filesystem) lockOn(t *lockTable) {
	fsys.locks = t
	fsys.others, fsys.waiting = make(chan struct{}, otherCalls), make(chan struct{}, maxWaiters)
	fsys.writingBack = make(chan struct{}, maxWritingBack)
}

// ops numbers the mount's operations, so the service can tell a repeat
// from a new call; boot tells two boots of the VM apart.
type ops struct {
	boot string

	mu     sync.Mutex
	last   uint64
	flying map[uint64]struct{}
	// heard is the service run that answered last; with locks, the newest.
	heard string
	// locks learns each run of the service from its first reply; runs are
	// those heard, so a late reply of an older run is not taken for a new,
	// nor named as heard.
	locks *lockTable
	runs  map[string]bool
}

func newOps() (*ops, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, fmt.Errorf("number the home's operations: %w", err)
	}
	return &ops{boot: hex.EncodeToString(b[:]), flying: map[uint64]struct{}{}}, nil
}

// begin numbers an operation and returns the service run heard before it.
func (o *ops) begin() (uint64, string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.last++
	o.flying[o.last] = struct{}{}
	return o.last, o.heard
}

// hear notes the service run each reply names.
func (o *ops) hear(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	var md metadata.MD
	err := invoker(ctx, method, req, reply, cc, append(opts, grpc.Header(&md))...)
	if s := md.Get(ServiceKey); len(s) == 1 {
		o.mu.Lock()
		switch {
		case o.locks == nil:
			o.heard = s[0]
		case !o.runs[s[0]]:
			o.runs[s[0]], o.heard = true, s[0]
			// Before the reply's answer is applied: answers to calls sent
			// to the run before are then stale.
			o.locks.newRun(s[0])
		}
		o.mu.Unlock()
	}
	return err
}

func (o *ops) end(n uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.flying, n)
}

// doneBelow is the lowest number still in flight: every operation below it
// has finished.
func (o *ops) doneBelow() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	low := o.last + 1
	for n := range o.flying {
		low = min(low, n)
	}
	return low
}

type reply interface{ GetErrno() int32 }

// call runs one operation, again after a connection that dropped under it.
// Every attempt carries the operation's id, so a service that ran it before
// the cut answers the repeat with that run's result. The kernel's interrupt
// does not end it, since the service may already have run it.
func call[R reply](ctx context.Context, fsys *filesystem, op func(context.Context) (R, error)) (R, syscall.Errno) {
	if fsys.others != nil {
		fsys.others <- struct{}{}
		defer func() { <-fsys.others }()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
	defer cancel()
	n, heard := fsys.ops.begin()
	defer fsys.ops.end(n)
	id := fsys.ops.boot + "-" + strconv.FormatUint(n, 10)
	for attempt := 1; ; attempt++ {
		r, err := op(metadata.AppendToOutgoingContext(ctx, OpIDKey, id, AttemptKey, strconv.Itoa(attempt),
			DoneBelowKey, strconv.FormatUint(fsys.ops.doneBelow(), 10), ServiceKey, heard))
		if err == nil {
			return r, syscall.Errno(r.GetErrno())
		}
		if status.Code(err) == codes.Unavailable && attempt < retries && ctx.Err() == nil {
			continue
		}
		slog.Warn("guest: home file service", "error", err)
		return r, syscall.EIO
	}
}

// node is one file of the service, named by its path from the root; its
// share is -1 for the root.
type node struct {
	fs.Inode
	fsys  *filesystem
	share int

	mu sync.Mutex
	// opened is the host file the guest's cache of the node is of: the one
	// the node was created with, or last opened.
	opened version

	// failedWrites counts the node's writeback Writes that failed,
	// writeErrno the last one's errno: a writeback learns whether its own
	// did. A program's own write(2) that fails fails only that program.
	failedWrites atomic.Uint64
	writeErrno   atomic.Int32
}

// fenced reports whether n's file is fenced and a handle of it from before
// the fence is still open: an open of it and a path call naming it answer
// EIO.
func (n *node) fenced() bool {
	if n.fsys.locks == nil || n.share < 0 {
		return false
	}
	n.mu.Lock()
	host := n.opened.node
	n.mu.Unlock()
	return n.fsys.locks.fencedFile(fileKey{uint32(n.share), host})
}

func fencedInode(i *fs.Inode) bool {
	if i == nil {
		return false
	}
	n, ok := i.Operations().(*node)
	return ok && n.fenced()
}

// version tells apart two host files at one path, or one file before and
// after a change.
type version struct {
	node, size   uint64
	mtime, ctime int64
}

func versionOf(a *guestpb.HomeAttr) version {
	return version{node: a.GetNode(), size: a.GetSize(), mtime: a.GetMtimeNs(), ctime: a.GetCtimeNs()}
}

var (
	_ fs.NodeLookuper   = (*node)(nil)
	_ fs.NodeGetattrer  = (*node)(nil)
	_ fs.NodeSetattrer  = (*node)(nil)
	_ fs.NodeReadlinker = (*node)(nil)
	_ fs.NodeReaddirer  = (*node)(nil)
	_ fs.NodeMkdirer    = (*node)(nil)
	_ fs.NodeMknoder    = (*node)(nil)
	_ fs.NodeSymlinker  = (*node)(nil)
	_ fs.NodeLinker     = (*node)(nil)
	_ fs.NodeUnlinker   = (*node)(nil)
	_ fs.NodeRmdirer    = (*node)(nil)
	_ fs.NodeRenamer    = (*node)(nil)
	_ fs.NodeCreater    = (*node)(nil)
	_ fs.NodeOpener     = (*node)(nil)
	_ fs.NodeStatfser   = (*node)(nil)
)

// path names n from the root. A node whose name was removed gets a path no
// share has, so it never names another file.
func (n *node) path() string { return n.Path(n.Root()) }

func (n *node) child(name string) string {
	if p := n.path(); p != "" {
		return p + "/" + name
	}
	return name
}

func (n *node) childShare(name string) int {
	if n.share >= 0 {
		return n.share
	}
	i, err := strconv.Atoi(name)
	if err != nil {
		return -1
	}
	return i
}

// ino keeps the same host file apart in two shares: each share has its own
// read-only flag.
func ino(share int, node uint64) uint64 {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[:8], uint64(share))
	binary.LittleEndian.PutUint64(b[8:], node)
	h := fnv.New64a()
	_, _ = h.Write(b[:])
	if v := h.Sum64(); v > fuse.FUSE_ROOT_ID && v != ^uint64(0) {
		return v
	}
	return fuse.FUSE_ROOT_ID + 1
}

// fill answers size 0 for a file whose truncate is held.
func (fsys *filesystem) fill(out *fuse.Attr, a *guestpb.HomeAttr, inode uint64) {
	out.Ino, out.Size, out.Blocks, out.Mode, out.Nlink = inode, a.GetSize(), a.GetBlocks(), a.GetMode(), a.GetNlink()
	if fsys.pins.held(a.GetNode()) != nil {
		out.Size, out.Blocks = 0, 0
	}
	out.Owner = fuse.Owner{Uid: a.GetUid(), Gid: a.GetGid()}
	out.Blksize = 4096
	atime, mtime, ctime := time.Unix(0, a.GetAtimeNs()), time.Unix(0, a.GetMtimeNs()), time.Unix(0, a.GetCtimeNs())
	out.SetTimes(&atime, &mtime, &ctime)
}

// inode numbers the file at path. A socket in a read-only share keeps its
// number when the host replaces it: the guest reaches it only through the
// helper's socket bound over it, which the kernel unmounts once the path
// names another inode.
func (n *node) inode(share int, path string, a *guestpb.HomeAttr) uint64 {
	if share < 0 {
		return fuse.FUSE_ROOT_ID
	}
	if a.GetMode()&syscall.S_IFMT == syscall.S_IFSOCK && slices.Contains(n.fsys.readOnly, share) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(path))
		return ino(share, h.Sum64())
	}
	return ino(share, a.GetNode())
}

func (n *node) newChild(ctx context.Context, name string, a *guestpb.HomeAttr, out *fuse.EntryOut) *fs.Inode {
	share := n.childShare(name)
	id := n.inode(share, n.child(name), a)
	n.fsys.fill(&out.Attr, a, id)
	return n.NewInode(ctx, &node{fsys: n.fsys, share: share, opened: versionOf(a)}, fs.StableAttr{Mode: a.GetMode() & syscall.S_IFMT, Ino: id})
}

func (n *node) entry(ctx context.Context, name string, out *fuse.EntryOut, op func(context.Context) (*guestpb.HomeEntryReply, error)) (*fs.Inode, syscall.Errno) {
	r, errno := call(ctx, n.fsys, op)
	if errno != 0 {
		return nil, errno
	}
	return n.newChild(ctx, name, r.GetAttr(), out), 0
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	req := &guestpb.HomeNodeRequest{Path: n.child(name)}
	return n.entry(ctx, name, out, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Lookup(ctx, req) })
}

func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if fh, ok := f.(*file); ok && fh.fenced() {
		return syscall.EIO
	}
	req := &guestpb.HomeNodeRequest{Path: n.path(), Handle: handleOf(f)}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Getattr(ctx, req) })
	if errno == 0 {
		n.fsys.fill(&out.Attr, r.GetAttr(), n.inode(n.share, req.GetPath(), r.GetAttr()))
	}
	return errno
}

// Setattr ignores owner changes: every file belongs to the session user.
// Of a fenced file it refuses a size change by path; the kernel sends
// chmod and utimes without a handle even through a descriptor, and they
// go through.
func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	_, resize := in.GetSize()
	if fh, ok := f.(*file); ok && fh.fenced() || f == nil && resize && n.fenced() {
		return syscall.EIO
	}
	req := &guestpb.HomeSetattrRequest{Path: n.path(), Handle: handleOf(f)}
	if mode, ok := in.GetMode(); ok {
		req.Mode = &mode
	}
	if size, ok := in.GetSize(); ok {
		req.Size = &size
	}
	req.AtimeNow, req.MtimeNow = in.Valid&fuse.FATTR_ATIME_NOW != 0, in.Valid&fuse.FATTR_MTIME_NOW != 0
	if in.Valid&(fuse.FATTR_ATIME|fuse.FATTR_ATIME_NOW) == fuse.FATTR_ATIME {
		ns := int64(in.Atime)*1e9 + int64(in.Atimensec)
		req.AtimeNs = &ns
	}
	if in.Valid&(fuse.FATTR_MTIME|fuse.FATTR_MTIME_NOW) == fuse.FATTR_MTIME {
		ns := int64(in.Mtime)*1e9 + int64(in.Mtimensec)
		req.MtimeNs = &ns
	}
	fh, _ := f.(*file)
	n.mu.Lock()
	host := n.opened.node
	n.mu.Unlock()
	r, errno := n.fsys.setattr(ctx, n.share, host, fh, req)
	if errno == 0 {
		n.fsys.fill(&out.Attr, r.GetAttr(), n.inode(n.share, req.GetPath(), r.GetAttr()))
	}
	return errno
}

func (n *node) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	req := &guestpb.HomeNodeRequest{Path: n.path()}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeReadlinkReply, error) { return n.fsys.api.Readlink(ctx, req) })
	return r.GetTarget(), errno
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	req := &guestpb.HomeNodeRequest{Path: n.path()}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeReaddirReply, error) { return n.fsys.api.Readdir(ctx, req) })
	if errno != 0 {
		return nil, errno
	}
	entries := make([]fuse.DirEntry, 0, len(r.GetEntries()))
	for _, e := range r.GetEntries() {
		entries = append(entries, fuse.DirEntry{Name: e.GetName(), Mode: e.GetMode(), Ino: ino(n.childShare(e.GetName()), e.GetNode())})
	}
	return fs.NewListDirStream(entries), 0
}

func (n *node) mknod(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	req := &guestpb.HomeMknodRequest{Path: n.child(name), Mode: mode}
	return n.entry(ctx, name, out, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Mknod(ctx, req) })
}

func (n *node) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return n.mknod(ctx, name, mode|syscall.S_IFDIR, out)
}

func (n *node) Mknod(ctx context.Context, name string, mode, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return n.mknod(ctx, name, mode, out)
}

func (n *node) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	req := &guestpb.HomeSymlinkRequest{Path: n.child(name), Target: []byte(target)}
	return n.entry(ctx, name, out, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Symlink(ctx, req) })
}

func (n *node) Link(ctx context.Context, target fs.InodeEmbedder, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if fencedInode(target.EmbeddedInode()) {
		return nil, syscall.EIO
	}
	req := &guestpb.HomeLinkRequest{Path: target.EmbeddedInode().Path(n.Root()), NewPath: n.child(name)}
	return n.entry(ctx, name, out, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Link(ctx, req) })
}

func (n *node) remove(ctx context.Context, name string, dir bool) syscall.Errno {
	req := &guestpb.HomeRemoveRequest{Path: n.child(name), Dir: dir}
	_, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return n.fsys.api.Remove(ctx, req) })
	return errno
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	if fencedInode(n.GetChild(name)) {
		return syscall.EIO
	}
	return n.remove(ctx, name, false)
}

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, true)
}

func (n *node) Rename(ctx context.Context, name string, parent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if fencedInode(n.GetChild(name)) || fencedInode(parent.EmbeddedInode().GetChild(newName)) {
		return syscall.EIO
	}
	newPath := newName
	if p := parent.EmbeddedInode().Path(n.Root()); p != "" {
		newPath = p + "/" + newName
	}
	req := &guestpb.HomeRenameRequest{Path: n.child(name), NewPath: newPath, Flags: flags}
	_, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return n.fsys.api.Rename(ctx, req) })
	return errno
}

func (n *node) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	h := &guestpb.HomeHandle{Id: n.fsys.handles.Add(1), Flags: flags}
	req := &guestpb.HomeOpenRequest{Path: n.child(name), Handle: h, Create: true, Mode: mode}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Open(ctx, req) })
	if errno != 0 {
		return nil, nil, 0, errno
	}
	h.Node = r.GetAttr().GetNode()
	child := n.newChild(ctx, name, r.GetAttr(), out)
	f := &file{handle: h, inode: child, fsys: n.fsys, share: uint32(n.childShare(name))}
	h.Share = &f.share
	if errno = n.fsys.opened(ctx, f); errno != 0 {
		return nil, nil, 0, errno
	}
	return child, f, fuse.FOPEN_KEEP_CACHE, 0
}

// Open keeps the guest's cached pages and attributes of the file only while
// the host's file is the one the guest last opened, unchanged.
//
// A node that lost its name to a rename or unlink in this mount has a path
// under go-fuse's ".go-fuse.<n>/deleted"; no share is named so. ESTALE
// makes open(2) walk the path again, so a reader that looked the name up
// just before a rename replaced the file opens the new one.
func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	p := n.path()
	if strings.HasPrefix(p, ".go-fuse.") {
		return nil, 0, syscall.ESTALE
	}
	if n.fenced() {
		return nil, 0, syscall.EIO
	}
	h := &guestpb.HomeHandle{Id: n.fsys.handles.Add(1), Flags: flags}
	req := &guestpb.HomeOpenRequest{Path: p, Handle: h}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Open(ctx, req) })
	if errno != 0 {
		return nil, 0, errno
	}
	h.Node = r.GetAttr().GetNode()
	f := &file{handle: h, inode: n.EmbeddedInode(), fsys: n.fsys, share: uint32(n.share)}
	h.Share = &f.share
	if errno = n.fsys.opened(ctx, f); errno != 0 {
		return nil, 0, errno
	}
	n.mu.Lock()
	v := versionOf(r.GetAttr())
	if v == n.opened {
		n.mu.Unlock()
		return f, fuse.FOPEN_KEEP_CACHE, 0
	}
	// The attributes only; the kernel drops the pages of an open without
	// FOPEN_KEEP_CACHE.
	if errno = n.NotifyContent(-1, 0); errno == 0 {
		n.opened = v
	}
	n.mu.Unlock()
	if errno != 0 {
		_ = f.Release(ctx)
		return nil, 0, errno
	}
	return f, 0, 0
}

func (n *node) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	req := &guestpb.HomeNodeRequest{Path: n.path()}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeStatfsReply, error) { return n.fsys.api.Statfs(ctx, req) })
	if errno == 0 {
		*out = fuse.StatfsOut{
			Blocks: r.GetBlocks(), Bfree: r.GetBfree(), Bavail: r.GetBavail(), Files: r.GetFiles(), Ffree: r.GetFfree(),
			Bsize: r.GetBsize(), NameLen: r.GetNamelen(), Frsize: r.GetFrsize(),
		}
	}
	return errno
}

// file is an open file; its path is looked up at each call, so a rename
// while it is open is followed.
type file struct {
	handle *guestpb.HomeHandle
	inode  *fs.Inode
	fsys   *filesystem
	// share is the share the handle was opened through, the first part of
	// its path; the handle names it to the service, as the Open reply
	// carries none.
	share uint32
	// spent is set once the handle wrote or a truncate it held was sent:
	// it holds none again.
	spent atomic.Bool
}

var (
	_ fs.FileReader   = (*file)(nil)
	_ fs.FileWriter   = (*file)(nil)
	_ fs.FileFsyncer  = (*file)(nil)
	_ fs.FileFlusher  = (*file)(nil)
	_ fs.FileReleaser = (*file)(nil)
	_ fs.FileGetlker  = (*file)(nil)
	_ fs.FileSetlker  = (*file)(nil)
	_ fs.FileSetlkwer = (*file)(nil)
)

func handleOf(f fs.FileHandle) *guestpb.HomeHandle {
	if fh, ok := f.(*file); ok {
		return fh.handle
	}
	return nil
}

func (f *file) path() string { return f.inode.Path(f.inode.Root()) }

// fenced reports whether f's file was fenced while f was open, or its Open
// out: every call through f but Flush and Release answers EIO unsent, before
// it waits for a slot.
func (f *file) fenced() bool {
	return f.fsys.locks != nil && f.fsys.locks.fenced(f.handle.GetId())
}

func (f *file) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if f.fenced() {
		return nil, syscall.EIO
	}
	if f.fsys.pins.held(f.handle.GetNode()) != nil {
		return fuse.ReadResultData(nil), 0
	}
	req := &guestpb.HomeReadRequest{Path: f.path(), Handle: f.handle, Offset: off, Size: uint32(len(dest))}
	r, errno := call(ctx, f.fsys, func(ctx context.Context) (*guestpb.HomeReadReply, error) { return f.fsys.api.Read(ctx, req) })
	if errno != 0 {
		return nil, errno
	}
	return fuse.ReadResultData(r.GetData()), 0
}

func (f *file) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	var r *guestpb.HomeWriteReply
	errno := syscall.EIO
	if !f.fenced() {
		req := &guestpb.HomeWriteRequest{Path: f.path(), Handle: f.handle, Offset: off, Data: data}
		r, errno = f.fsys.write(ctx, f, req)
	}
	if _, back := f.fsys.writebacks.Load(ctx.(*fuse.Context).Cancel); back && errno != 0 {
		n := f.inode.Operations().(*node)
		n.writeErrno.Store(int32(errno))
		n.failedWrites.Add(1)
	}
	return r.GetWritten(), errno
}

func (f *file) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	if f.fenced() {
		return syscall.EIO
	}
	return f.fsys.fsync(ctx, f, &guestpb.HomeHandleRequest{Path: f.path(), Handle: f.handle, Datasync: flags&1 != 0})
}

// Flush has no data to send: every write already reached the host. With
// locks it ends the owner's byte-range locks on the file, as close(2) does.
func (f *file) Flush(ctx context.Context) syscall.Errno {
	if f.fsys.locks == nil {
		return 0
	}
	return f.releaseOwner(ctx)
}

func (f *file) Release(ctx context.Context) syscall.Errno {
	if f.fsys.released(f) {
		_ = f.inode.NotifyContent(-1, 0)
	}
	if f.fsys.locks != nil {
		return f.release(ctx)
	}
	req := &guestpb.HomeHandleRequest{Handle: f.handle}
	_, errno := call(context.WithoutCancel(ctx), f.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return f.fsys.api.Release(ctx, req) })
	return errno
}
