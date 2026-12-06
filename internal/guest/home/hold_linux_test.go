package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// pinnedNames are the login files a session pins: share 0 is the home,
// share 1+i the i-th name pinned, and the share after them the first name
// as a plain subpath.
var pinnedNames = []string{".claude/.credentials.json", ".claude/.claude.json", ".claude/.config.json", ".gemini/oauth_creds.json"}

func pinnedShare(rel string) string { return strconv.Itoa(1 + slices.Index(pinnedNames, rel)) }

var plainShare = strconv.Itoa(1 + len(pinnedNames))

// madeUp is a made-up file of size bytes.
func madeUp(rel, tag string, size int) string {
	head := `{"file":"` + rel + `","version":"` + tag + `","pad":"`
	return head + strings.Repeat(tag[:1], max(size-len(head)-2, 0)) + `"}`
}

// pinnedHome is a home holding a made-up file of 300 bytes at each pinned
// name.
func pinnedHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	for _, rel := range pinnedNames {
		if err := os.MkdirAll(filepath.Join(home, filepath.Dir(rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, rel), []byte(madeUp(rel, "old", 300)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

func readHost(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// sent is a call the service received.
type sent struct {
	method string
	req    proto.Message
}

// guestVM is one VM without a mount: the helper's filesystem, calling a
// real service over a unix socket as a VM's monitor serves it, on a data
// filesystem of 100 GiB with free bytes free and a 5 GiB reserve. Its
// methods are the requests the guest kernel sends the helper.
type guestVM struct {
	t      *testing.T
	home   string
	socket string
	// old serves a service without WriteCut.
	old  bool
	free atomic.Uint64

	svc  *server
	g    *grpc.Server
	mu   sync.Mutex
	sent []sent

	fsys  *filesystem
	nodes map[string]uint64
}

// newGuestVM serves home with pinnedNames' shares marked pinned when
// pinned.
func newGuestVM(t *testing.T, home string, pinned bool) *guestVM {
	t.Helper()
	v := &guestVM{t: t, home: home, socket: filepath.Join(t.TempDir(), "home.sock"), nodes: map[string]uint64{}}
	v.free.Store(50 << 30)
	v.serve()
	t.Cleanup(v.lose)
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient("unix://"+v.socket, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.Config{BaseDelay: 5 * time.Millisecond, Multiplier: 1, MaxDelay: 5 * time.Millisecond}}),
		grpc.WithDefaultCallOptions(grpc.WaitForReady(true)), grpc.WithUnaryInterceptor(o.hear))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var shares []int
	if pinned {
		for _, rel := range pinnedNames {
			i, _ := strconv.Atoi(pinnedShare(rel))
			shares = append(shares, i)
		}
	}
	v.fsys = &filesystem{api: guestpb.NewHomeClient(conn), ops: o, pins: newPins(shares)}
	return v
}

func (v *guestVM) serve() {
	t := v.t
	shares := []Share{{Source: v.home}}
	for _, rel := range pinnedNames {
		shares = append(shares, Share{Source: v.home, Subpath: rel})
	}
	shares = append(shares, Share{Source: v.home, Subpath: pinnedNames[0]})
	v.svc = newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: shares}, Reserve{Dir: "/data"})
	v.svc.space.measure = func(string) (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: v.free.Load()}, nil
	}
	k := newKept()
	record := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		v.mu.Lock()
		v.sent = append(v.sent, sent{info.FullMethod[strings.LastIndex(info.FullMethod, "/")+1:], proto.Clone(req.(proto.Message))})
		v.mu.Unlock()
		return handler(ctx, req)
	}
	v.g = grpc.NewServer(grpc.StatsHandler(k), grpc.ChainUnaryInterceptor(record, v.svc.gate(k.service), k.intercept))
	desc := guestpb.Home_ServiceDesc
	if v.old {
		desc.Methods = slices.DeleteFunc(slices.Clone(desc.Methods), func(m grpc.MethodDesc) bool { return m.MethodName == "WriteCut" })
	}
	v.g.RegisterService(&desc, v.svc)
	_ = os.Remove(v.socket)
	l, err := net.Listen("unix", v.socket)
	if err != nil {
		t.Fatal(err)
	}
	// A server stopped before its Serve began closes l then, which would
	// remove the next service's socket.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	g := v.g
	go func() { _ = g.Serve(l) }()
}

// lose stands for the VM lost: the service ends and nothing more is sent.
func (v *guestVM) lose() {
	if v.svc != nil {
		v.g.Stop()
		v.svc.close()
		v.svc = nil
	}
}

// restore stands for a save and restore of the VM: a new service, old
// when old, and the helper as it was.
func (v *guestVM) restore(old bool) {
	v.lose()
	v.old = old
	v.serve()
}

// reserve sets the data filesystem's free space, read again at once.
func (v *guestVM) reserve(low bool) {
	v.free.Store(50 << 30)
	if low {
		v.free.Store(1 << 30)
	}
	v.svc.space.mu.Lock()
	v.svc.space.read = time.Time{}
	v.svc.space.mu.Unlock()
}

// calls returns what the service received since the last calls, but
// Lookups.
func (v *guestVM) calls() []sent {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := slices.DeleteFunc(v.sent, func(s sent) bool { return s.method == "Lookup" })
	v.sent = nil
	return out
}

func shareOf(p string) int {
	n, _, _ := strings.Cut(p, "/")
	i, _ := strconv.Atoi(n)
	return i
}

// node looks p up as the kernel does before it first names it.
func (v *guestVM) node(p string) uint64 {
	if n, ok := v.nodes[p]; ok {
		return n
	}
	req := &guestpb.HomeNodeRequest{Path: p}
	r, errno := call(v.t.Context(), v.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return v.fsys.api.Lookup(ctx, req) })
	if errno != 0 {
		v.t.Fatalf("lookup %s = %v", p, errno)
	}
	v.nodes[p] = r.GetAttr().GetNode()
	return v.nodes[p]
}

// The kernel's requests, as fs_linux.go's node and file methods send them.

func (v *guestVM) open(id uint64, flags int, p string) (*file, syscall.Errno) {
	v.node(p)
	h := handle(id, flags)
	req := &guestpb.HomeOpenRequest{Path: p, Handle: h}
	r, errno := call(v.t.Context(), v.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return v.fsys.api.Open(ctx, req) })
	if errno != 0 {
		return nil, errno
	}
	h.Node = r.GetAttr().GetNode()
	f := &file{handle: h, fsys: v.fsys, share: uint32(shareOf(p))}
	h.Share = &f.share
	if errno = v.fsys.opened(v.t.Context(), f); errno != 0 {
		_ = v.release(f)
		return nil, errno
	}
	return f, 0
}

// getattr returns the size the kernel is answered.
func (v *guestVM) getattr(p string, f *file) (uint64, syscall.Errno) {
	v.node(p)
	req := &guestpb.HomeNodeRequest{Path: p, Handle: handleOfFile(f)}
	r, errno := call(v.t.Context(), v.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return v.fsys.api.Getattr(ctx, req) })
	var out fuse.Attr
	if errno == 0 {
		v.fsys.fill(&out, r.GetAttr(), 0)
	}
	return out.Size, errno
}

func (v *guestVM) setattr(p string, f *file, req *guestpb.HomeSetattrRequest) (uint64, syscall.Errno) {
	req.Path, req.Handle = p, handleOfFile(f)
	r, errno := v.fsys.setattr(v.t.Context(), shareOf(p), v.node(p), f, req)
	var out fuse.Attr
	if errno == 0 {
		v.fsys.fill(&out, r.GetAttr(), 0)
	}
	return out.Size, errno
}

func (v *guestVM) write(f *file, p string, off int64, data string) syscall.Errno {
	_, errno := v.fsys.write(v.t.Context(), f, &guestpb.HomeWriteRequest{Path: p, Handle: f.handle, Offset: off, Data: []byte(data)})
	return errno
}

func (v *guestVM) fsync(f *file, p string) syscall.Errno {
	return v.fsys.fsync(v.t.Context(), f, &guestpb.HomeHandleRequest{Path: p, Handle: f.handle})
}

func (v *guestVM) read(f *file, p string) (string, syscall.Errno) {
	if v.fsys.pins.held(f.handle.GetNode()) != nil {
		return "", 0
	}
	req := &guestpb.HomeReadRequest{Path: p, Handle: f.handle, Size: maxIO}
	r, errno := call(v.t.Context(), v.fsys, func(ctx context.Context) (*guestpb.HomeReadReply, error) { return v.fsys.api.Read(ctx, req) })
	return string(r.GetData()), errno
}

func (v *guestVM) release(f *file) syscall.Errno {
	v.fsys.released(f)
	req := &guestpb.HomeHandleRequest{Handle: f.handle}
	_, errno := call(v.t.Context(), v.fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return v.fsys.api.Release(ctx, req) })
	return errno
}

func handleOfFile(f *file) *guestpb.HomeHandle {
	if f == nil {
		return nil
	}
	return f.handle
}

func size(n uint64) *guestpb.HomeSetattrRequest { return &guestpb.HomeSetattrRequest{Size: &n} }

func mustNot(t *testing.T, what string, errno syscall.Errno) {
	t.Helper()
	if errno != 0 {
		t.Fatalf("%s = %v", what, errno)
	}
}

// A reader on the host, reading while rewrites of a pinned file alternate
// between 512 KiB of "a" and 256 KiB of "b", never finds the file empty
// or shorter than both: the new bytes are written before the file is cut.
// Its reads are not atomic on ext4, so it may see the versions mixed, and
// zeros in a part a write is extending the file by.
func TestARewriteOfAPinnedFileIsNeverEmptyToAReaderOnTheHost(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host, p := filepath.Join(home, rel), pinnedShare(rel)
	versions := []string{strings.Repeat("a", 512<<10), strings.Repeat("b", 256<<10)}
	if err := os.WriteFile(host, []byte(versions[0]), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newGuestVM(t, home, true)
	var reads atomic.Int64
	bad := make(chan string, 1)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(host)
			if err != nil {
				bad <- err.Error()
				return
			}
			reads.Add(1)
			if len(data) < 256<<10 {
				bad <- strconv.Itoa(len(data)) + " bytes"
				return
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	for i := range 300 {
		f, errno := v.open(uint64(i+1), unix.O_WRONLY, p)
		mustNot(t, "open", errno)
		_, errno = v.setattr(p, f, size(0))
		mustNot(t, "ftruncate", errno)
		mustNot(t, "write", v.write(f, p, 0, versions[(i+1)%2]))
		mustNot(t, "close", v.release(f))
		select {
		case b := <-bad:
			t.Fatalf("after %d rewrites and %d reads the host read %s", i, reads.Load(), b)
		default:
		}
	}
	t.Logf("%d reads during 300 rewrites", reads.Load())
}
