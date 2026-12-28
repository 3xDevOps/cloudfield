package home

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// pins holds back a truncate to zero of a file of a pinned share until the
// first write that follows it, and sends the two as one WriteCut
// (docs/vm-guest.md). It is nil on a mount without pinned shares.
type pins struct {
	shares []int
	// noCut is the service run that answered WriteCut Unimplemented: while
	// it is the one heard, nothing is held.
	noCut atomic.Pointer[string]

	mu sync.Mutex
	// nodes has a pin for each host file a write handle of this mount has
	// open, by its node.
	nodes map[uint64]*pin
}

// pin is one host file's open write handles, guarded by pins.mu, and the
// handle holding a truncate of the file at path. busy is held across every
// decision on the held truncate and the call that sends or replaces it,
// and is taken before pins.mu.
type pin struct {
	busy    sync.Mutex
	writers map[*file]bool
	holder  atomic.Pointer[file]
	path    string
}

func newPins(shares []int) *pins {
	if len(shares) == 0 {
		return nil
	}
	return &pins{shares: shares, nodes: map[uint64]*pin{}}
}

func (p *pins) pin(node uint64) *pin {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nodes[node]
}

// held returns the pin of node while it holds a truncate.
func (p *pins) held(node uint64) *pin {
	if pn := p.pin(node); pn != nil && pn.holder.Load() != nil {
		return pn
	}
	return nil
}

func (o *ops) service() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.heard
}

// opened registers f, which the service opened, as f.opened does, and
// counts it among its file's write handles, sending first the truncate
// another handle holds; f is closed again when that fails.
func (fsys *filesystem) opened(ctx context.Context, f *file) syscall.Errno {
	p := fsys.pins
	if errno := f.opened(ctx); errno != 0 || p == nil || !writes(openFlags(f.handle.GetFlags())) {
		return errno
	}
	p.mu.Lock()
	pn := p.nodes[f.handle.GetNode()]
	if pn == nil {
		pn = &pin{writers: map[*file]bool{}}
		p.nodes[f.handle.GetNode()] = pn
	}
	pn.writers[f] = true
	p.mu.Unlock()
	pn.busy.Lock()
	errno := fsys.apply(ctx, pn)
	pn.busy.Unlock()
	if errno != 0 {
		_ = f.Release(ctx)
	}
	return errno
}

// released forgets f and drops the truncate it holds, reporting whether it
// held one: the file keeps its old content.
func (fsys *filesystem) released(f *file) bool {
	node := f.handle.GetNode()
	pn := fsys.pins.pin(node)
	if pn == nil {
		return false
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	dropped := pn.holder.CompareAndSwap(f, nil)
	p := fsys.pins
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(pn.writers, f)
	if len(pn.writers) == 0 && p.nodes[node] == pn {
		delete(p.nodes, node)
	}
	return dropped
}

// apply sends the truncate pn holds through its holder's handle, after a
// Getattr through it: a service that does not know the handle, as after a
// restore, opens it again only while its path still names its file, where
// a Setattr would cut whatever file the path names. A file replaced since
// stays as it is. pn.busy is held.
func (fsys *filesystem) apply(ctx context.Context, pn *pin) syscall.Errno {
	f := pn.holder.Load()
	if f == nil {
		return 0
	}
	get := &guestpb.HomeNodeRequest{Path: pn.path, Handle: f.handle}
	_, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Getattr(ctx, get) })
	if errno == 0 {
		cut := &guestpb.HomeSetattrRequest{Path: pn.path, Handle: f.handle, Size: proto.Uint64(0)}
		_, errno = call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Setattr(ctx, cut) })
	}
	if errno != 0 && errno != unix.ESTALE {
		return errno
	}
	pn.holder.Store(nil)
	f.spent.Store(true)
	return 0
}

// holderOf returns the handle req, of a file in share, is held on: a
// truncate to zero and nothing else through a write handle f that is not
// O_APPEND and holds no truncate again, or by path while the file has one
// write handle open and it is such. pn.busy is held.
func (fsys *filesystem) holderOf(share int, pn *pin, f *file, req *guestpb.HomeSetattrRequest) *file {
	p := fsys.pins
	cutOnly := req.Size != nil && req.GetSize() == 0 && req.Mode == nil && req.AtimeNs == nil && req.MtimeNs == nil &&
		!req.GetAtimeNow() && !req.GetMtimeNow()
	if no := p.noCut.Load(); no != nil && *no == fsys.ops.service() || !slices.Contains(p.shares, share) || !cutOnly {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if f == nil && len(pn.writers) == 1 {
		for w := range pn.writers {
			f = w
		}
	}
	if f == nil || !pn.writers[f] || f.spent.Load() {
		return nil
	}
	if flags := f.handle.GetFlags(); flags&unix.O_ACCMODE == unix.O_RDONLY || flags&unix.O_APPEND != 0 {
		return nil
	}
	if h := pn.holder.Load(); h != nil && h != f {
		return nil
	}
	return f
}

// setattr sends req, of the file node in share, or of f's file, unless it
// is held: then the kernel is answered with the file's attributes. A size
// change sends a held truncate first.
func (fsys *filesystem) setattr(ctx context.Context, share int, node uint64, f *file, req *guestpb.HomeSetattrRequest) (*guestpb.HomeEntryReply, syscall.Errno) {
	send := func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Setattr(ctx, req) }
	if f != nil {
		node = f.handle.GetNode()
	}
	pn := fsys.pins.pin(node)
	if pn == nil {
		return call(ctx, fsys, send)
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	if holder := fsys.holderOf(share, pn, f, req); holder != nil {
		get := &guestpb.HomeNodeRequest{Path: req.GetPath(), Handle: req.GetHandle()}
		r, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Getattr(ctx, get) })
		if errno == 0 {
			pn.holder.Store(holder)
			pn.path = req.GetPath()
		}
		return r, errno
	}
	if req.Size != nil {
		if errno := fsys.apply(ctx, pn); errno != 0 {
			return nil, errno
		}
	}
	return call(ctx, fsys, send)
}

// write sends req through f. The first write at 0 of the handle that holds
// its file's truncate goes as WriteCut, or, to a service without it, as
// the truncate and then the write; any other write sends the truncate
// first.
func (fsys *filesystem) write(ctx context.Context, f *file, req *guestpb.HomeWriteRequest) (*guestpb.HomeWriteReply, syscall.Errno) {
	f.spent.Store(true)
	send := func(ctx context.Context) (*guestpb.HomeWriteReply, error) { return fsys.api.Write(ctx, req) }
	pn := fsys.pins.held(f.handle.GetNode())
	if pn == nil {
		return call(ctx, fsys, send)
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	if pn.holder.Load() == f && req.GetOffset() == 0 && len(req.GetData()) > 0 {
		unimplemented := false
		r, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeWriteReply, error) {
			r, err := fsys.api.WriteCut(ctx, req)
			if status.Code(err) == codes.Unimplemented {
				unimplemented = true
				return &guestpb.HomeWriteReply{}, nil
			}
			return r, err
		})
		if !unimplemented {
			if errno == 0 {
				pn.holder.Store(nil)
			}
			return r, errno
		}
		heard := fsys.ops.service()
		fsys.pins.noCut.Store(&heard)
	}
	if errno := fsys.apply(ctx, pn); errno != 0 {
		return nil, errno
	}
	return call(ctx, fsys, send)
}

// fsync sends req through f, after the truncate f holds: a truncate synced
// without a write empties the file.
func (fsys *filesystem) fsync(ctx context.Context, f *file, req *guestpb.HomeHandleRequest) syscall.Errno {
	if pn := fsys.pins.held(f.handle.GetNode()); pn != nil {
		pn.busy.Lock()
		defer pn.busy.Unlock()
		if pn.holder.Load() == f {
			if errno := fsys.apply(ctx, pn); errno != 0 {
				return errno
			}
		}
	}
	_, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return fsys.api.Fsync(ctx, req) })
	return errno
}
