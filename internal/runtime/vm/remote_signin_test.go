package vm

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestAssistantAttemptKeepsHostPathsOnTheController(t *testing.T) {
	dir := socketDir(t, "assistant.sock", "one-off.sock", "egress.sock")
	spec := runtime.Spec{Image: "standard", User: "1000:1000", Command: []string{coordtransport.BinaryPath}, Offline: true}
	for i, target := range []string{"/home/cloudfield", "/assistant", "/opt/cloudfield-assistant", "/etc/claude-code", "/etc/codex", coordtransport.BinaryPath, coordtransport.CLIPath} {
		spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: filepath.Join("/controller", target), ContainerPath: target, ReadOnly: i != 0})
	}
	spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: dir, ContainerPath: coordtransport.AssistantMountDir, ReadOnly: true})
	trusted := func(d string) bool { return d == dir }
	hs, files, ports, err := assistantSpec(spec, trusted)
	if err != nil || len(hs.GetHome()) != 5 || len(files.Shares) != 5 || len(hs.GetSockets()) != 3 ||
		strings.Contains(hs.String(), "/controller") || strings.Contains(hs.String(), dir) {
		t.Fatalf("Assistant spec = %v, %v", hs, err)
	}
	for _, socket := range hs.GetSockets() {
		if ports[socket.GetPort()] != filepath.Join(dir, filepath.Base(socket.GetPath())) {
			t.Fatal("incorrect socket binding")
		}
	}
	if _, _, _, err = assistantSpec(spec, func(string) bool { return false }); err == nil {
		t.Fatal("untrusted directory was forwarded")
	}
	spec.Offline = false
	if _, _, _, err = assistantSpec(spec, trusted); err == nil {
		t.Fatal("networked Assistant was forwarded")
	}
}

func signInRuntimeSpec(t *testing.T, files string) runtime.Spec {
	t.Helper()
	settings := stagedSessionSpec(t).Mounts[1]
	return runtime.Spec{
		Image: "standard:1", User: "1000:1001", Env: map[string]string{"HOME": "/home/agent"}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
		Mounts: []runtime.Mount{
			{HostPath: files, ContainerPath: "/home/agent"},
			{HostPath: "/srv/homes/mem-1", Subpath: ".local/bin", ContainerPath: "/home/agent/.local/bin", ReadOnly: true, NoSymlinks: true},
			settings,
		},
	}
}

// What another machine is told of a sign-in names no path of this server,
// and nothing of a session or a socket goes with it.
func TestASignInForAnotherMachineIsItsHomeAlone(t *testing.T) {
	files := t.TempDir()
	spec := signInRuntimeSpec(t, files)
	hs, served, err := SignInSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	want := &hostpb.HostSpec{
		Image: "standard:1", User: "1000:1001", Env: []string{"HOME=/home/agent"}, CpuLimit: 1, MemoryLimitBytes: 1 << 30,
		Home: []*hostpb.HomeShare{{Target: "/home/agent"}, {Target: "/home/agent/.local/bin", ReadOnly: true}},
	}
	if !proto.Equal(hs, want) {
		t.Errorf("the spec is %v, want %v", hs, want)
	}
	shares := []home.Share{{Source: files}, {Source: "/srv/homes/mem-1", Subpath: ".local/bin", ReadOnly: true, NoSymlinks: true}}
	if served.UID != 1000 || served.GID != 1001 || !slices.Equal(served.Shares, shares) {
		t.Errorf("this server serves %+v, want %+v", served, shares)
	}

	for name, change := range map[string]func(*runtime.Spec){
		"a checkout":        func(s *runtime.Spec) { s.WorktreeHostPath = "/srv/checkouts/run-a" },
		"a cache":           func(s *runtime.Spec) { s.Mounts[1].Kind = runtime.MountCache },
		"a state directory": func(s *runtime.Spec) { s.Mounts[1].Kind = runtime.MountState },
		"no settings":       func(s *runtime.Spec) { s.Mounts = s.Mounts[:2] },
		"no home":           func(s *runtime.Spec) { s.Mounts = s.Mounts[2:] },
		"a named user":      func(s *runtime.Spec) { s.User = "agent" },
		"a loopback port":   func(s *runtime.Spec) { s.Mounts[1].Port = 47630 },
	} {
		changed := signInRuntimeSpec(t, files)
		change(&changed)
		if _, _, err = SignInSpec(changed); err == nil {
			t.Errorf("a sign-in with %s was taken", name)
		}
	}
}

// signingHosts is fakeHosts that also makes sign-ins.
type signingHosts struct {
	*fakeHosts
	reach  func(name string, host domain.HostID, generation int64) runtime.ID
	forget func(name string)
}

func (h *signingHosts) OnSignIns(reach func(name string, host domain.HostID, generation int64) runtime.ID, forget func(name string)) {
	h.reach, h.forget = reach, forget
}

func TestASignInsVMIsReachedUntilItIsForgotten(t *testing.T) {
	const name = "0123456789abcdefghijklmnopqrstuv"
	hosts := &signingHosts{fakeHosts: newFakeHosts()}
	m, err := newRemote(t.Context(), hosts)
	if err != nil {
		t.Fatal(err)
	}
	id := hosts.reach(name, "w1", 1)
	key, ok := vmKey(id)
	if v, on := m.on(key); !ok || !on || key != name || v.host != "w1" || v.generation != 1 {
		t.Fatalf("the VM %q is reached as %+v, %v", id, v, on)
	}
	hosts.forget(name)
	if _, on := m.on(name); on {
		t.Error("the VM is reached after it was forgotten")
	}
}
