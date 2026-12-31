package hostvm

import (
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const signInName = "0123456789abcdefghijklmnopqrstuv"

func signInHostSpec() *hostpb.HostSpec {
	return &hostpb.HostSpec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "idle"}, Env: []string{"HOME=/home/agent"}, User: "1000:1000",
		MemoryLimitBytes: 2 << 30, Home: []*hostpb.HomeShare{{Target: "/home/agent"}, {Target: "/home/agent/.local/bin", ReadOnly: true}},
	}
}

func TestASignInsVMGetsItsHomeAndNothingOfASession(t *testing.T) {
	f := newDisksFixture(t)
	if err := f.teams.Takes(signInName, 1, signInHostSpec()); err == nil {
		t.Error("a machine that carries no streams takes a home")
	}
	streams := &fakeStreams{}
	f.teams.BindStreams(streams)
	for name, change := range map[string]func(*hostpb.HostSpec){
		"a checkout":     func(h *hostpb.HostSpec) { h.Checkouts = diskSpec("run-1").Checkouts },
		"a state disk":   func(h *hostpb.HostSpec) { h.StateDisk = true },
		"a cache":        func(h *hostpb.HostSpec) { h.Cache = true },
		"a socket":       func(h *hostpb.HostSpec) { h.Sockets = streamSpec("run-1").Sockets },
		"a setup script": func(h *hostpb.HostSpec) { h.SetupScript = "true" },
		"nested Docker":  func(h *hostpb.HostSpec) { h.NestedDocker = true },
		"sudo":           func(h *hostpb.HostSpec) { h.Sudo = true },
		"an egress list": func(h *hostpb.HostSpec) { h.EgressList = &hostpb.EgressRequest{RunId: signInName, Generation: 1} },
		"a run ID":       func(h *hostpb.HostSpec) { h.Env = append(h.Env, "CLOUDFIELD_RUN_ID=run-1") },
		"a repeated ID":  func(h *hostpb.HostSpec) { h.Env = append(h.Env, "CLOUDFIELD_RUN_ID=", "CLOUDFIELD_RUN_ID=run-1") },
	} {
		h := proto.CloneOf(signInHostSpec())
		change(h)
		if err := f.teams.Takes(signInName, 1, h); err == nil {
			t.Errorf("a sign-in with %s is taken", name)
		}
	}
	if err := f.teams.Takes(signInName, 1, signInHostSpec()); err != nil {
		t.Fatalf("Takes = %v", err)
	}
	if r := f.create(Stated(t.Context(), "create-1"), signInName, signInHostSpec()); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	files := filepath.Join(f.dir, "teams", disksTeam.String(), "streams", signInName, "1", "1023", "home.sock")
	want := []runtime.Mount{
		{HostPath: files, ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome},
		{HostPath: files, ContainerPath: "/home/agent/.local/bin", ReadOnly: true, Kind: runtime.MountRemoteHome},
		{HostPath: filepath.Join(f.dir, "session-settings", "managed-settings.json"), ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile},
	}
	if made := f.engine.specs[0]; !slices.Equal(made.Mounts, want) || made.WorktreeHostPath != "" {
		t.Errorf("the VM was made with %+v and the checkout %q, want %+v and none", made.Mounts, made.WorktreeHostPath, want)
	}
	if len(streams.bindings) != 1 || streams.bindings[0].Run != signInName || streams.bindings[0].Create != "create-1" {
		t.Errorf("listened for %+v", streams.bindings)
	}

	if err := f.teams.RemoveAttempt(t.Context(), disksTeam, "run-1", 1); err == nil {
		t.Error("a session was removed as a sign-in")
	}
	if err := f.teams.RemoveAttempt(t.Context(), disksTeam, signInName, 2); err == nil {
		t.Error("another generation was removed")
	}
	if made, err := f.teams.Made(t.Context(), signInName); err != nil || made != 1 {
		t.Fatalf("after the refused removals the VM is of generation %d, %v", made, err)
	}
	for range 2 {
		if err := f.teams.RemoveAttempt(t.Context(), disksTeam, signInName, 1); err != nil {
			t.Fatal(err)
		}
		if made, err := f.teams.Made(t.Context(), signInName); err != nil || made != 0 {
			t.Fatalf("after the removal the VM is of generation %d, %v", made, err)
		}
	}
	if len(streams.ended) == 0 {
		t.Error("its streams were not ended")
	}
}
