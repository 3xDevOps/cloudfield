//go:build kvm && inventorytrial

package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm/trialdisks"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
)

// Capture599 reads a session's stopped disks for the capture trial. It is
// called on the worker, in the stop of the session's VM, with the worker's
// own link, record and disks of that VM: state is its state disk, open to
// read alone, wake the wake count the VM's record holds and clean whether
// that record says the guest shut down clean.
//
// While it runs the session's lock and the engine's lock of the VM are
// held: it must not call the session path or the engine for this VM, and
// nothing starts, resumes, pauses or stops the VM until it returns. An
// error from it fails the stop it runs in. It deletes and releases nothing.
type Capture599 func(ctx context.Context, link *workercheck.Link, record workercheck.VMRecord, held trialdisks.Held, state *os.File, wake uint64, clean bool) error

// Hooks599 is the controller's part of the capture trial, which its caller
// holds. Both members are required.
type Hooks599 struct {
	// OnCreated is called once, after the create answered done and before
	// the boot is asked, with the signed create statement exactly as the
	// create carried it and the admission the worker's checks returned for
	// that create's first use, as the create's own reply carried it. An
	// error from it ends the trial before anything boots.
	OnCreated func(ctx context.Context, statement string, first workercheck.Admission) error
	// Capture gives the trial's Capture599 for the worker's disk provider.
	// It is called once, inside the visit of the stopped VM and only after
	// every check of that visit passed, and must give one.
	Capture func(*trialdisks.Provider) Capture599
}

func (h Hooks599) complete() error {
	if h.OnCreated == nil || h.Capture == nil {
		return errors.New("the capture trial runs with both OnCreated and Capture, and with neither missing")
	}
	return nil
}

// captured599 is what one visit of a stopped VM handed to Capture599.
type captured599 struct {
	Record workercheck.VMRecord
	Held   trialdisks.Held
	Wake   uint64
	Clean  bool
}

// capture599Host is the Host service the capture trial's worker serves on
// its one connection, over the session path's own.
//
// A create is first599Create, and the admission of the trial's one first
// create is kept here as the checks returned it. A pause, a resume and a
// stop take the lock of their team and session that Residents.Create and
// its boot take, and those two take it themselves: no call of a session
// runs beside another of that session, and none takes the lock twice.
//
// The first stop of that session's VM that the machine answers done goes
// on, with the lock still held, to visit the stopped VM once: see visit. A
// stop the machine answers from its record, refuses or fails visits
// nothing. A visit that fails makes the stop fail with a reason that names
// nothing of the machine; the test reads the reason from outcome.
type capture599Host struct {
	*Residents
	engine *kvmEngine
	// capture is Hooks599.Capture.
	capture func(*trialdisks.Provider) Capture599

	mu         sync.Mutex
	run        string
	generation int64
	first      workercheck.Admission
	// wake is the wake count residentAt took, zero until it has.
	wake     uint64
	visits   int
	captured *captured599
	failure  error
}

func (c *capture599Host) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	op, run, generation := req.GetOp(), req.GetRunId(), req.GetGeneration()
	if op == "create" {
		reply, first, err := first599Create(ctx, c.Residents, req)
		if err == nil && first != (workercheck.Admission{}) {
			c.mu.Lock()
			if c.run == "" {
				c.run, c.generation, c.first = run, generation, first
			}
			c.mu.Unlock()
		}
		return reply, err
	}
	// A boot takes the session's lock in Residents, and a call that asks
	// for an earlier answer begins nothing.
	if !taken[op] {
		return c.Residents.Call(ctx, req)
	}
	l, err := c.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	defer c.creating.lock(l.Team.String() + "/" + run)()
	reply, err := c.Residents.Call(ctx, req)
	if err != nil || op != "stop" || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		return reply, err
	}
	seen, err := c.visit(ctx, l, run, generation)
	c.mu.Lock()
	if seen != nil {
		c.captured = seen
	}
	c.failure = errors.Join(c.failure, err)
	c.mu.Unlock()
	if err != nil {
		return nil, status.Error(codes.Aborted, "this machine stopped the VM and did not finish what follows the stop")
	}
	return reply, nil
}

// residentAt takes the wake count this worker's engine held for the VM of
// the trial's session when its guest first answered: the trial reads it
// from the engine, and no controller sends it. The first one taken stands,
// and a visit hands over nothing at any other.
func (c *capture599Host) residentAt(run string, generation int64, wake uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case wake == 0:
		return errors.New("a VM whose guest answered has a wake count above zero")
	case c.run == "" || run != c.run || generation != c.generation:
		return errors.New("the guest that answered is not of the session the trial's one create made")
	case c.wake != 0 && c.wake != wake:
		return fmt.Errorf("the session's guest first answered at wake count %d, and %d is given now", c.wake, wake)
	}
	c.wake = wake
	return nil
}

// outcome is what the one visit handed to Capture599, where it and every
// check around it passed, and why any visit that was begun failed.
func (c *capture599Host) outcome() (*captured599, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.captured, c.failure
}

// visit hands the stopped VM of run at generation to the trial's
// Capture599, once in the trial's life, for the session the trial's one
// create made and for no other. Its caller holds the session's lock and
// has the machine's own answer that the VM stopped; l is the link of that
// call, which the worker's checks opened and no request named.
//
// Before the engine is asked, the checks, the machine and the disk
// provider must all name one VM: standing599 and disks599 pass, the
// machine's key for l's VM is the team's key of the session, and the
// engine holds that VM as started once, ending when the checks say, and at
// the wake count residentAt took when its guest first answered. The paths
// handed to the engine are the provider's own. The engine then holds its
// lock of the VM, powers off a guest that exited and lingers, and calls
// back with the state disk open to read, the wake count and the clean bit
// its record holds. That wake count must be the one residentAt took, and
// the checks and the disks, read again there, must be as they were: only
// then are the trial's hooks asked for their Capture599, once, and it runs.
// A wake count that differs, before the engine's lock or under it, hands
// nothing over.
//
// It counts as done only where the engine, Capture599 and a last reading
// of the checks all pass and ctx has not ended.
func (c *capture599Host) visit(ctx context.Context, l *workercheck.Link, run string, generation int64) (*captured599, error) {
	c.mu.Lock()
	made, at, first, wake, before := c.run, c.generation, c.first, c.wake, c.visits
	c.visits++
	c.mu.Unlock()
	switch {
	case made == "" || made != run || at != generation:
		return nil, errors.New("the stopped VM is not of the session the trial's one create made")
	case before != 0:
		return nil, errors.New("the trial visits one stopped VM once, and a visit was begun before")
	case wake == 0:
		return nil, errors.New("the trial took no wake count at the guest's first answer")
	case c.engine == nil || c.capture == nil:
		return nil, errors.New("the trial's worker has no engine or no capture")
	}
	team := l.Team
	key := team.String() + "-" + run
	record, err := standing599(c.Residents, l, run, generation, first)
	if err != nil {
		return nil, err
	}
	if got, keyErr := c.teams.VMKey(ctx, run, generation); keyErr != nil || got != key {
		return nil, fmt.Errorf("the machine's VM of the session is not the team's own: %v", keyErr)
	}
	held, err := disks599(c.engine, team, run, generation, record)
	if err != nil {
		return nil, err
	}
	state, err := c.engine.host.State(ctx, key)
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading the stopped VM: %w", err)
	case state.Partial || state.Boots != 1 || !state.EndsAt.Equal(record.EndsAt):
		return nil, fmt.Errorf("the engine's VM: partial %t, %d boots, ends %s; the checks' record ends %s", state.Partial, state.Boots, state.EndsAt, record.EndsAt)
	case state.WakeCount != wake:
		return nil, fmt.Errorf("the stopped VM is at wake count %d, and its guest first answered at %d", state.WakeCount, wake)
	}

	var seen *captured599
	calls := 0
	err = c.engine.host.WithStoppedTrial(ctx, key, held.StateDisk, held.CheckoutDisk, wake, func(file *os.File, persisted uint64, clean bool) error {
		if calls++; calls != 1 {
			return errors.New("the engine visited the stopped VM more than once")
		}
		if file == nil || persisted != wake {
			return fmt.Errorf("the engine's record holds wake count %d with the state disk open %t; the guest first answered at wake count %d", persisted, file != nil, wake)
		}
		// Read again with the engine's lock of the VM held: only the
		// checks and the provider are asked, never the engine.
		now, standErr := standing599(c.Residents, l, run, generation, first)
		if standErr != nil {
			return standErr
		}
		again, diskErr := disks599(c.engine, team, run, generation, now)
		switch {
		case diskErr != nil:
			return diskErr
		case !sameRecord599(now, record) || again.CheckoutDisk != held.CheckoutDisk || again.StateDisk != held.StateDisk || again.StateDir != held.StateDir:
			return errors.New("the checks' record or the session's disks changed between the stop and the visit")
		}
		capture := c.capture(c.engine.provider)
		if capture == nil {
			return errors.New("the trial's hooks gave no capture for the worker's disks")
		}
		seen = &captured599{Record: now, Held: again, Wake: persisted, Clean: clean}
		return capture(ctx, l, now, again, file, persisted, clean)
	})
	switch {
	case err != nil:
		return nil, fmt.Errorf("visiting the stopped VM: %w", err)
	case calls != 1 || seen == nil:
		return nil, fmt.Errorf("the engine visited the stopped VM %d times and handed nothing over", calls)
	case ctx.Err() != nil:
		return nil, fmt.Errorf("the stop's call ended during the visit: %w", context.Cause(ctx))
	}
	if after, standErr := standing599(c.Residents, l, run, generation, first); standErr != nil || !sameRecord599(after, record) {
		return nil, fmt.Errorf("the checks' record did not stand through the visit: %v", standErr)
	}
	return seen, nil
}

// standing599 is the record the worker's checks hold for run at generation
// where l may still act on it as the session the trial made: the checks
// hold l open, the record is l's team's and controller's session at that
// generation, its end has not come, it was admitted under a serve order
// with exactly first, the admission its create first returned, and the
// order the worker holds for the team now is that order. It asks the
// checks alone: no engine, no disk and nothing a controller sent.
func standing599(r *Residents, l *workercheck.Link, run string, generation int64, first workercheck.Admission) (workercheck.VMRecord, error) {
	none := workercheck.VMRecord{}
	w := r.sessions.worker
	if l == nil || !w.Current(l) {
		return none, errors.New("the link is not one the worker's checks hold open")
	}
	record, err := w.VM(l, run)
	if err != nil {
		return none, fmt.Errorf("the checks' record of the session: %w", err)
	}
	admitted, err := w.Admitted(l, run, generation)
	if err != nil {
		return none, fmt.Errorf("the checks' admission of the session: %w", err)
	}
	made := record.Admission
	switch {
	case record.Team != l.Team.String() || record.Session != run || record.Controller != l.Controller || record.Generation != generation || record.Kind != kindSession:
		return none, errors.New("the checks record the session for another team, controller, generation or kind")
	case first == (workercheck.Admission{}) || !sameAdmission(made, first) || !sameAdmission(admitted, first) || record.Grant != first.CreateID:
		return none, errors.New("the checks' admission of the session is not the one its create first returned")
	case made.Under != workercheck.UnderOrder || made.LeaseID != "" || made.GrantID == "" || made.Epoch != l.Epoch:
		return none, errors.New("the session was not admitted under a serve order at the link's epoch")
	case record.EndsAt.IsZero() || !time.Now().Before(record.EndsAt):
		return none, errors.New("the VM's end has come")
	case !slices.ContainsFunc(w.DialTargets(), func(t workercheck.DialTarget) bool {
		return t.Team == l.Team && !t.Withdrawn && t.Epoch == l.Epoch && t.Seq == made.Seq && t.Ref == made.GrantID
	}):
		return none, errors.New("the team's serve order is not the one the VM was made under")
	}
	return record, nil
}

// sameRecord599 is whether a and b are one record: every member equal, the
// times as instants.
func sameRecord599(a, b workercheck.VMRecord) bool {
	same := a.EndsAt.Equal(b.EndsAt) && sameAdmission(a.Admission, b.Admission)
	b.EndsAt, b.Admission = a.EndsAt, a.Admission
	return same && a == b
}

// disks599 is the disks the provider of e holds for team's session run at
// generation, where they are the ones the create record made: held under
// that create's ID and the team's key of the session, as two regular files
// in the team's folder outside its VMs. Every path is the provider's.
func disks599(e *kvmEngine, team teamkey.Key, run string, generation int64, record workercheck.VMRecord) (trialdisks.Held, error) {
	held, err := e.provider.Held(team, run, generation)
	if err != nil {
		return trialdisks.Held{}, fmt.Errorf("the session's disks: %w", err)
	}
	folder := e.teamDir(team)
	switch {
	case record.Grant == "" || held.Create != record.Grant || held.Run != run || held.Checkout.Key != team.String()+"-"+run:
		return trialdisks.Held{}, errors.New("the disks are not held for the create the checks record, or not under the team's key of the session")
	case held.CheckoutDisk == held.StateDisk:
		return trialdisks.Held{}, errors.New("the session's checkout and state are one disk")
	}
	for _, path := range []string{held.CheckoutDisk, held.StateDisk} {
		if info, statErr := os.Lstat(path); statErr != nil || !info.Mode().IsRegular() {
			return trialdisks.Held{}, fmt.Errorf("%s is no regular file: %v", path, statErr)
		}
		if filepath.Clean(path) != path || !strings.HasPrefix(path, folder+"/") || strings.HasPrefix(path, filepath.Join(folder, "vm")+"/") {
			return trialdisks.Held{}, fmt.Errorf("%s is not in the team's folder outside its VMs", path)
		}
	}
	return held, nil
}

// trial599 is the controller's side of the capture trial for one create:
// what kvmStatedGuest calls after the create and what follows the guest's
// answer. It runs on the test's goroutine alone.
type trial599 struct {
	hooks Hooks599
	// host is the worker's side, which is in this process; peer and calls
	// are the one connection the worker dialed and the Host client on it.
	host  *capture599Host
	peer  *peer
	calls hostpb.HostClient
	// order and planned are the order and the statement the create is
	// made under, as the caller checked them.
	order   workercheck.DialTarget
	planned placementv1.Statement

	created int
	first   workercheck.Admission
	stopped bool
}

// onCreated is kvmStatedCreate.Created: it takes the create's one first
// admission from the reply's trailer and hands it, with the signed
// statement as it was sent, to OnCreated, once.
func (c *trial599) onCreated(ctx context.Context, statement string, trailer metadata.MD) error {
	if c.created++; c.created != 1 {
		return fmt.Errorf("the trial's one create answered %d times", c.created)
	}
	if shook := c.peer.shook(); shook != 1 {
		return fmt.Errorf("the peer saw %d handshakes by the create's answer, and the trial's worker makes one connection", shook)
	}
	first, err := openFirst599(trailer, c.order, c.planned.CreateID)
	if err != nil {
		return err
	}
	if err = c.hooks.OnCreated(ctx, statement, first); err != nil {
		return fmt.Errorf("OnCreated: %w", err)
	}
	c.first = first
	return nil
}

// stop is what follows the guest's answer once nothing else is to run
// while the session is resident: the admission read back from the worker
// must be the one the create first returned, the worker's side takes the
// wake count its engine held at that answer, and then the controller asks
// the stop on its own connection. The trial passes only where the machine
// itself stopped the VM for this call, the worker's visit of the stopped
// VM passed, and what Capture599 was handed is the session that was seen
// resident, at the wake count it answered at. Nothing is removed.
func (c *trial599) stop(ctx context.Context, e *kvmEngine, seen kvmStatedSeen) error {
	switch {
	case c.created != 1 || c.first == (workercheck.Admission{}):
		return errors.New("the session is resident and OnCreated did not take its create's first admission")
	case !sameAdmission(seen.Admission, c.first):
		return errors.New("the admission read back from the worker is not the one the create first returned")
	case c.stopped:
		return errors.New("the trial stops its session once")
	}
	c.stopped = true
	// The wake count is the one kvmStatedGuest read from this worker's
	// engine once the guest had answered.
	if err := c.host.residentAt(seen.Run, seen.Generation, seen.Wake); err != nil {
		return err
	}
	reply, err := c.calls.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: seen.Run, Generation: seen.Generation, Seq: 4, Op: "stop"})
	captured, failure := c.host.outcome()
	switch {
	case err != nil:
		return fmt.Errorf("the stop: %w; the worker: %v", err, failure)
	case reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat():
		return fmt.Errorf("the stop: status %q, repeat %t, %q; the worker: %v", reply.GetStatus(), reply.GetRepeat(), reply.GetError(), failure)
	case captured == nil || failure != nil:
		return fmt.Errorf("the stop was answered done and the worker handed nothing to Capture599: %v", failure)
	case c.peer.shook() != 1:
		return fmt.Errorf("the peer saw %d handshakes by the stop's answer", c.peer.shook())
	}
	record := captured.Record
	key := seen.Team.String() + "-" + seen.Run
	switch {
	case record.Team != seen.Team.String() || record.Session != seen.Run || record.Controller != seen.Controller || record.Generation != seen.Generation || record.Grant != seen.CreateID:
		return errors.New("Capture599 was handed the record of another session than the one seen resident")
	case !sameAdmission(record.Admission, c.first):
		return errors.New("Capture599 was handed another admission than the create first returned")
	case captured.Held.Run != seen.ReceiptCheckout || captured.Held.Create != seen.CreateID || captured.Held.Checkout.Key != key:
		return errors.New("Capture599 was handed the disks of another create than the one seen resident")
	case captured.Wake == 0 || captured.Wake != seen.Wake:
		return fmt.Errorf("Capture599 was handed wake count %d, and the guest answered at wake count %d", captured.Wake, seen.Wake)
	}
	state, err := e.host.State(ctx, key)
	if err != nil || state.Boots != 1 || state.WakeCount != captured.Wake {
		return fmt.Errorf("the VM after the visit: %d boots, wake count %d, %v", state.Boots, state.WakeCount, err)
	}
	return nil
}

// stubCapture599 is a Capture599 that checks what it is handed against
// the worker of host and engine e, and delivers nothing: the link is one
// the checks hold open, the record is the checks' own, the disks are the
// provider's and the state disk is open to read alone. during, where set,
// runs last, still inside the visit. got counts the calls.
func stubCapture599(host func() *capture599Host, e func() *kvmEngine, got *atomic.Int32, during func(ctx context.Context, record workercheck.VMRecord) error) func(*trialdisks.Provider) Capture599 {
	return func(p *trialdisks.Provider) Capture599 {
		return func(ctx context.Context, link *workercheck.Link, record workercheck.VMRecord, held trialdisks.Held, state *os.File, wake uint64, clean bool) error {
			got.Add(1)
			h, engine := host(), e()
			if p == nil || p != engine.provider {
				return errors.New("the capture was made for another provider than the worker's")
			}
			now, err := h.sessions.worker.VM(link, record.Session)
			if err != nil || !h.sessions.worker.Current(link) || !sameRecord599(now, record) {
				return fmt.Errorf("the record handed over is not the checks' own on a link they hold open: %v", err)
			}
			again, err := engine.provider.Held(link.Team, record.Session, record.Generation)
			if err != nil || again.StateDisk != held.StateDisk || again.CheckoutDisk != held.CheckoutDisk || held.Create != record.Grant {
				return fmt.Errorf("the disks handed over are not the provider's own for the record's create: %v", err)
			}
			flags, err := unix.FcntlInt(state.Fd(), unix.F_GETFL, 0)
			if err != nil || flags&unix.O_ACCMODE != unix.O_RDONLY {
				return fmt.Errorf("the state disk is open with flags %#o, not to read alone: %v", flags, err)
			}
			opened, err := state.Stat()
			named, statErr := os.Stat(held.StateDisk)
			if err != nil || statErr != nil || !os.SameFile(opened, named) || opened.Size() == 0 {
				return fmt.Errorf("the open state disk is not the provider's file, or is empty: %v, %v", err, statErr)
			}
			if _, err = state.ReadAt(make([]byte, 512), 0); err != nil {
				return fmt.Errorf("reading the state disk: %w", err)
			}
			if wake == 0 {
				return errors.New("the wake count handed over is zero")
			}
			if during == nil {
				return nil
			}
			return during(ctx, record)
		}
	}
}

// The capture trial runs with both of its hooks or not at all.
func TestCapture599NeedsBothHooks(t *testing.T) {
	whole := Hooks599{
		OnCreated: func(context.Context, string, workercheck.Admission) error { return nil },
		Capture:   func(*trialdisks.Provider) Capture599 { return nil },
	}
	if err := whole.complete(); err != nil {
		t.Fatalf("both hooks: %v", err)
	}
	for name, cut := range map[string]func(*Hooks599){
		"no OnCreated": func(h *Hooks599) { h.OnCreated = nil },
		"no Capture":   func(h *Hooks599) { h.Capture = nil },
	} {
		h := whole
		cut(&h)
		if err := h.complete(); err == nil {
			t.Errorf("hooks with %s were taken", name)
		}
		if err := runSelectedCapture599(t, t.Context(), nil, SelectedDriver602{}, h); err == nil {
			t.Errorf("the capture trial began with %s", name)
		}
	}
}

// What the capture trial's worker checks before and during its visit of a
// stopped VM, on a worker with a stand-in engine: the session stands for
// the link that made it with the admission its create first returned, and
// for nothing else. Another admission, generation or session, another
// team's link, a link whose connection ended and an order that was
// replaced are each refused, as is a stop the trial's create did not make
// a VM for, which visits nothing.
func TestCapture599StandsOnlyForTheSessionItsCreateMade(t *testing.T) {
	h := newCreateHouse(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	type side struct {
		team  string
		host  ed25519.PrivateKey
		peer  *peer
		wire  *dialedLink
		first workercheck.Admission
	}
	a, b := &side{team: teamA, host: firstOfA}, &side{team: teamB, host: onlyOfB}
	for _, s := range []*side{a, b} {
		s.peer = newPeer(t, s.host)
		h.assigned(s.peer, s.team, 2)
		w, err := h.wired(s.team, h.certificate(h.identity, s.team, 3, s.host), nil)
		if err != nil {
			t.Fatalf("team %s: the worker's connection: %v", s.team, err)
		}
		s.wire = w
		s.peer.linked()
		statement := h.stated(s.host, s.team, "run-8", 1, 1, func(st *placementv1.Statement) { st.Seq = 2 })
		reply, err := h.service.create(WithLink(ctx, w.link), statement, asks("run-8", 1), &s.first)
		if err != nil || reply.GetStatus() != hostcall.StatusDone || s.first == (workercheck.Admission{}) {
			t.Fatalf("team %s: the create: %v, %v, first admission %+v", s.team, reply, err, s.first)
		}
	}

	record, err := standing599(h.service, a.wire.link, "run-8", 1, a.first)
	if err != nil || record.Session != "run-8" || record.Team != teamA || !sameAdmission(record.Admission, a.first) {
		t.Fatalf("the session of the link that made it: %+v, %v", record, err)
	}
	later := a.first
	later.CreatedAt.Time = later.CreatedAt.Add(time.Second)
	for name, try := range map[string]func() error{
		"no first admission": func() error {
			_, standErr := standing599(h.service, a.wire.link, "run-8", 1, workercheck.Admission{})
			return standErr
		},
		"an admission made a second later": func() error {
			_, standErr := standing599(h.service, a.wire.link, "run-8", 1, later)
			return standErr
		},
		"another team's first admission": func() error {
			_, standErr := standing599(h.service, a.wire.link, "run-8", 1, b.first)
			return standErr
		},
		"another generation": func() error {
			_, standErr := standing599(h.service, a.wire.link, "run-8", 2, a.first)
			return standErr
		},
		"another session": func() error {
			_, standErr := standing599(h.service, a.wire.link, "run-9", 1, a.first)
			return standErr
		},
		"another team's link": func() error {
			_, standErr := standing599(h.service, b.wire.link, "run-8", 1, a.first)
			return standErr
		},
		"no link": func() error {
			_, standErr := standing599(h.service, nil, "run-8", 1, a.first)
			return standErr
		},
	} {
		if standErr := try(); standErr == nil {
			t.Errorf("the session stood with %s", name)
		}
	}

	// A stop of a session the trial's create did not make visits nothing,
	// and neither does a second visit: the hooks are asked for no capture.
	visited := 0
	host := &capture599Host{Residents: h.service, capture: func(*trialdisks.Provider) Capture599 {
		visited++
		return nil
	}}
	if _, err = host.visit(WithLink(ctx, a.wire.link), a.wire.link, "run-8", 1); err == nil {
		t.Error("a stopped VM was visited for a session no create of the trial made")
	}
	if err = host.residentAt("run-8", 1, 1); err == nil {
		t.Error("a wake count was taken for a session no create of the trial made")
	}
	host.run, host.generation, host.first = "run-8", 1, a.first
	if _, err = host.visit(WithLink(ctx, a.wire.link), a.wire.link, "run-8", 1); err == nil {
		t.Error("a stopped VM was visited after a visit was begun before")
	}
	// With no wake count taken at the guest's first answer nothing is
	// visited, and the first one taken is the only one that stands.
	unanswered := &capture599Host{Residents: h.service, capture: host.capture, run: "run-8", generation: 1, first: a.first}
	if _, err = unanswered.visit(WithLink(ctx, a.wire.link), a.wire.link, "run-8", 1); err == nil {
		t.Error("a stopped VM was visited with no wake count from its guest's first answer")
	}
	for name, wake := range map[string]func() error{
		"a wake count of zero": func() error { return host.residentAt("run-8", 1, 0) },
		"another session":      func() error { return host.residentAt("run-9", 1, 1) },
		"another generation":   func() error { return host.residentAt("run-8", 2, 1) },
	} {
		if wakeErr := wake(); wakeErr == nil {
			t.Errorf("a wake count was taken with %s", name)
		}
	}
	if err = host.residentAt("run-8", 1, 1); err != nil {
		t.Errorf("the wake count at the first answer: %v", err)
	}
	if err = host.residentAt("run-8", 1, 1); err != nil {
		t.Errorf("the same wake count again: %v", err)
	}
	if err = host.residentAt("run-8", 1, 2); err == nil {
		t.Error("another wake count replaced the one taken at the first answer")
	}
	if visited != 0 {
		t.Errorf("the hooks were asked for a capture %d times", visited)
	}

	// A replaced order and an ended connection each end the standing of
	// team A's session, and never team B's.
	h.assigned(a.peer, teamA, 3)
	if _, err = standing599(h.service, a.wire.link, "run-8", 1, a.first); err == nil {
		t.Error("the session stood under an order that was replaced")
	}
	a.peer.proxy.Cut()
	select {
	case <-a.wire.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker's connection did not end 10s after it was cut")
	}
	if _, err = standing599(h.service, a.wire.link, "run-8", 1, a.first); err == nil {
		t.Error("the session stood on a link whose connection ended")
	}
	if _, err = standing599(h.service, b.wire.link, "run-8", 1, b.first); err != nil {
		t.Errorf("team B's session, untouched: %v", err)
	}
}

// kvmCapture599 is the standalone capture trial: kvmStatedSession's one
// session on a worker that serves capture599Host, with hooks as its
// controller's part. Nothing is joined or selected, and no receipt is made:
// the controller is the fixture's peer. then runs once the guest answered,
// with the trial's controller side, the worker's side and its engine.
func kvmCapture599(t *testing.T, hooks func(host func() *capture599Host, e func() *kvmEngine) Hooks599, then func(ctx context.Context, c *trial599, host *capture599Host, e *kvmEngine, seen kvmStatedSeen) error) {
	t.Helper()
	var (
		host   *capture599Host
		engine *kvmEngine
		follow *trial599
	)
	held := hooks(func() *capture599Host { return host }, func() *kvmEngine { return engine })
	if err := held.complete(); err != nil {
		t.Fatal(err)
	}
	ran := 0
	kvmStatedSessionAs(t, kvmStatedVariant{
		Serve: func(h *house, e *kvmEngine) hostpb.HostServer {
			engine = e
			host = &capture599Host{Residents: h.service, engine: e, capture: held.Capture}
			return host
		},
		Create: func(c *kvmStatedCreate) {
			follow = &trial599{hooks: held, host: host, peer: c.Peer, calls: c.Calls, order: c.Order, planned: c.Statement}
			c.Created = follow.onCreated
		},
	}, func(ctx context.Context, _ *house, seen kvmStatedSeen) error {
		ran++
		return then(ctx, follow, host, engine, seen)
	})
	if ran != 1 || follow == nil || follow.created != 1 {
		t.Fatalf("what follows the guest's answer ran %d times, after a create that answered once: %t", ran, follow != nil && follow.created == 1)
	}
}

// On a worker a serve order already assigned, with a synthetic controller
// and no receipt: the create's own reply carries the admission its first
// use was given, which OnCreated gets with the signed statement before the
// boot and which the worker's checks hold afterwards. The controller's
// stop, asked on the connection the worker dialed, is answered done only
// after the worker handed the stopped VM to the capture once, with its own
// record, its provider's disks, the state disk open to read alone and the
// wake count the guest answered at. A pause asked during that visit is not
// answered until it is over, and wakes nothing.
func TestKVMCapture599VisitsTheStoppedSessionUnderItsLock(t *testing.T) {
	var (
		captures   atomic.Int32
		statements []string
		firsts     []workercheck.Admission
		calls      atomic.Pointer[hostpb.HostClient]
	)
	paused := make(chan error, 1)
	kvmCapture599(t, func(host func() *capture599Host, e func() *kvmEngine) Hooks599 {
		return Hooks599{
			OnCreated: func(_ context.Context, statement string, first workercheck.Admission) error {
				statements, firsts = append(statements, statement), append(firsts, first)
				return nil
			},
			Capture: stubCapture599(host, e, &captures, func(_ context.Context, record workercheck.VMRecord) error {
				go func() {
					_, err := (*calls.Load()).Call(t.Context(), &hostpb.CallRequest{OpId: "op-pause", RunId: record.Session, Generation: record.Generation, Seq: 5, Op: "pause"})
					paused <- err
				}()
				select {
				case err := <-paused:
					return fmt.Errorf("a pause of the session was answered during the visit of its stopped VM: %v", err)
				case <-time.After(500 * time.Millisecond):
					return nil
				}
			}),
		}
	}, func(ctx context.Context, c *trial599, host *capture599Host, e *kvmEngine, seen kvmStatedSeen) error {
		calls.Store(&c.calls)
		if len(statements) != 1 || len(firsts) != 1 || !sameAdmission(firsts[0], seen.Admission) {
			return fmt.Errorf("OnCreated ran %d times before the boot, with the admission the worker holds: %t", len(firsts), len(firsts) == 1 && sameAdmission(firsts[0], seen.Admission))
		}
		sent, err := placementv1.OpenStatement(statements[0], firstOfA.Public().(ed25519.PublicKey))
		if err != nil || !sameStatement(sent, c.planned) {
			return fmt.Errorf("OnCreated was not handed the controller's signed statement of the planned create: %v", err)
		}
		if got := captures.Load(); got != 0 {
			return fmt.Errorf("the capture ran %d times while the session was resident", got)
		}
		if err = c.stop(ctx, e, seen); err != nil {
			return err
		}
		select {
		case <-paused:
		case <-time.After(30 * time.Second):
			return errors.New("the pause asked during the visit was not answered 30s after the stop")
		}
		state, err := e.host.State(ctx, seen.Team.String()+"-"+seen.Run)
		if err != nil || state.Boots != 1 || state.WakeCount != seen.Wake {
			return fmt.Errorf("the VM after the pause that waited: %d boots, wake count %d, %v", state.Boots, state.WakeCount, err)
		}
		captured, failure := host.outcome()
		if captured == nil || failure != nil || captures.Load() != 1 {
			return fmt.Errorf("the capture ran %d times: %v", captures.Load(), failure)
		}
		return nil
	})
}

// A capture that fails is no stop that counts: the controller's stop is
// answered with an error, the trial refuses to go on, and neither the stop
// asked again, which the machine answers from its record, nor another stop
// visits the stopped VM a second time.
func TestKVMCapture599AFailedCaptureFailsTheStop(t *testing.T) {
	var captures atomic.Int32
	kvmCapture599(t, func(host func() *capture599Host, e func() *kvmEngine) Hooks599 {
		return Hooks599{
			OnCreated: func(context.Context, string, workercheck.Admission) error { return nil },
			Capture: stubCapture599(host, e, &captures, func(context.Context, workercheck.VMRecord) error {
				return errors.New("the test's capture refuses")
			}),
		}
	}, func(ctx context.Context, c *trial599, host *capture599Host, _ *kvmEngine, seen kvmStatedSeen) error {
		stop := func(id string, seq int64) (*hostpb.CallReply, error) {
			return c.calls.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: seen.Run, Generation: seen.Generation, Seq: seq, Op: "stop"})
		}
		if err := host.residentAt(seen.Run, seen.Generation, seen.Wake); err != nil {
			return err
		}
		if reply, err := stop("op-stop", 4); status.Code(err) != codes.Aborted {
			return fmt.Errorf("the stop whose capture failed: %v, %v", reply, err)
		}
		if got := captures.Load(); got != 1 {
			return fmt.Errorf("the capture ran %d times in the stop it failed", got)
		}
		if captured, failure := host.outcome(); captured != nil || failure == nil {
			return fmt.Errorf("the worker counts a capture that failed: %+v, %v", captured, failure)
		}
		// The trial's own stop asks op-stop again and must not pass on the
		// machine's recorded answer.
		if err := c.stop(ctx, nil, seen); err == nil {
			return errors.New("the trial went on after a capture that failed")
		}
		if reply, err := stop("op-stop-2", 5); err == nil && reply.GetStatus() == hostcall.StatusDone {
			return fmt.Errorf("another stop was answered done after a capture that failed: %v", reply)
		}
		if captured, _ := host.outcome(); captured != nil || captures.Load() != 1 {
			return fmt.Errorf("the capture ran %d times, and the worker counts one: %t", captures.Load(), captured != nil)
		}
		return nil
	})
}

// A stopped VM is handed over only at the wake count the worker's engine
// held when its guest first answered: with another one taken, the stop is
// answered with an error and the trial's hooks are never asked for a
// capture, so nothing is handed over and nothing runs.
func TestKVMCapture599AnotherWakeCountPreventsTheCapture(t *testing.T) {
	var captures, asked atomic.Int32
	kvmCapture599(t, func(host func() *capture599Host, e func() *kvmEngine) Hooks599 {
		stub := stubCapture599(host, e, &captures, nil)
		return Hooks599{
			OnCreated: func(context.Context, string, workercheck.Admission) error { return nil },
			Capture: func(p *trialdisks.Provider) Capture599 {
				asked.Add(1)
				return stub(p)
			},
		}
	}, func(ctx context.Context, c *trial599, host *capture599Host, _ *kvmEngine, seen kvmStatedSeen) error {
		if err := host.residentAt(seen.Run, seen.Generation, seen.Wake+1); err != nil {
			return err
		}
		reply, err := c.calls.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: seen.Run, Generation: seen.Generation, Seq: 4, Op: "stop"})
		if status.Code(err) != codes.Aborted {
			return fmt.Errorf("the stop of a VM at another wake count than was taken: %v, %v", reply, err)
		}
		// The trial's own stop gives the wake count the guest answered
		// at, which does not replace the one taken.
		if err = c.stop(ctx, nil, seen); err == nil {
			return errors.New("the trial went on at another wake count than was taken")
		}
		if captured, failure := host.outcome(); captured != nil || failure == nil || asked.Load() != 0 || captures.Load() != 0 {
			return fmt.Errorf("the hooks were asked for a capture %d times and it ran %d times: %v", asked.Load(), captures.Load(), failure)
		}
		return nil
	})
}
