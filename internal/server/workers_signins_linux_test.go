//go:build linux

package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

const (
	signInMember = domain.MemberID("mem-1")
	signInKeyOf1 = "login-signin-default-mem-1"
)

// signInBed is a selection service, one worker and the streams of a
// controller, each made up, under a real placer and real records. Every
// step is written down in the order it came.
type signInBed struct {
	t       *testing.T
	dir     string
	placer  *workerplacement.Placer
	signs   *signIns
	windows []workerplacement.FinalizeRequest
	holds   []workerplacement.HoldRequest

	mu    sync.Mutex
	steps []string
	// lose is how many answers of a step are lost after it was taken.
	lose map[string]int
	// creating, when set, runs as the worker takes a create.
	creating func(ctx context.Context)
	// down fails every removal.
	down error
	vms  map[string]bool
}

func (b *signInBed) step(name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.steps = append(b.steps, name)
	if b.lose[name] > 0 {
		b.lose[name]--
		return workerplacement.ErrUnanswered
	}
	return nil
}

func (b *signInBed) took() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.steps)
}

func (b *signInBed) running() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.vms))
}

func (b *signInBed) Select(context.Context, workerplacement.Request) (workerplacement.Reply, error) {
	b.t.Error("a sign-in was selected with no hold")
	return workerplacement.Reply{}, workerplacement.ErrUnavailable
}

var signInOrder = strings.Repeat("1", 64)

func (b *signInBed) Hold(_ context.Context, r workerplacement.HoldRequest) (workerplacement.Hold, error) {
	b.holds = append(b.holds, r)
	if err := b.step("hold"); err != nil {
		return workerplacement.Hold{}, err
	}
	return workerplacement.Hold{Worker: "w1", Under: placementv1.UnderOrder, Seq: 4, OrderRef: signInOrder, ID: strings.Repeat("2", 64)}, nil
}

func (b *signInBed) Finalize(_ context.Context, r workerplacement.FinalizeRequest) (workerplacement.Reply, error) {
	b.windows = append(b.windows, r)
	if err := b.step("finalize"); err != nil {
		return workerplacement.Reply{}, err
	}
	return workerplacement.Reply{OrderRef: signInOrder, Statement: placementv1.Statement{
		Version: r.Version, Cell: r.Cell, Worker: r.Worker, Team: r.Team, Controller: r.Controller, Epoch: r.Epoch, Under: r.Under, Seq: r.Seq,
		Session: r.Session, Kind: r.Kind, Class: r.Class, Generation: r.Generation, Shape: r.Shape, EndBy: r.EndBy, CreateID: r.CreateID,
		IssuedAt: r.IssuedAt, CreateBy: r.CreateBy,
	}}, nil
}

func (b *signInBed) Create(ctx context.Context, _ string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if b.creating != nil {
		b.creating(ctx)
	}
	b.mu.Lock()
	b.vms[req.GetRunId()] = true
	b.mu.Unlock()
	if err := b.step("create"); err != nil {
		return nil, err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, ctx.Err()
}

func (b *signInBed) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if err := b.step("boot"); err != nil {
		return nil, err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (b *signInBed) Serve(_ context.Context, _ string, _ int64, _ string, files *home.Config, ports map[uint32]string) error {
	if files == nil || len(files.Shares) != 1 || len(ports) != 0 {
		b.t.Errorf("a sign-in is served %+v and the ports %v", files, ports)
	}
	return b.step("serve")
}

func (b *signInBed) End(context.Context, string) error { return b.step("end") }

func (b *signInBed) destroy(_ context.Context, worker, name string) error {
	if err := b.step("destroy " + worker); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down != nil {
		return b.down
	}
	delete(b.vms, name)
	return nil
}

func newSignInBed(t *testing.T) *signInBed {
	t.Helper()
	b := &signInBed{t: t, dir: t.TempDir(), lose: map[string]int{}, vms: map[string]bool{}}
	b.restart()
	return b
}

// restart starts the controller anew over what it stored.
func (b *signInBed) restart() {
	b.t.Helper()
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	order := workerplacement.Assignment{Worker: "w1", Epoch: 3, Seq: 4, Ref: signInOrder}
	var err error
	if b.placer, err = workerplacement.New(workerplacement.Config{
		Scope: workerplacement.Scope{Operator: "op", Cell: "c", Team: "team", Controller: placementv1.ControllerName(key.Public().(ed25519.PublicKey)), Epoch: 3},
		Key:   key, Selector: b, Holder: b, Reservations: workerplacement.Dir(filepath.Join(b.dir, "reservations")),
		Authorized: func(context.Context, workerplacement.Scope, string) (workerplacement.Assignment, error) {
			return order, nil
		},
		Limits: func(context.Context, workerplacement.Scope, workerplacement.Request) error { return nil },
		Unused: func(context.Context, workerplacement.Scope, string, int64) error { return nil },
		Called: func(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil },
		Worker: func(context.Context, workerplacement.Scope, workerplacement.Assignment) (workerplacement.Calls, error) {
			return b, nil
		},
		Now: time.Now,
	}); err != nil {
		b.t.Fatal(err)
	}
	b.signs = &signIns{
		records: signInRecords(filepath.Join(b.dir, "sign-ins")), team: "team", class: "std", placer: b.placer,
		eligible: func(context.Context, string) error { return b.step("eligible") }, streams: b, destroy: b.destroy,
		routes: func() *signInRoutes {
			return &signInRoutes{
				reach:  func(name string, _ domain.HostID, _ int64) runtime.ID { return runtime.ID("vm:" + name) },
				forget: func(string) { _ = b.step("forget") },
			}
		},
		now: time.Now, wait: time.Millisecond, starting: map[string]*signInStart{},
	}
}

func (b *signInBed) spec() runtime.Spec {
	b.t.Helper()
	settings := filepath.Join(b.dir, "managed-settings.json")
	if err := os.WriteFile(settings, runtime.SessionSettings(), 0o600); err != nil {
		b.t.Fatal(err)
	}
	files := filepath.Join(b.dir, "home")
	if err := os.MkdirAll(files, 0o700); err != nil {
		b.t.Fatal(err)
	}
	return runtime.Spec{
		Image: "standard:1", User: "1000:1000", Env: map[string]string{"HOME": "/home/agent"}, CreationKey: signInKeyOf1,
		CPULimit: 1, MemoryLimitBytes: 1 << 30,
		Mounts: []runtime.Mount{
			{HostPath: files, ContainerPath: "/home/agent"},
			{HostPath: settings, ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile},
		},
	}
}

func (b *signInBed) recorded() []signInRecord {
	b.t.Helper()
	records, err := b.signs.records.all()
	if err != nil {
		b.t.Fatal(err)
	}
	return records
}

// A start asks each step once more where its answer was lost, for the same
// create and window, and its VM ends with the attempt.
func TestASignInOnAWorkerIsOneCreateHoweverOftenItIsAsked(t *testing.T) {
	b := newSignInBed(t)
	b.lose = map[string]int{"hold": 1, "finalize": 1, "create": 1, "boot": 1}
	expires := time.Now().Add(20 * time.Minute)
	id, err := b.signs.StartSignIn(t.Context(), signInMember, "lgn-1", b.spec(), expires)
	if err != nil {
		t.Fatal(err)
	}
	records := b.recorded()
	if len(records) != 1 || records[0].Attempt != "lgn-1" || records[0].Member != signInMember || id != runtime.ID("vm:"+records[0].Name) {
		t.Fatalf("the VM is %q and what is written down %+v", id, records)
	}
	for _, r := range b.holds {
		if r != b.holds[0] || r.Kind != string(vmkind.SignIn) || r.Session != records[0].Name || r.Generation != 1 || r.EndBy.After(expires) {
			t.Errorf("held as %+v", r)
		}
	}
	for _, r := range b.windows {
		if r != b.windows[0] || r.CreateID != b.holds[0].CreateID {
			t.Errorf("the window was opened as %+v, and at first as %+v", r, b.windows[0])
		}
	}
	want := []string{"hold", "hold", "eligible", "finalize", "finalize", "create", "finalize", "create", "serve", "eligible", "boot", "boot"}
	if got := b.took(); !slices.Equal(got, want) {
		t.Errorf("the steps were %v, want %v", got, want)
	}
}

// The VM of a sign-in that is to end late ends with its kind's lifetime.
func TestASignInOnAWorkerEndsWithinItsKindsLifetime(t *testing.T) {
	b := newSignInBed(t)
	kind, _ := vmkind.Of(vmkind.SignIn)
	if _, err := b.signs.StartSignIn(t.Context(), signInMember, "lgn-1", b.spec(), time.Now().Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if end := b.windows[0].EndBy; end.After(b.windows[0].IssuedAt.Add(kind.Lifetime)) {
		t.Errorf("it ends at %s, more than %s after %s", end, kind.Lifetime, b.windows[0].IssuedAt)
	}
}

// A removal is done only on its worker's answer, and the home is served
// until then. What failed is found again after a restart, by the member's
// key alone, and another member's sign-in is left alone.
func TestASignInIsRemovedOnlyOnItsWorkersAnswer(t *testing.T) {
	b := newSignInBed(t)
	ctx := t.Context()
	if _, err := b.signs.StartSignIn(ctx, signInMember, "lgn-1", b.spec(), time.Now().Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	other := b.spec()
	other.CreationKey = "login-signin-default-mem-2"
	if _, err := b.signs.StartSignIn(ctx, "mem-2", "lgn-2", other, time.Now().Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	b.down = errors.New("the worker is out of reach")
	b.steps = nil
	if err := b.signs.RemoveSignIn(ctx, signInMember, "lgn-1", signInKeyOf1); err == nil || !slices.Equal(b.took(), []string{"destroy w1"}) || len(b.recorded()) != 2 {
		t.Fatalf("a removal its worker did not answer = %v, after %v, with %d written down", err, b.took(), len(b.recorded()))
	}
	b.restart()
	if err := b.signs.RemoveSignIn(ctx, signInMember, "", signInKeyOf1); err == nil {
		t.Fatal("a removal its worker did not answer passed after a restart")
	}
	b.down, b.steps = nil, nil
	if err := b.signs.RemoveSignIn(ctx, signInMember, "", signInKeyOf1); err != nil {
		t.Fatal(err)
	}
	if got := b.took(); !slices.Equal(got, []string{"destroy w1", "end", "forget"}) {
		t.Errorf("the removal went %v", got)
	}
	left := b.recorded()
	if len(left) != 1 || left[0].Member != "mem-2" || !slices.Equal(b.running(), []string{left[0].Name}) {
		t.Fatalf("after the removal %v runs and %+v is written down", b.running(), left)
	}
	b.steps = nil
	if err := b.signs.RemoveSignIn(ctx, signInMember, "", signInKeyOf1); err != nil || len(b.took()) != 0 {
		t.Errorf("a removal with nothing left = %v, after %v", err, b.took())
	}
}

// A removal that comes while the attempt starts ends the start first, and
// removes what its worker may have made by then.
func TestARemovalEndsTheStartItRaces(t *testing.T) {
	b := newSignInBed(t)
	reached := make(chan struct{})
	b.creating = func(ctx context.Context) {
		close(reached)
		<-ctx.Done()
	}
	started := make(chan error, 1)
	spec := b.spec()
	go func() {
		_, err := b.signs.StartSignIn(t.Context(), signInMember, "lgn-1", spec, time.Now().Add(20*time.Minute))
		started <- err
	}()
	<-reached
	if err := b.signs.RemoveSignIn(t.Context(), signInMember, "lgn-1", signInKeyOf1); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err == nil {
		t.Error("the start passed although its sign-in was removed")
	}
	if len(b.running()) != 0 || len(b.recorded()) != 0 || slices.Contains(b.took(), "boot") {
		t.Errorf("after the removal %v runs, %+v is written down and the steps were %v", b.running(), b.recorded(), b.took())
	}
}

// A sign-in whose create never left has no VM, so its worker is not asked.
func TestASignInThatNeverLeftIsForgotten(t *testing.T) {
	b := newSignInBed(t)
	b.lose = map[string]int{"hold": signInTries}
	if _, err := b.signs.StartSignIn(t.Context(), signInMember, "lgn-1", b.spec(), time.Now().Add(20*time.Minute)); err == nil {
		t.Fatal("a start with no worker passed")
	}
	b.down, b.steps = errors.New("the worker is out of reach"), nil
	if err := b.signs.RemoveSignIn(t.Context(), signInMember, "lgn-1", signInKeyOf1); err != nil {
		t.Fatal(err)
	}
	if len(b.recorded()) != 0 || slices.Contains(b.took(), "destroy w1") {
		t.Errorf("after the removal %+v is written down and the steps were %v", b.recorded(), b.took())
	}
}

// dialedStreams is the streams of a controller whose workers' connections
// are made up, as workerSessions dials through them.
type dialedStreams struct {
	sessionStreams
	real *workerStreams[*streamTestConn]
}

func (d dialedStreams) DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error) {
	return d.real.DialGuest(ctx, run, generation, port)
}

// realStreams is s's streams as a controller that starts opens them, over
// what b stored, with made-up connections.
func (b *signInBed) realStreams(s *workerSessions, homes *streamTestHomes, links map[string]*streamTestConn) *workerStreams[*streamTestConn] {
	b.t.Helper()
	streams, err := newWorkerStreams(b.dir, filepath.Join(b.dir, "streams"), homes,
		func(_ context.Context, worker string) (*streamTestConn, bool, error) {
			return links[worker], false, nil
		},
		func(session string, generation int64) (string, error) {
			r, err := s.made(session, generation)
			return r.Worker, err
		}, s.servedSpec, s.handed)
	if err != nil {
		b.t.Fatal(err)
	}
	return streams
}

// The runtime's streams into a sign-in's VM go over the controller's own
// routes to the worker and the generation its create was made on, and to
// no other. The route stands until the worker answered that the VM is
// gone, and nothing is left of it then, also for a restarted controller.
func TestASignInsStreamsGoToItsOwnWorkerUntilItIsRemoved(t *testing.T) {
	b := newSignInBed(t)
	ctx := t.Context()
	links := map[string]*streamTestConn{"w1": {name: "w1"}, "w2": {name: "w2"}}
	homes := &streamTestHomes{}
	s := &workerSessions{workers: &workers[*sshd.HostConn]{placer: b.placer}}
	streams := b.realStreams(s, homes, links)
	s.streams = dialedStreams{real: streams}
	hosts := workerHosts{s: s}
	var reached, forgotten []string
	hosts.OnSignIns(func(name string, host domain.HostID, generation int64) runtime.ID {
		reached = append(reached, madeKey(name+" on "+string(host), generation))
		return runtime.ID("vm:" + name)
	}, func(name string) { forgotten = append(forgotten, name) })
	b.signs.streams, b.signs.routes = streams, s.signInRoutes.Load

	if _, err := b.signs.StartSignIn(ctx, signInMember, "lgn-1", b.spec(), time.Now().Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	name := b.recorded()[0].Name
	if want := []string{madeKey(name+" on w1", 1)}; !slices.Equal(reached, want) {
		t.Errorf("the runtime was told of %v, want %v", reached, want)
	}
	if got, want := homes.took(), []string{"stop " + name, "start " + name + " uid 1000 shares 1"}; !slices.Equal(got, want) {
		t.Errorf("the home's unit was asked %v, want %v", got, want)
	}
	at := vm.HostRun{Run: name, Host: "w1", Generation: 1}
	dialed := func(when string) {
		t.Helper()
		before := len(links["w1"].opened)
		if _, err := hosts.DialGuest(ctx, at, 1024); !errors.Is(err, errStreamTestOpen) {
			t.Fatalf("%s a stream into the VM = %v", when, err)
		}
		if len(links["w1"].opened) != before+1 || len(links["w2"].opened) != 0 {
			t.Fatalf("%s w1 was asked for %d streams and w2 for %d", when, len(links["w1"].opened)-before, len(links["w2"].opened))
		}
		var target hosttunnel.Target
		if err := json.Unmarshal(links["w1"].opened[before], &target); err != nil || target != (hosttunnel.Target{RunID: name, Generation: 1, Port: 1024}) {
			t.Fatalf("%s w1 was asked for %+v, %v", when, target, err)
		}
	}
	dialed("once it started")
	for _, other := range []vm.HostRun{
		{Run: name, Host: "w2", Generation: 1},
		{Run: name, Host: "w1", Generation: 2},
		{Run: name, Generation: 1},
	} {
		asked := len(links["w1"].opened)
		if _, err := hosts.DialGuest(ctx, other, 1024); err == nil || errors.Is(err, errStreamTestOpen) {
			t.Errorf("a stream into %+v = %v", other, err)
		}
		if len(links["w1"].opened) != asked || len(links["w2"].opened) != 0 {
			t.Errorf("for %+v w1 was asked for %d streams and w2 for %d", other, len(links["w1"].opened)-asked, len(links["w2"].opened))
		}
	}

	// What the VM opens is carried from its own worker, at its generation.
	if _, err := streams.routed(ctx, links["w1"], name, 1); err != nil {
		t.Errorf("a stream of the VM from its worker = %v", err)
	}
	if _, err := streams.routed(ctx, links["w2"], name, 1); err == nil {
		t.Error("a stream of the VM from another worker is carried")
	}
	if _, err := streams.routed(ctx, links["w1"], name, 2); err == nil {
		t.Error("a stream of another generation is carried")
	}

	b.down = errors.New("the worker is out of reach")
	if err := b.signs.RemoveSignIn(ctx, signInMember, "lgn-1", signInKeyOf1); err == nil || len(forgotten) != 0 || len(homes.took()) != 0 {
		t.Fatalf("a removal its worker did not answer = %v, with %v forgotten", err, forgotten)
	}
	dialed("after a removal that failed")
	b.down = nil
	if err := b.signs.RemoveSignIn(ctx, signInMember, "lgn-1", signInKeyOf1); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(forgotten, []string{name}) || !slices.Equal(homes.took(), []string{"stop " + name}) {
		t.Errorf("after the removal the runtime forgot %v", forgotten)
	}
	asked := len(links["w1"].opened)
	if _, err := hosts.DialGuest(ctx, at, 1024); !errors.Is(err, hosttunnel.ErrNoRoute) || len(links["w1"].opened) != asked {
		t.Errorf("a stream into the VM after its removal = %v", err)
	}
	if _, err := streams.routed(ctx, links["w1"], name, 1); err == nil {
		t.Error("a stream of the VM is carried after its removal")
	}
	if left := b.realStreams(s, homes, links).routes; len(left) != 0 {
		t.Errorf("a restarted controller finds the routes %v", left)
	}
}

// A stream into a session's sandbox is asked of the session's own record
// with the worker and generation the runtime names, and dialed at them.
func TestASessionsStreamsAreDialedAtTheSandboxTheRuntimeNames(t *testing.T) {
	c := newRunningLinkCase(t)
	hosts := c.e.s.hosts().(workerHosts)
	type dial struct {
		at   vm.HostRun
		port uint32
	}
	var dials []dial
	hosts.Dial = func(_ context.Context, worker string, run domain.RunID, generation int64, port uint32) (net.Conn, error) {
		dials = append(dials, dial{vm.HostRun{Run: string(run), Host: domain.HostID(worker), Generation: generation}, port})
		return nil, errStreamTestOpen
	}
	at := vm.HostRun{Run: c.id, Host: "w0", Generation: 1}
	for _, other := range []vm.HostRun{{Run: c.id, Host: "w1", Generation: 1}, {Run: c.id, Host: "w0", Generation: 2}} {
		if _, err := hosts.DialGuest(c.ctx, other, 1024); err == nil || len(dials) != 0 {
			t.Errorf("a stream into %+v = %v, with %+v dialed", other, err, dials)
		}
	}
	if _, err := hosts.DialGuest(c.ctx, at, 1024); !errors.Is(err, errStreamTestOpen) || !slices.Equal(dials, []dial{{at, 1024}}) {
		t.Errorf("a stream into %+v = %v, with %+v dialed", at, err, dials)
	}
}

// A removal whose home does not stop is not done: the attempt stays
// written down and each later one asks the home to stop again, by the
// same controller and by one that started since. Nothing is left of the
// home and its route once one passes.
func TestARemovalStopsTheHomeHoweverOftenThatFails(t *testing.T) {
	for name, restarted := range map[string]bool{"the same controller": false, "a restarted controller": true} {
		t.Run(name, func(t *testing.T) {
			b := newSignInBed(t)
			ctx := t.Context()
			homes := &streamTestHomes{}
			s := &workerSessions{workers: &workers[*sshd.HostConn]{placer: b.placer}}
			streams := b.realStreams(s, homes, nil)
			b.signs.streams = streams
			if _, err := b.signs.StartSignIn(ctx, signInMember, "lgn-1", b.spec(), time.Now().Add(20*time.Minute)); err != nil {
				t.Fatal(err)
			}
			key := b.recorded()[0].Name
			stop := []string{"stop " + key}
			route := filepath.Join(b.dir, "streams", key+routeSuffix)
			homes.took()

			homes.failStop = errors.New("made-up failure")
			for try := range 2 {
				err := b.signs.RemoveSignIn(ctx, signInMember, "lgn-1", signInKeyOf1)
				asked := homes.took()
				if !errors.Is(err, homes.failStop) || !slices.Equal(asked, stop) || len(b.recorded()) != 1 {
					t.Fatalf("removal %d whose home did not stop = %v, after %v, with %d attempts written down", try+1, err, asked, len(b.recorded()))
				}
				if _, err = os.Stat(route); err != nil {
					t.Fatalf("after removal %d the route of a home that may run: %v", try+1, err)
				}
				if restarted {
					streams = b.realStreams(s, homes, nil)
					b.signs.streams = streams
				}
			}

			homes.failStop = nil
			if err := b.signs.RemoveSignIn(ctx, signInMember, "lgn-1", signInKeyOf1); err != nil {
				t.Fatal(err)
			}
			if asked := homes.took(); !slices.Equal(asked, stop) || len(b.recorded()) != 0 || len(streams.routes) != 0 {
				t.Errorf("the removal went %v and left %d attempts and the routes %v", asked, len(b.recorded()), streams.routes)
			}
			if _, err := os.Stat(route); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the stored route after the removal: %v", err)
			}
			if left := b.realStreams(s, homes, nil).routes; len(left) != 0 {
				t.Errorf("a restarted controller finds the routes %v", left)
			}
		})
	}
}
