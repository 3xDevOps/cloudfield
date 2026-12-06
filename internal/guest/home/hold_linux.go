package home

import (
	"context"
	"sync"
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

	mu sync.Mutex
	// nodes has a pin for each host file a write handle of this mount has
	// open, by its node.
	nodes map[uint64]*pin
	// noCut is the service run that answered WriteCut Unimplemented: while
	// it is the one heard, nothing is held.
	noCut  string
	cutOff bool
}

// pin is one host file's open write handles, and the truncate held for
// holder. busy is held across every decision on the held truncate and the
// call that sends or replaces it, and is taken before pins.mu, which
// guards the rest.
type pin struct {
	busy    sync.Mutex
	writers map[*file]bool
	holder  *file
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

// held returns the pin of node while it holds a truncate.
func (p *pins) held(node uint64) *pin {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if pn := p.nodes[node]; pn != nil && pn.holder != nil {
		return pn
	}
	return nil
}

func canHold(f *file) bool {
	flags := f.handle.GetFlags()
	return flags&unix.O_ACCMODE != unix.O_RDONLY && flags&unix.O_APPEND == 0
}

// truncatesOnly reports whether req sets the size to zero and nothing else.
func truncatesOnly(req *guestpb.HomeSetattrRequest) bool {
	return req.Size != nil && req.GetSize() == 0 && req.Mode == nil && req.AtimeNs == nil && req.MtimeNs == nil &&
		!req.GetAtimeNow() && !req.GetMtimeNow()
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
	p := fsys.pins
	if p == nil {
		return false
	}
	node := f.handle.GetNode()
	p.mu.Lock()
	pn := p.nodes[node]
	p.mu.Unlock()
	if pn == nil {
		return false
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(pn.writers, f)
	dropped := pn.holder == f
	if dropped {
		pn.holder, pn.cut = nil, nil
	}
	if len(pn.writers) == 0 && p.nodes[node] == pn {
		delete(p.nodes, node)
	}
	return dropped
}

// apply sends the truncate pn holds. pn.busy is held.
func (fsys *filesystem) apply(ctx context.Context, pn *pin) syscall.Errno {
	fsys.pins.mu.Lock()
	cut := pn.cut
	fsys.pins.mu.Unlock()
	if cut == nil {
		return 0
	}
	_, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Setattr(ctx, cut) })
	if errno == 0 {
		fsys.pins.mu.Lock()
		pn.holder, pn.cut = nil, nil
		fsys.pins.mu.Unlock()
	}
	return errno
}

// setattr sends req, of the file node in share, or of f's file. A
// truncate to zero of a pinned share's file through a write handle, or by
// path while one write handle has it open, is held on that handle and
// answered with the file's attributes; any other size change sends a held
// truncate first.
func (fsys *filesystem) setattr(ctx context.Context, share int, node uint64, f *file, req *guestpb.HomeSetattrRequest) (*guestpb.HomeEntryReply, syscall.Errno) {
	send := func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Setattr(ctx, req) }
	p := fsys.pins
	if p == nil {
		return call(ctx, fsys, send)
	}
	if f != nil {
		node = f.handle.GetNode()
	}
	heard := fsys.ops.service()
	p.mu.Lock()
	pn := p.nodes[node]
	off := p.cutOff && p.noCut == heard
	p.mu.Unlock()
	if pn == nil {
		return call(ctx, fsys, send)
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	p.mu.Lock()
	holder := f
	if holder == nil && len(pn.writers) == 1 {
		for w := range pn.writers {
			holder = w
		}
	}
	hold := !off && p.shares[share] && truncatesOnly(req) && holder != nil && pn.writers[holder] && canHold(holder) &&
		(pn.holder == nil || pn.holder == holder)
	p.mu.Unlock()
	if hold {
		get := &guestpb.HomeNodeRequest{Path: req.GetPath(), Handle: req.GetHandle()}
		r, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return fsys.api.Getattr(ctx, get) })
		if errno == 0 {
			p.mu.Lock()
			if pn.holder == nil {
				pn.holder, pn.cut = holder, req
			}
			p.mu.Unlock()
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
	p := fsys.pins
	pn := p.held(f.handle.GetNode())
	if pn == nil {
		return call(ctx, fsys, send)
	}
	pn.busy.Lock()
	defer pn.busy.Unlock()
	p.mu.Lock()
	mine := pn.holder == f
	p.mu.Unlock()
	if mine && req.GetOffset() == 0 && len(req.GetData()) > 0 {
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
				p.mu.Lock()
				pn.holder, pn.cut = nil, nil
				p.mu.Unlock()
			}
			return r, errno
		}
		heard := fsys.ops.service()
		p.mu.Lock()
		p.cutOff, p.noCut = true, heard
		p.mu.Unlock()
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
		fsys.pins.mu.Lock()
		mine := pn.holder == f
		fsys.pins.mu.Unlock()
		if mine {
			if errno := fsys.apply(ctx, pn); errno != 0 {
				return errno
			}
		}
	}
	_, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) { return fsys.api.Fsync(ctx, req) })
	return errno
}
