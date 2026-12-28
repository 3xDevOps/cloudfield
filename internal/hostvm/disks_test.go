package hostvm

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

const disksTeam = teamkey.Key("tdiskteamaaa2")

// specEngine keeps the spec of every create it is asked for.
type specEngine struct {
	*fakeEngine
	specs []runtime.Spec
}

func (e *specEngine) Create(ctx context.Context, spec runtime.Spec) error {
	e.specs = append(e.specs, spec)
	return e.fakeEngine.Create(ctx, spec)
}

// fakeDisks answers every binding with bound and err, and keeps what it
// was asked.
type fakeDisks struct {
	bound Bound
	err   error
	asked []Binding
}

func (f *fakeDisks) Bound(_ context.Context, b Binding) (Bound, error) {
	f.asked = append(f.asked, b)
	return f.bound, f.err
}

type disksFixture struct {
	t      *testing.T
	dir    string
	engine *specEngine
	teams  *Teams
	seq    int64
}

func newDisksFixture(t *testing.T) *disksFixture {
	f := &disksFixture{t: t, dir: t.TempDir(), engine: &specEngine{fakeEngine: &fakeEngine{vms: map[string]*vm.VM{}}}}
	wide := roomy
	wide.MemoryAvailableBytes = wide.MemoryFloorBytes + 40*wide.StartMemoryBytes
	f.teams = NewTeams(f.engine, &fakeEgress{lists: map[string]*hostpb.EgressRequest{}}, nil, func() scheduler.MachineStatus { return wide }, f.dir,
		func(context.Context) (teamkey.Key, error) { return disksTeam, nil }, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = f.teams.Close() })
	return f
}

// own is a folder of the team's own on the machine, which exists.
func (f *disksFixture) own(team teamkey.Key, parts ...string) string {
	f.t.Helper()
	p := filepath.Join(append([]string{f.dir, "teams", team.String()}, parts...)...)
	if err := os.MkdirAll(p, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// create admits and asks for the VM of run at generation 1 under ctx.
func (f *disksFixture) create(ctx context.Context, run string, spec *hostpb.HostSpec) *hostpb.CallReply {
	f.t.Helper()
	call := func(req *hostpb.CallRequest) *hostpb.CallReply {
		f.seq++
		req.OpId, req.RunId, req.Generation, req.Seq = fmt.Sprintf("op-%d", f.seq), run, 1, f.seq
		reply, err := f.teams.Call(ctx, req)
		if err != nil {
			f.t.Fatal(err)
		}
		return reply
	}
	admitted := call(&hostpb.CallRequest{Op: "admit"})
	if admitted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("admit = %v", admitted)
	}
	return call(&hostpb.CallRequest{Op: "create", Spec: spec, Reservation: admitted.GetReservation()})
}

func diskSpec(run string) *hostpb.HostSpec {
	h := hostSpec(run)
	h.StateDisk = true
	h.Checkouts = []*hostpb.CheckoutStage{{
		PackDigest: "sha256:" + strings.Repeat("ab", 32), Commit: strings.Repeat("cd", 20), Branch: "trial/work",
		Target: "/workspace", Uid: 1000, Gid: 1000, BaseBranch: "main",
	}}
	return h
}

func TestAVMOnDisksIsRefusedWhereNoDisksAreBound(t *testing.T) {
	const run = "run-disksnone"
	f := newDisksFixture(t)
	if err := f.teams.Takes(run, 1, diskSpec(run)); err == nil || !strings.Contains(err.Error(), "does not take a VM with checkouts yet") {
		t.Errorf("Takes = %v", err)
	}
	r := f.create(Stated(t.Context(), "create-1"), run, diskSpec(run))
	if r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "does not take a VM with checkouts yet") {
		t.Errorf("create = %v", r)
	}
	// A host that keeps no teams apart binds none either.
	plain := newFixture(t)
	if r = plain.call(run, "create", diskSpec(run)); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "does not take a VM with checkouts yet") {
		t.Errorf("create on a plain host = %v", r)
	}
	if got := append(f.engine.called(), plain.engine.called()...); len(got) != 0 {
		t.Errorf("engine calls = %v", got)
	}
}

func TestACreateOnDisksGetsExactlyTheDisksBoundToIt(t *testing.T) {
	const run = "run-disksbound"
	f := newDisksFixture(t)
	disks := &fakeDisks{bound: Bound{
		Checkout: f.own(disksTeam, "disks", "checkouts", run), State: f.own(disksTeam, "disks", "state", run), StateTarget: "/var/lib/state",
	}}
	f.teams.BindDisks(disks)
	spec := diskSpec(run)
	if err := f.teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}

	const unstated = "run-disksunstated"
	r := f.create(t.Context(), unstated, diskSpec(unstated))
	if r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "only under a create statement") {
		t.Errorf("a create under no statement = %v", r)
	}
	if len(disks.asked) != 0 || len(f.engine.called()) != 0 {
		t.Fatalf("a create under no statement asked for disks %v and made %v", disks.asked, f.engine.called())
	}

	if r = f.create(Stated(t.Context(), "create-7"), run, spec); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if len(disks.asked) != 1 {
		t.Fatalf("asked for disks %d times", len(disks.asked))
	}
	b := disks.asked[0]
	if b.Team != disksTeam || b.Run != run || b.Generation != 1 || b.Create != "create-7" || !proto.Equal(b.Checkout, spec.GetCheckouts()[0]) {
		t.Errorf("binding = %+v", b)
	}
	if len(f.engine.specs) != 1 {
		t.Fatalf("made %d VMs", len(f.engine.specs))
	}
	made := f.engine.specs[0]
	if made.CreationKey != disksTeam.String()+"-"+run || made.WorktreeHostPath != disks.bound.Checkout || made.WorktreeMountPath != "/workspace" {
		t.Errorf("made %s with the checkout %s at %s", made.CreationKey, made.WorktreeHostPath, made.WorktreeMountPath)
	}
	settings := filepath.Join(f.dir, "session-settings", "managed-settings.json")
	want := []runtime.Mount{
		{HostPath: disks.bound.State, Subpath: "0", ContainerPath: "/var/lib/state", Kind: runtime.MountState},
		{HostPath: disks.bound.State, ContainerPath: "/tmp", Kind: runtime.MountScratch},
		{HostPath: settings, ContainerPath: "/etc/claude-code/managed-settings.d/cloudfield.json", ReadOnly: true, Kind: runtime.MountRootFile},
	}
	for _, target := range []string{"/opt/cloudfield/cloudfield-server", "/opt/cloudfield/cloudfield-server", "/usr/local/bin/cloudfield-internal", "/usr/local/bin/cloudfield-internal", "/usr/local/bin/sudo"} {
		want = append(want, runtime.Mount{HostPath: disks.bound.State, ContainerPath: target, ReadOnly: true, Kind: runtime.MountServerBinary})
	}
	if !slices.Equal(made.Mounts, want) {
		t.Errorf("mounts = %+v, want %+v", made.Mounts, want)
	}
	if kept, err := os.ReadFile(settings); err != nil || string(kept) != `{"cleanupPeriodDays":3650}` {
		t.Errorf("the managed settings this machine keeps = %q, %v", kept, err)
	}
}

func TestDisksThatAreNotTheTeamsOwnRefuseTheCreate(t *testing.T) {
	f := newDisksFixture(t)
	disks := &fakeDisks{}
	f.teams.BindDisks(disks)
	checkout, state := f.own(disksTeam, "disks", "checkout"), f.own(disksTeam, "disks", "state")
	other := f.own("tdiskteambbb2", "disks", "checkout")
	for i, c := range []struct {
		name  string
		bound Bound
		err   error
	}{
		{"the disks are not ready", Bound{}, errors.New("not ready at " + checkout)},
		{"another team's checkout", Bound{Checkout: other, State: state, StateTarget: "/state"}, nil},
		{"a state disk outside the teams", Bound{Checkout: checkout, State: f.dir, StateTarget: "/state"}, nil},
		{"the team's folder itself", Bound{Checkout: f.own(disksTeam), State: state, StateTarget: "/state"}, nil},
		{"a path that climbs out", Bound{Checkout: checkout + "/../../../tdiskteambbb2/disks/checkout", State: state, StateTarget: "/state"}, nil},
		{"a relative path", Bound{Checkout: "disks/checkout", State: state, StateTarget: "/state"}, nil},
		{"one directory for both", Bound{Checkout: checkout, State: checkout, StateTarget: "/state"}, nil},
		{"state inside the checkout", Bound{Checkout: checkout, State: f.own(disksTeam, "disks", "checkout", "state"), StateTarget: "/state"}, nil},
		{"no state target", Bound{Checkout: checkout, State: state}, nil},
		{"a state target in the checkout", Bound{Checkout: checkout, State: state, StateTarget: "/workspace/state"}, nil},
		{"a state target over the checkout", Bound{Checkout: checkout, State: state, StateTarget: "/"}, nil},
	} {
		disks.bound, disks.err = c.bound, c.err
		run := fmt.Sprintf("run-disksbad%d", i)
		r := f.create(Stated(t.Context(), "create-1"), run, diskSpec(run))
		if r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "holds no disks bound to the create") {
			t.Errorf("%s: create = %v", c.name, r)
		}
		if strings.Contains(r.GetError(), f.dir) {
			t.Errorf("%s: the refusal names a path of this machine: %s", c.name, r.GetError())
		}
	}
	if got := f.engine.called(); len(got) != 0 {
		t.Errorf("engine calls = %v", got)
	}
}

func TestOnlyOneCheckoutWithAStateDiskIsTakenOnDisks(t *testing.T) {
	const run = "run-disksshape"
	f := newDisksFixture(t)
	f.teams.BindDisks(&fakeDisks{})
	for name, change := range map[string]func(*hostpb.HostSpec){
		"no state disk":       func(h *hostpb.HostSpec) { h.StateDisk = false },
		"no checkout":         func(h *hostpb.HostSpec) { h.Checkouts = nil },
		"two checkouts":       func(h *hostpb.HostSpec) { h.Checkouts = append(h.Checkouts, h.Checkouts[0]) },
		"a pack by name":      func(h *hostpb.HostSpec) { h.Checkouts[0].PackDigest = "pack-1" },
		"a branch for a base": func(h *hostpb.HostSpec) { h.Checkouts[0].Commit = "main" },
		"no branch":           func(h *hostpb.HostSpec) { h.Checkouts[0].Branch = "" },
		"a relative target":   func(h *hostpb.HostSpec) { h.Checkouts[0].Target = "workspace" },
		"an unclean target":   func(h *hostpb.HostSpec) { h.Checkouts[0].Target = "/workspace/../etc" },
		"another owner":       func(h *hostpb.HostSpec) { h.Checkouts[0].Uid = 0 },
		"a home as well":      func(h *hostpb.HostSpec) { h.Home = []*hostpb.HomeShare{{Target: "/home/cloudfield"}} },
		"another session":     func(h *hostpb.HostSpec) { h.Env = []string{"CLOUDFIELD_RUN_ID=run-ffffffffff"} },
	} {
		spec := diskSpec(run)
		change(spec)
		if err := f.teams.Takes(run, 1, spec); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if err := f.teams.Takes(run, 1, hostSpec(run)); err != nil {
		t.Errorf("a VM with no disks: %v", err)
	}
}

// fakeStreams keeps what it was asked to carry and to end.
type fakeStreams struct {
	err      error
	bindings []Binding
	sockets  []map[uint32]string
	ended    []string
}

func (f *fakeStreams) Listen(_ context.Context, b Binding, sockets map[uint32]string) error {
	f.bindings, f.sockets = append(f.bindings, b), append(f.sockets, sockets)
	return f.err
}

func (f *fakeStreams) Unlisten(_ context.Context, team teamkey.Key, run string, generation int64) error {
	f.ended = append(f.ended, fmt.Sprintf("%s/%s/%d", team, run, generation))
	return nil
}

// streamSpec is diskSpec with a home, one part of each kind, and two
// sockets, one of them also on a loopback port.
func streamSpec(run string) *hostpb.HostSpec {
	h := diskSpec(run)
	h.Home = []*hostpb.HomeShare{
		{Target: "/home/agent"},
		{Target: "/home/agent/.gitconfig", ReadOnly: true},
		{Target: "/home/agent/.cache", Overlay: true},
		{Target: "/home/agent/.login.json", Pinned: true},
	}
	h.Sockets = []*hostpb.GuestSocket{
		{Port: 1025, Path: "/run/cloudfield/coord3.sock"},
		{Port: 47630, Path: "/run/cloudfield-omp/broker.sock", Loopback: true},
	}
	return h
}

func (f *disksFixture) bound(run string) *fakeDisks {
	disks := &fakeDisks{bound: Bound{
		Checkout: f.own(disksTeam, "disks", "checkouts", run), State: f.own(disksTeam, "disks", "state", run), StateTarget: "/var/lib/state",
	}}
	f.teams.BindDisks(disks)
	return disks
}

func TestAHomeAndSocketsAreRefusedWhereNoStreamsAreBound(t *testing.T) {
	const run = "run-streamsnone"
	f := newDisksFixture(t)
	f.bound(run)
	for name, spec := range map[string]*hostpb.HostSpec{
		"a home":  func() *hostpb.HostSpec { h := streamSpec(run); h.Sockets = nil; return h }(),
		"sockets": func() *hostpb.HostSpec { h := streamSpec(run); h.Home = nil; return h }(),
	} {
		want := "does not take a VM with " + name + " yet"
		if err := f.teams.Takes(run, 1, spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Takes = %v", name, err)
		}
		if r := f.create(Stated(t.Context(), "create-1"), run, spec); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), want) {
			t.Errorf("%s: create = %v", name, r)
		}
	}
	if len(f.engine.specs) != 0 {
		t.Errorf("made %d VMs", len(f.engine.specs))
	}
}

func TestACreateWithAHomeAndSocketsReachesItsControllerByStreams(t *testing.T) {
	const run = "run-streamsbound"
	f := newDisksFixture(t)
	disks := f.bound(run)
	streams := &fakeStreams{}
	f.teams.BindStreams(streams)
	spec := streamSpec(run)
	if err := f.teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}
	if r := f.create(Stated(t.Context(), "create-7"), run, spec); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	root := filepath.Join(f.dir, "teams", disksTeam.String(), "streams", run, "1")
	coord, broker, files := filepath.Join(root, "1025", "coord3.sock"), filepath.Join(root, "47630", "broker.sock"), filepath.Join(root, "1023", "home.sock")
	if len(streams.bindings) != 1 || streams.bindings[0].Team != disksTeam || streams.bindings[0].Run != run ||
		streams.bindings[0].Generation != 1 || streams.bindings[0].Create != "create-7" {
		t.Fatalf("listened for %+v", streams.bindings)
	}
	if want := map[uint32]string{1025: coord, 47630: broker, 1023: files}; !maps.Equal(streams.sockets[0], want) {
		t.Errorf("sockets = %v, want %v", streams.sockets[0], want)
	}
	made := f.engine.specs[0]
	want := []runtime.Mount{
		{HostPath: coord, ContainerPath: "/run/cloudfield/coord3.sock"},
		{HostPath: filepath.Dir(broker), ContainerPath: "/run/cloudfield-omp", Port: 47630},
		{HostPath: files, ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome},
		{HostPath: files, ContainerPath: "/home/agent/.gitconfig", ReadOnly: true, Kind: runtime.MountRemoteHome},
		{HostPath: files, ContainerPath: "/home/agent/.cache", Kind: runtime.MountRemoteOverlay},
		{HostPath: files, ContainerPath: "/home/agent/.login.json", Kind: runtime.MountRemotePinned},
	}
	if len(made.Mounts) != 8+len(want) || !slices.Equal(made.Mounts[8:], want) {
		t.Errorf("mounts = %+v, want the machine's own eight mounts and then %+v", made.Mounts, want)
	}
	if made.WorktreeHostPath != disks.bound.Checkout {
		t.Errorf("the checkout is %s", made.WorktreeHostPath)
	}

	f.seq++
	reply, err := f.teams.Call(t.Context(), &hostpb.CallRequest{OpId: fmt.Sprintf("op-%d", f.seq), RunId: run, Generation: 1, Seq: f.seq, Op: "destroy"})
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("destroy = %v, %v", reply, err)
	}
	if want := []string{disksTeam.String() + "/" + run + "/1"}; !slices.Equal(streams.ended, want) {
		t.Errorf("ended the streams of %v, want %v", streams.ended, want)
	}
}

func TestStreamsTheEngineWouldReadAnotherWayRefuseTheCreate(t *testing.T) {
	f := newDisksFixture(t)
	streams := &fakeStreams{}
	f.teams.BindStreams(streams)
	i := 0
	for name, change := range map[string]func(*hostpb.HostSpec){
		"the file service's port":        func(h *hostpb.HostSpec) { h.Sockets[0].Port = 1023 },
		"the helper's port":              func(h *hostpb.HostSpec) { h.Sockets[0].Port = 1024 },
		"the git service's port":         func(h *hostpb.HostSpec) { h.Sockets[0].Port = 1100 },
		"no port":                        func(h *hostpb.HostSpec) { h.Sockets[0].Port = 0 },
		"one port twice":                 func(h *hostpb.HostSpec) { h.Sockets[1].Port = 1025 },
		"a loopback port over 65535":     func(h *hostpb.HostSpec) { h.Sockets[1].Port = 70000 },
		"a relative socket":              func(h *hostpb.HostSpec) { h.Sockets[0].Path = "run/coord3.sock" },
		"a socket that climbs":           func(h *hostpb.HostSpec) { h.Sockets[0].Path = "/run/../etc/coord3.sock" },
		"a socket at the root":           func(h *hostpb.HostSpec) { h.Sockets[0].Path = "/coord3.sock" },
		"a relative home":                func(h *hostpb.HostSpec) { h.Home[0].Target = "home/agent" },
		"a home over the root":           func(h *hostpb.HostSpec) { h.Home[0].Target = "/" },
		"a read-only overlay":            func(h *hostpb.HostSpec) { h.Home[2].ReadOnly = true },
		"a read-only pinned file":        func(h *hostpb.HostSpec) { h.Home[3].ReadOnly = true },
		"an overlay that is also pinned": func(h *hostpb.HostSpec) { h.Home[2].Pinned = true },
	} {
		i++
		run := fmt.Sprintf("run-streamsbad%d", i)
		f.bound(run)
		spec := streamSpec(run)
		change(spec)
		if err := f.teams.Takes(run, 1, spec); err == nil {
			t.Errorf("%s: taken", name)
		}
		if r := f.create(Stated(t.Context(), "create-1"), run, spec); r.GetStatus() != hostcall.StatusRefused {
			t.Errorf("%s: create = %v", name, r)
		}
	}
	if len(streams.bindings) != 0 || len(f.engine.specs) != 0 {
		t.Errorf("listened %d times and made %d VMs", len(streams.bindings), len(f.engine.specs))
	}
}

func TestStreamsThatDoNotListenRefuseTheCreate(t *testing.T) {
	const run = "run-streamsdown"
	f := newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{err: errors.New("no room under " + f.dir)})
	r := f.create(Stated(t.Context(), "create-1"), run, streamSpec(run))
	if r.GetStatus() != hostcall.StatusRefused || strings.Contains(r.GetError(), f.dir) {
		t.Errorf("create = %v; want a refusal that names no path of this machine", r)
	}
	if len(f.engine.specs) != 0 {
		t.Errorf("made %d VMs", len(f.engine.specs))
	}
}

// A create refused while its session has no VM ends the streams it had
// listen. One asked again for a VM that exists keeps them.
func TestOnlyARefusedCreateWithNoVMEndsItsStreams(t *testing.T) {
	const run = "run-streamsrefused"
	f := newDisksFixture(t)
	f.bound(run)
	streams := &fakeStreams{}
	f.teams.BindStreams(streams)
	ctx := Stated(t.Context(), "create-1")
	call := func(req *hostpb.CallRequest) *hostpb.CallReply {
		t.Helper()
		f.seq++
		req.OpId, req.RunId, req.Generation, req.Seq = fmt.Sprintf("op-%d", f.seq), run, 1, f.seq
		reply, err := f.teams.Call(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if r := call(&hostpb.CallRequest{Op: "create", Spec: streamSpec(run), Reservation: []byte("not a reservation")}); r.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a create with no room admitted = %v", r)
	}
	ended := []string{disksTeam.String() + "/" + run + "/1"}
	if len(streams.bindings) != 1 || !slices.Equal(streams.ended, ended) || len(f.engine.specs) != 0 {
		t.Fatalf("listened %d times, ended %v, made %d VMs; want the refused create's streams ended", len(streams.bindings), streams.ended, len(f.engine.specs))
	}
	if r := f.create(ctx, run, streamSpec(run)); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if r := f.create(ctx, run, streamSpec(run)); r.GetStatus() == hostcall.StatusDone && len(f.engine.specs) != 1 {
		t.Fatalf("a second create made another VM: %v", r)
	}
	if !slices.Equal(streams.ended, ended) {
		t.Errorf("ended %v; want the streams of the VM that exists kept", streams.ended)
	}
}

// A VM on disks gets a cache that is this one create's own: its pool is
// named by the team, the session and the generation, and it is published
// to nobody. A machine that binds no disks takes no cache.
func TestACacheOnDisksIsTheCreatesOwn(t *testing.T) {
	const run = "run-diskscache"
	f := newDisksFixture(t)
	spec := diskSpec(run)
	spec.Cache = true
	if err := f.teams.Takes(run, 1, spec); err == nil || !strings.Contains(err.Error(), "does not take a VM with") {
		t.Fatalf("Takes with no disks bound = %v", err)
	}
	f.bound(run)
	if r := f.create(Stated(t.Context(), "create-1"), run, spec); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	made := f.engine.specs[0]
	want := runtime.Mount{HostPath: filepath.Join(f.dir, "teams", disksTeam.String(), "caches", run, "1"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	if !made.CacheUnpublished || !slices.Contains(made.Mounts, want) {
		t.Errorf("unpublished %v, mounts %+v; want the unpublished cache %+v", made.CacheUnpublished, made.Mounts, want)
	}
}
