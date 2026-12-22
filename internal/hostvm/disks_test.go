package hostvm

import (
	"context"
	"errors"
	"fmt"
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
		"a cache as well":     func(h *hostpb.HostSpec) { h.Cache = true },
		"a home as well":      func(h *hostpb.HostSpec) { h.Home = []*hostpb.HomeShare{{Target: "/home/aether"}} },
		"another session":     func(h *hostpb.HostSpec) { h.Env = []string{"AETHER_RUN_ID=run-ffffffffff"} },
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
