package home

import (
	"context"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

func sizeTo(size uint64) *fuse.SetAttrIn {
	return &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_SIZE, Size: size}}
}

// everyCall answers each call as the service does when it succeeds, the
// file being host node 7; lock calls numbered.
func everyCall() func(context.Context, fakeCall) (proto.Message, error) {
	var seq atomic.Uint64
	return func(_ context.Context, c fakeCall) (proto.Message, error) {
		switch c.method {
		case "Open", "Getattr", "Setattr", "Link":
			return &guestpb.HomeEntryReply{Attr: &guestpb.HomeAttr{Node: 7, Mode: syscall.S_IFREG}}, nil
		case "Read":
			return &guestpb.HomeReadReply{}, nil
		case "Write":
			return &guestpb.HomeWriteReply{Written: uint32(len(c.req.(*guestpb.HomeWriteRequest).GetData()))}, nil
		case "Remove", "Rename", "Fsync":
			return &guestpb.HomeErrnoReply{}, nil
		}
		return errnoReply(0, seq.Add(1)), nil
	}
}

// Every call through a fenced handle but Flush and Release answers EIO
// without being sent, and without waiting for a slot: a writeback Write so
// answered counts as failed, for a writeback; a write(2) does not.
func TestFencedHandleAnswersEIOUnsent(t *testing.T) {
	f, s := lockMount(t, everyCall())
	f.fsys.locks.fence(fileKey{0, 7})
	for range otherCalls {
		f.fsys.others <- struct{}{}
	}
	ctx, _ := fuseCtx()
	n := f.inode.Operations().(*node)
	var attr fuse.AttrOut
	for name, call := range map[string]func() syscall.Errno{
		"read":      func() syscall.Errno { _, errno := f.Read(ctx, make([]byte, 4), 0); return errno },
		"write":     func() syscall.Errno { _, errno := f.Write(ctx, []byte("x"), 0); return errno },
		"writeback": func() syscall.Errno { return writeBackWrite(f, []byte("x"), 0) },
		"fsync":     func() syscall.Errno { return f.Fsync(ctx, 0) },
		"fstat":     func() syscall.Errno { return n.Getattr(ctx, f, &attr) },
		"ftruncate": func() syscall.Errno { return n.Setattr(ctx, f, sizeTo(0), &attr) },
	} {
		done := make(chan syscall.Errno, 1)
		go func() { done <- call() }()
		select {
		case errno := <-done:
			if errno != syscall.EIO {
				t.Errorf("%s through the fenced handle = %v, want EIO", name, errno)
			}
		case <-time.After(time.Second):
			t.Errorf("%s through the fenced handle waited for a slot", name)
			<-f.fsys.others
			<-done
			f.fsys.others <- struct{}{}
		}
	}
	if calls := s.sent(); len(calls) != 0 {
		t.Errorf("sent %v, want nothing", calls)
	}
	if got := n.failedWrites.Load(); got != 1 {
		t.Errorf("%d failed Writes counted, want 1", got)
	}
}

// While a handle from before the fence is open, an open of the fenced file
// and a path call naming it answer EIO unsent; a path call naming another
// file is sent. After that handle's Release they are sent again.
func TestFencedFileRefusesOpensAndPathCalls(t *testing.T) {
	f, s := lockMount(t, everyCall())
	ctx, _ := fuseCtx()
	n := f.inode.Operations().(*node)
	_, parent := f.inode.Parent()
	dir := parent.Operations().(*node)
	other := &node{fsys: f.fsys, share: 0, opened: version{node: 8}}
	parent.AddChild("g", parent.NewPersistentInode(ctx, other, fs.StableAttr{Mode: syscall.S_IFREG, Ino: ino(0, 8)}), false)
	f.fsys.locks.fence(fileKey{0, 7})

	var attr fuse.AttrOut
	var entry fuse.EntryOut
	_, _, open := n.Open(ctx, syscall.O_RDWR)
	_, link := dir.Link(ctx, n, "h", &entry)
	for name, errno := range map[string]syscall.Errno{
		"open":             open,
		"truncate by path": n.Setattr(ctx, nil, sizeTo(0), &attr),
		"unlink":           dir.Unlink(ctx, "f"),
		"rename from it":   dir.Rename(ctx, "f", dir, "h", 0),
		"rename over it":   dir.Rename(ctx, "g", dir, "f", 0),
		"link to it":       link,
	} {
		if errno != syscall.EIO {
			t.Errorf("%s = %v, want EIO", name, errno)
		}
	}
	if calls := s.sent(); len(calls) != 0 {
		t.Fatalf("sent %v, want nothing", calls)
	}
	if errno := dir.Rename(ctx, "g", dir, "h", 0); errno != 0 {
		t.Errorf("a rename of another file = %v, want 0", errno)
	}
	before := len(s.sent())
	chmod := &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_MODE, Mode: 0o600}}
	touch := &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_ATIME_NOW | fuse.FATTR_MTIME_NOW}}
	for name, in := range map[string]*fuse.SetAttrIn{"chmod by path": chmod, "utimes by path": touch} {
		if errno := n.Setattr(ctx, nil, in, &attr); errno != 0 {
			t.Errorf("%s of the fenced file = %v, want 0: no size change", name, errno)
		}
	}
	if calls := s.sent()[before:]; len(calls) != 2 || calls[0].method != "Setattr" || calls[1].method != "Setattr" {
		t.Errorf("sent %v for chmod and utimes by path, want two Setattrs", calls)
	}

	if errno := f.Release(ctx); errno != 0 {
		t.Fatalf("the fenced handle's Release = %v, want 0", errno)
	}
	before = len(s.sent())
	if _, _, errno := n.Open(ctx, syscall.O_RDWR); errno != 0 {
		t.Errorf("an open after the last earlier handle closed = %v, want 0", errno)
	}
	if errno := dir.Unlink(ctx, "f"); errno != 0 {
		t.Errorf("an unlink after the last earlier handle closed = %v, want 0", errno)
	}
	if calls := s.sent()[before:]; len(calls) != 2 || calls[0].method != "Open" || calls[1].method != "Remove" {
		t.Errorf("sent %v after the Release, want the Open and the Remove", calls)
	}
}

// A Getlk the service refused as lost (DataLoss) answers EIO; it reports no
// conflict.
func TestGetlkWithoutAnAnswerFails(t *testing.T) {
	f, _ := lockMount(t, func(_ context.Context, c fakeCall) (proto.Message, error) {
		return nil, status.Error(codes.DataLoss, "lost")
	})
	ctx, _ := fuseCtx()
	out := fuse.FileLock{Typ: unix.F_UNLCK}
	if errno := f.Getlk(ctx, 5, write(0, 9), 0, &out); errno != syscall.EIO {
		t.Errorf("the Getlk = %v, want EIO", errno)
	}
	if out.Typ != unix.F_UNLCK {
		t.Errorf("the Getlk reported a lock of type %d", out.Typ)
	}
}

// A flock call counted on a handle whose entry is gone changes nothing.
func TestFlockCallWithoutAnEntry(t *testing.T) {
	tab := lockTableFor(t)
	c := tab.beginFileFlock(9)
	if lost, stale := tab.flocked(c, answer(1, 1), false, unix.F_WRLCK); lost || stale {
		t.Errorf("flocked = %v, %v, want neither", lost, stale)
	}
	if tab.holding() {
		t.Error("the table holds a lock")
	}
}
