package hostbare_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/baretest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

const vm1 = "bare-tlocal-vm1"

// slow is the stand-in engine with a call that can be made to wait: a
// List before it looks, a CreateBare before it makes the VM, a Start
// before it starts and once it has, or a Destroy once the VM is gone.
type slow struct {
	*baretest.Engine
	mu     sync.Mutex
	pauses map[string]*pause
}

type pause struct {
	reached, release chan struct{}
	once             sync.Once
}

func (p *pause) resume() { p.once.Do(func() { close(p.release) }) }

// pause makes the next call of that name wait until resume.
func (e *slow) pause(t *testing.T, call string) *pause {
	p := &pause{reached: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(p.resume)
	e.mu.Lock()
	e.pauses[call] = p
	e.mu.Unlock()
	return p
}

func (e *slow) at(call string) {
	e.mu.Lock()
	p := e.pauses[call]
	delete(e.pauses, call)
	e.mu.Unlock()
	if p != nil {
		close(p.reached)
		<-p.release
	}
}

func (e *slow) List(ctx context.Context) ([]vm.VM, error) {
	e.at("list")
	return e.Engine.List(ctx)
}

func (e *slow) CreateBare(ctx context.Context, key string, s vm.BareSpec) error {
	e.at("create")
	return e.Engine.CreateBare(ctx, key, s)
}

func (e *slow) Start(ctx context.Context, key string) error {
	e.at("start")
	err := e.Engine.Start(ctx, key)
	e.at("started")
	return err
}

func (e *slow) Destroy(ctx context.Context, key string) error {
	err := e.Engine.Destroy(ctx, key)
	e.at("destroyed")
	return err
}

// newSlowWorker is a worker on a slow engine that sweeps only when a test
// tells it to.
func newSlowWorker(t *testing.T) (*worker, *slow) {
	w := newWorker(t)
	w.stop()
	engine := &slow{Engine: w.engine, pauses: map[string]*pause{}}
	w.over, w.sweep = engine, time.Hour
	w.start()
	return w, engine
}

func (w *worker) end(generation int64) bool {
	w.t.Helper()
	reply, err := w.vms().End(w.t.Context(), &workerv1.EndRequest{VmId: "vm1", Generation: generation})
	if err != nil {
		w.t.Fatal(err)
	}
	return reply.GetExisted()
}

func (w *worker) holds() bool {
	_, err := w.engine.State(w.t.Context(), vm1)
	return err == nil
}

// A sweep decides on what it reads once it has the VM's turn. A VM made
// while the sweep listed the engine's VMs stays, and so does one that
// replaced a VM the sweep had found past its end.
func TestASweepLeavesAVMMadeWhileItLooked(t *testing.T) {
	t.Run("new", func(t *testing.T) {
		w, engine := newSlowWorker(t)
		looking := engine.pause(t, "list")
		swept := make(chan error, 1)
		go func() { swept <- w.svc.Sweep(context.Background()) }()
		<-looking.reached
		if _, err := w.vms().Create(t.Context(), w.request(1)); err != nil {
			t.Fatal(err)
		}
		looking.resume()
		if err := <-swept; err != nil {
			t.Fatal(err)
		}
		if got := w.listed()["vm1"]; !w.holds() || got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
			t.Errorf("after the sweep the engine holds the VM: %v, and it is listed as %v", w.holds(), got)
		}
	})
	t.Run("replaced", func(t *testing.T) {
		w, engine := newSlowWorker(t)
		if _, err := w.vms().Create(t.Context(), w.request(1)); err != nil {
			t.Fatal(err)
		}
		w.offset.Store(int64(11 * time.Minute))
		looking := engine.pause(t, "list")
		swept := make(chan error, 1)
		go func() { swept <- w.svc.Sweep(context.Background()) }()
		<-looking.reached
		if !w.end(1) {
			t.Fatal("the end of generation 1 found no VM")
		}
		if _, err := w.vms().Create(t.Context(), w.request(2)); err != nil {
			t.Fatal(err)
		}
		looking.resume()
		if err := <-swept; err != nil {
			t.Fatal(err)
		}
		if got := w.listed()["vm1"]; !w.holds() || got.GetGeneration() != 2 || got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
			t.Errorf("after the sweep the engine holds the VM: %v, and it is listed as %v", w.holds(), got)
		}
	})
}

// late is a helper that is reached only when a call is made on it, as a
// connection to a VM's socket is: it answers with whichever VM has the
// name by then.
type late struct {
	hostbare.Guest
	engine *baretest.Engine
	key    string
}

func (l late) Close() error { return nil }

func (l late) Spawn(ctx context.Context, spec guest.ProcessSpec) error {
	for {
		if g, err := l.engine.Dial(l.key); err == nil {
			return g.Spawn(ctx, spec)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A call for a VM that is being ended reaches no helper: the next VM of
// the same id runs nothing an earlier generation's caller started.
func TestACallForAVMThatIsEndingReachesNoLaterOne(t *testing.T) {
	w, engine := newSlowWorker(t)
	w.stop()
	w.dial = func(key string) (hostbare.Guest, error) { return late{engine: w.engine, key: key}, nil }
	w.start()
	if _, err := w.vms().Create(t.Context(), w.request(1)); err != nil {
		t.Fatal(err)
	}
	going := engine.pause(t, "destroyed")
	ended := make(chan error, 1)
	go func() {
		_, err := w.vms().End(context.Background(), &workerv1.EndRequest{VmId: "vm1", Generation: 1})
		ended <- err
	}()
	<-going.reached

	started := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := workerv1.NewProcessesClient(w.conn()).Start(ctx, &workerv1.StartRequest{VmId: "vm1", Generation: 1, ProcessId: "p1", Argv: []string{"true"}})
		started <- err
	}()
	var startErr error
	answered := false
	select {
	case startErr = <-started:
		answered = true
	case <-time.After(500 * time.Millisecond):
	}
	going.resume()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if _, err := w.vms().Create(t.Context(), w.request(2)); err != nil {
		t.Fatal(err)
	}
	if !answered {
		startErr = <-started
	}
	wantCode(t, "a start for the VM that was ending", startErr, codes.NotFound)
	next, err := w.engine.Dial(vm1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = next.Process("bare-p1").Status(t.Context()); !errors.Is(err, guest.ErrNotFound) {
		t.Errorf("the next VM holds the earlier generation's process: status = %v", err)
	}
}

// The highest generation of an id outlives the record of its VM: once the
// host has forgotten an ended VM, and after a restart, the id still takes
// no generation it had, and an end of the old generation ends nothing.
func TestAnIDTakesNoGenerationItHad(t *testing.T) {
	w := newWorker(t)
	if _, err := w.vms().Create(t.Context(), w.request(7)); err != nil {
		t.Fatal(err)
	}
	if !w.end(7) {
		t.Fatal("the end of generation 7 found no VM")
	}
	for range 2 {
		w.stop()
		w.offset.Store(int64(time.Hour))
		w.start()
	}
	again := w.request(7)
	again.Grant = w.grant(again.GetSpec(), 7, func(g *placementv1.Grant) { g.GrantID = "anothergrantforvm1" })
	_, err := w.vms().Create(t.Context(), again)
	wantCode(t, "a new grant of generation 7", err, codes.PermissionDenied)
	if _, err = w.vms().Create(t.Context(), w.request(8)); err != nil {
		t.Fatal(err)
	}
	if w.end(7) {
		t.Error("an end of generation 7 ended generation 8")
	}
	if got := w.listed()["vm1"]; got.GetGeneration() != 8 {
		t.Errorf("after the end of generation 7 the VM is %v, want generation 8", got)
	}
}

// An id that has had the highest generation there is takes no other
// grant, of any generation, after its VM has ended and the host has
// restarted. Until then a repeat of its create gets the VM's answer.
func TestAnIDPastTheHighestGenerationTakesNoGrant(t *testing.T) {
	w := newWorker(t)
	req := w.request(2)
	req.Grant = w.grant(req.GetSpec(), math.MaxInt64, func(g *placementv1.Grant) { g.GrantID = "ceilinggrantforvm1" })
	if _, err := w.vms().Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if again, err := w.vms().Create(t.Context(), req); err != nil || !again.GetRepeat() {
		t.Fatalf("a repeat of the create = %v, %v", again, err)
	}
	if !w.end(math.MaxInt64) {
		t.Fatal("the end of the highest generation found no VM")
	}
	w.stop()
	w.start()
	_, err := w.vms().Create(t.Context(), w.request(1))
	wantCode(t, "a grant of generation 1", err, codes.PermissionDenied)
	req.Grant = w.grant(req.GetSpec(), math.MaxInt64, func(g *placementv1.Grant) { g.GrantID = "anothergrantforvm1" })
	_, err = w.vms().Create(t.Context(), req)
	wantCode(t, "another grant of the highest generation", err, codes.PermissionDenied)
	if got := w.listed(); len(got) != 0 {
		t.Errorf("the list is %v", got)
	}
}

// A VM is listed only while there is one: not before its create has
// finished, and not after a restart that finds it gone, when a repeat of
// its create is refused and not answered with a running VM.
func TestAVMIsListedOnlyWhileItIs(t *testing.T) {
	w, engine := newSlowWorker(t)
	starting := engine.pause(t, "start")
	req := w.request(1)
	created := make(chan error, 1)
	go func() {
		_, err := w.vms().Create(context.Background(), req)
		created <- err
	}()
	<-starting.reached
	if got := w.listed(); len(got) != 0 {
		t.Errorf("before the VM started the list is %v", got)
	}
	starting.resume()
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if got := w.listed()["vm1"]; got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
		t.Fatalf("after the create the VM is %v", got)
	}

	w.stop()
	if err := w.engine.Destroy(t.Context(), vm1); err != nil {
		t.Fatal(err)
	}
	w.start()
	if got := w.listed(); len(got) != 0 {
		t.Errorf("after a restart that found the VM gone the list is %v", got)
	}
	_, err := w.vms().Create(t.Context(), req)
	wantCode(t, "a repeat of the create of a VM that is gone", err, codes.PermissionDenied)
}

// A create whose VM came up only once its end had passed answers with no
// running VM, and leaves none.
func TestACreateThatEndedBeforeItWasUpMakesNoVM(t *testing.T) {
	w, engine := newSlowWorker(t)
	started := engine.pause(t, "started")
	created := make(chan error, 1)
	go func() {
		_, err := w.vms().Create(context.Background(), w.request(1))
		created <- err
	}()
	<-started.reached
	w.offset.Store(int64(48 * time.Hour))
	started.resume()
	wantCode(t, "a create that was up past its VM's end", <-created, codes.Unavailable)
	if got := w.listed(); len(got) != 0 {
		t.Errorf("the list is %v", got)
	}
	if w.holds() {
		t.Error("the engine still holds the VM")
	}
}

// What a destroy that stopped half way left of a VM is no VM: after a
// restart it is not listed, a repeat of its create is refused, and the
// rest of it is removed, whether or not the journal still holds the id.
func TestAPartOfAVMIsRemoved(t *testing.T) {
	w := newWorker(t)
	req := w.request(1)
	if _, err := w.vms().Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	const unknown = "bare-" + workerv1.TeamLocal + "-vm7"
	w.stop()
	for _, key := range []string{vm1, unknown} {
		if err := w.engine.Destroy(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		w.engine.Add(vm.VM{Key: key, Partial: true})
	}
	w.start()
	if got := w.listed(); len(got) != 0 {
		t.Errorf("after a restart that found a part of the VM the list is %v", got)
	}
	_, err := w.vms().Create(t.Context(), req)
	wantCode(t, "a repeat of the create of a VM of which a part is left", err, codes.PermissionDenied)
	if left, _ := w.engine.List(t.Context()); len(left) != 0 {
		t.Errorf("the engine still holds %+v", left)
	}
}

// A VM's lifetime runs from its boot, however long its image took to
// make ready, and the VM never outlives the end its grant gave it.
func TestALifetimeRunsFromTheBoot(t *testing.T) {
	for name, tc := range map[string]struct {
		lifetime int64
		prepare  time.Duration
		// endBy, when set, is how long after the create the grant ends.
		endBy time.Duration
	}{
		"one second":      {lifetime: 1, prepare: 6 * time.Second},
		"five seconds":    {lifetime: 5, prepare: 6 * time.Second},
		"the grant's end": {lifetime: 5, prepare: 2 * time.Second, endBy: 6 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, engine := newSlowWorker(t)
			preparing := engine.pause(t, "create")
			go func() {
				<-preparing.reached
				time.Sleep(tc.prepare)
				preparing.resume()
			}()
			req := w.request(1)
			req.Spec.LifetimeSeconds = tc.lifetime
			var bound time.Time
			req.Grant = w.grant(req.GetSpec(), 1, func(g *placementv1.Grant) {
				if tc.endBy != 0 {
					g.EndBy = signed.At(time.Now().Add(tc.endBy))
				}
				bound = g.EndBy.Time
			})
			asked := time.Now()
			created, err := w.vms().Create(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			ends, lifetime := time.Unix(created.GetVm().GetEndsAtUnix(), 0), time.Duration(tc.lifetime)*time.Second
			earliest, latest := asked.Add(tc.prepare+lifetime-time.Second), time.Now().Add(lifetime)
			if tc.endBy != 0 {
				earliest, latest = bound.Add(-time.Second), bound
			}
			if created.GetVm().GetState() != workerv1.VMState_VM_STATE_RUNNING || ends.Before(earliest) || ends.After(latest) {
				t.Fatalf("a VM of %s made ready in %s is %v and ends at %s, want it running with its end from %s to %s",
					lifetime, tc.prepare, created.GetVm().GetState(), ends, earliest, latest)
			}
			time.Sleep(time.Until(ends.Add(time.Second)))
			if got := w.listed()["vm1"]; got.GetState() != workerv1.VMState_VM_STATE_ENDED {
				t.Errorf("past its end the VM is %v", got)
			}
		})
	}
}
