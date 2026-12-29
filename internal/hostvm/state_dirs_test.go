package hostvm

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

func stateDirSpec(run string) *hostpb.HostSpec {
	h := streamSpec(run)
	h.Home = []*hostpb.HomeShare{{Target: "/home/cloudfield"}, {Target: "/home/cloudfield/.local/share/omp/plugins"}}
	h.StateDirs = []*hostpb.StateDir{
		{Name: "0", Target: "/home/cloudfield/.local/share/omp", After: 1},
		{Name: "2", Target: "/home/cloudfield/.copilot", Seed: []string{"config.json"}, After: 1},
	}
	return h
}

// Each directory of the state disk is mounted at the agent's own path,
// after the home it is in and before the part of the home that goes over
// it, with the files the boot copies into it.
func TestStateDirectoriesAreMountedInTheOrderOfTheHome(t *testing.T) {
	const run = "run-statedirs"
	f := newDisksFixture(t)
	disks := f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	f.teams.BindStateDirs()
	spec := stateDirSpec(run)
	if err := f.teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}
	if r := f.create(Stated(t.Context(), "create-1"), run, spec); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	state := disks.bound.State
	var got []runtime.Mount
	for _, m := range f.engine.specs[0].Mounts {
		switch m.Kind {
		case runtime.MountState, runtime.MountSeed, runtime.MountRemoteHome:
			m.HostPath = map[bool]string{true: "state", false: "home"}[m.HostPath == state]
			got = append(got, m)
		}
	}
	want := []runtime.Mount{
		{HostPath: "state", Subpath: "0", ContainerPath: "/var/lib/state", Kind: runtime.MountState},
		{HostPath: "home", ContainerPath: "/home/cloudfield", Kind: runtime.MountRemoteHome},
		{HostPath: "state", Subpath: filepath.Join("0", "0"), ContainerPath: "/home/cloudfield/.local/share/omp", Kind: runtime.MountState},
		{HostPath: "state", Subpath: filepath.Join("0", "2"), ContainerPath: "/home/cloudfield/.copilot", Kind: runtime.MountState},
		{HostPath: "state", ContainerPath: "/home/cloudfield/.copilot/config.json", Kind: runtime.MountSeed},
		{HostPath: "home", ContainerPath: "/home/cloudfield/.local/share/omp/plugins", Kind: runtime.MountRemoteHome},
	}
	if len(got) != len(want) {
		t.Fatalf("mounts = %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("mount %d = %+v; want %+v", i, got[i], want[i])
		}
	}
}

func TestAStateDirectoryIsOnlyInsideTheHome(t *testing.T) {
	const run = "run-statedirsbad"
	f := newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	f.teams.BindStateDirs()
	for name, change := range map[string]func(h *hostpb.HostSpec, d *hostpb.StateDir){
		"outside the home":     func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Target = "/etc" },
		"the home itself":      func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Target = "/home/cloudfield" },
		"an unclean target":    func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Target = "/home/cloudfield/../root" },
		"a name that climbs":   func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Name = "../0" },
		"a name twice":         func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Name = "0" },
		"one inside another":   func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Target = "/home/cloudfield/.local/share/omp/db" },
		"a seed that climbs":   func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.Seed = []string{"../../.ssh/id"} },
		"after no such part":   func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.After = 3 },
		"before the one ahead": func(_ *hostpb.HostSpec, d *hostpb.StateDir) { d.After = 0 },
		"too many": func(h *hostpb.HostSpec, _ *hostpb.StateDir) {
			h.StateDirs = append(h.StateDirs, make([]*hostpb.StateDir, maxStateDirs)...)
		},
	} {
		spec := stateDirSpec(run)
		change(spec, spec.StateDirs[1])
		if err := f.teams.Takes(run, 1, spec); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// Only a machine that was told to takes the list. Any other refuses the VM
// before it is made, at the admission and at the create.
func TestStateDirectoriesAreRefusedWhereNotBound(t *testing.T) {
	const run = "run-statedirsoff"
	f := newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	spec := stateDirSpec(run)
	if err := f.teams.Takes(run, 1, spec); err == nil || !strings.Contains(err.Error(), "directories of a state disk") {
		t.Errorf("Takes = %v; want a refusal of the directories", err)
	}
	if r := f.create(Stated(t.Context(), "create-1"), run, spec); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "directories of a state disk") {
		t.Errorf("create = %v; want a refusal of the directories", r)
	}
	if len(f.engine.specs) != 0 {
		t.Errorf("made %d VMs", len(f.engine.specs))
	}
	spec.StateDirs = nil
	if err := f.teams.Takes(run, 1, spec); err != nil {
		t.Errorf("the same VM without the list: %v", err)
	}
}

// How often a VM was woken is told only by a machine that takes the list.
func TestOnlyAJoinedMachineTellsAVMsWake(t *testing.T) {
	t.Parallel()
	for _, joined := range []bool{false, true} {
		s := &Service{stateDirs: joined}
		if got, want := s.vmState(vm.VM{Key: "run-a", WakeCount: 4}).GetWake(), map[bool]uint64{true: 4}[joined]; got != want {
			t.Errorf("joined %v: wake %d; want %d", joined, got, want)
		}
	}
}
