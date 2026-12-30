package hostvm

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// Only a machine that was told to takes a saved environment, and it starts
// the VM from its own copy, never from the name it was sent.
func TestASavedEnvironmentIsTheMachinesOwnCopy(t *testing.T) {
	const run = "run-environment"
	digest := strings.Repeat("ab", 32)
	spec := func(digest string) *hostpb.HostSpec {
		h := streamSpec(run)
		h.Image, h.ImageDigest = "cloudfield/member-one:1", digest
		return h
	}
	f := newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	if err := f.teams.Takes(run, 1, spec(digest)); err == nil || !strings.Contains(err.Error(), "staged by its digest") {
		t.Errorf("Takes where not bound = %v; want a refusal", err)
	}
	f = newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	f.teams.BindEnvironments()
	for _, bad := range []string{"../" + digest, strings.ToUpper(digest), "sha256:" + digest} {
		if err := f.teams.Takes(run, 1, spec(bad)); err == nil {
			t.Errorf("Takes of digest %q = nil; want a refusal", bad)
		}
	}
	if r := f.create(Stated(t.Context(), "create-1"), run, spec(digest)); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if got := f.engine.specs[0].Image; got != "cloudfield/environment:"+digest {
		t.Errorf("the VM starts from %q", got)
	}
}

func TestWorkerEnvironmentBinding(t *testing.T) {
	const run, target = "run-selected", "/opt/agent"
	digest := strings.Repeat("ab", 32)
	f := newDisksFixture(t)
	disks := f.bound(run)
	h := diskSpec(run)
	h.ImageDigest = digest
	calls := 0
	var refuse error
	dir := filepath.Join(disks.bound.State, "environment")
	resolve := func(_ context.Context, b Binding, got string) (string, string, error) {
		calls++
		if b != disks.asked[len(disks.asked)-1] || b.Team != disksTeam || b.Run != run || b.Generation != 1 || b.Create != "create-1" || got != digest {
			t.Fatalf("unexpected worker binding %+v, digest %q", b, got)
		}
		return filepath.Join(dir, "base.raw"), filepath.Join(dir, "program.raw"), refuse
	}
	for _, bad := range []string{"", "agent", "/", "/opt/../bin"} {
		if f.teams.BindWorkerEnvironment(bad, resolve) == nil {
			t.Fatalf("accepted target %q", bad)
		}
	}
	if err := f.teams.BindWorkerEnvironment(target, resolve); err != nil {
		t.Fatal(err)
	}
	if err := f.teams.Takes(run, 1, h); err != nil || calls != 0 {
		t.Fatalf("preflight called the resolver %d times, err %v", calls, err)
	}
	for _, bad := range []*hostpb.HostSpec{hostSpec(run), diskSpec(run)} {
		bad.ImageDigest = digest
		if bad.StateDisk {
			bad.ImageDigest = strings.ToUpper(digest)
		}
		if err := f.teams.Takes(run, 1, bad); err == nil {
			t.Fatal("accepted an unbound image or an invalid digest")
		}
	}
	program := diskSpec(run)
	program.ImageDigest = digest
	program.Programs = []*hostpb.ProgramStage{{Target: "/controller/path"}}
	if f.teams.Takes(run, 1, program) == nil {
		t.Fatal("accepted a controller-supplied program")
	}
	ctx := Stated(t.Context(), "create-1")
	refuse = errors.New("unverified disks in " + dir)
	if r := f.create(ctx, run, h); r.GetStatus() != hostcall.StatusRefused || strings.Contains(r.GetError(), dir) || len(f.engine.specs) != 0 {
		t.Fatalf("unverified environment got %v", r)
	}
	refuse = nil
	dir = filepath.Join(disks.bound.State+"-other", "environment")
	if r := f.create(ctx, run, h); r.GetStatus() != hostcall.StatusRefused || len(f.engine.specs) != 0 {
		t.Fatalf("environment from another generation got %v", r)
	}
	dir = filepath.Join(disks.bound.State, "environment")
	if r := f.create(ctx, run, h); r.GetStatus() != hostcall.StatusDone || calls != 3 || len(f.engine.specs) != 1 {
		t.Fatalf("create got %v after %d resolutions", r, calls)
	}
	if spec := f.engine.specs[0]; spec.Image != h.Image || len(spec.Programs) != 0 || h.ImageDigest != digest {
		t.Fatal("changed the requested image or passed host programs in the spec")
	}
	const other = "run-ordinary"
	if r := f.create(ctx, other, diskSpec(other)); r.GetStatus() != hostcall.StatusDone || calls != 3 {
		t.Fatalf("ordinary create got %v after %d resolutions", r, calls)
	}
}

func TestWorkerEnvironmentKeepsStateApart(t *testing.T) {
	const run, state = "run-selected", "/var/lib/state"
	for _, tc := range []struct {
		name, program string
		edit          func(*hostpb.HostSpec)
	}{
		{"separate", "/opt/agent", nil},
		{"program", state + "/agent", func(*hostpb.HostSpec) {}},
		{"checkout", "/opt/agent", func(h *hostpb.HostSpec) { h.Checkouts[0].Target = state }},
		{"home", "/opt/agent", func(h *hostpb.HostSpec) { h.Home[0].Target = "/var/lib" }},
		{"socket", "/opt/agent", func(h *hostpb.HostSpec) { h.Sockets[0].Path = state + "/agent.sock" }},
		{"extra directory", "/opt/agent", func(h *hostpb.HostSpec) {
			h.StateDirs = []*hostpb.StateDir{{Name: "0", Target: "/home/agent/db", After: 1}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDisksFixture(t)
			disks := f.bound(run)
			streams := &fakeStreams{}
			f.teams.BindStreams(streams)
			if err := f.teams.BindWorkerEnvironment(tc.program, func(context.Context, Binding, string) (string, string, error) {
				dir := filepath.Join(disks.bound.State, "environment")
				return filepath.Join(dir, "base.raw"), filepath.Join(dir, "program.raw"), nil
			}); err != nil {
				t.Fatal(err)
			}
			spec := streamSpec(run)
			spec.ImageDigest = strings.Repeat("ab", 32)
			if tc.edit != nil {
				tc.edit(spec)
			}
			reply := f.create(Stated(t.Context(), "create-1"), run, spec)
			if tc.edit != nil {
				if reply.GetStatus() != hostcall.StatusRefused || len(f.engine.specs) != 0 || len(streams.bindings) != 0 {
					t.Fatalf("conflict reached the worker: %v", reply)
				}
				return
			}
			if reply.GetStatus() != hostcall.StatusDone {
				t.Fatal(reply)
			}
			got := f.engine.specs[0].Mounts[0]
			if got.Kind != runtime.MountState || got.HostPath != disks.bound.State || got.ContainerPath != state || got.Subpath != "0" {
				t.Fatalf("unexpected state mount %+v", got)
			}
		})
	}
}

func TestWorkerEnvironmentMountsCodexStateAfterHome(t *testing.T) {
	const run, home = "run-codex", "/home/cloudfield"
	f := newDisksFixture(t)
	disks := f.bound(run)
	disks.bound.StateTarget = home + "/.codex/vm-sqlite"
	f.teams.BindStreams(&fakeStreams{})
	if err := f.teams.BindWorkerEnvironment("/opt/agent", func(context.Context, Binding, string) (string, string, error) {
		dir := filepath.Join(disks.bound.State, "environment")
		return filepath.Join(dir, "base.raw"), filepath.Join(dir, "program.raw"), nil
	}); err != nil {
		t.Fatal(err)
	}
	spec := streamSpec(run)
	spec.Home = []*hostpb.HomeShare{{Target: home}, {Target: home + "/.codex", Overlay: true}}
	spec.ImageDigest = strings.Repeat("ab", 32)
	if reply := f.create(Stated(t.Context(), "create-1"), run, spec); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	mounts := f.engine.specs[0].Mounts
	overlay := slices.IndexFunc(mounts, func(m runtime.Mount) bool {
		return m.Kind == runtime.MountRemoteOverlay && m.ContainerPath == home+"/.codex"
	})
	state := runtime.Mount{HostPath: disks.bound.State, Subpath: "0", ContainerPath: disks.bound.StateTarget, Kind: runtime.MountState}
	if overlay < 0 || slices.Index(mounts, state) <= overlay {
		t.Fatalf("expected the worker state disk after the Codex home, got %+v", mounts)
	}
	f.engine.vms[f.engine.specs[0].CreationKey].WakeCount = 4
	list, err := f.teams.Sessions(t.Context(), map[string]int64{run: 1})
	if err != nil || len(list) != 1 || list[0].GetWake() != 4 || list[0].GetGeneration() != 1 {
		t.Fatalf("worker session listing: %v, %v", list, err)
	}
}
