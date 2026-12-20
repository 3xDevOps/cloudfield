package home

import (
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

// The causes of a fence, in its console line.
const (
	causeNewRun      = "new service run"
	causeLapse       = "lease lapse"
	causeUnknown     = "lock call without an answer"
	causeRefused     = "refused retake"
	causeNotReopened = "handle not reopened"
	causeElsewhere   = "its path no longer names this file"
	causeRebound     = "a close found its handle bound to another file"
	causeUnbound     = "a close found its handle unknown to the service"
)

// because notes why of a loss, unless a new service run, or a lapse over a
// call without an answer, already explains it. t.mu is held.
func (t *lockTable) because(why string) {
	if t.why == "" || t.why == causeUnknown && why == causeLapse {
		t.why = why
	}
}

// cause returns why the losses since the last call were, and forgets it.
func (t *lockTable) cause() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	why := t.why
	t.why = ""
	return why
}

// inRecovery reports whether a recovery runs.
func (t *lockTable) inRecovery() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recovering
}

// linked reports whether r may be linked to h once its calls out end.
func (r *lockRecord) linked(h uint64) bool {
	return slices.Contains(r.base.links, h) || slices.ContainsFunc(r.steps, func(st lockStep) bool { return st.h == h })
}

// unlocked reports whether no record is linked to h and h's open file holds
// no flock and has no flock call out: its Release ends no lock, so a
// recovery has nothing to wait for it. t.mu is held.
func (t *lockTable) unlocked(h uint64) bool {
	for _, r := range t.records {
		if r.linked(h) {
			return false
		}
	}
	f := t.files[h]
	return f == nil || len(f.flock.now().ranges) == 0 && !f.flock.calling()
}

// closing reports whether h's Release began. t.mu is held.
func (t *lockTable) closing(h uint64) bool {
	f := t.files[h]
	return f != nil && f.closing
}

// beginRetake begins rt's call. t.mu is held.
func (t *lockTable) beginRetake(rt *lockRetake) {
	if rt.flock {
		rt.c = t.beginFileFlock(rt.h)
	} else {
		rt.c = t.beginRecord(rt.id)
	}
}

// retakeAgain begins rt again after its handle was reopened, while the
// lock is still believed held through it and not lost again meanwhile,
// which the next round decides.
func (t *lockTable) retakeAgain(rt *lockRetake) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	var h *held
	if f := t.files[rt.h]; rt.flock && f != nil {
		h = &f.flock
	} else if r := t.records[rt.id]; !rt.flock && r != nil && slices.Contains(r.now().links, rt.h) {
		h = &r.held
	}
	if h == nil || h.lost || len(h.now().ranges) == 0 {
		return false
	}
	t.beginRetake(rt)
	return true
}

// unsent ends rt's call without sending it when its file was fenced after
// the call began, by a retake refused earlier in the round or a fence
// outside: it would take nothing the table holds.
func (t *lockTable) unsent(rt *lockRetake) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := rt.c
	if !c.fenced {
		return false
	}
	for _, id := range c.ids {
		if r := t.records[id]; r != nil {
			r.done(c)
			t.settle(id, r)
		}
	}
	if f := t.files[c.h]; f != nil {
		f.flock.done(c)
	}
	t.ended(false)
	return true
}

// retook ends rt's call with its answer, or without one when the service
// refused it as lost, and decides what follows, as the recovery driver
// does: a lock taken, an answer from another run or no answer leaves the
// rest to the next round of the recovery, if any. EBADFD, the service not
// holding the handle, reopens it: once reopened, rt is begun again and
// again is true (retakeAgain); ESTALE, or a handle not reopened, fences
// the file, as a refused retake does. why is the cause of a fence, else
// empty. A call fenced while out changed nothing and fences nothing more.
func (t *lockTable) retook(rt *lockRetake, a lockAnswer, refused bool, reopen func() syscall.Errno) (again bool, why string) {
	if refused {
		t.failed(rt.c)
		return false, ""
	}
	var stale bool
	if rt.flock {
		_, stale = t.flocked(rt.c, a, false, unix.F_RDLCK)
	} else {
		_, stale = t.ranged(rt.c, a, rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
	}
	switch {
	case stale || a.errno == 0 || t.fencedCall(rt.c):
		return false, ""
	case a.errno != unix.EBADFD:
		why = causeRefused
	default:
		switch reopen() {
		case 0:
			return t.retakeAgain(rt), ""
		case unix.ESTALE:
			why = causeElsewhere
		default:
			why = causeNotReopened
		}
	}
	t.fence(fileKey{rt.id.share, rt.id.node})
	return false, why
}

// fencedCall reports whether c was out when its file was fenced: a take
// it made changed nothing the table holds, and its program gets EIO.
func (t *lockTable) fencedCall(c *lockCall) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return c.fenced
}

// fence fails every handle of the file open now, after a retake of its lock
// was refused, and forgets the file's records and flocks: its programs lost
// them. A call waiting to begin through a handle of the file looks again.
// Nothing is released: what the service still holds for this VM on the
// file (another owner's read lock when there was no lapse, a lock taken
// under the new lock_gen, what a retake took, a lock left by an unlock that
// got no answer) stays held until the program closes its handles of the
// file, or until the lease lapses because the VM made no lock call and held
// or waited for no lock for about 30 seconds; other sessions wait for the
// file until then.
func (t *lockTable) fence(file fileKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fenceFile(file)
	t.ended(false)
}

// fenceFile is fence with t.mu held. Calls still out on the file are
// marked, so their answers change nothing.
func (t *lockTable) fenceFile(file fileKey) {
	for _, f := range t.files {
		if f.fileKey == file {
			f.fenced = true
			fenceCalls(f.flock.out)
			f.flock = held{out: f.flock.out}
		}
	}
	for id, r := range t.records {
		if (fileKey{id.share, id.node}) == file {
			fenceCalls(r.out)
			r.held = held{out: r.out}
			t.settle(id, r)
		}
	}
}

func fenceCalls(out map[*lockCall]struct{}) {
	for c := range out {
		c.fenced = true
	}
}

func (t *lockTable) fenced(h uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.fencedHandle(h)
}

// fencedHandle is fenced with t.mu held.
func (t *lockTable) fencedHandle(h uint64) bool {
	f := t.files[h]
	return f != nil && f.fenced
}

// fencedFile reports whether a handle of file that was open when the file
// was fenced, or whose Open was out then, is still open: until the last
// such handle's Release, new opens of the file and path calls naming it
// fail too.
func (t *lockTable) fencedFile(file fileKey) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.fencedLocked(file)
}

func (t *lockTable) fencedLocked(file fileKey) bool {
	for _, f := range t.files {
		if f.fenced && f.fileKey == file {
			return true
		}
	}
	return false
}
