package fleetsession

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// removing is how the house's engine releases a VM: it holds what the
// engine would read of each VM under its lock.
type removing struct {
	h *house

	mu    sync.Mutex
	vms   map[string]vm.Held
	disks map[string]string
	// remains is the mark of each VM a removal that began left part of.
	remains map[string]string
	calls   []string
	// before runs with the VM's lock held, before decide.
	before func()
	// stop fails a removal once decide allowed it and before the VM is
	// marked: the VM is left whole. cut fails it once the VM is marked,
	// which leaves the VM as a removal's remains. unended fails it once
	// the VM is gone and before the machine forgot the rest of it.
	// finishErr fails FinishRelease. leaves has a removal answer that it
	// removed a VM it left whole.
	stop, cut, unended, finishErr error
	leaves                        bool
	// removed is told each VM as it is removed.
	removed func(key string)
}

func (e *engine) Release(_ context.Context, key string, decide func(vm.Held) (string, error), marked, gone func() error) error {
	if e.removing == nil {
		return errors.New("this engine releases no VM")
	}
	return e.removing.release(key, decide, marked, gone)
}

func (e *engine) FinishRelease(_ context.Context, key, mark string, marked, gone func() error) error {
	if e.removing == nil {
		return errors.New("this engine releases no VM")
	}
	return e.removing.finish(key, mark, marked, gone)
}

func (e *engine) ExportStopped(_ context.Context, key string, visit func(vm.Exported) error) error {
	if e.removing == nil {
		return errors.New("this engine exports no VM")
	}
	return e.removing.export(key, visit)
}

func (e *engine) ExportFinished(_ context.Context, key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error {
	if e.removing == nil {
		return errors.New("this engine exports no VM")
	}
	return e.removing.finished(key, wake, allow, visit)
}

func (e *engine) CloneState(context.Context, string, bool) (vm.Exported, error) {
	return vm.Exported{}, errors.New("this engine clones no state disk")
}

// finished is export for a whole VM at exactly wake, once allow let it:
// the engine's VMs are down already, so nothing is powered off.
func (m *removing) finished(key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error {
	m.mu.Lock()
	h, ok := m.vms[key]
	_, remains := m.remains[key]
	m.mu.Unlock()
	switch {
	case remains || !ok:
		return fmt.Errorf("no whole VM %s", key)
	case wake == 0 || h.Wake != wake:
		return fmt.Errorf("VM %s is not at wake %d", key, wake)
	}
	if err := allow(h); err != nil {
		return err
	}
	return m.export(key, visit)
}

// export shows visit a whole VM that no removal has begun on.
func (m *removing) export(key string, visit func(vm.Exported) error) (err error) {
	m.mu.Lock()
	m.calls = append(m.calls, "export "+key)
	h, ok := m.vms[key]
	_, remains := m.remains[key]
	path := m.disks[key]
	m.mu.Unlock()
	if remains || !ok {
		return fmt.Errorf("no whole VM %s", key)
	}
	if path != "" {
		if h.State, err = os.Open(path); err != nil {
			return err
		}
		defer func() { _ = h.State.Close() }()
	}
	return visit(vm.Exported{Held: h, Clean: true})
}

func (m *removing) release(key string, decide func(vm.Held) (string, error), marked, gone func() error) (err error) {
	m.mu.Lock()
	m.calls = append(m.calls, "release "+key)
	h, ok := m.vms[key]
	_, remains := m.remains[key]
	before, stop, cut, unended, leaves := m.before, m.stop, m.cut, m.unended, m.leaves
	m.mu.Unlock()
	switch {
	case remains:
		return fmt.Errorf("%w: %s is part removed", vm.ErrReleaseBegun, key)
	case !ok:
		return fmt.Errorf("no VM %s", key)
	}
	if path := m.disks[key]; path != "" {
		if h.State, err = os.Open(path); err != nil {
			return err
		}
		defer func() { _ = h.State.Close() }()
	}
	if before != nil {
		before()
	}
	mark, err := decide(h)
	if err != nil {
		return fmt.Errorf("the release of %s was not allowed: %w", key, err)
	}
	if stop != nil {
		return stop
	}
	if leaves {
		return nil
	}
	m.mu.Lock()
	m.remains[key] = mark
	m.mu.Unlock()
	if err = marked(); err == nil && cut != nil {
		err = cut
	}
	if err == nil && unended != nil {
		gone = func() error { return unended }
	}
	if err == nil {
		err = m.remove(key, gone)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, err)
	}
	return nil
}

func (m *removing) finish(key, mark string, marked, gone func() error) error {
	m.mu.Lock()
	m.calls = append(m.calls, "finish "+key)
	_, ok := m.vms[key]
	began, finishErr := m.remains[key], m.finishErr
	m.mu.Unlock()
	switch {
	case finishErr != nil:
		return finishErr
	case !ok:
		return gone()
	case began != mark:
		return fmt.Errorf("%s is not marked %s", key, mark)
	}
	if err := marked(); err != nil {
		return err
	}
	return m.remove(key, gone)
}

// remove takes key's VM off the machine, and then has the machine forget
// the rest of it.
func (m *removing) remove(key string, gone func() error) error {
	m.mu.Lock()
	delete(m.vms, key)
	delete(m.remains, key)
	removed := m.removed
	m.mu.Unlock()
	m.h.engine.mu.Lock()
	m.h.engine.vms = slices.DeleteFunc(m.h.engine.vms, func(v vm.VM) bool { return v.Key == key })
	m.h.engine.mu.Unlock()
	if removed != nil {
		removed(key)
	}
	return gone()
}

func (m *removing) called() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// releasing is a house whose session run-1 of team A, of the controller
// that holds firstOfA, is a stopped VM its controller stored: created
// under a serve order, booted, with a state disk and its own checkout.
// Team B's run-1 is the same in every name but the team.
type releasing struct {
	*house
	kept    *workerrelease.Removals
	machine *removing
	ctx     context.Context
	link    *workercheck.Link
	op      workerrelease.Operation
}

const releaseRun = "run-1"

var releaseState = bytes.Repeat([]byte("the state disk of run-1\n"), 4096)

func admitted(now time.Time) workercheck.Admission {
	return workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: "order-ref", Epoch: 3, Seq: 1, CreateID: "create0000000001", CreatedAt: signed.At(now),
	}
}

func newReleasing(t *testing.T) *releasing {
	t.Helper()
	r := &releasing{house: newHouse(t)}
	r.restart(func(record *workercheck.VMRecord) {
		if record.Session == releaseRun {
			record.Kind, record.Grant, record.Admission = string(vmkind.Session), "create0000000001", admitted(r.now)
		}
	})
	state := filepath.Join(r.dir, "state.img")
	if err := os.WriteFile(state, releaseState, 0o600); err != nil {
		t.Fatal(err)
	}
	r.machine = &removing{h: r.house, vms: map[string]vm.Held{}, disks: map[string]string{}, remains: map[string]string{}}
	r.engine.removing = r.machine
	for _, team := range []string{teamA, teamB} {
		key := team + "-" + releaseRun
		r.machine.vms[key] = vm.Held{Instance: "vm-of-" + team, Booted: true, Stopped: true, Wake: 4, Checkouts: []string{releaseRun}}
		r.machine.disks[key] = state
	}
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)
	r.op = r.operation("operation-1", r.link, firstOfA)
	return r
}

// bind opens the release records and gives them to the service, as a
// start of the machine's agent does.
func (r *releasing) bind() {
	r.t.Helper()
	kept, err := workerrelease.OpenRemovals(filepath.Join(r.dir, "releases"))
	if err != nil {
		r.t.Fatal(err)
	}
	r.kept = kept
	r.service.BindRemovals(kept)
}

// operation is what the controller that holds host sends on l once it
// stored the VM of releaseRun as the machine holds it.
func (r *releasing) operation(id string, l *workercheck.Link, host ed25519.PrivateKey) workerrelease.Operation {
	r.t.Helper()
	const generation = 2
	run := domain.RunID(releaseRun)
	disk := artifact.Digest(sha256.Sum256(releaseState))
	inventory := workerrelease.Inventory{Worker: testWorker, Booted: true, Stopped: true, Wake: 4, Disk: disk, Checkouts: []domain.RunID{run}}
	bound, err := workerrelease.InventoryDigest(inventory)
	if err != nil {
		r.t.Fatal(err)
	}
	at := r.now.Add(time.Minute)
	return workerrelease.Operation{
		ID: id, Epoch: l.Epoch, Wake: 4, InventoryDigest: bound,
		Request: workerrelease.Request{
			Worker: testWorker, Team: l.Team.String(), Controller: encodeKey(host.Public().(ed25519.PublicKey)), CreateID: "create0000000001",
			Run: run, Generation: generation, Admission: admitted(r.now),
			Receipts: []artifact.Receipt{
				{Run: run, Generation: generation, Wake: 4, Kind: "state", Manifest: artifact.Digest{1}, Size: int64(len(releaseState)), At: at, Clean: true, Disk: disk},
				{Run: run, Generation: generation, Wake: 4, Checkout: run, Kind: "park", Manifest: artifact.Digest{2}, Size: 50, At: at},
			},
		},
	}
}

func confirmationOf(t *testing.T, op workerrelease.Operation) workerrelease.Confirmation {
	t.Helper()
	digest, err := workerrelease.OperationDigest(op)
	if err != nil {
		t.Fatal(err)
	}
	return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}
}

// checks is the worker's checks as their file holds them now.
func (r *releasing) checks() workercheck.State {
	r.t.Helper()
	state, err := workercheck.FileStore{Path: filepath.Join(r.dir, "host", "checks.json")}.Load()
	if err != nil {
		r.t.Fatal(err)
	}
	return state
}

// records is whether the checks' file holds a record of releaseRun for
// team at generation.
func (r *releasing) records(team string, generation int64) bool {
	return slices.ContainsFunc(r.checks().VMs, func(v workercheck.VMRecord) bool {
		return v.Team == team && v.Session == releaseRun && v.Generation == generation
	})
}

func (r *releasing) holds(team string) bool {
	_, err := r.engine.State(context.Background(), team+"-"+releaseRun)
	return err == nil
}

// untouched fails the test unless nothing of the release was carried out:
// both teams' VMs and records stand, and no decision is kept.
func (r *releasing) untouched(what string) {
	r.t.Helper()
	for _, team := range []string{teamA, teamB} {
		if !r.holds(team) || !r.records(team, 2) {
			r.t.Errorf("%s: team %s's VM or its record is gone", what, team)
		}
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, "releases"))
	if err != nil || len(entries) != 0 {
		r.t.Errorf("%s: the release records hold %d files (%v)", what, len(entries), err)
	}
	for _, call := range r.machine.called() {
		if strings.HasPrefix(call, "finish ") {
			r.t.Errorf("%s: the machine was asked to %s", what, call)
		}
	}
}

func TestAReleaseRemovesTheStoredVMAndThenRetiresItsGeneration(t *testing.T) {
	r := newReleasing(t)
	r.machine.removed = func(key string) {
		if instance, decided, err := r.kept.Decided(r.op); instance != "vm-of-"+teamA || !decided || err != nil {
			t.Errorf("%s was removed with the decision %q, %v, %v", key, instance, decided, err)
		}
		if _, removed, err := r.kept.Confirmed(r.op); removed || err != nil {
			t.Errorf("%s's removal was kept before it was removed: %v, %v", key, removed, err)
		}
		if !r.records(teamA, 2) {
			t.Errorf("the checks retired %s's generation before it was removed", key)
		}
	}
	got, err := r.service.Release(r.ctx, r.op)
	if want := confirmationOf(t, r.op); err != nil || got != want {
		t.Fatalf("Release: %+v, %v; want %+v", got, err, want)
	}
	if r.holds(teamA) || r.records(teamA, 2) {
		t.Error("team A's VM or its record is still here")
	}
	if !r.holds(teamB) || !r.records(teamB, 2) {
		t.Error("team B's VM of the same session and generation, or its record, is gone")
	}
	if _, removed, err := r.kept.Confirmed(r.op); !removed || err != nil {
		t.Errorf("the removal is not kept: %v, %v", removed, err)
	}
	state := r.checks()
	if floor := state.Generations[teamA+"/"+releaseRun]; floor < 2 {
		t.Errorf("the session's generations start again at %d", floor)
	}
	if a, err := r.s.worker.Admitted(r.link, releaseRun, 2); err != nil || a.CreateID != "create0000000001" {
		t.Errorf("the ended generation's admission: %+v, %v", a, err)
	}
	if calls := r.machine.called(); !slices.Equal(calls, []string{"release " + teamA + "-" + releaseRun}) {
		t.Errorf("the machine was asked %v", calls)
	}
}

func TestNoReleaseIsTakenUntilItsRecordsAreBound(t *testing.T) {
	r := newReleasing(t)
	r.service.BindRemovals(nil)
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("Release: %+v", got)
	}
	r.service.BindRemovals(r.kept)
	r.engine.removing = nil
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("Release on an engine that releases no VM: %+v", got)
	}
	r.engine.removing = r.machine
	if got, err := r.service.Release(context.Background(), r.op); err == nil {
		t.Fatalf("Release on no link: %+v", got)
	}
	if calls := r.machine.called(); len(calls) != 0 {
		t.Errorf("the machine was asked %v", calls)
	}
	r.untouched("unbound")
}

func TestAReleaseIsRefusedUnlessItIsOfTheLinkAndTheVMThisMachineHolds(t *testing.T) {
	key := teamA + "-" + releaseRun
	vmIs := func(change func(*vm.Held)) func(*releasing) {
		return func(r *releasing) {
			h := r.machine.vms[key]
			change(&h)
			r.machine.vms[key] = h
		}
	}
	cases := map[string]func(*releasing){
		"never booted":  vmIs(func(h *vm.Held) { h.Booted = false }),
		"not stopped":   vmIs(func(h *vm.Held) { h.Stopped = false }),
		"no wake":       vmIs(func(h *vm.Held) { h.Wake = 0 }),
		"a later wake":  vmIs(func(h *vm.Held) { h.Wake = 5 }),
		"no checkout":   vmIs(func(h *vm.Held) { h.Checkouts = nil }),
		"two checkouts": vmIs(func(h *vm.Held) { h.Checkouts = []string{releaseRun, "run-7"} }),
		"no instance":   vmIs(func(h *vm.Held) { h.Instance = "" }),
		"no state disk": func(r *releasing) { delete(r.machine.disks, key) },
		"another state disk": func(r *releasing) {
			other := filepath.Join(r.dir, "other.img")
			if err := os.WriteFile(other, []byte("written since"), 0o600); err != nil {
				r.t.Fatal(err)
			}
			r.machine.disks[key] = other
		},
		"no VM":               func(r *releasing) { delete(r.machine.vms, key) },
		"another epoch":       func(r *releasing) { r.op.Epoch++ },
		"another worker":      func(r *releasing) { r.op.Request.Worker = "worker-9" },
		"another team":        func(r *releasing) { r.op.Request.Team = teamB },
		"another controller":  func(r *releasing) { r.op.Request.Controller = encodeKey(secondOfA.Public().(ed25519.PublicKey)) },
		"another session":     func(r *releasing) { r.op.Request.Run = "run-4" },
		"another generation":  func(r *releasing) { r.op.Request.Generation = 3 },
		"another create":      func(r *releasing) { r.op.Request.CreateID = "create0000000002" },
		"another admission":   func(r *releasing) { r.op.Request.Admission.Seq = 2 },
		"an admission's time": func(r *releasing) { r.op.Request.Admission.CreatedAt = signed.At(r.now.Add(time.Second)) },
		"no receipt":          func(r *releasing) { r.op.Request.Receipts = nil },
		"no state receipt":    func(r *releasing) { r.op.Request.Receipts = r.op.Request.Receipts[1:] },
		"no checkout receipt": func(r *releasing) { r.op.Request.Receipts = r.op.Request.Receipts[:1] },
		"a receipt of another wake": func(r *releasing) {
			r.op.Request.Receipts[1].Wake = 3
		},
		"no id": func(r *releasing) { r.op.ID = "" },
		"the other team's link": func(r *releasing) {
			r.ctx, r.link = r.on(teamB, onlyOfB)
		},
		"the team's other controller's link": func(r *releasing) {
			r.ctx, r.link = r.on(teamA, secondOfA)
		},
		"the other team's own operation on team A's link": func(r *releasing) {
			_, l := r.on(teamB, onlyOfB)
			r.op = r.operation("operation-1", l, onlyOfB)
		},
		"a closed link": func(r *releasing) { r.s.CloseLink(r.link) },
		"a record that changes as the VM is read": func(r *releasing) {
			r.machine.before = func() {
				if err := r.s.worker.Destroy(r.link, releaseRun, 2); err != nil {
					r.t.Error(err)
				}
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r := newReleasing(t)
			change(r)
			got, err := r.service.Release(r.ctx, r.op)
			if err == nil || got != (workerrelease.Confirmation{}) {
				t.Fatalf("Release: %+v, %v", got, err)
			}
			if name == "a record that changes as the VM is read" {
				if !r.holds(teamA) {
					t.Error("the VM was removed under a record that changed")
				}
				return
			}
			r.untouched(name)
		})
	}
}

func TestAReleaseCutShortIsCarriedOnOnlyByItsOwnOperation(t *testing.T) {
	r := newReleasing(t)
	key := teamA + "-" + releaseRun
	r.machine.cut, r.machine.finishErr = errors.New("the machine stopped"), errors.New("the machine is stopped")
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release cut short answered %+v", got)
	}
	if !r.records(teamA, 2) {
		t.Fatal("the checks retired a generation whose removal was cut short")
	}
	if _, removed, err := r.kept.Confirmed(r.op); removed || err != nil {
		t.Fatalf("a removal cut short is kept: %v, %v", removed, err)
	}

	// The agent starts again over what the cut left.
	r.machine.cut, r.machine.finishErr = nil, nil
	r.restart(func(*workercheck.VMRecord) {})
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)

	asked := len(r.machine.called())
	other := r.operation("operation-2", r.link, firstOfA)
	if got, err := r.service.Release(r.ctx, other); err == nil {
		t.Fatalf("another operation carried the removal on: %+v", got)
	}
	changed := r.op
	changed.Request.Receipts = slices.Clone(changed.Request.Receipts)
	changed.Request.Receipts[1].Size++
	if got, err := r.service.Release(r.ctx, changed); err == nil {
		t.Fatalf("a changed operation carried the removal on: %+v", got)
	}
	if !r.holds(teamA) || !r.records(teamA, 2) {
		t.Fatal("the VM's remains or its record went under another operation")
	}
	// Nor does the operation itself, while the checks' record is not of
	// the create it names.
	edit := func(grant string) {
		r.restart(func(record *workercheck.VMRecord) {
			if record.Team == teamA && record.Session == releaseRun {
				record.Grant = grant
			}
		})
		r.bind()
		r.ctx, r.link = r.on(teamA, firstOfA)
	}
	edit("create0000000002")
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("the removal was carried on under another create's record: %+v", got)
	}
	if !r.holds(teamA) || !r.records(teamA, 2) {
		t.Fatal("the VM's remains or its record went under another create's record")
	}
	for _, call := range r.machine.called()[asked:] {
		if strings.HasPrefix(call, "finish ") {
			t.Fatalf("the machine was asked to %s", call)
		}
	}
	edit("create0000000001")

	got, err := r.service.Release(r.ctx, r.op)
	if want := confirmationOf(t, r.op); err != nil || got != want {
		t.Fatalf("the same operation again: %+v, %v", got, err)
	}
	if calls := r.machine.called(); calls[len(calls)-1] != "finish "+key {
		t.Fatalf("the machine was asked %v", calls)
	}
	if r.holds(teamA) || r.records(teamA, 2) || !r.holds(teamB) || !r.records(teamB, 2) {
		t.Error("the removal carried on did not remove team A's VM alone")
	}
}

func TestAReleaseStoppedBeforeItsVMIsMarkedChecksThatVMAgainInFull(t *testing.T) {
	key := teamA + "-" + releaseRun
	cases := map[string]struct {
		change  func(*releasing)
		removes bool
	}{
		"the VM as it was": {func(*releasing) {}, true},
		"a later wake": {func(r *releasing) {
			h := r.machine.vms[key]
			h.Wake = 5
			r.machine.vms[key] = h
		}, false},
		"a state disk written since": {func(r *releasing) {
			other := filepath.Join(r.dir, "other.img")
			if err := os.WriteFile(other, []byte("written since"), 0o600); err != nil {
				r.t.Fatal(err)
			}
			r.machine.disks[key] = other
		}, false},
		"another VM under the same names, with the same readings": {func(r *releasing) {
			h := r.machine.vms[key]
			h.Instance = "another-vm"
			r.machine.vms[key] = h
		}, false},
		"remains another removal marked": {func(r *releasing) {
			r.machine.remains[key] = "another removal's mark"
		}, false},
		"a VM that is running again": {func(r *releasing) {
			h := r.machine.vms[key]
			h.Stopped = false
			r.machine.vms[key] = h
		}, false},
		"no VM, and nothing that says this removal took it": {func(r *releasing) {
			delete(r.machine.vms, key)
		}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newReleasing(t)
			r.machine.stop = errors.New("the machine stopped")
			if got, err := r.service.Release(r.ctx, r.op); err == nil {
				t.Fatalf("a release that stopped answered %+v", got)
			}
			if instance, decided, err := r.kept.Decided(r.op); instance != "vm-of-"+teamA || !decided || err != nil {
				t.Fatalf("the decision: %q, %v, %v", instance, decided, err)
			}
			if !r.holds(teamA) || !r.records(teamA, 2) {
				t.Fatal("the VM or its record went with a release that stopped")
			}

			r.machine.stop = nil
			c.change(r)
			r.restart(func(*workercheck.VMRecord) {})
			r.bind()
			r.ctx, r.link = r.on(teamA, firstOfA)
			asked := len(r.machine.called())
			got, err := r.service.Release(r.ctx, r.op)
			if !c.removes {
				if err == nil {
					t.Fatalf("Release: %+v", got)
				}
				if !r.holds(teamA) || !r.records(teamA, 2) {
					t.Error("the VM or its record went under a decision made for another")
				}
				if _, removed, confirmErr := r.kept.Confirmed(r.op); removed || confirmErr != nil {
					t.Errorf("a removal is kept: %v, %v", removed, confirmErr)
				}
				return
			}
			if want := confirmationOf(t, r.op); err != nil || got != want {
				t.Fatalf("Release: %+v, %v", got, err)
			}
			if r.holds(teamA) || r.records(teamA, 2) || !r.holds(teamB) || !r.records(teamB, 2) {
				t.Error("the release did not remove team A's VM alone")
			}
			if calls := r.machine.called()[asked:]; !slices.Equal(calls, []string{"release " + key}) {
				t.Errorf("the machine was asked %v for a VM it never marked", calls)
			}
		})
	}
}

func TestARemovalTheMachineCarriedOutIsKeptAfterAStop(t *testing.T) {
	r := newReleasing(t)
	// The machine removed the VM and stopped before the removal was kept:
	// it can no longer be asked what it holds.
	key := teamA + "-" + releaseRun
	r.machine.removed = func(string) {
		r.engine.mu.Lock()
		r.engine.unreadable = map[string]error{key: errors.New("the machine stopped")}
		r.engine.mu.Unlock()
	}
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release that stopped answered %+v", got)
	}
	if r.holds(teamA) || !r.records(teamA, 2) {
		t.Fatal("the stop did not leave the VM gone and its generation counted")
	}
	if _, removed, err := r.kept.Confirmed(r.op); removed || err != nil {
		t.Fatalf("the removal was kept before the stop: %v, %v", removed, err)
	}

	r.engine.mu.Lock()
	r.engine.unreadable = nil
	r.engine.mu.Unlock()
	r.restart(func(*workercheck.VMRecord) {})
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)
	other := r.operation("operation-2", r.link, firstOfA)
	if got, err := r.service.Release(r.ctx, other); err == nil {
		t.Fatalf("another operation was answered for the removal: %+v", got)
	}
	if !r.records(teamA, 2) {
		t.Fatal("the checks retired the generation for another operation")
	}
	got, err := r.service.Release(r.ctx, r.op)
	if want := confirmationOf(t, r.op); err != nil || got != want {
		t.Fatalf("the same operation again: %+v, %v", got, err)
	}
	if r.records(teamA, 2) || !r.holds(teamB) || !r.records(teamB, 2) {
		t.Error("the checks did not retire team A's generation alone")
	}
}

func TestRemainsAreLeftOnceTheirDecisionIsLost(t *testing.T) {
	r := newReleasing(t)
	r.machine.cut, r.machine.finishErr = errors.New("the machine stopped"), errors.New("the machine is stopped")
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release cut short answered %+v", got)
	}
	r.machine.cut, r.machine.finishErr = nil, nil
	// The machine still holds its own record of the removal. This
	// operation's decision is gone from the release records.
	releases := filepath.Join(r.dir, "releases")
	if err := os.RemoveAll(releases); err != nil {
		t.Fatal(err)
	}
	r.restart(func(*workercheck.VMRecord) {})
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)
	asked := len(r.machine.called())
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("Release: %+v", got)
	}
	if !r.holds(teamA) || !r.records(teamA, 2) {
		t.Error("the VM's remains or its record went with no decision kept")
	}
	for _, call := range r.machine.called()[asked:] {
		if strings.HasPrefix(call, "finish ") {
			t.Errorf("the machine was asked to %s", call)
		}
	}
}

func TestRemainsUnderNoDecisionAreLeft(t *testing.T) {
	r := newReleasing(t)
	r.machine.remains[teamA+"-"+releaseRun] = "another removal's mark"
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("Release: %+v", got)
	}
	r.untouched("remains")
}

func TestAnAnsweredReleaseIsAnsweredAgainAndRemovesNothing(t *testing.T) {
	r := newReleasing(t)
	want := confirmationOf(t, r.op)
	if got, err := r.service.Release(r.ctx, r.op); err != nil || got != want {
		t.Fatalf("Release: %+v, %v", got, err)
	}
	asked := r.machine.called()
	if got, err := r.service.Release(r.ctx, r.op); err != nil || got != want {
		t.Fatalf("the same operation again: %+v, %v", got, err)
	}

	r.restart(func(*workercheck.VMRecord) {})
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)
	if got, err := r.service.Release(r.ctx, r.op); err != nil || got != want {
		t.Fatalf("the same operation after a restart: %+v, %v", got, err)
	}
	changed := r.op
	changed.Wake++
	if got, err := r.service.Release(r.ctx, changed); err == nil {
		t.Fatalf("a changed operation was answered %+v", got)
	}
	// The answer is the controller's that asked: no other link reads it,
	// whether or not its team has a session of that name.
	for name, host := range map[string]struct {
		team string
		key  ed25519.PrivateKey
	}{"the other team": {teamB, onlyOfB}, "the team's other controller": {teamA, secondOfA}} {
		other, _ := r.on(host.team, host.key)
		if got, err := r.service.Release(other, r.op); err == nil {
			t.Errorf("%s was answered %+v", name, got)
		}
	}
	if calls := r.machine.called(); !slices.Equal(calls, asked) {
		t.Errorf("the machine was asked %v after its answer, and %v before", calls, asked)
	}
	if !r.holds(teamB) || !r.records(teamB, 2) {
		t.Error("team B's VM or its record is gone")
	}
}

func TestAKeptRemovalRetiresTheGenerationItsCutLeftCounted(t *testing.T) {
	r := newReleasing(t)
	// The agent stopped once the removal was kept and before the checks
	// retired the generation.
	if err := r.kept.Decide(r.op, "vm-of-"+teamA); err != nil {
		t.Fatal(err)
	}
	if err := r.machine.remove(teamA+"-"+releaseRun, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := r.kept.Removed(r.op); err != nil {
		t.Fatal(err)
	}
	got, err := r.service.Release(r.ctx, r.op)
	if want := confirmationOf(t, r.op); err != nil || got != want {
		t.Fatalf("Release: %+v, %v", got, err)
	}
	if r.records(teamA, 2) || !r.records(teamB, 2) {
		t.Error("the checks did not retire team A's generation alone")
	}
	if calls := r.machine.called(); len(calls) != 0 {
		t.Errorf("the machine was asked %v", calls)
	}
}

func TestALaterGenerationWaitsForARemovalThatHasNotEnded(t *testing.T) {
	r := newReleasing(t)
	// The VM's folder is gone and the machine stopped before it forgot the
	// rest of the generation.
	r.machine.unended, r.machine.finishErr = errors.New("the machine stopped"), errors.New("the machine is stopped")
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release that stopped answered %+v", got)
	}
	if r.holds(teamA) {
		t.Fatal("the VM's folder is still there")
	}
	// A create asks Made before the checks replace the session's record,
	// and makes nothing while it is not zero.
	made := func(want int64) {
		t.Helper()
		if got, err := r.teams.Made(r.ctx, releaseRun); err != nil || got != want {
			t.Fatalf("the machine has generation %d of the session, %v; want %d", got, err, want)
		}
	}
	made(2)
	r.machine.unended, r.machine.finishErr = nil, nil
	r.restart(func(*workercheck.VMRecord) {})
	r.bind()
	r.ctx, r.link = r.on(teamA, firstOfA)
	made(2)
	if !r.records(teamA, 2) {
		t.Fatal("the checks retired a generation whose removal has not ended")
	}
	got, err := r.service.Release(r.ctx, r.op)
	if want := confirmationOf(t, r.op); err != nil || got != want {
		t.Fatalf("the same operation again: %+v, %v", got, err)
	}
	made(0)
	if r.records(teamA, 2) {
		t.Error("the checks still count the generation")
	}
}

// stateOnly is a machine's disks for an export of a state disk alone.
type stateOnly struct{}

func (stateOnly) State() (name, target string) { return "var/lib/state", "/var/lib/state" }

func (stateOnly) FlattenCheckout(context.Context, teamkey.Key, string, int64, string, string) (gitengine.FlatDisk, error) {
	return gitengine.FlatDisk{}, errors.New("no checkout is flattened here")
}

type parkedDisk struct {
	stateOnly
	image string
}

func (d *parkedDisk) FlattenCheckout(_ context.Context, team teamkey.Key, run string, generation int64, create, dst string) (gitengine.FlatDisk, error) {
	if team != teamA || run != releaseRun || generation != 2 || create != "create0000000001" {
		return gitengine.FlatDisk{}, errors.New("another checkout")
	}
	if err := os.WriteFile(dst, []byte(d.image), 0o600); err != nil {
		return gitengine.FlatDisk{}, err
	}
	return gitengine.FlatDisk{Path: dst, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(d.image))), Size: int64(len(d.image))}, nil
}

func TestFrozenReleaseChecksTheParkedImage(t *testing.T) {
	r := newReleasing(t)
	disk := &parkedDisk{image: "saved"}
	exports, err := r.service.Exports(disk, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := ExportRequest{Run: releaseRun, Generation: 2, CreateID: r.op.Request.CreateID, Epoch: r.link.Epoch, Kind: ExportParked}
	err = exports.Export(r.ctx, req, func(e Export) error {
		r.op.Frozen = &workerrelease.Frozen{Instance: e.Instance, Checkout: e.CheckoutDigest}
		r.op.Request.Receipts[1].Size = e.CheckoutSize
		bound, bindErr := r.op.BindInventory(e.Inventory)
		r.op.InventoryDigest = bound
		return bindErr
	})
	if err != nil {
		t.Fatal(err)
	}
	keeps := func(why string) {
		t.Helper()
		if got, releaseErr := r.service.Release(r.ctx, r.op); !errors.Is(releaseErr, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
			t.Fatalf("%s = %+v, %v", why, got, releaseErr)
		}
		r.untouched(why)
	}
	keeps("before binding")
	exports.BindFrozenRelease()
	key := teamA + "-" + releaseRun
	original := r.machine.vms[key]
	other := original
	other.Instance = "other"
	r.machine.vms[key] = other
	keeps("another instance")
	r.machine.vms[key] = original
	r.op.Request.Receipts[1].Size++
	keeps("another image size")
	r.op.Request.Receipts[1].Size--
	// The state disk and wake are unchanged. The checkout differs by
	// one byte when the worker enters the removal lock.
	r.machine.before = func() { disk.image = "saves" }
	keeps("changed checkout")

	r.machine.before, disk.image = nil, "saved"
	r.machine.stop = errors.New("stopped before marking the VM")
	if _, err = r.service.Release(r.ctx, r.op); err == nil {
		t.Fatal("removal finished before the VM was marked")
	}
	if _, decided, readErr := r.kept.Decided(r.op); readErr != nil || !decided {
		t.Fatalf("decision before the stop = %v, %v", decided, readErr)
	}
	r.machine.stop, disk.image = nil, "saves"
	if _, err = r.service.Release(r.ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) || !r.holds(teamA) || !r.records(teamA, 2) {
		t.Fatalf("retry with a changed checkout = %v", err)
	}
	disk.image = "saved"
	want := confirmationOf(t, r.op)
	for range 2 {
		if got, err := r.service.Release(r.ctx, r.op); err != nil || got != want {
			t.Fatalf("retry = %+v, %v", got, err)
		}
	}
	if r.holds(teamA) || r.records(teamA, 2) || !r.holds(teamB) || !r.records(teamB, 2) {
		t.Fatal("the removal did not retire team A's VM alone")
	}
}

func TestAnExportedVMIsReleasedByAnOperationOfItsExportAndAnsweredAgain(t *testing.T) {
	r := newReleasing(t)
	exports, err := r.service.Exports(stateOnly{}, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	req := ExportRequest{Run: releaseRun, Generation: 2, CreateID: "create0000000001", Epoch: r.link.Epoch, Kind: ExportStopped}
	other := r.op
	other.ID, other.Wake = "operation-0", 9
	var inventory workerrelease.Inventory
	waited := make(chan error, 1)
	err = exports.Export(r.ctx, req, func(e Export) error {
		inventory = e.Inventory
		// A release of the session waits for the export to end.
		go func() {
			_, releaseErr := r.service.Release(r.ctx, other)
			waited <- releaseErr
		}()
		select {
		case releaseErr := <-waited:
			return fmt.Errorf("a release ran during the export: %v", releaseErr)
		case <-time.After(50 * time.Millisecond):
		}
		state, readErr := io.ReadAll(e.State)
		if readErr == nil && !bytes.Equal(state, releaseState) {
			readErr = errors.New("the export's state disk is not the VM's")
		}
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = <-waited; err == nil {
		t.Fatal("an operation of another wake was carried out")
	}
	if !r.holds(teamA) || !r.records(teamA, 2) {
		t.Fatal("the export or the refused release took the VM or its record")
	}
	// The operation the controller makes of the export names the
	// inventory a release reads of the same VM.
	if bound, digestErr := workerrelease.InventoryDigest(inventory); digestErr != nil || bound != r.op.InventoryDigest {
		t.Fatalf("the export's inventory %+v is not the one a release reads: %v", inventory, digestErr)
	}

	// The worker carries the operation out and its answer is lost.
	lose := true
	send := func(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		got, sendErr := r.service.Release(r.ctx, op)
		if sendErr == nil && lose {
			lose = false
			return workerrelease.Confirmation{}, errors.New("the link closed")
		}
		return got, sendErr
	}
	open := func() *workerrelease.Deliveries {
		t.Helper()
		d, openErr := workerrelease.OpenDeliveries(filepath.Join(r.dir, "deliveries"), workerrelease.LocalDisk)
		if openErr != nil {
			t.Fatal(openErr)
		}
		return d
	}
	if got, deliverErr := open().Deliver(r.ctx, r.op, inventory, send); !errors.Is(deliverErr, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a delivery whose answer was lost: %+v, %v", got, deliverErr)
	}
	if r.holds(teamA) || r.records(teamA, 2) {
		t.Fatal("the worker did not carry the operation out")
	}
	// The VM is gone: nothing can be exported again, and only the kept
	// operation finds out what became of it.
	if err = exports.Export(r.ctx, req, func(Export) error { return nil }); err == nil {
		t.Fatal("a VM that is gone was exported")
	}
	asked := r.machine.called()
	controller := open()
	if got, confirmErr := controller.Confirmed(r.op); !errors.Is(confirmErr, workerrelease.ErrUnconfirmed) {
		t.Fatalf("before the answer: %+v, %v", got, confirmErr)
	}
	kept, got, err := controller.Resume(r.ctx, r.op.ID, send)
	want := confirmationOf(t, r.op)
	if err != nil || got != want || confirmationOf(t, kept) != want {
		t.Fatalf("the kept operation again: %+v, %v", got, err)
	}
	if again, confirmErr := open().Confirmed(r.op); confirmErr != nil || again != want {
		t.Fatalf("read back: %+v, %v", again, confirmErr)
	}
	if calls := r.machine.called(); !slices.Equal(calls, asked) {
		t.Errorf("the machine was asked %v for an answer it had given", calls[len(asked):])
	}
}

func TestNoVMIsExportedWhileItsRemovalHasNotEnded(t *testing.T) {
	r := newReleasing(t)
	r.machine.cut, r.machine.finishErr = errors.New("the machine stopped"), errors.New("the machine is stopped")
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release cut short answered %+v", got)
	}
	exports, err := r.service.Exports(stateOnly{}, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	req := ExportRequest{Run: releaseRun, Generation: 2, CreateID: "create0000000001", Epoch: r.link.Epoch, Kind: ExportStopped}
	if err = exports.Export(r.ctx, req, func(Export) error {
		t.Error("the remains of a removal were shown to an export")
		return nil
	}); err == nil {
		t.Fatal("a VM whose removal began was exported")
	}
}

// releasingYard is a yard whose engine releases a VM: it takes the VM's
// folder away and, while unended is set, stops before the machine forgot
// the rest of it.
type releasingYard struct {
	*yard
	unended error
}

func (y *releasingYard) Release(_ context.Context, key string, decide func(vm.Held) (string, error), marked, gone func() error) error {
	if _, err := decide(vm.Held{Instance: "vm-1", Booted: true, Stopped: true, Wake: 1}); err != nil {
		return err
	}
	err := marked()
	if err == nil {
		y.mu.Lock()
		delete(y.vms, key)
		y.mu.Unlock()
		if err = y.unended; err == nil {
			err = gone()
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, err)
	}
	return nil
}

func (y *releasingYard) FinishRelease(_ context.Context, _, _ string, _, gone func() error) error {
	return gone()
}

func TestNoLaterGenerationIsCreatedWhileARemovalHasNotEnded(t *testing.T) {
	h := newLot(t, true)
	engine := &releasingYard{yard: h.yard, unended: errors.New("the machine stopped")}
	if err := h.teams.Close(); err != nil {
		t.Fatal(err)
	}
	h.teams = hostvm.NewTeams(engine, &lists{}, &group{}, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, h.dir, h.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	teams := h.teams
	t.Cleanup(func() { _ = teams.Close() })
	h.service = h.s.Residents(h.teams)
	h.service.now = func() time.Time { return h.clock }

	ctx, l := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create: %v", reply)
	}
	mark := strings.Repeat("a", 64)
	if err := h.teams.Release(ctx, "run-1", 1, func(hostvm.Held) (string, error) { return mark, nil }); !errors.Is(err, hostvm.ErrBegun) {
		t.Fatalf("a removal that stopped: %v", err)
	}

	later := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.Generation, s.CreateID = 2, "create0000000002" })
	call := func(id string) *hostpb.CallRequest {
		req := createCall(id, 2)
		req.Generation = 2
		return req
	}
	reply := h.create(ctx, later, call("op-create-later"))
	if reply.GetStatus() != hostcall.StatusRefused || !strings.Contains(reply.GetError(), "removed before another is made") {
		t.Fatalf("a later generation's create during the removal: %v", reply)
	}
	if got := h.recorded(); got != 1 {
		t.Fatalf("the checks keep generation %d of the session", got)
	}
	if _, made := h.yard.vms[teamA+"-run-1"]; made {
		t.Fatal("a VM was made during the removal")
	}

	engine.unended = nil
	if err := h.teams.Finish(ctx, "run-1", 1, mark); err != nil {
		t.Fatal(err)
	}
	if err := h.s.worker.Destroy(l, "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if reply = h.create(ctx, later, call("op-create-after")); reply.GetStatus() != hostcall.StatusDone || h.recorded() != 2 {
		t.Fatalf("the later generation's create once the removal ended: %v, generation %d", reply, h.recorded())
	}
}

func TestARemovalIsNotKeptWhileTheMachineHoldsTheVM(t *testing.T) {
	r := newReleasing(t)
	r.machine.leaves = true
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release that left the VM answered %+v", got)
	}
	if _, removed, err := r.kept.Confirmed(r.op); removed || err != nil {
		t.Errorf("a removal is kept of a VM the machine holds: %v, %v", removed, err)
	}
	if !r.holds(teamA) || !r.records(teamA, 2) {
		t.Error("the VM or its record is gone")
	}
}

func TestAGenerationIsCountedUntilItsRemovalIsKept(t *testing.T) {
	r := newReleasing(t)
	// The removal cannot be kept: its folder is no folder once the VM is
	// gone.
	releases := filepath.Join(r.dir, "releases")
	r.machine.removed = func(string) {
		if err := os.RemoveAll(releases); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(releases, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("a release whose removal was not kept answered %+v", got)
	}
	if r.holds(teamA) {
		t.Fatal("the VM was not removed")
	}
	if !r.records(teamA, 2) {
		t.Error("the checks retired a generation whose removal is not kept")
	}
}

func TestAKeptRemovalAnswersNothingOfALaterVM(t *testing.T) {
	later := vm.VM{Key: teamA + "-" + releaseRun, Booted: true}
	// recorded starts the agent again over a record of generation, made
	// under grant, that the checks hold for the session.
	recorded := func(generation int64, grant string) func(*releasing) {
		return func(r *releasing) {
			r.s.Close()
			if err := r.teams.Close(); err != nil {
				r.t.Fatal(err)
			}
			store := workercheck.FileStore{Path: filepath.Join(r.dir, "host", "checks.json")}
			state := r.checks()
			state.VMs = append(state.VMs, workercheck.VMRecord{
				Team: teamA, Session: releaseRun, Controller: r.op.Request.Controller, Kind: string(vmkind.Session),
				Generation: generation, Grant: grant, Admission: admitted(r.now),
			})
			if err := store.Save(state); err != nil {
				r.t.Fatal(err)
			}
			r.open()
			r.bind()
			r.ctx, r.link = r.on(teamA, firstOfA)
		}
	}
	cases := map[string]func(*releasing){
		"a VM of the session on the machine again": func(r *releasing) {
			r.engine.mu.Lock()
			r.engine.vms = append(r.engine.vms, later)
			r.engine.mu.Unlock()
			r.machineGeneration(teamA, releaseRun, 2)
			r.restart(func(*workercheck.VMRecord) {})
			r.bind()
			r.ctx, r.link = r.on(teamA, firstOfA)
		},
		"a later generation in the checks":                    recorded(3, "create0000000002"),
		"another create of the same generation in the checks": recorded(2, "create0000000002"),
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r := newReleasing(t)
			if _, err := r.service.Release(r.ctx, r.op); err != nil {
				t.Fatal(err)
			}
			asked := r.machine.called()
			change(r)
			if got, err := r.service.Release(r.ctx, r.op); err == nil {
				t.Fatalf("Release: %+v", got)
			}
			if calls := r.machine.called(); !slices.Equal(calls, asked) {
				t.Errorf("the machine was asked %v", calls[len(asked):])
			}
			switch name {
			case "a later generation in the checks":
				if !r.records(teamA, 3) {
					t.Error("the later generation's record is gone")
				}
			case "another create of the same generation in the checks":
				if !r.records(teamA, 2) {
					t.Error("the other create's record is gone")
				}
			}
		})
	}
}

func TestAReleaseWaitsTheTurnOfTheSessionsCreates(t *testing.T) {
	r := newReleasing(t)
	leave, err := r.service.turn(r.ctx, teamA+"/"+releaseRun)
	if err != nil {
		t.Fatal(err)
	}
	waited, cancel := context.WithCancel(r.ctx)
	gaveUp := make(chan error, 1)
	go func() {
		_, releaseErr := r.service.Release(waited, r.op)
		gaveUp <- releaseErr
	}()
	cancel()
	if err = <-gaveUp; !errors.Is(err, context.Canceled) {
		t.Fatalf("a release that gave up its wait: %v", err)
	}
	r.untouched("waiting")

	done := make(chan error, 1)
	go func() {
		_, releaseErr := r.service.Release(r.ctx, r.op)
		done <- releaseErr
	}()
	select {
	case err = <-done:
		t.Fatalf("a release ran during a create's turn: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if calls := r.machine.called(); len(calls) != 0 {
		t.Fatalf("the machine was asked %v during a create's turn", calls)
	}
	leave()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

// A release that retired a session's generation has the machine's
// accounts forget the session: what it held here as one that sleeps is
// gone with its VM. Another team's session of the same name is kept.
func TestAReleaseForgetsTheSessionInTheMachinesAccounts(t *testing.T) {
	r := newReleasing(t)
	b := newAccountBench(t, 2, 0)
	b.basis.Settings.SlotFloorMilliCores = 1000
	ids := map[string]wakepool.ID{}
	for _, team := range []string{teamA, teamB} {
		b.shares[teamkey.Key(team)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
		ids[team] = wakepool.ID{Team: teamkey.Key(team), Session: releaseRun}
		b.census.Sessions = append(b.census.Sessions, VM{ID: ids[team], Generation: 2, State: VMStopped})
	}
	a := b.open()
	r.service.BindAccounts(a)
	for _, id := range ids {
		settle, _, err := a.Admit(Ask{ID: id, Generation: 2, Kind: wakepool.Wake, Key: "the wake it slept after", Now: r.now})
		if err != nil {
			t.Fatal(err)
		}
		if err = errors.Join(settle(OutcomeUp), a.Ended(id, 2, true)); err != nil {
			t.Fatal(err)
		}
	}
	known := func(team string) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.attempts[ids[team]] != nil
	}
	if !known(teamA) || !known(teamB) {
		t.Fatal("the accounts know nothing of the sessions that sleep")
	}
	if _, err := r.service.Release(r.ctx, r.op); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if known(teamA) {
		t.Error("the accounts still know the released session")
	}
	if !known(teamB) {
		t.Error("the accounts forgot another team's session of the same name")
	}
}
