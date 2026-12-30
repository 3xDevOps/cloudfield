package home

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"hash/maphash"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// maxKept bounds the results one VM's service keeps; past it a new result is
// not kept, and a repeat numbered among those not kept fails.
const maxKept = 65536

// mutating are the calls whose result is kept; every other call reads and
// always runs.
var mutating = map[string]bool{
	"Setattr": true, "Mknod": true, "Symlink": true, "Link": true, "Remove": true,
	"Rename": true, "Open": true, "Write": true, "WriteCut": true, "Release": true, "Fsync": true,
	"Lock": true, "LockRelease": true,
}

// sameTwice reports whether a second run of a mutating call leaves what one
// run leaves, so a repeat whose result is lost may run again:
//
//	runs again                      fails with EIO
//	Lookup, Getattr, Readlink,
//	Readdir, Read, Statfs,
//	Getlk, LockRenew (always)
//	Write, WriteCut                 either on an O_APPEND handle
//	Open                            Open with O_EXCL or O_APPEND
//	Setattr of the size or times    Setattr of the mode
//	Fsync, Release                  Mknod, Symlink, Link, Remove, Rename,
//	                                Lock, LockRelease
func sameTwice(req any) bool {
	switch r := req.(type) {
	case *guestpb.HomeWriteRequest:
		return r.GetHandle().GetFlags()&unix.O_APPEND == 0
	case *guestpb.HomeOpenRequest:
		return r.GetHandle().GetFlags()&(unix.O_EXCL|unix.O_APPEND) == 0
	case *guestpb.HomeSetattrRequest:
		return r.Mode == nil
	case *guestpb.HomeHandleRequest:
		return true
	}
	return false
}

// kept answers a repeated mutating call with the result of its first run.
// A repeat it holds no result for runs when the guest had heard from this
// service before the first attempt and has not reported it finished: the
// service keeps every call it admits before running it, so that attempt
// has run nowhere; if it arrives late, it is answered from the repeat's run,
// or refused as the repeat was. No attempt but a Release numbered below
// done-below runs: the guest gave up on it. Otherwise it may
// have run on a service before this one, as for a VM restored after a
// save, and runs again only when sameTwice. A repeat whose result it did
// not keep, past maxKept, or that differs from the call kept under its
// number, fails rather than run twice.
//
// One run of the service serves lock calls to one boot of the guest, the
// boot of the first stamped lock call; it refuses every other lock call,
// stamped by another boot or not stamped, with ENOLCK before anything else
// sees it. From that call on, the results of that boot's mutating calls are
// kept in a table of their own, which a call of another boot never clears;
// every other boot's results are kept as before.
type kept struct {
	seed maphash.Seed
	// service names this run of the service to the guest.
	service string
	// conns numbers the connections in the order the service starts serving them.
	conns atomic.Uint64

	mu sync.Mutex
	// boot is the boot of the last stamped call, whose results table keeps
	// unless it is the lock boot.
	boot string
	table
	// lockBoot is the boot whose lock calls run, once claimed, and
	// lockTable keeps its calls.
	lockBoot  [8]byte
	claimed   bool
	lockTable table
}

// table holds one boot's kept results.
type table struct {
	below uint64
	// conn is the newest connection a call of the boot came on. The guest
	// dials anew only after its connection failed, so a call read from an
	// older one is stale: its operation was repeated or has ended.
	conn    uint64
	results map[uint64]*result
	// unkeptLow and unkeptHigh span the operations of the boot that ran
	// without their results kept, both 0 for none. claimLow and claimHigh
	// keep that span as it was when the boot claimed the locks: a Release
	// in it may have run, so its repeat is refused even as the lock boot's.
	unkeptLow, unkeptHigh uint64
	claimLow, claimHigh   uint64
}

var lockCalls = map[string]bool{"Lock": true, "Getlk": true, "LockRelease": true, "LockRenew": true}

// unkeptRefusal answers a call of the lock boot that changes its locks
// when the call's result cannot be kept: run unkept, a lost answer would
// leave the guest unable to learn what it changed (#1840). A Release gets
// EBUSY, which it never answers otherwise: the guest keeps the handle and
// sends a new operation after a pause, as after a waiter's EBUSY.
var unkeptRefusal = map[string]unix.Errno{"Lock": unix.ENOLCK, "LockRelease": unix.ENOLCK, "Release": unix.EBUSY}

type result struct {
	sum   uint64
	done  chan struct{}
	reply any
	err   error
	// stale, when the call's handler set it, gives a repeat the answer to
	// get in place of reply once what reply told the guest no longer holds.
	stale func() any
	// lost marks a repeat refused as lost, so its first attempt, if it
	// arrives later, is refused too rather than run.
	lost bool
}

type resultKey struct{}

func (r *result) answer() (any, error) {
	if r.stale != nil {
		if a := r.stale(); a != nil {
			return a, nil
		}
	}
	return r.reply, r.err
}

type operation struct {
	id, boot, heard string
	n, below, conn  uint64
	attempt         int
}

type connKey struct{}

// TagConn numbers each connection; kept is the service's stats.Handler.
func (k *kept) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return context.WithValue(ctx, connKey{}, k.conns.Add(1))
}

func (k *kept) HandleConn(context.Context, stats.ConnStats) {}

func (k *kept) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context { return ctx }

func (k *kept) HandleRPC(context.Context, stats.RPCStats) {}

func newKept() *kept {
	return &kept{
		seed: maphash.MakeSeed(), service: rand.Text(),
		table: table{results: map[uint64]*result{}}, lockTable: table{results: map[uint64]*result{}},
	}
}

func operationOf(ctx context.Context) (operation, bool) {
	md, _ := metadata.FromIncomingContext(ctx)
	id, attempt, below := md.Get(OpIDKey), md.Get(AttemptKey), md.Get(DoneBelowKey)
	if len(id) != 1 || len(attempt) != 1 || len(below) != 1 {
		return operation{}, false
	}
	op := operation{id: id[0]}
	var number string
	var ok bool
	op.boot, number, ok = strings.Cut(id[0], "-")
	n, errN := strconv.ParseUint(number, 10, 64)
	a, errA := strconv.Atoi(attempt[0])
	b, errB := strconv.ParseUint(below[0], 10, 64)
	if !ok || !bootID(op.boot) || errN != nil || n == 0 || errA != nil || a < 1 || errB != nil {
		return operation{}, false
	}
	op.n, op.attempt, op.below = n, a, b
	op.conn, _ = ctx.Value(connKey{}).(uint64)
	if heard := md.Get(ServiceKey); len(heard) == 1 {
		op.heard = heard[0]
	}
	return op, true
}

// bootID reports whether s is a boot id as the guest makes them: 16
// lowercase hex digits.
func bootID(s string) bool {
	if len(s) != 16 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

func (k *kept) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	_ = grpc.SetHeader(ctx, metadata.Pairs(ServiceKey, k.service))
	method := path.Base(info.FullMethod)
	op, ok := operationOf(ctx)
	if lockCalls[method] && (!ok || !k.claim(op.boot)) {
		if method == "Getlk" {
			return &guestpb.HomeLockReply{Errno: int32(unix.ENOLCK)}, nil
		}
		return &guestpb.HomeErrnoReply{Errno: int32(unix.ENOLCK)}, nil
	}
	if !ok {
		return handler(ctx, req)
	}
	if !mutating[method] {
		k.mu.Lock()
		k.follow(op)
		k.mu.Unlock()
		return handler(ctx, req)
	}
	lock, _ := req.(*guestpb.HomeLockRequest)
	wait := method == "Lock" && lock.GetWait()
	r, run := k.admit(op, k.sum(method, req), sameTwice(req), method == "Release", unkeptRefusal[method])
	switch {
	case r == nil && !run:
		// The guest logs it; a line here per refusal would let the VM fill
		// the host's disk through the monitor's log.
		return nil, status.Errorf(codes.DataLoss, "%s %s attempt %d: its result is lost, so it is not run again", method, op.id, op.attempt)
	case !run && wait:
		// A repeat does not hold a stream for the rest of the slice.
		select {
		case <-r.done:
			return r.answer()
		default:
			return &guestpb.HomeErrnoReply{Errno: int32(unix.EINPROGRESS)}, nil
		}
	case !run:
		select {
		case <-r.done:
			return r.answer()
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	ctx = context.WithValue(ctx, resultKey{}, r)
	if wait {
		ctx = context.WithValue(ctx, supersededKey{}, func() bool {
			k.mu.Lock()
			defer k.mu.Unlock()
			return op.conn < k.lockTable.conn
		})
	}
	reply, err := handler(ctx, req)
	r.reply, r.err = reply, err
	close(r.done)
	return reply, err
}

// claim reports whether boot's lock calls run, making boot the lock boot
// when none is yet. The lock boot takes the table along if it owns it.
func (k *kept) claim(boot string) bool {
	b := bootKey(boot)
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.claimed {
		k.lockBoot, k.claimed = b, true
		if k.boot == boot {
			k.lockTable, k.table, k.boot = k.table, table{results: map[uint64]*result{}}, ""
			k.lockTable.claimLow, k.lockTable.claimHigh = k.lockTable.unkeptLow, k.lockTable.unkeptHigh
		}
	}
	return k.lockBoot == b
}

func bootKey(boot string) [8]byte {
	var b [8]byte
	_, _ = hex.Decode(b[:], []byte(boot))
	return b
}

type supersededKey struct{}

// superseded reports whether the guest has called on a newer connection than
// ctx's call came on: it has repeated or ended that call.
func superseded(ctx context.Context) bool {
	f, _ := ctx.Value(supersededKey{}).(func() bool)
	return f != nil && f()
}

// admit returns the result to answer op from and whether op runs to fill
// it; no result and no run refuses op. A call of the lock boot with a
// refusal never runs unkept: past maxKept it is answered the refusal,
// lock_seq 0, and changes nothing, so its number stays free for a repeat,
// also inside the span of other calls that ran unkept. release is whether op
// is a Release.
func (k *kept) admit(op operation, sum uint64, same, release bool, refusal unix.Errno) (*result, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.follow(op)
	lock := refusal != 0 && t == &k.lockTable
	again := same || op.heard == k.service
	r, held := t.results[op.n]
	switch {
	// A first attempt can arrive after its repeat, when the connection that
	// carried it was read late.
	case held && r.sum == sum:
		if r.lost {
			return nil, false
		}
		return r, false
	case op.conn < t.conn:
		return nil, false
	// While an operation is in flight, every done-below the guest sends is
	// at most its number, so any attempt below is one the guest gave up on.
	// A Release still runs: the kernel sends it once nothing uses the file
	// and handle ids are never reused, so it closes only a handle the guest
	// let go, or finds it closed; refused, it would leave the handle open,
	// since a guest without locks does not send it again.
	case op.n < t.below && !release:
		return nil, false
	case op.attempt > 1 && (held || !again || within(op.n, t.claimLow, t.claimHigh) || !lock && within(op.n, t.unkeptLow, t.unkeptHigh)):
		if !held && len(t.results) < maxKept {
			t.results[op.n] = &result{sum: sum, lost: true}
		}
		return nil, false
	}
	// A guest numbers each operation of a boot once, and a restore starts a
	// new run of the service, so only a guest that breaks that rule sends a
	// first attempt that differs from the call kept under its number.
	r = &result{sum: sum, done: make(chan struct{})}
	switch {
	case held || len(t.results) < maxKept:
		t.results[op.n] = r
	case lock:
		r.reply = &guestpb.HomeErrnoReply{Errno: int32(refusal)}
		close(r.done)
		return r, false
	case op.n < t.below:
		// A late Release cannot be retried by the guest.
		return r, true
	case t.unkeptHigh == 0:
		t.unkeptLow, t.unkeptHigh = op.n, op.n
	default:
		t.unkeptLow, t.unkeptHigh = min(t.unkeptLow, op.n), max(t.unkeptHigh, op.n)
	}
	return r, true
}

// follow drops what op's boot and done-below say is never asked for again,
// and returns the table that keeps op. k.mu is held.
func (k *kept) follow(op operation) *table {
	if op.boot != k.boot {
		k.boot = op.boot
		k.table = table{results: k.results}
		clear(k.results)
	}
	t := &k.table
	if k.claimed && bootKey(op.boot) == k.lockBoot {
		t = &k.lockTable
	}
	t.follow(op)
	return t
}

func (t *table) follow(op operation) {
	t.conn = max(t.conn, op.conn)
	if op.below > t.below {
		t.below = op.below
		for n := range t.results {
			if n < t.below {
				delete(t.results, n)
			}
		}
		if t.below > t.unkeptHigh {
			t.unkeptLow, t.unkeptHigh = 0, 0
		}
		if t.below > t.claimHigh {
			t.claimLow, t.claimHigh = 0, 0
		}
	}
}

// within reports whether n is in the span low to high, none when high is 0.
func within(n, low, high uint64) bool {
	return high != 0 && n >= low && n <= high
}

// sum tells a repeat from another call under the same number. A write's
// data is hashed where it is, not copied.
func (k *kept) sum(method string, req any) uint64 {
	var h maphash.Hash
	h.SetSeed(k.seed)
	_, _ = h.WriteString(method)
	msg, _ := req.(proto.Message)
	if w, ok := req.(*guestpb.HomeWriteRequest); ok {
		_, _ = h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(w.GetData()))))
		_, _ = h.Write(w.GetData())
		msg = &guestpb.HomeWriteRequest{Path: w.GetPath(), Handle: w.GetHandle(), Offset: w.GetOffset()}
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	_, _ = h.Write(b)
	return h.Sum64()
}
