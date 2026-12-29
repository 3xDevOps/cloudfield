package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// exporting is the house's engine with vm.Host's reads for an export. It
// holds what the engine would read of each VM under its lock.
type exporting struct {
	*engine

	mu sync.Mutex
	// held is each VM by its key, and disks its state disk.
	held  map[string]vm.Exported
	disks map[string]string
	// locked is the keys whose lock a read holds now, and lingering
	// those of the VMs that exited with their unit still up.
	locked    map[string]bool
	lingering map[string]bool
	reads     []string
	// before, when set, runs with a VM's lock held, ahead of the question
	// whether a finished export may go on.
	before func()
}

func (e *exporting) open(key string) (vm.Exported, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	x, ok := e.held[key]
	if !ok {
		return vm.Exported{}, fmt.Errorf("no VM %s", key)
	}
	if path := e.disks[key]; path != "" {
		f, err := os.Open(path)
		if err != nil {
			return vm.Exported{}, err
		}
		x.State = f
	}
	return x, nil
}

func (e *exporting) lock(key string, held bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.locked[key] = held
}

func (e *exporting) isLocked(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.locked[key]
}

func (e *exporting) ExportStopped(ctx context.Context, key string, visit func(vm.Exported) error) error {
	return e.export(ctx, key, "stopped", nil, visit)
}

func (e *exporting) ExportFinished(ctx context.Context, key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error {
	return e.export(ctx, key, "finished", func(h vm.Held) error {
		if h.Wake != wake {
			return errors.New("the VM is at another wake")
		}
		return allow(h)
	}, visit)
}

// export reads a stopped VM. One in lingering has exited with its unit
// up: only a finished export, once it is allowed, powers it off and reads
// it.
func (e *exporting) export(_ context.Context, key, how string, finish func(vm.Held) error, visit func(vm.Exported) error) error {
	x, err := e.open(key)
	e.mu.Lock()
	e.reads = append(e.reads, how+" "+key)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if x.State != nil {
		defer func() { _ = x.State.Close() }()
	}
	e.lock(key, true)
	defer e.lock(key, false)
	if finish != nil {
		if e.before != nil {
			e.before()
		}
		if err = finish(x.Held); err != nil {
			return err
		}
	}
	e.mu.Lock()
	lingers := e.lingering[key]
	if lingers && finish != nil && x.Stopped {
		delete(e.lingering, key)
		lingers = false
	}
	e.mu.Unlock()
	if !x.Stopped || lingers {
		return errors.New("the VM is running")
	}
	return visit(x)
}

func (e *exporting) CloneState(_ context.Context, key string, frozen bool) (vm.Exported, error) {
	x, err := e.open(key)
	e.mu.Lock()
	e.reads = append(e.reads, fmt.Sprintf("clone %s frozen=%v", key, frozen))
	e.mu.Unlock()
	if err == nil && (x.Stopped || frozen && !x.Frozen) {
		if x.State != nil {
			_ = x.State.Close()
		}
		err = errors.New("the VM is not running as asked")
	}
	if err != nil {
		return vm.Exported{}, err
	}
	x.Frozen = frozen
	return x, nil
}

// flattening is a machine's disks that flatten a checkout to fixed bytes.
type flattening struct {
	e     *exporting
	mu    sync.Mutex
	asked []string
	err   error
}

const flatCheckout = "the session's checkout, flattened"

func (f *flattening) State() (string, string) { return "var/lib/state", "/var/lib/state" }

func (f *flattening) FlattenCheckout(_ context.Context, team teamkey.Key, run string, generation int64, create, dst string) (gitengine.FlatDisk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, fmt.Sprintf("%s %s %d %s locked=%v", team, run, generation, create, f.e.isLocked(team.String()+"-"+run)))
	if f.err != nil {
		return gitengine.FlatDisk{}, f.err
	}
	if err := os.WriteFile(dst, []byte(flatCheckout), 0o600); err != nil {
		return gitengine.FlatDisk{}, err
	}
	sum := sha256.Sum256([]byte(flatCheckout))
	return gitengine.FlatDisk{Path: dst, Digest: hex.EncodeToString(sum[:]), Size: int64(len(flatCheckout))}, nil
}

// exportHouse is a house whose residents were each made under the create
// "create-" and its session, with the machine's reads for an export.
type exportHouse struct {
	*house
	e       *exporting
	disks   *flattening
	x       *Exports
	scratch string
}

func newExportHouse(t *testing.T) *exportHouse {
	t.Helper()
	h := newHouse(t)
	h.restart(func(record *workercheck.VMRecord) {
		record.Grant = "create-" + record.Session
		record.Admission.CreateID = record.Grant
	})
	e := &exporting{engine: h.engine, held: map[string]vm.Exported{}, disks: map[string]string{}, locked: map[string]bool{}, lingering: map[string]bool{}}
	for key, x := range map[string]vm.Exported{
		teamA + "-run-1": {Held: vm.Held{Booted: true, Stopped: true, Wake: 4, Checkouts: []string{teamA + "-run-1"}}, Clean: true},
		teamA + "-run-2": {Held: vm.Held{Booted: true, Wake: 6, Checkouts: []string{teamA + "-run-2"}}},
		teamB + "-run-1": {Held: vm.Held{Booted: true, Wake: 9, Checkouts: []string{teamB + "-run-1"}}, Frozen: true},
		teamB + "-run-3": {Held: vm.Held{Booted: true, Stopped: true, Wake: 1, Checkouts: []string{teamB + "-run-3", "another-key"}}},
	} {
		x.Instance = "instance of " + key
		e.held[key] = x
		e.disks[key] = filepath.Join(t.TempDir(), "disk.img")
		if err := os.WriteFile(e.disks[key], []byte("state of "+key), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	teams := hostvm.NewTeams(e, h.egress, h.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, h.dir, h.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	out := &exportHouse{house: h, e: e, disks: &flattening{e: e}, scratch: t.TempDir()}
	x, err := h.s.Residents(teams).Exports(out.disks, out.scratch)
	if err != nil {
		t.Fatal(err)
	}
	out.x = x
	return out
}

// exportRead is one export as take read it.
type exportRead struct {
	Export
	state, checkout string
	// locked says the engine's lock of the VM was held while take ran.
	locked bool
	asked  int
}

func (h *exportHouse) export(ctx context.Context, key string, req ExportRequest) (exportRead, error) {
	var got exportRead
	err := h.x.Export(ctx, req, func(e Export) error {
		got.asked++
		got.Export, got.locked = e, h.e.isLocked(key)
		state, err := io.ReadAll(e.State)
		if err != nil {
			return err
		}
		got.state = string(state)
		if e.Checkout != nil {
			checkout, readErr := io.ReadAll(e.Checkout)
			if readErr != nil {
				return readErr
			}
			got.checkout = string(checkout)
		}
		return nil
	})
	return got, err
}

func request(run string, generation int64, epoch int64, kind ExportKind) ExportRequest {
	return ExportRequest{Run: domain.RunID(run), Generation: generation, CreateID: "create-" + run, Epoch: epoch, Kind: kind}
}

func TestAStoppedVMIsExportedUnderItsLockAsAReleaseReadsIt(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	key := teamA + "-run-1"

	got, err := h.export(ctx, key, request("run-1", 2, l.Epoch, ExportParked))
	if err != nil {
		t.Fatal(err)
	}
	want := workerrelease.Inventory{
		Worker: testWorker, Booted: true, Stopped: true, Wake: 4,
		Disk: sha256.Sum256([]byte("state of " + key)), Checkouts: []domain.RunID{"run-1"},
	}
	if got.asked != 1 || !got.locked || got.Kind != ExportParked || got.Instance != "instance of "+key || !got.Clean ||
		got.Inventory.Worker != want.Worker || got.Inventory.Booted != want.Booted || got.Inventory.Stopped != want.Stopped ||
		got.Inventory.Wake != want.Wake || got.Inventory.Disk != want.Disk || !slices.Equal(got.Inventory.Checkouts, want.Checkouts) {
		t.Fatalf("take was asked %d times with the lock held=%v and saw %+v", got.asked, got.locked, got.Export)
	}
	if got.StateName != "var/lib/state" || got.StateTarget != "/var/lib/state" || got.Size != int64(len(got.state)) || got.state != "state of "+key {
		t.Fatalf("the state disk: %q of %d bytes, named %q at %q", got.state, got.Size, got.StateName, got.StateTarget)
	}
	if got.checkout != flatCheckout || got.CheckoutSize != int64(len(flatCheckout)) || got.CheckoutDigest != artifact.Digest(sha256.Sum256([]byte(flatCheckout))) {
		t.Fatalf("the checkout: %q of %d bytes", got.checkout, got.CheckoutSize)
	}
	// The checkout was flattened for exactly the create, with the VM's
	// lock held, and nothing of it is left on the machine.
	if asked := []string{teamA + " run-1 2 create-run-1 locked=true"}; !slices.Equal(h.disks.asked, asked) {
		t.Fatalf("the disks were asked %v, want %v", h.disks.asked, asked)
	}
	if left, readErr := os.ReadDir(h.scratch); readErr != nil || len(left) != 0 {
		t.Fatalf("left in the scratch directory: %v, %v", left, readErr)
	}
	if h.e.isLocked(key) {
		t.Fatal("the VM's lock was kept after the export")
	}
	// The inventory is one a release binds an operation to.
	if _, err = workerrelease.InventoryDigest(got.Inventory); err != nil {
		t.Fatal(err)
	}

	// The state disk alone asks nothing of the machine's disks.
	h.disks.asked = nil
	alone, err := h.export(ctx, key, request("run-1", 2, l.Epoch, ExportStopped))
	if err != nil || alone.Kind != ExportStopped || alone.Checkout != nil || alone.CheckoutSize != 0 || alone.state != got.state ||
		alone.Inventory.Disk != want.Disk || !alone.locked || len(h.disks.asked) != 0 {
		t.Fatalf("the state disk alone = %+v, %v, disks asked %v", alone.Export, err, h.disks.asked)
	}

	// take's own error is the export's.
	kept := errors.New("not stored")
	if err = h.x.Export(ctx, request("run-1", 2, l.Epoch, ExportStopped), func(Export) error { return kept }); !errors.Is(err, kept) {
		t.Fatalf("take's error came back as %v", err)
	}

	// A checkout that cannot be flattened is no export, and take is not
	// asked.
	h.disks.err = errors.New("no room at /var/lib/machine")
	failed, err := h.export(ctx, key, request("run-1", 2, l.Epoch, ExportParked))
	if err == nil || failed.asked != 0 || errors.Is(err, h.disks.err) {
		t.Fatalf("an export whose checkout was not flattened = %v, take asked %d times", err, failed.asked)
	}
}

func TestAnExportReadsOnlyTheVMItsLinkAndRequestName(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	other, lo := h.on(teamA, secondOfA)
	ofB, lb := h.on(teamB, onlyOfB)
	parked := func(run string, generation, epoch int64) ExportRequest {
		return request(run, generation, epoch, ExportParked)
	}

	for name, tc := range map[string]struct {
		ctx context.Context
		req ExportRequest
	}{
		"no link":            {t.Context(), parked("run-1", 2, l.Epoch)},
		"another epoch":      {ctx, parked("run-1", 2, l.Epoch+1)},
		"another generation": {ctx, parked("run-1", 3, l.Epoch)},
		"no generation":      {ctx, parked("run-1", 0, l.Epoch)},
		"another create":     {ctx, ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-run-2", Epoch: l.Epoch, Kind: ExportParked}},
		"no create":          {ctx, ExportRequest{Run: "run-1", Generation: 2, Epoch: l.Epoch, Kind: ExportParked}},
		"no kind":            {ctx, request("run-1", 2, l.Epoch, 0)},
		"an unknown kind":    {ctx, request("run-1", 2, l.Epoch, ExportParked+1)},
		"a session of the team's other controller": {other, parked("run-1", 2, lo.Epoch)},
		"a session nobody has":                     {ctx, parked("run-8", 1, l.Epoch)},
		"a session of another team alone":          {ctx, parked("run-3", 1, l.Epoch)},
		"a running VM asked as a stopped one":      {other, parked("run-2", 5, lo.Epoch)},
		"a stopped VM asked as a running one":      {ctx, request("run-1", 2, l.Epoch, ExportLive)},
		"a session with another checkout too":      {ofB, parked("run-3", 1, lb.Epoch)},
		"a session that no pause froze":            {other, request("run-2", 5, lo.Epoch, ExportFrozen)},
	} {
		t.Run(name, func(t *testing.T) {
			h.disks.asked = nil
			asked := 0
			err := h.x.Export(tc.ctx, tc.req, func(Export) error {
				asked++
				return nil
			})
			if err == nil || asked != 0 || len(h.disks.asked) != 0 {
				t.Fatalf("the export = %v, take asked %d times, disks asked %v", err, asked, h.disks.asked)
			}
		})
	}
	if err := h.x.Export(ctx, parked("run-1", 2, l.Epoch), nil); err == nil {
		t.Fatal("an export with nothing to take it was read")
	}

	// Two teams' sessions of one ID are two VMs: each link reads its own.
	a, err := h.export(ctx, teamA+"-run-1", request("run-1", 2, l.Epoch, ExportStopped))
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.export(ofB, teamB+"-run-1", request("run-1", 2, lb.Epoch, ExportFrozen))
	if err != nil {
		t.Fatal(err)
	}
	if a.state != "state of "+teamA+"-run-1" || b.state != "state of "+teamB+"-run-1" || a.Instance == b.Instance {
		t.Fatalf("team A read %q of %s and team B %q of %s", a.state, a.Instance, b.state, b.Instance)
	}
}

func TestARunningVMsCloneIsReadWithoutItsLock(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, secondOfA)
	key := teamA + "-run-2"
	got, err := h.export(ctx, key, request("run-2", 5, l.Epoch, ExportLive))
	if err != nil {
		t.Fatal(err)
	}
	if got.asked != 1 || got.locked || got.Kind != ExportLive || got.Clean || got.Inventory.Stopped || !got.Inventory.Booted || got.Inventory.Wake != 6 ||
		got.Inventory.Worker != testWorker || got.Inventory.Disk != artifact.Digest(sha256.Sum256([]byte("state of "+key))) ||
		got.state != "state of "+key || got.Checkout != nil || !slices.Equal(got.Inventory.Checkouts, []domain.RunID{"run-2"}) {
		t.Fatalf("the clone was read as %+v with the lock held=%v", got.Export, got.locked)
	}
	if len(h.disks.asked) != 0 {
		t.Fatalf("a clone asked the machine's disks %v", h.disks.asked)
	}

	ofB, lb := h.on(teamB, onlyOfB)
	frozen, err := h.export(ofB, teamB+"-run-1", request("run-1", 2, lb.Epoch, ExportFrozen))
	if err != nil || frozen.Kind != ExportFrozen || frozen.Clean || frozen.Inventory.Stopped || frozen.Inventory.Wake != 9 {
		t.Fatalf("the frozen clone = %+v, %v", frozen.Export, err)
	}
	if want := []string{"clone " + key + " frozen=false", "clone " + teamB + "-run-1 frozen=true"}; !slices.Equal(h.e.reads, want) {
		t.Fatalf("the engine was asked %v, want %v", h.e.reads, want)
	}
}

func TestAnExportKeepsTheSessionsTurnUntilItsBytesAreTaken(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	turn := teamA + "/run-1"

	// An export waits for a create or a release of the session to end.
	leave, err := h.x.r.turn(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	taking, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- h.x.Export(ctx, request("run-1", 2, l.Epoch, ExportStopped), func(Export) error {
			close(taking)
			<-release
			return nil
		})
	}()
	select {
	case <-taking:
		t.Fatal("the export read the VM during another's turn")
	case <-time.After(50 * time.Millisecond):
	}
	leave()
	select {
	case <-taking:
	case <-time.After(10 * time.Second):
		t.Fatal("the export did not go on once the turn was free")
	}

	// While its bytes are being exportRead, nothing else has the turn.
	waited, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	if _, err = h.x.r.turn(waited, turn); err == nil {
		t.Fatal("the session's turn was free while an export was being exportRead")
	}
	cancel()
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if leave, err = h.x.r.turn(ctx, turn); err != nil {
		t.Fatal(err)
	}
	leave()
}

func TestAnExitedVMIsPoweredOffOnlyForAnExportThatNamesTheWakeItsWorkWasDoneAt(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	key := teamA + "-run-1"
	h.e.lingering[key] = true
	lingers := func() bool {
		h.e.mu.Lock()
		defer h.e.mu.Unlock()
		return h.e.lingering[key]
	}
	finish := func(run string, generation, epoch int64, kind ExportKind, wake uint64) ExportRequest {
		req := request(run, generation, epoch, kind)
		req.Finish = wake
		return req
	}

	// Without the word of its controller the VM is left as it is.
	got, err := h.export(ctx, key, request("run-1", 2, l.Epoch, ExportParked))
	if err == nil || got.asked != 0 || !lingers() || len(h.disks.asked) != 0 {
		t.Fatalf("an export of a VM whose unit is up = %v, take asked %d times, disks asked %v", err, got.asked, h.disks.asked)
	}
	// No clone is taken of a VM for which the work is said to be done.
	other, lo := h.on(teamA, secondOfA)
	for _, kind := range []ExportKind{ExportLive, ExportFrozen} {
		if clone, cloneErr := h.export(other, teamA+"-run-2", finish("run-2", 5, lo.Epoch, kind, 6)); !errors.Is(cloneErr, ErrExportRefused) || clone.asked != 0 {
			t.Fatalf("a finished export of kind %d = %v, take asked %d times", kind, cloneErr, clone.asked)
		}
	}
	// Work done at another wake, another controller's word, another
	// generation and another create finish nothing.
	for name, tc := range map[string]struct {
		ctx context.Context
		req ExportRequest
	}{
		"an earlier wake":             {ctx, finish("run-1", 2, l.Epoch, ExportParked, 3)},
		"a later wake":                {ctx, finish("run-1", 2, l.Epoch, ExportParked, 5)},
		"the team's other controller": {other, finish("run-1", 2, lo.Epoch, ExportParked, 4)},
		"another generation":          {ctx, finish("run-1", 3, l.Epoch, ExportParked, 4)},
		"another epoch":               {ctx, finish("run-1", 2, l.Epoch+1, ExportParked, 4)},
		"another create":              {ctx, ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-run-2", Epoch: l.Epoch, Kind: ExportParked, Finish: 4}},
	} {
		if refused, refusedErr := h.export(tc.ctx, key, tc.req); refusedErr == nil || refused.asked != 0 || !lingers() {
			t.Fatalf("a finished export of %s = %v, take asked %d times, powered off=%v", name, refusedErr, refused.asked, !lingers())
		}
	}
	// The checks' record is read again with the VM's lock held: a record
	// that changed once the export began finishes nothing.
	h.e.before = func() {
		if retireErr := h.s.worker.Destroy(l, "run-1", 2); retireErr != nil {
			t.Error(retireErr)
		}
	}
	if got, err = h.export(ctx, key, finish("run-1", 2, l.Epoch, ExportParked, 4)); err == nil || got.asked != 0 || !lingers() {
		t.Fatalf("a finished export whose record went under the lock = %v, take asked %d times, powered off=%v", err, got.asked, !lingers())
	}
}

func TestAFinishedExportPowersOffAndReadsTheVMUnderOneLock(t *testing.T) {
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	key := teamA + "-run-1"
	h.e.lingering[key] = true
	req := request("run-1", 2, l.Epoch, ExportParked)
	req.Finish = 4
	got, err := h.export(ctx, key, req)
	if err != nil || got.asked != 1 || !got.locked || h.e.lingering[key] || got.checkout != flatCheckout || got.Inventory.Wake != 4 || !got.Inventory.Stopped {
		t.Fatalf("the finished export = %+v, %v, take asked %d times", got.Export, err, got.asked)
	}
	if want := []string{"finished " + key}; !slices.Equal(h.e.reads, want) {
		t.Fatalf("the engine was asked %v, want %v", h.e.reads, want)
	}
	if asked := []string{teamA + " run-1 2 create-run-1 locked=true"}; !slices.Equal(h.disks.asked, asked) {
		t.Fatalf("the disks were asked %v, want %v", h.disks.asked, asked)
	}
}

func TestExportsNeedTheMachinesDisksAndAScratchDirectory(t *testing.T) {
	h := newExportHouse(t)
	if x, err := h.x.r.Exports(nil, h.scratch); err == nil || x != nil {
		t.Error("exports with no disks were made")
	}
	if x, err := h.x.r.Exports(h.disks, "scratch"); err == nil || x != nil {
		t.Error("exports with a relative scratch directory were made")
	}
}
