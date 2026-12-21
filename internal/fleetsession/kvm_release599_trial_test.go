//go:build kvm && inventorytrial

package fleetsession

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm/trialdisks"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
)

// The one call the release trial's worker takes beside the session path's
// own: its operation, its ID and its place in the generation's calls, after
// the stop at 4.
const (
	release599Op  = "trial-release599"
	release599ID  = "op-release599"
	release599Seq = 5
)

// What the release call answers where it does not answer done. Each is
// fixed: none names a team, a session, a path, a receipt or the reason.
const (
	// release599NotTaken answers a call that spent nothing and changed
	// nothing.
	release599NotTaken = "this machine does not take that release"
	// release599Refused answers the one call that was taken and refused
	// with nothing removed.
	release599Refused = "this machine refused the release"
	// release599Closed is what Released answers while the gate is closed.
	release599Closed = "this trial has not shown that what left this worker was released"
)

var (
	errRelease599NoLink = status.Error(codes.PermissionDenied, "this link speaks for no team")
	// errRelease599Began answers the one call that was taken once the
	// engine was let remove the VM, wherever it failed after that.
	errRelease599Began = status.Error(codes.Aborted, "this machine began the release and did not finish it")
)

// ReleaseHooks599 is the controller's part of the release trial, which its
// caller holds. Every member is required.
type ReleaseHooks599 struct {
	Hooks599
	// Deliver asks the release on calls, the Host client of the connection
	// the worker dialed, once the stop and its capture returned. It returns
	// nil only where the worker answered done with the trailer Reply set.
	Deliver func(ctx context.Context, calls hostpb.HostClient) error
	// Receive reads the request from the release call, on the worker, once
	// the worker's checks named the link the call came on.
	Receive func(ctx context.Context, req *hostpb.CallRequest) (workerrelease.Request, error)
	// Prepare runs after workerrelease.Verify passed and before anything is
	// removed, with the session's lock and the engine's lock of the VM
	// held. An error from it removes nothing.
	Prepare func(record workercheck.VMRecord, request workerrelease.Request, inventory workerrelease.Inventory) error
	// Confirm runs once the VM and its disks are gone, with the session's
	// lock held and the checks still recording the generation. It returns
	// nil only once its confirmation would survive a power cut.
	Confirm func(record workercheck.VMRecord, request workerrelease.Request, inventory workerrelease.Inventory) error
	// Reply sets what the release call's answer carries back, on that
	// call's own context, after the checks retired the generation.
	Reply func(ctx context.Context, request workerrelease.Request) error
	// Reopened reads the confirmation again from where Confirm stored it,
	// for the planned create, its first admission and the wake count. It is
	// never called before Confirm returned nil, and its first error ends
	// the trial.
	Reopened func(statement placementv1.Statement, first workercheck.Admission, wake uint64) error
}

func (h ReleaseHooks599) complete() error {
	if err := h.Hooks599.complete(); err != nil {
		return err
	}
	if h.Deliver == nil || h.Receive == nil || h.Prepare == nil || h.Confirm == nil || h.Reply == nil || h.Reopened == nil {
		return errors.New("the release trial runs with Deliver, Receive, Prepare, Confirm, Reply and Reopened, and with none missing")
	}
	return nil
}

// machine599 is what the release asks of the worker's engine and disks.
// engine599 gives the real ones; a test without a VM sets stand-ins.
type machine599 struct {
	// disks is disks599.
	disks func(team teamkey.Key, run string, generation int64, record workercheck.VMRecord) (trialdisks.Held, error)
	// state is (*vm.Host).State.
	state func(ctx context.Context, key string) (vm.VM, error)
	// remove is (*vm.Host).RemoveStoppedTrial: for a VM that is down, it
	// calls verify with the engine's lock of the VM held, destroys the VM
	// where verify returned nil, and then calls finish once, lock still
	// held.
	remove func(ctx context.Context, key, statePath, checkoutPath string, wake uint64, verify func(*os.File, uint64, bool) error, finish func() error) error
	// removeDisks is (*trialdisks.Provider).RemoveTrial.
	removeDisks func(ctx context.Context, team teamkey.Key, run string, generation int64, expected trialdisks.Held) error
}

func engine599(e *kvmEngine) machine599 {
	return machine599{
		disks: func(team teamkey.Key, run string, generation int64, record workercheck.VMRecord) (trialdisks.Held, error) {
			return disks599(e, team, run, generation, record)
		},
		state:       e.host.State,
		remove:      e.host.RemoveStoppedTrial,
		removeDisks: e.provider.RemoveTrial,
	}
}

// released599 is what the one release call did, kept once it answered done.
type released599 struct {
	Link      *workercheck.Link
	Record    workercheck.VMRecord
	Request   workerrelease.Request
	Inventory workerrelease.Inventory
	First     workercheck.Admission
}

// release599Host is the Host service the release trial's worker serves on
// its one connection: capture599Host, and the one release call.
//
// The call is taken once, for the session the trial's one create made, on
// the link that create came on, after the trial's stop and its capture
// returned: see release and remove. Whatever fails from then on is kept and
// ends the trial: the call is not taken again and Released never opens.
//
// gate guards the members below it. It is never held while a session's or
// the engine's lock is waited for, while a hook runs, or while a file is
// read, and neither of those locks is held while it is waited for longer
// than a member takes to read.
type release599Host struct {
	*capture599Host
	hooks   ReleaseHooks599
	machine machine599
	// worker is the ID this worker joined as, read from its own joined
	// file. No controller sends it.
	worker string
	// checks is the file the worker's checks store their journal in.
	checks workercheck.FileStore

	gate sync.Mutex
	// link is the link the trial's one first create came on.
	link *workercheck.Link
	// statement is the planned create, set with stopped once the trial's
	// stop and its capture returned.
	statement placementv1.Statement
	stopped   bool
	begun     bool
	done      *released599
	fault     error
	// delivered is Deliver having returned nil, and armed the driver's
	// BeforeDrained having.
	delivered, armed bool
}

func (r *release599Host) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	switch req.GetOp() {
	case release599Op:
		return r.release(ctx, req)
	case "create":
		l, linkErr := r.sessions.link(ctx)
		reply, err := r.capture599Host.Call(ctx, req)
		// Only the call that first used the statement answers done and no
		// repeat.
		if linkErr == nil && err == nil && reply.GetStatus() == hostcall.StatusDone && !reply.GetRepeat() {
			r.gate.Lock()
			if r.link == nil {
				r.link = l
			}
			r.gate.Unlock()
		}
		return reply, err
	}
	return r.capture599Host.Call(ctx, req)
}

// made is the session the trial's one create made, the admission that
// create first returned and the wake count taken at its guest's first
// answer.
func (r *release599Host) made() (run string, generation int64, first workercheck.Admission, wake uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run, r.generation, r.first, r.wake
}

// stoppedFor lets the release call be taken: the trial's stop and its
// capture returned for the planned create.
func (r *release599Host) stoppedFor(planned placementv1.Statement) {
	r.gate.Lock()
	defer r.gate.Unlock()
	r.statement, r.stopped = planned, true
}

// fail keeps why the trial ended. Nothing takes it back.
func (r *release599Host) fail(err error) {
	r.gate.Lock()
	defer r.gate.Unlock()
	r.fault = errors.Join(r.fault, err)
}

// result is what the release call did where it answered done, and why the
// trial ended where it did.
func (r *release599Host) result() (*released599, error) {
	r.gate.Lock()
	defer r.gate.Unlock()
	return r.done, r.fault
}

// release answers the release call. The link is the one the worker's
// checks opened for the connection the call came on: nothing in req says
// who calls.
//
// A call is taken only where it is the trial's own: its ID and seq, the
// session and generation the trial's one create made, on the link that
// create came on, after the stop and its capture returned, and where no
// call was taken before and nothing failed. Any other is answered refused
// and spends nothing. The call that is taken is the only one there is: it
// is answered done, or refused with nothing removed, or with an error once
// the engine was let remove the VM.
func (r *release599Host) release(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil || !r.sessions.worker.Current(l) {
		return nil, errRelease599NoLink
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: release599NotTaken}
	run, generation, first, wake := r.made()
	captured, failure := r.outcome()
	r.gate.Lock()
	take := ctx.Err() == nil && req.GetOpId() == release599ID && req.GetSeq() == release599Seq &&
		run != "" && req.GetRunId() == run && req.GetGeneration() == generation &&
		first != (workercheck.Admission{}) && wake != 0 && captured != nil && failure == nil &&
		r.stopped && r.link == l && !r.begun && r.fault == nil
	if take {
		r.begun = true
	}
	r.gate.Unlock()
	if !take {
		return reply, nil
	}
	done, began, err := r.remove(ctx, l, req, run, generation, first, wake, captured.Held)
	switch {
	case err != nil && began:
		r.fail(err)
		return nil, errRelease599Began
	case err != nil:
		r.fail(err)
		reply.Error = release599Refused
		return reply, nil
	}
	r.gate.Lock()
	r.done = done
	r.gate.Unlock()
	reply.Status, reply.Error = hostcall.StatusDone, ""
	return reply, nil
}

// remove is the one release call once it was taken. began is whether the
// engine was let remove the VM: where it is false, nothing was removed.
//
// Receive reads the request first. Then, with the lock of the team and
// session held that a create, a boot, a pause, a resume and a stop of the
// session take, to the end:
//
// The checks, the machine and the disk provider must name one stopped VM,
// as capture599Host.visit asks them: standing599 and the disks pass, the
// disks are bound in every member as bound, which is what that visit handed
// to Capture599, the machine's key is the team's key of the session, and
// the engine holds the VM as started once, ending when the checks say, at
// the wake count taken at its guest's first answer. The engine then takes
// its lock of the VM and calls back with the state disk open to read and
// the wake count its record holds. There the checks are read again and
// must be as they were, the disks are read again and must still be bound
// as bound, the whole state disk is digested, and the inventory is made of
// this worker's own readings alone: the ID it joined as, the engine's word
// that the VM booted and is down, that wake count, that digest and the
// provider's ID of the checkout. workerrelease.Verify must pass on the
// record read there, then Prepare, then the checks once more and ctx. Only
// then does the engine destroy the VM, and in its finish the provider
// removes the disks under bound alone, which must be gone.
//
// With the engine's lock given up and the session's still held, the engine
// must hold no VM of the key and the checks must still record the
// generation: then Confirm. Then, with the checks read once more, they
// retire the generation, their journal is read again from its file, and
// Reply runs on the call's own context.
func (r *release599Host) remove(ctx context.Context, l *workercheck.Link, req *hostpb.CallRequest, run string, generation int64, first workercheck.Admission, wake uint64, bound trialdisks.Held) (done *released599, began bool, err error) {
	request, err := r.hooks.Receive(ctx, req)
	if err != nil {
		return nil, false, fmt.Errorf("Receive: %w", err)
	}
	if string(request.Run) != run || request.Generation != generation {
		return nil, false, errors.New("the request received is not for the session the trial's one create made")
	}
	team := l.Team
	key := team.String() + "-" + run
	defer r.creating.lock(team.String() + "/" + run)()

	record, err := standing599(r.Residents, l, run, generation, first)
	if err != nil {
		return nil, false, err
	}
	if got, keyErr := r.teams.VMKey(ctx, run, generation); keyErr != nil || got != key {
		return nil, false, fmt.Errorf("the machine's VM of the session is not the team's own: %v", keyErr)
	}
	held, err := r.machine.disks(team, run, generation, record)
	switch {
	case err != nil:
		return nil, false, err
	case held != bound:
		return nil, false, errors.New("the session's disks are not bound as its capture was handed them")
	}
	state, err := r.machine.state(ctx, key)
	switch {
	case err != nil:
		return nil, false, fmt.Errorf("reading the stopped VM: %w", err)
	case state.Partial || state.Boots != 1 || !state.EndsAt.Equal(record.EndsAt):
		return nil, false, fmt.Errorf("the engine's VM: partial %t, %d boots, ends %s; the checks' record ends %s", state.Partial, state.Boots, state.EndsAt, record.EndsAt)
	case state.WakeCount != wake:
		return nil, false, fmt.Errorf("the stopped VM is at wake count %d, and its guest first answered at %d", state.WakeCount, wake)
	}

	var (
		inventory          workerrelease.Inventory
		verified, finished int
		passed             bool
	)
	err = r.machine.remove(ctx, key, held.StateDisk, held.CheckoutDisk, wake, func(file *os.File, persisted uint64, _ bool) error {
		if verified++; verified != 1 {
			return errors.New("the engine asked to verify the stopped VM more than once")
		}
		if file == nil || persisted != wake {
			return fmt.Errorf("the engine's record holds wake count %d with the state disk open %t; the guest first answered at wake count %d", persisted, file != nil, wake)
		}
		// Read again with the engine's lock of the VM held: only the
		// checks and the provider are asked, never the engine.
		now, standErr := standing599(r.Residents, l, run, generation, first)
		if standErr != nil {
			return standErr
		}
		again, diskErr := r.machine.disks(team, run, generation, now)
		switch {
		case diskErr != nil:
			return diskErr
		case !sameRecord599(now, record) || again != bound:
			return errors.New("the checks' record changed since the release was taken, or the session's disks since their capture")
		}
		digest, digestErr := stateDigest599(file)
		if digestErr != nil {
			return digestErr
		}
		inventory = workerrelease.Inventory{
			Worker: r.worker,
			// The engine calls here for a VM that is down alone, and a wake
			// count above zero is one its guest answered at.
			Booted: state.Boots > 0 && persisted > 0, Stopped: true,
			Wake: persisted, Disk: digest, Checkouts: []domain.RunID{domain.RunID(held.Run)},
		}
		if verifyErr := workerrelease.Verify(now, request, inventory); verifyErr != nil {
			return verifyErr
		}
		if prepareErr := r.hooks.Prepare(now, request, inventory); prepareErr != nil {
			return fmt.Errorf("Prepare: %w", prepareErr)
		}
		if after, afterErr := standing599(r.Residents, l, run, generation, first); afterErr != nil || !sameRecord599(after, record) {
			return fmt.Errorf("the checks' record did not stand through Prepare: %v", afterErr)
		}
		if ctx.Err() != nil {
			return fmt.Errorf("the release's call ended before anything was removed: %w", context.Cause(ctx))
		}
		passed = true
		return nil
	}, func() error {
		if finished++; finished != 1 || !passed {
			return fmt.Errorf("the engine finished the removal %d times, verified %t", finished, passed)
		}
		if diskErr := r.machine.removeDisks(ctx, team, run, generation, bound); diskErr != nil {
			return fmt.Errorf("removing the session's disks: %w", diskErr)
		}
		for _, path := range []string{held.CheckoutDisk, held.StateDisk} {
			if _, statErr := os.Lstat(path); !errors.Is(statErr, fs.ErrNotExist) {
				return fmt.Errorf("a disk of the session is left after its removal: %v", statErr)
			}
		}
		return nil
	})
	// An engine that returned nil without a verify that passed did what
	// nobody checked: that counts as begun too.
	began = passed || err == nil
	switch {
	case err != nil:
		return nil, began, fmt.Errorf("removing the stopped VM: %w", err)
	case verified != 1 || finished != 1 || !passed:
		return nil, began, fmt.Errorf("the engine verified the stopped VM %d times and finished its removal %d times", verified, finished)
	}
	if _, stateErr := r.machine.state(ctx, key); !errors.Is(stateErr, runtime.ErrNotFound) {
		return nil, began, fmt.Errorf("the engine still holds the VM after its removal: %v", stateErr)
	}
	// The generation is still charged: the checks record it as they did.
	charged := func(before string) error {
		now, standErr := standing599(r.Residents, l, run, generation, first)
		switch {
		case standErr != nil || !sameRecord599(now, record):
			return fmt.Errorf("the checks' record did not stand until %s: %v", before, standErr)
		case ctx.Err() != nil:
			return fmt.Errorf("the release's call ended before %s: %w", before, context.Cause(ctx))
		}
		return nil
	}
	if err = charged("Confirm"); err != nil {
		return nil, began, err
	}
	if err = r.hooks.Confirm(record, request, inventory); err != nil {
		return nil, began, fmt.Errorf("Confirm: %w", err)
	}
	if err = charged("the generation was retired"); err != nil {
		return nil, began, err
	}
	if err = r.sessions.worker.Destroy(l, run, generation); err != nil {
		return nil, began, fmt.Errorf("retiring the generation in the checks: %w", err)
	}
	done = &released599{Link: l, Record: record, Request: request, Inventory: inventory, First: first}
	if err = r.retired(done); err != nil {
		return nil, began, err
	}
	if ctx.Err() != nil {
		return nil, began, fmt.Errorf("the release's call ended before its reply: %w", context.Cause(ctx))
	}
	if err = r.hooks.Reply(ctx, request); err != nil {
		return nil, began, fmt.Errorf("Reply: %w", err)
	}
	return done, began, nil
}

// stateDigest599 is the SHA-256 of everything file holds now, where file is
// open to read alone and is not empty.
func stateDigest599(file *os.File) (artifact.Digest, error) {
	flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_RDONLY {
		return artifact.Digest{}, fmt.Errorf("the state disk is open with flags %#o, not to read alone: %v", flags, err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return artifact.Digest{}, fmt.Errorf("the open state disk is no regular file, or is empty: %v", err)
	}
	sum := sha256.New()
	read, err := io.Copy(sum, io.NewSectionReader(file, 0, info.Size()))
	if err != nil || read != info.Size() {
		return artifact.Digest{}, fmt.Errorf("read %d of the state disk's %d bytes: %v", read, info.Size(), err)
	}
	return artifact.Digest(sum.Sum(nil)), nil
}

// ended599 reads the checks' journal from its file and passes only where it
// holds record as its session's one ended generation, with no generation of
// the session standing, by any controller, and the session's highest
// generation ever admitted being record's. A file that is not there holds
// nothing.
func ended599(store workercheck.FileStore, record workercheck.VMRecord) error {
	if info, err := os.Lstat(store.Path); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the checks' journal is no regular file: %v", err)
	}
	state, err := store.Load()
	if err != nil {
		return err
	}
	of := func(v workercheck.VMRecord) bool { return v.Team == record.Team && v.Session == record.Session }
	ended := 0
	for _, e := range state.Ended {
		if !of(e) {
			continue
		}
		if !sameRecord599(e, record) {
			return errors.New("the checks' journal holds an ended generation of the session that is not the one released")
		}
		ended++
	}
	switch {
	case ended != 1:
		return fmt.Errorf("the checks' journal holds the released generation as ended %d times", ended)
	case slices.ContainsFunc(state.VMs, of):
		return errors.New("the checks' journal holds a generation of the session that stands")
	case record.Generation < 1 || state.Generations[record.Team+"/"+record.Session] != record.Generation:
		return errors.New("the session's highest generation in the checks' journal is not the one released")
	}
	return nil
}

// retired is whether the checks retired done's generation and nothing took
// its place: their journal, read from its file now, passes ended599, and
// the checks themselves hold the link open, no record of the session for
// it, and the first admission for the generation that ended.
func (r *release599Host) retired(done *released599) error {
	if err := ended599(r.checks, done.Record); err != nil {
		return err
	}
	w, run := r.sessions.worker, done.Record.Session
	if !w.Current(done.Link) {
		return errors.New("the link the release came on is not one the worker's checks hold open")
	}
	if _, err := w.VM(done.Link, run); !errors.Is(err, workercheck.ErrNoSuchSession) {
		return fmt.Errorf("the checks still record the session after its generation was retired: %v", err)
	}
	if admitted, err := w.Admitted(done.Link, run, done.Record.Generation); err != nil || !sameAdmission(admitted, done.First) {
		return fmt.Errorf("the checks' admission of the ended generation is not the one its create first returned: %v", err)
	}
	return nil
}

// evidence reads everything a release rests on again: the checks' journal
// from its file, and the confirmation through Reopened. It is called only
// for a release call that answered done, and so after Confirm.
func (r *release599Host) evidence(done *released599, statement placementv1.Statement) error {
	if err := r.retired(done); err != nil {
		return err
	}
	if err := r.hooks.Reopened(statement, done.First, done.Inventory.Wake); err != nil {
		return fmt.Errorf("Reopened: %w", err)
	}
	return nil
}

// released is the worker's answer to whether what left it was released:
// fleetlink.Options.Released. It is nil only where the release call
// answered done, Deliver and the driver's BeforeDrained returned nil,
// nothing failed, and the evidence read again now still stands. The first
// reading that fails ends the trial, and nothing is read after that.
func (r *release599Host) released() error {
	r.gate.Lock()
	done, statement := r.done, r.statement
	open := done != nil && r.fault == nil && r.delivered && r.armed
	r.gate.Unlock()
	if !open {
		return errors.New(release599Closed)
	}
	if err := r.evidence(done, statement); err != nil {
		r.fail(err)
	}
	if _, failure := r.result(); failure != nil {
		return errors.New(release599Closed)
	}
	return nil
}

// handoff is what follows the trial's stop and its capture, on the test's
// goroutine with no lock held, while the worker still serves: Deliver on
// calls, the Host client of the worker's one connection, which must leave
// the release call answered done for exactly the planned create, its first
// admission and wake; then the evidence read again; then d.BeforeDrained,
// which alone lets Released open; then d.AfterRelease, once. The first
// step that fails ends the trial with Released closed, d.AfterRelease too.
//
// A probe of Released may still read the evidence when it returns: only
// stopSelected, once the worker's Serve has returned, reads what the
// release kept for the last time.
func (r *release599Host) handoff(ctx context.Context, d SelectedDriver602, p *peer, calls hostpb.HostClient, planned placementv1.Statement, first workercheck.Admission, wake uint64) error {
	err := r.deliver(ctx, d, p, calls, planned, first, wake)
	if err != nil {
		r.fail(err)
		return err
	}
	r.gate.Lock()
	r.armed = true
	r.gate.Unlock()
	if err = d.AfterRelease(ctx, planned, first); err != nil {
		err = fmt.Errorf("AfterRelease: %w", err)
		r.fail(err)
		return err
	}
	if _, failure := r.result(); failure != nil {
		return fmt.Errorf("the release's evidence did not stand while the worker reported: %w", failure)
	}
	return nil
}

// deliver is handoff up to and with BeforeDrained.
func (r *release599Host) deliver(ctx context.Context, d SelectedDriver602, p *peer, calls hostpb.HostClient, planned placementv1.Statement, first workercheck.Admission, wake uint64) error {
	if first == (workercheck.Admission{}) || wake == 0 {
		return errors.New("the release is handed over with the create's first admission and a wake count above zero")
	}
	r.stoppedFor(planned)
	if err := r.hooks.Deliver(ctx, calls); err != nil {
		_, failure := r.result()
		return fmt.Errorf("Deliver: %w; the worker: %v", err, failure)
	}
	done, failure := r.result()
	switch {
	case done == nil || failure != nil:
		return fmt.Errorf("Deliver returned nil and the worker's release call did not answer done: %v", failure)
	case p.shook() != 1:
		return fmt.Errorf("the peer saw %d handshakes by the release's answer", p.shook())
	case done.Record.Session != planned.Session || done.Record.Generation != planned.Generation || done.Record.Grant != planned.CreateID || done.Record.Team != planned.Team:
		return errors.New("the worker released another session than the planned create made")
	case !sameAdmission(done.First, first) || !sameAdmission(done.Record.Admission, first) || done.Inventory.Wake != wake:
		return errors.New("the worker released under another first admission or wake count than the trial saw")
	}
	r.gate.Lock()
	r.delivered = true
	r.gate.Unlock()
	if err := r.evidence(done, planned); err != nil {
		return err
	}
	if err := d.BeforeDrained(ctx, planned, first, wake); err != nil {
		return fmt.Errorf("BeforeDrained: %w", err)
	}
	return nil
}

// runSelectedRelease599 is runSelectedCapture599 with the release trial
// after it, for a caller that holds every member of h and a driver with
// BeforeDrained and AfterRelease; the other two entries run none of it.
//
// The worker serves its one connection through release599Host. Once the
// stop and its capture returned, h.Deliver asks the release on the same
// connection, and the worker, under the session's and the engine's locks,
// verifies the request against what it holds itself, removes the stopped
// VM and its disks, has h.Confirm record that, and retires the generation
// in its checks: see release599Host.remove and handoff. Released answers
// nil only after all of that, d.BeforeDrained included, and reads the
// evidence again each time it is asked. d.AfterRelease then runs once,
// while the worker still serves and reports.
//
// It is the trial's own VM and disks that are removed, on the engine the
// trial made, and nothing else of the machine.
func runSelectedRelease599(t *testing.T, ctx context.Context, fresh *selectedFresh, d SelectedDriver602, h ReleaseHooks599) error {
	t.Helper()
	if err := h.complete(); err != nil {
		return err
	}
	if d.BeforeDrained == nil || d.AfterRelease == nil {
		return errors.New("the release trial's driver lacks BeforeDrained or AfterRelease")
	}
	return runSelected(t, ctx, fresh, d, &h.Hooks599, &h)
}
