package home

import (
	"context"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// pins holds back a truncate to zero of a file of a pinned share until the
// first write that follows it, and sends the two as one WriteCut
// (docs/vm-guest.md). It is nil on a mount without pinned shares.
type pins struct {
	shares map[int]bool
	// noCut is the service run that answered WriteCut Unimplemented: while
	// it is the one heard, nothing is held.
	noCut atomic.Pointer[string]

	mu sync.Mutex
	// nodes has a pin for each host file a write handle of this mount has
	// open, by its node.
	nodes map[uint64]*pin
}

// pin is one host file's open write handles, guarded by pins.mu, and the
// truncate held for holder. busy is held across every decision on the
// held truncate and the call that sends or replaces it, and is taken
// before pins.mu.
type pin struct {
	busy    sync.Mutex
	writers map[*file]bool
	holder  atomic.Pointer[file]
	cut     *guestpb.HomeSetattrRequest
}

func newPins(shares []int) *pins {
	if len(shares) == 0 {
		return nil
	}
	p := &pins{shares: map[int]bool{}, nodes: map[uint64]*pin{}}
	for _, i := range shares {
		p.shares[i] = true
	}
	return p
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

// opened counts f among its file's write handles once the service opened
// it, sending first the truncate another handle holds.
func (fsys *filesystem) opened(ctx context.Context, f *file) syscall.Errno {
	p := fsys.pins
	if p == nil || !writes(openFlags(f.handle.GetFlags())) {
		return 0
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
	defer pn.busy.Unlock()
	return fsys.apply(ctx, pn)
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
	dropped := pn.holder.Load() == f
	if dropped {
		pn.holder.Store(nil)
		pn.cut = nil
	}
	p := fsys.pins
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(pn.writers, f)
	if len(pn.writers) == 0 && p.nodes[node] == pn {
		delete(p.nodes, node)
	}
	return dropped
}

// apply sends the truncate pn holds. pn.busy is held.
func (fsys *filesystem) apply(ctx context.Context, pn *pin) syscall.Errno {
	if pn.cut == nil {
		return 0
	}
	_, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Setattr(ctx, pn.cut) })
	if errno == 0 {
		pn.holder.Store(nil)
		pn.cut = nil
	}
	return errno
}

// holderOf returns the handle req, of a file in share, is held on: a
// truncate to zero and nothing else through a write handle f that is not
// O_APPEND, or by path while the file has one write handle open and it is
// such. pn.busy is held.
func (fsys *filesystem) holderOf(share int, pn *pin, f *file, req *guestpb.HomeSetattrRequest) *file {
	p := fsys.pins
	cutOnly := req.Size != nil && req.GetSize() == 0 && req.Mode == nil && req.AtimeNs == nil && req.MtimeNs == nil &&
		!req.GetAtimeNow() && !req.GetMtimeNow()
	if no := p.noCut.Load(); no != nil && *no == fsys.ops.service() || !p.shares[share] || !cutOnly {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if f == nil && len(pn.writers) == 1 {
		for w := range pn.writers {
			f = w
		}
	}
	if f == nil || !pn.writers[f] {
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
		if errno == 0 && pn.cut == nil {
			pn.holder.Store(holder)
			pn.cut = req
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
				pn.cut = nil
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
