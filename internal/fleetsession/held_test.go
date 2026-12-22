package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// heldEngine is the house's engine with vm.Host's read of whether a VM
// runs: stopped unless up names its key, and not read where unread does.
type heldEngine struct {
	*engine
	up     map[string]bool
	unread map[string]error
	// during, when set, runs once, inside the next read.
	during func()
}

func (e *heldEngine) Running(_ context.Context, key string) (bool, error) {
	if during := e.during; during != nil {
		e.during = nil
		during()
	}
	return e.up[key], e.unread[key]
}

// The held records name team A's run-1 as the order that retires it does,
// say of each flag only what the machine read, follow a link and a rise
// of the team's epoch, and are refused whole when the checks changed
// while they were read. Reading them calls nothing on a VM.
func TestHeldRecordsSayWhatTheMachineHoldsAndOnlyWhatItRead(t *testing.T) {
	r := newRetiring(t)
	fenced(t, r.s, workercheck.DefaultFenceTimes)
	fence := r.s.fenced()
	e := &heldEngine{engine: r.engine, up: map[string]bool{}, unread: map[string]error{}}
	teams := hostvm.NewTeams(e, r.egress, r.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, r.dir, r.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	id, key := wakepool.ID{Team: teamA, Session: releaseRun}, teamA+"-"+releaseRun
	b := newAccountBench(t, 2, 0)
	b.shares[teamA] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	b.has(VM{ID: id, Generation: 2, State: VMStopped})
	accounts := b.open()
	_, called := r.engine.reached()

	if _, err := r.s.HeldRecords(t.Context(), nil, accounts); err == nil {
		t.Fatal("the held records were read with no VMs' service")
	}
	if _, err := r.s.HeldRecords(t.Context(), teams, nil); err == nil {
		t.Fatal("the held records were read with no accounts")
	}

	want := fleetlink.HeldRecord{
		TeamID: teamA, Session: releaseRun, Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 3,
		PriorController: encodeKey(firstOfA.Public().(ed25519.PublicKey)), Epoch: 4, WithdrawalSeq: 3,
		CurrentController: encodeKey(r.current.Public().(ed25519.PublicKey)),
		LinkedKnown:       true, RunningKnown: true, CapacityCounted: true, CapacityCountedKnown: true,
	}
	is := func(what string) {
		t.Helper()
		records, err := r.s.HeldRecords(t.Context(), teams, accounts)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		at := slices.IndexFunc(records, func(h fleetlink.HeldRecord) bool { return h.TeamID == teamA && h.Session == releaseRun })
		if at < 0 {
			t.Fatalf("%s: team A's run-1 is not among the held records %+v", what, records)
		}
		got := records[at]
		if got.HeldSince == nil || !got.HeldSince.Equal(r.now.Truncate(time.Second)) {
			t.Fatalf("%s: held since %v, want when the team's epoch rose, %v", what, got.HeldSince, r.now)
		}
		got.HeldSince = nil
		if got != want {
			t.Fatalf("%s: the held record is\n%+v\nwant\n%+v", what, got, want)
		}
	}
	is("with no team at the fence")

	if err := fence.Recover(t.Context(), []teamkey.Key{teamA}, r.now); err != nil {
		t.Fatal(err)
	}
	want.Frozen, want.FrozenKnown = true, true
	is("with the team held frozen")

	e.up[key] = true
	want.Running = true
	is("with the VM's unit up")
	delete(e.up, key)
	e.unread[key] = errors.New("the VM is stopping")
	want.Running, want.RunningKnown = false, false
	is("with the VM in the middle of a stop")
	delete(e.unread, key)
	r.machineGeneration(teamA, releaseRun, 3)
	is("with a VM of another generation on the machine")
	r.machineGeneration(teamA, releaseRun, 2)
	want.RunningKnown = true
	is("with the VM stopped again")

	b.has(VM{ID: id, Generation: 3, State: VMStopped})
	want.CapacityCounted = false
	is("with the accounts counting another generation")
	b.has()
	is("with the accounts counting nothing of the session")
	b.has(VM{ID: id, Generation: 2, State: VMAwake})
	want.CapacityCountedKnown = false
	is("with accounts that do not add up")
	b.has(VM{ID: id, Generation: 2, State: VMStopped})
	want.CapacityCounted, want.CapacityCountedKnown = true, true

	l, _, err := r.connect(r.s, teamA, 4, r.current)
	if err != nil {
		t.Fatal(err)
	}
	want.Linked = true
	is("with a link of the team open")
	r.s.CloseLink(l)
	want.Linked = false
	is("with that link closed")

	e.during = func() {
		if l, _, err = r.connect(r.s, teamA, 4, r.current); err != nil {
			t.Error(err)
		}
	}
	if records, readErr := r.s.HeldRecords(t.Context(), teams, accounts); !errors.Is(readErr, ErrHeldChanged) {
		t.Fatalf("a read across which a link opened = %+v, %v", records, readErr)
	}
	r.s.CloseLink(l)
	is("read again")

	// The team is assigned anew at a higher epoch: the record is still
	// held, and no withdrawal or controller of that epoch is known.
	if err = r.assign(r.s, teamA, 5, 4); err != nil {
		t.Fatal(err)
	}
	want.Epoch, want.WithdrawalSeq, want.CurrentController = 0, 0, ""
	is("once the team's epoch rose again")

	if _, now := r.engine.reached(); !slices.Equal(now, called) {
		t.Fatalf("reading the held records called %v on the machine's VMs, after %v", now, called)
	}
}

// stalledCensus opens accounts again over r's, with the census of the
// machine's own checks (CensusOf) and a list of VMs that, once stalled is
// set, answers only when its context ends: a monitor that took the call
// and stopped answering. reads counts the lists asked for.
func stalledCensus(t *testing.T, a *Accounts, records func() []workercheck.Resident, listed []vm.VM) (accounts *Accounts, stalled *atomic.Bool, reads *atomic.Int64) {
	t.Helper()
	stalled, reads = &atomic.Bool{}, &atomic.Int64{}
	over := make(chan struct{})
	t.Cleanup(func() { close(over) })
	parts := a.parts
	parts.Census = CensusOf(records, func(ctx context.Context) ([]vm.VM, error) {
		reads.Add(1)
		if !stalled.Load() {
			return listed, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-over:
			return nil, errors.New("the list of VMs never answered")
		}
	}, nil)
	accounts, err := OpenAccounts(parts)
	if err != nil {
		t.Fatal(err)
	}
	return accounts, stalled, reads
}

// heldWithin reads the held records and fails the test when the read is
// not back long after ctx ended.
func heldWithin(ctx context.Context, t *testing.T, s *Sessions, teams *hostvm.Teams, accounts *Accounts) ([]fleetlink.HeldRecord, error) {
	t.Helper()
	type read struct {
		records []fleetlink.HeldRecord
		err     error
	}
	done := make(chan read, 1)
	go func() {
		records, err := s.HeldRecords(ctx, teams, accounts)
		done <- read{records, err}
	}()
	select {
	case got := <-done:
		return got.records, got.err
	case <-time.After(30 * time.Second):
		t.Fatal("the held records were still being read 30s on, past the end of their context")
		return nil, nil
	}
}

// A machine that holds no displaced record answers at once: it lists no
// VM and does not wait for the accounts, whose turn a start may hold
// behind a VM that stopped answering.
func TestHeldRecordsOfNothingHeldReadNoVMAndNoAccount(t *testing.T) {
	r := newReleasing(t)
	if held := r.s.worker.Held(); len(held) != 0 {
		t.Fatalf("the house holds %+v before any team's epoch rose", held)
	}
	b := newAccountBench(t, 2, 0)
	accounts, stalled, reads := stalledCensus(t, b.open(), func() []workercheck.Resident { return nil }, nil)
	stalled.Store(true)
	before := reads.Load()
	accounts.mu.Lock()
	defer accounts.mu.Unlock()

	records, err := heldWithin(t.Context(), t, r.s, r.teams, accounts)
	if err != nil || len(records) != 0 {
		t.Fatalf("the held records of a machine that holds none = %+v, %v", records, err)
	}
	if now := reads.Load(); now != before {
		t.Fatalf("an empty capture listed the machine's VMs %d times", now-before)
	}
}

// A capture ends with its context: behind a list of VMs that stopped
// answering, and behind a start that holds the accounts' turn. Neither
// keeps the turn afterwards, and the next capture reads the records.
func TestHeldRecordsEndWithTheirContextBehindAStalledVMRead(t *testing.T) {
	r := newRetiring(t)
	e := &heldEngine{engine: r.engine, up: map[string]bool{}, unread: map[string]error{}}
	teams := hostvm.NewTeams(e, r.egress, r.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, r.dir, r.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	accounts, stalled, reads := stalledCensus(t, r.a, func() []workercheck.Resident { return r.s.worker.Residents() },
		[]vm.VM{{Key: teamA + "-" + releaseRun}, {Key: teamB + "-" + releaseRun}})
	if len(r.s.worker.Held()) == 0 {
		t.Fatal("the house holds no displaced record")
	}
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	free := func(what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !accounts.mu.TryLock() {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the accounts' turn is still held", what)
			}
			time.Sleep(time.Millisecond)
		}
		accounts.mu.Unlock()
	}

	stalled.Store(true)
	before := reads.Load()
	if records, err := heldWithin(short(), t, r.s, teams, accounts); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a capture behind a list of VMs that never answers = %+v, %v", records, err)
	}
	if now := reads.Load(); now != before+1 {
		t.Fatalf("the capture listed the machine's VMs %d times, want once", now-before)
	}
	free("after a capture behind a stalled list")

	stalled.Store(false)
	accounts.mu.Lock()
	before = reads.Load()
	records, err := heldWithin(short(), t, r.s, teams, accounts)
	accounts.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a capture behind a start that holds the accounts' turn = %+v, %v", records, err)
	}
	if now := reads.Load(); now != before {
		t.Fatalf("a capture that never had the turn listed the machine's VMs %d times", now-before)
	}
	free("after a capture that gave up its wait")

	if records, err = heldWithin(t.Context(), t, r.s, teams, accounts); err != nil || len(records) == 0 {
		t.Fatalf("the capture after both = %+v, %v", records, err)
	}
}
