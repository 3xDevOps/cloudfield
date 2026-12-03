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

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
// connection drops, as it does across a save and restore.
func Mount(dir string, dial func(context.Context) (net.Conn, error)) error {
	o, err := newOps()
	if err != nil {
		return err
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
	root := &node{fsys: &filesystem{api: guestpb.NewHomeClient(conn), ops: o}, share: -1}
	_, err = fs.Mount(dir, root, &fs.Options{
		EntryTimeout: &ttl, AttrTimeout: &ttl, NegativeTimeout: &ttl,
		MountOptions: fuse.MountOptions{
			FsName: "aether-home", Name: "aether", AllowOther: true,
			DirectMount: true, DirectMountStrict: true,
			Options:  []string{"default_permissions"},
			MaxWrite: maxIO, MaxBackground: 64, DisableReadDirPlus: true,
			// Read returns bytes, which go-fuse cannot splice; each try
			// costs a pipe write.
			DisableSplice: true,
			// Requests in flight live in PID 1, outside the session's
			// memory cap; the kernel queues the rest.
			MaxInflightRequestBytes: 8 << 20,
		},
	})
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

type filesystem struct {
	api     guestpb.HomeClient
	handles atomic.Uint64
	ops     *ops
}

// ops numbers the mount's operations, so the service can tell a repeat
// from a new call; boot tells two boots of the VM apart.
type ops struct {
	boot string

	mu     sync.Mutex
	last   uint64
	flying map[uint64]struct{}
	// heard is the service run that answered last.
	heard string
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
		o.heard = s[0]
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
// the cut answers the repeat with that run's result.
func call[R reply](ctx context.Context, fsys *filesystem, op func(context.Context) (R, error)) (R, syscall.Errno) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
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
		if ctx.Err() != nil && status.Code(err) == codes.Canceled {
			return r, syscall.EINTR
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
	files  []*file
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

func fill(out *fuse.Attr, a *guestpb.HomeAttr, inode uint64) {
	out.Ino, out.Size, out.Blocks, out.Mode, out.Nlink = inode, a.GetSize(), a.GetBlocks(), a.GetMode(), a.GetNlink()
	out.Owner = fuse.Owner{Uid: a.GetUid(), Gid: a.GetGid()}
	out.Blksize = 4096
	atime, mtime, ctime := time.Unix(0, a.GetAtimeNs()), time.Unix(0, a.GetMtimeNs()), time.Unix(0, a.GetCtimeNs())
	out.SetTimes(&atime, &mtime, &ctime)
}

func (n *node) inode(share int, a *guestpb.HomeAttr) uint64 {
	if share < 0 {
		return fuse.FUSE_ROOT_ID
	}
	return ino(share, a.GetNode())
}

func (n *node) newChild(ctx context.Context, name string, a *guestpb.HomeAttr, out *fuse.EntryOut) *fs.Inode {
	share := n.childShare(name)
	id := n.inode(share, a)
	fill(&out.Attr, a, id)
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

// Getattr gets a handle from go-fuse, the node's oldest open one, as fstat
// sends none. A handle closed in the process that opened it is likely only
// waiting for its RELEASE, so when that process asks and has exactly one
// other handle of the node open, that handle answers: a program that closed
// one version and opened the next gets the next one's size, not the old
// one's. With two open, the guest cannot tell which one fstat is for.
func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if g := n.onlyOpen(ctx, f); g != nil {
		defer g.users.Done()
		f = g
	}
	req := &guestpb.HomeNodeRequest{Path: n.path(), Handle: handleOf(f)}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Getattr(ctx, req) })
	if errno == 0 {
		fill(&out.Attr, r.GetAttr(), n.inode(n.share, r.GetAttr()))
	}
	return errno
}

// onlyOpen returns, counted as a user until Done, the handle Getattr
// answers from in place of f, or nil to answer from f.
func (n *node) onlyOpen(ctx context.Context, f fs.FileHandle) *file {
	old, ok := f.(*file)
	if !ok || !old.closed.Load() || old.owner != processOf(ctx) {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var g *file
	for _, h := range n.files {
		if h.owner == old.owner && !h.closed.Load() {
			if g != nil {
				return nil
			}
			g = h
		}
	}
	if g != nil {
		g.users.Add(1)
	}
	return g
}

// processOf returns the process of the thread FUSE names as the caller, or
// 0 when it is unknown: FUSE gives thread 0 for one outside the mount's pid
// namespace, and a thread can exit before its status is read.
func processOf(ctx context.Context) int {
	caller, ok := fuse.FromContext(ctx)
	if !ok || caller.Pid == 0 {
		return 0
	}
	status, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(caller.Pid), 10) + "/status")
	if err != nil {
		return 0
	}
	_, rest, _ := strings.Cut(string(status), "\nTgid:")
	line, _, _ := strings.Cut(rest, "\n")
	tgid, _ := strconv.Atoi(strings.TrimSpace(line))
	return tgid
}

func (n *node) track(ctx context.Context, f *file) *file {
	f.owner = processOf(ctx)
	n.mu.Lock()
	n.files = append(n.files, f)
	n.mu.Unlock()
	return f
}

// Setattr ignores owner changes: every file belongs to the session user.
func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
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
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Setattr(ctx, req) })
	if errno == 0 {
		fill(&out.Attr, r.GetAttr(), n.inode(n.share, r.GetAttr()))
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
	req := &guestpb.HomeLinkRequest{Path: target.EmbeddedInode().Path(n.Root()), NewPath: n.child(name)}
	return n.entry(ctx, name, out, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Link(ctx, req) })
}

func (n *node) remove(ctx context.Context, name string, dir bool) syscall.Errno {
	req := &guestpb.HomeRemoveRequest{Path: n.child(name), Dir: dir}
	_, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return n.fsys.api.Remove(ctx, req) })
	return errno
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, false)
}

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, true)
}

func (n *node) Rename(ctx context.Context, name string, parent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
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
	f := &file{handle: h, inode: child, fsys: n.fsys}
	child.Operations().(*node).track(ctx, f)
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
	h := &guestpb.HomeHandle{Id: n.fsys.handles.Add(1), Flags: flags}
	req := &guestpb.HomeOpenRequest{Path: p, Handle: h}
	r, errno := call(ctx, n.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return n.fsys.api.Open(ctx, req) })
	if errno != 0 {
		return nil, 0, errno
	}
	h.Node = r.GetAttr().GetNode()
	f := &file{handle: h, inode: n.EmbeddedInode(), fsys: n.fsys}
	n.mu.Lock()
	v := versionOf(r.GetAttr())
	if v == n.opened {
		n.mu.Unlock()
		return n.track(ctx, f), fuse.FOPEN_KEEP_CACHE, 0
	}
	// The attributes only; the kernel drops the pages of an open without
	// FOPEN_KEEP_CACHE.
	if errno = n.NotifyContent(-1, 0); errno == 0 {
		n.opened = v
	}
	n.mu.Unlock()
	if errno != 0 {
		_ = f.release(ctx)
		return nil, 0, errno
	}
	return n.track(ctx, f), 0, 0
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
	// owner is the process that opened the file, and closed tells that it
	// has since closed a descriptor of it.
	owner  int
	closed atomic.Bool
	users  sync.WaitGroup
}

var (
	_ fs.FileReader   = (*file)(nil)
	_ fs.FileWriter   = (*file)(nil)
	_ fs.FileFsyncer  = (*file)(nil)
	_ fs.FileFlusher  = (*file)(nil)
	_ fs.FileReleaser = (*file)(nil)
)

func handleOf(f fs.FileHandle) *guestpb.HomeHandle {
	if fh, ok := f.(*file); ok {
		return fh.handle
	}
	return nil
}

func (f *file) path() string { return f.inode.Path(f.inode.Root()) }

func (f *file) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	req := &guestpb.HomeReadRequest{Path: f.path(), Handle: f.handle, Offset: off, Size: uint32(len(dest))}
	r, errno := call(ctx, f.fsys, func(ctx context.Context) (*guestpb.HomeReadReply, error) { return f.fsys.api.Read(ctx, req) })
	if errno != 0 {
		return nil, errno
	}
	return fuse.ReadResultData(r.GetData()), 0
}

func (f *file) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	req := &guestpb.HomeWriteRequest{Path: f.path(), Handle: f.handle, Offset: off, Data: data}
	r, errno := call(ctx, f.fsys, func(ctx context.Context) (*guestpb.HomeWriteReply, error) { return f.fsys.api.Write(ctx, req) })
	return r.GetWritten(), errno
}

func (f *file) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	req := &guestpb.HomeHandleRequest{Path: f.path(), Handle: f.handle, Datasync: flags&1 != 0}
	_, errno := call(ctx, f.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return f.fsys.api.Fsync(ctx, req) })
	return errno
}

// Flush has nothing to send: every write already reached the host. Linux
// sends it at every close(2), from the closing thread.
func (f *file) Flush(ctx context.Context) syscall.Errno {
	if f.owner != 0 && processOf(ctx) == f.owner {
		f.closed.Store(true)
	}
	return 0
}

func (f *file) Release(ctx context.Context) syscall.Errno {
	n := f.inode.Operations().(*node)
	n.mu.Lock()
	for i, h := range n.files {
		if h == f {
			n.files = append(n.files[:i], n.files[i+1:]...)
			break
		}
	}
	n.mu.Unlock()
	f.users.Wait()
	return f.release(ctx)
}

func (f *file) release(ctx context.Context) syscall.Errno {
	req := &guestpb.HomeHandleRequest{Handle: f.handle}
	_, errno := call(context.WithoutCancel(ctx), f.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return f.fsys.api.Release(ctx, req) })
	return errno
}
