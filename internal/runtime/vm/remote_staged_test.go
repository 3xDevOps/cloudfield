package vm

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// stagerHosts is fakeHosts as a SessionStager: it keeps what it was asked
// to serve, and notes each Serve among the calls.
type stagerHosts struct {
	*fakeHosts
	stage    *hostpb.CheckoutStage
	stageErr error
	serveErr error
	files    *home.Config
	ports    map[uint32]string
	// served is the spec of each Serve.
	served []*hostpb.HostSpec
	// target is where the machines keep a VM's state disk.
	target string
	// checkouts counts the stages asked for.
	checkouts int
	// moved is where the record says the session is once its create was
	// sent: nowhere for "none", and at generation 4 for any other value.
	moved string
}

func (s *stagerHosts) Machine(ctx context.Context, run string) (domain.HostID, int64, error) {
	if s.moved != "" && slices.Contains(s.sent(), "create") {
		if s.moved == "none" {
			return "", 0, nil
		}
		return "machine-1", 4, nil
	}
	return s.fakeHosts.Machine(ctx, run)
}

func (s *stagerHosts) StateTarget() string { return s.target }

func (s *stagerHosts) Checkout(_ context.Context, run string, generation int64) (*hostpb.CheckoutStage, error) {
	s.checkouts++
	if run != "run-a" || generation != 3 {
		return nil, errors.New("not the create this test makes")
	}
	return s.stage, s.stageErr
}

func (s *stagerHosts) Serve(_ context.Context, _ string, _ int64, spec *hostpb.HostSpec, files *home.Config, ports map[uint32]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "serve")
	s.served = append(s.served, spec)
	s.files, s.ports = files, ports
	return s.serveErr
}

// builtHosts is stagerHosts whose machines run this server's build
// unless buildErr says otherwise.
type builtHosts struct {
	*stagerHosts
	buildErr error
}

func (b *builtHosts) SameBuild(context.Context) error { return b.buildErr }

func newStagerHosts() *builtHosts {
	return &builtHosts{stagerHosts: &stagerHosts{fakeHosts: newFakeHosts("run-a"), target: "/home/agent/.agent", stage: &hostpb.CheckoutStage{
		PackDigest: "sha256:" + strings.Repeat("ab", 32), Commit: strings.Repeat("cd", 20), Branch: "cloudfield/task", BaseBranch: "main",
	}}}
}

// stagedRuntime is a runtime over hosts that trusts exactly the
// directories in trusted to hold sockets.
func stagedRuntime(t *testing.T, hosts Hosts, trusted ...string) *Runtime {
	t.Helper()
	m := mustRemote(t, hosts)
	m.trusted = func(dir string) bool { return slices.Contains(trusted, dir) }
	return &Runtime{vms: newHarness(t).engine, remote: m}
}

// socketDir is a short directory, since a unix socket's path is bounded,
// that holds a listening socket per name.
func socketDir(t *testing.T, names ...string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, name := range names {
		l, err := net.Listen("unix", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	return dir
}

// stagedSessionSpec is a session with a checkout and the two mounts its
// machine gives it itself: scratch space and the managed settings file.
func stagedSessionSpec(t *testing.T) runtime.Spec {
	t.Helper()
	settings := filepath.Join(t.TempDir(), "cloudfield.json")
	if err := os.WriteFile(settings, runtime.SessionSettings(), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := sessionSpec("run-a")
	spec.User, spec.WorkingDir = "1000:1001", "/workspace"
	spec.WorktreeHostPath, spec.WorktreeMountPath = "/srv/checkouts/run-a", "/workspace"
	spec.Mounts = []runtime.Mount{
		{HostPath: "/srv/scratch/run-a", ContainerPath: "/tmp", Kind: runtime.MountScratch},
		{HostPath: settings, ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile},
		{HostPath: "/srv/state/run-a", Subpath: "0", ContainerPath: "/home/agent/.agent", Kind: runtime.MountState},
	}
	for _, target := range []string{coordtransport.BinaryPath, coordtransport.CLIPath, coordtransport.SudoPath} {
		spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: "/srv/runtime/bin/server", ContainerPath: target, ReadOnly: true, Kind: runtime.MountServerBinary})
	}
	return spec
}

func TestAStagedSessionNamesNoPathOfThisServer(t *testing.T) {
	hosts := newStagerHosts()
	homeDir := t.TempDir()
	coord, broker := socketDir(t, "coord3.sock"), socketDir(t, "broker.sock")
	r := stagedRuntime(t, hosts, coord, broker)
	spec := stagedSessionSpec(t)
	spec.Programs = []runtime.Program{{Home: homeDir, Target: "/home/agent", Executable: ".local/bin/agent"}}
	spec.Mounts = append(spec.Mounts, []runtime.Mount{
		{HostPath: homeDir, ContainerPath: "/home/agent"},
		{HostPath: homeDir, Subpath: ".gitconfig", ContainerPath: "/home/agent/.gitconfig", ReadOnly: true, NoSymlinks: true, Hidden: "secret"},
		{HostPath: homeDir, Subpath: ".cache", ContainerPath: "/home/agent/.cache", Overlay: "/srv/overlays/run-a"},
		{HostPath: homeDir, Subpath: ".login.json", ContainerPath: "/home/agent/.login.json", Kind: runtime.MountPinned},
		{HostPath: filepath.Join(homeDir, "pool"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache},
		{HostPath: coord, ContainerPath: "/run/cloudfield", ReadOnly: true},
		{HostPath: broker, ContainerPath: "/run/cloudfield-omp", ReadOnly: true, Port: 47630},
	}...)
	if _, err := r.Create(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if calls := hosts.sent(); !slices.Equal(calls, []string{"admit", "create", "serve"}) {
		t.Fatalf("calls = %v; want the home and sockets served once the create is made", calls)
	}
	got := hosts.specs[0]
	if len(hosts.served) != 1 || hosts.served[0] != got {
		t.Errorf("the stager was not given the very spec the create sent")
	}
	want := &hostpb.HostSpec{
		Checkouts: []*hostpb.CheckoutStage{{
			PackDigest: hosts.stage.GetPackDigest(), Commit: hosts.stage.GetCommit(), Branch: "cloudfield/task", BaseBranch: "main",
			Target: "/workspace", Uid: 1000, Gid: 1001,
		}},
		StateDisk: true, Cache: true,
		Home: []*hostpb.HomeShare{
			{Target: "/home/agent"}, {Target: "/home/agent/.gitconfig", ReadOnly: true},
			{Target: "/home/agent/.cache", Overlay: true}, {Target: "/home/agent/.login.json", Pinned: true},
		},
		Sockets: []*hostpb.GuestSocket{
			{Port: 1025, Path: "/run/cloudfield/coord3.sock"},
			{Port: 47630, Path: "/run/cloudfield-omp/broker.sock", Loopback: true},
		},
	}
	part := &hostpb.HostSpec{Checkouts: got.GetCheckouts(), StateDisk: got.GetStateDisk(), Cache: got.GetCache(), Home: got.GetHome(),
		Sockets: got.GetSockets(), Programs: got.GetPrograms()}
	if !proto.Equal(part, want) {
		t.Errorf("staged parts of the spec:\n%s\nwant:\n%s", prototext.Format(part), prototext.Format(want))
	}
	if hosts.stage.GetTarget() != "" {
		t.Error("the create wrote into the stager's own answer")
	}
	for _, path := range []string{homeDir, coord, broker, spec.WorktreeHostPath, "/srv/overlays", "/srv/runtime", "/srv/scratch", "/srv/state"} {
		if strings.Contains(prototext.Format(got), path) {
			t.Errorf("the spec names %s, a path of this server", path)
		}
	}
	wantFiles := &home.Config{UID: 1000, GID: 1001, Shares: []home.Share{
		{Source: homeDir},
		{Source: homeDir, Subpath: ".gitconfig", ReadOnly: true, NoSymlinks: true, Hidden: "secret"},
		{Source: homeDir, Subpath: ".cache", ReadOnly: true},
		{Source: homeDir, Subpath: ".login.json"},
	}}
	if hosts.files == nil || hosts.files.UID != 1000 || hosts.files.GID != 1001 || !slices.Equal(hosts.files.Shares, wantFiles.Shares) {
		t.Errorf("served files = %+v; want %+v", hosts.files, wantFiles)
	}
	wantPorts := map[uint32]string{1025: filepath.Join(coord, "coord3.sock"), 47630: filepath.Join(broker, "broker.sock")}
	if len(hosts.ports) != len(wantPorts) || hosts.ports[1025] != wantPorts[1025] || hosts.ports[47630] != wantPorts[47630] {
		t.Errorf("served ports = %v; want %v", hosts.ports, wantPorts)
	}
}

// A coordination directory that holds a file beside its socket, as a
// terminal session's does, gives the session's own socket one port and is
// still shared read-only. Without the socket, or with it where others may
// write, the session is refused before its machine is asked anything.
func TestAStagedSessionReachesItsOwnCoordinationSocket(t *testing.T) {
	coord := socketDir(t, coordtransport.SocketName)
	if err := os.WriteFile(filepath.Join(coord, "AGENTS.md"), []byte("instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	mount := runtime.Mount{HostPath: coord, ContainerPath: coordtransport.MountDir, ReadOnly: true}
	hosts := newStagerHosts()
	r := stagedRuntime(t, hosts, coord)
	spec := stagedSessionSpec(t)
	spec.Mounts = append(spec.Mounts, mount)
	if _, err := r.Create(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	got := hosts.specs[0]
	if s := got.GetSockets(); len(s) != 1 || s[0].GetPort() != 1025 || s[0].GetPath() != coordtransport.SocketPath || s[0].GetLoopback() {
		t.Errorf("sockets = %v; want the coordination socket alone on port 1025", s)
	}
	if h := got.GetHome(); len(h) != 1 || h[0].GetTarget() != coordtransport.MountDir || !h[0].GetReadOnly() {
		t.Errorf("home = %v; want the directory shared read-only", h)
	}
	if want := filepath.Join(coord, coordtransport.SocketName); len(hosts.ports) != 1 || hosts.ports[1025] != want {
		t.Errorf("served ports = %v; want port 1025 at this run's socket %s", hosts.ports, want)
	}
	if hosts.files == nil || len(hosts.files.Shares) != 1 || hosts.files.Shares[0] != (home.Share{Source: coord, ReadOnly: true}) {
		t.Errorf("served files = %+v; want the directory read-only", hosts.files)
	}

	empty := t.TempDir()
	other := socketDir(t, "other.sock")
	for name, tc := range map[string]struct {
		mount   runtime.Mount
		trusted []string
	}{
		"no socket":                {runtime.Mount{HostPath: empty, ContainerPath: coordtransport.MountDir, ReadOnly: true}, []string{empty}},
		"another socket":           {runtime.Mount{HostPath: other, ContainerPath: coordtransport.MountDir, ReadOnly: true}, []string{other}},
		"a directory others write": {mount, nil},
	} {
		t.Run(name, func(t *testing.T) {
			refused := newStagerHosts()
			r := stagedRuntime(t, refused, tc.trusted...)
			spec := stagedSessionSpec(t)
			spec.Mounts = append(spec.Mounts, tc.mount)
			if _, err := r.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "no coordination socket") {
				t.Fatalf("create = %v; want a refusal for the coordination socket", err)
			}
			if len(refused.sent()) != 0 {
				t.Errorf("sent %v; want no call to the machine", refused.sent())
			}
		})
	}
}

func TestAStagedSpecIsTheSameAtEveryAttempt(t *testing.T) {
	hosts := newStagerHosts()
	coord := socketDir(t, "b.sock", "a.sock")
	spec := stagedSessionSpec(t)
	spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: coord, ContainerPath: "/run/tools"})
	trusted := func(dir string) bool { return dir == coord }
	first, _, _, err := stagedSpec(t.Context(), hosts, "run-a", 3, spec, trusted)
	if err != nil {
		t.Fatal(err)
	}
	second, _, _, err := stagedSpec(t.Context(), hosts, "run-a", 3, spec, trusted)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := proto.MarshalOptions{Deterministic: true}.Marshal(first)
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(second)
	if string(a) != string(b) {
		t.Errorf("two attempts of one create differ:\n%s\n%s", prototext.Format(first), prototext.Format(second))
	}
	if s := first.GetSockets(); len(s) != 2 || s[0].GetPath() != "/run/tools/a.sock" || s[1].GetPath() != "/run/tools/b.sock" {
		t.Errorf("sockets = %v; want them in name order", s)
	}
}

func TestAStagedSessionWithWhatNoSpecSaysIsRefusedBeforeAnyCall(t *testing.T) {
	homeDir := t.TempDir()
	coord, one := socketDir(t, "a.sock", "b.sock"), socketDir(t, "one.sock")
	other := filepath.Join(homeDir, "other.json")
	if err := os.WriteFile(other, []byte(`{"cleanupPeriodDays":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	add := func(mounts ...runtime.Mount) func(*runtime.Spec) {
		return func(s *runtime.Spec) { s.Mounts = append(s.Mounts, mounts...) }
	}
	for name, tc := range map[string]struct {
		change func(*runtime.Spec)
		want   string
	}{
		"no scratch space":          {func(s *runtime.Spec) { s.Mounts = s.Mounts[1:] }, "no scratch space at /tmp or no managed settings file"},
		"no managed settings":       {func(s *runtime.Spec) { s.Mounts = append(s.Mounts[:1:1], s.Mounts[2:]...) }, "no scratch space at /tmp or no managed settings file"},
		"scratch space twice":       {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/tmp", Kind: runtime.MountScratch}), "scratch space at /tmp"},
		"scratch space elsewhere":   {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/var/tmp", Kind: runtime.MountScratch}), "scratch space at /var/tmp"},
		"another root file":         {add(runtime.Mount{HostPath: other, ContainerPath: "/etc/agent.json", Kind: runtime.MountRootFile, ReadOnly: true}), "written as root at /etc/agent.json"},
		"other managed settings":    {func(s *runtime.Spec) { s.Mounts[1].HostPath = other }, "written as root at " + runtime.SessionSettingsTarget},
		"a root file that is gone":  {func(s *runtime.Spec) { s.Mounts[1].HostPath = filepath.Join(homeDir, "gone") }, "read the file a session gets"},
		"seed":                      {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/home/agent/.agent/config", Kind: runtime.MountSeed}), "copied onto its state disk"},
		"server binary elsewhere":   {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/usr/local/bin/other", Kind: runtime.MountServerBinary, ReadOnly: true}), "the server's binary at other paths"},
		"no server binary":          {func(s *runtime.Spec) { s.Mounts = s.Mounts[:3] }, "the server's binary at other paths"},
		"no state directory":        {func(s *runtime.Spec) { s.Mounts = append(s.Mounts[:2:2], s.Mounts[3:]...) }, "not exactly one state directory"},
		"state directory elsewhere": {func(s *runtime.Spec) { s.Mounts[2].ContainerPath = "/home/agent/.other" }, "a state directory at /home/agent/.other, where its machine keeps none"},
		"a later state directory":   {func(s *runtime.Spec) { s.Mounts[2].Subpath = "1" }, "not exactly one state directory"},
		"a sudo shim for root":      {func(s *runtime.Spec) { s.Sudo = true }, "the server's binary at other paths"},
		"overlaid cache":            {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache, Overlay: homeDir}), "a cache it does not publish"},
		"cache elsewhere":           {add(runtime.Mount{HostPath: homeDir, ContainerPath: "/var/cache", Kind: runtime.MountCache}), "a cache at /var/cache"},
		"unpublished cache":         {func(s *runtime.Spec) { s.CacheUnpublished = true }, "a cache it does not publish"},
		"second state directory":    {add(runtime.Mount{HostPath: homeDir, Subpath: "1", ContainerPath: "/b", Kind: runtime.MountState}), "not exactly one state directory"},
		"second repository": {func(s *runtime.Spec) {
			s.ExtraWorktrees = []runtime.Mount{{HostPath: homeDir, ContainerPath: "/other"}}
		}, "more than one repository"},
		"loopback port for two sockets": {add(runtime.Mount{HostPath: coord, ContainerPath: "/run/cloudfield", Port: 47630}), "holds 2 sockets"},
		"loopback on the helper's port": {add(runtime.Mount{HostPath: one, ContainerPath: "/run/one", Port: 1024}), "port 1024 of a forwarded socket is taken"},
		"egress control":                {func(s *runtime.Spec) { s.Egress = true }, "egress control"},
		"no network":                    {func(s *runtime.Spec) { s.Offline = true }, "no network"},
		"image's user":                  {func(s *runtime.Spec) { s.User = "" }, "numeric uid:gid"},
		"named user":                    {func(s *runtime.Spec) { s.User = "agent:agent" }, "numeric uid:gid"},
	} {
		t.Run(name, func(t *testing.T) {
			hosts := newStagerHosts()
			spec := stagedSessionSpec(t)
			tc.change(&spec)
			r := stagedRuntime(t, hosts, coord, one)
			_, err := r.Create(t.Context(), spec)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("create = %v; want a refusal that says %q", err, tc.want)
			}
			if calls := hosts.sent(); len(calls) != 0 {
				t.Errorf("calls = %v; want none", calls)
			}
			if _, ok := r.remote.on("run-a"); ok {
				t.Error("a refused create is routed to its machine")
			}
		})
	}
}

// The VM gets its machine's own binary, so a session runs there only while
// its machines are known to run this server's build.
// The state mapping is checked before a checkout is staged: a machine set
// that does not know where its machines keep a state disk stages nothing.
func TestNoCheckoutIsStagedWithoutATrustedStateTarget(t *testing.T) {
	for name, change := range map[string]func(*builtHosts, *runtime.Spec){
		"no known target":    func(h *builtHosts, _ *runtime.Spec) { h.target = "" },
		"another target":     func(h *builtHosts, _ *runtime.Spec) { h.target = "/var/lib/state" },
		"no state directory": func(_ *builtHosts, s *runtime.Spec) { s.Mounts = append(s.Mounts[:2:2], s.Mounts[3:]...) },
	} {
		t.Run(name, func(t *testing.T) {
			hosts := newStagerHosts()
			spec := stagedSessionSpec(t)
			change(hosts, &spec)
			r := stagedRuntime(t, hosts)
			if _, err := r.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "state directory") {
				t.Fatalf("create = %v; want a refusal for the state directory", err)
			}
			if hosts.checkouts != 0 || len(hosts.sent()) != 0 {
				t.Errorf("staged %d checkouts and sent %v; want nothing", hosts.checkouts, hosts.sent())
			}
		})
	}
}

func TestAStagedSessionRunsOnlyOnThisServersBuild(t *testing.T) {
	unknown := newStagerHosts().stagerHosts
	r := stagedRuntime(t, unknown)
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); err == nil || !strings.Contains(err.Error(), "not known to run the same build") {
		t.Fatalf("create on machines of an unknown build = %v", err)
	}
	other := newStagerHosts()
	other.buildErr = errors.New("the worker's build is not this server's")
	r = stagedRuntime(t, other)
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); !errors.Is(err, other.buildErr) {
		t.Fatalf("create on machines of another build = %v", err)
	}
	if calls := append(unknown.sent(), other.sent()...); len(calls) != 0 {
		t.Errorf("calls = %v; want none", calls)
	}
}

func TestAStagedSessionWithNoStageIsNotCreated(t *testing.T) {
	hosts := newStagerHosts()
	hosts.stageErr = errors.New("the base commit has no pack")
	r := stagedRuntime(t, hosts)
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); err == nil || !strings.Contains(err.Error(), "the base commit has no pack") {
		t.Fatalf("create = %v; want the stager's own error", err)
	}
	if calls := hosts.sent(); len(calls) != 0 {
		t.Errorf("calls = %v; want none", calls)
	}
}

// A VM is booted only after its home and sockets are served, and a Serve
// that failed is tried again by the same create, which makes no second VM.
func TestAStagedSessionIsNotBootedBeforeItIsServed(t *testing.T) {
	hosts := newStagerHosts()
	hosts.serveErr = errors.New("no unit for the home")
	r := stagedRuntime(t, hosts)
	spec := stagedSessionSpec(t)
	if _, err := r.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "no unit for the home") {
		t.Fatalf("create = %v; want the serve's own error", err)
	}
	if err := r.Start(t.Context(), "vm-run-a"); err == nil || !strings.Contains(err.Error(), "not served yet") {
		t.Fatalf("start = %v; want a refusal to boot a VM that is not served", err)
	}
	if calls := hosts.sent(); !slices.Equal(calls, []string{"admit", "create", "serve"}) {
		t.Fatalf("calls = %v; want no boot", calls)
	}
	hosts.serveErr = nil
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if calls := hosts.sent(); !slices.Equal(calls, []string{"admit", "create", "serve", "admit", "create", "serve", "boot"}) {
		t.Errorf("calls = %v; want the boot only after a serve that succeeded", calls)
	}
	if len(hosts.vms) != 1 || !proto.Equal(hosts.specs[0], hosts.specs[1]) {
		t.Errorf("the second create made another VM or sent another spec: %d VMs", len(hosts.vms))
	}
}

// A record that moved on between the create and the read of its machine is
// served nothing of the earlier create, on the same machine or on none.
func TestAStagedSessionWhoseRecordMovedIsNotServed(t *testing.T) {
	for _, moved := range []string{"later", "none"} {
		t.Run(moved, func(t *testing.T) {
			hosts := newStagerHosts()
			hosts.moved = moved
			r := stagedRuntime(t, hosts)
			if _, err := r.Create(t.Context(), stagedSessionSpec(t)); err == nil || !strings.Contains(err.Error(), "created at generation 3") {
				t.Fatalf("create = %v; want a refusal that names the generation it created", err)
			}
			if err := r.Start(t.Context(), "vm-run-a"); err == nil || !strings.Contains(err.Error(), "not served yet") {
				t.Fatalf("start = %v; want no boot of a VM that is not served", err)
			}
			if calls := hosts.sent(); !slices.Equal(calls, []string{"admit", "create"}) {
				t.Errorf("calls = %v; want neither a serve nor a boot", calls)
			}
		})
	}
}

func TestNothingIsServedToASessionItsMachineRefused(t *testing.T) {
	hosts := newStagerHosts()
	hosts.refuse = "create"
	r := stagedRuntime(t, hosts)
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); !errors.Is(err, errRefused) {
		t.Fatalf("create = %v; want the machine's refusal", err)
	}
	if slices.Contains(hosts.sent(), "serve") {
		t.Error("a home was served to a session whose create was refused")
	}
}

func TestAPlainHostStillRefusesACheckoutOfThisServer(t *testing.T) {
	hosts := newFakeHosts("run-a")
	r := stagedRuntime(t, hosts)
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); err == nil || !strings.Contains(err.Error(), "a worktree from this server does not run on another machine") {
		t.Fatalf("create = %v; want the refusal of a worktree", err)
	}
	if calls := hosts.sent(); len(calls) != 0 {
		t.Errorf("calls = %v; want none", calls)
	}
}

// The layout of a spec is the same whatever its environment, secrets,
// command, fingerprint and pack are, and another for any other change.
func TestLayoutKeepsWhatAVMMadeAgainMustKeep(t *testing.T) {
	spec := func() *hostpb.HostSpec {
		return &hostpb.HostSpec{
			Image: "cloudfield/standard:1", User: "1000:1000", WorkingDir: "/workspace", Tty: true, SetupScript: "make deps",
			Env: []string{"TOKEN=one"}, SecretEnv: []string{"TOKEN"}, Command: []string{"agent"}, Fingerprint: "fp-1",
			CpuLimit: 2, MemoryLimitBytes: 4 << 30, PidsLimit: 4096, NestedDocker: true, StateDisk: true, Cache: true,
			Checkouts: []*hostpb.CheckoutStage{{PackDigest: "sha256:aa", Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000}},
			Home:      []*hostpb.HomeShare{{Target: "/root"}, {Target: "/root/.login.json", Pinned: true}},
			Sockets:   []*hostpb.GuestSocket{{Port: 1025, Path: "/run/cloudfield/coord3.sock"}},
		}
	}
	layout := func(change func(*hostpb.HostSpec)) string {
		t.Helper()
		s := spec()
		if change != nil {
			change(s)
		}
		sum, err := Layout(s)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	want := layout(nil)
	for name, change := range map[string]func(*hostpb.HostSpec){
		"another environment": func(s *hostpb.HostSpec) { s.Env = []string{"TOKEN=two", "MORE=1"} },
		"other secret names":  func(s *hostpb.HostSpec) { s.SecretEnv = nil },
		"another command":     func(s *hostpb.HostSpec) { s.Command = []string{"agent", "resume"} },
		"another fingerprint": func(s *hostpb.HostSpec) { s.Fingerprint = "fp-2" },
		"another pack":        func(s *hostpb.HostSpec) { s.Checkouts[0].PackDigest = "sha256:bb" },
	} {
		if got := layout(change); got != want {
			t.Errorf("%s: the layout changed", name)
		}
	}
	for name, change := range map[string]func(*hostpb.HostSpec){
		"another image":             func(s *hostpb.HostSpec) { s.Image = "cloudfield/standard:2" },
		"another user":              func(s *hostpb.HostSpec) { s.User = "1001:1001" },
		"another setup script":      func(s *hostpb.HostSpec) { s.SetupScript = "make deps && make gen" },
		"no setup script":           func(s *hostpb.HostSpec) { s.SetupScript = "" },
		"another CPU ceiling":       func(s *hostpb.HostSpec) { s.CpuLimit = 4 },
		"another memory ceiling":    func(s *hostpb.HostSpec) { s.MemoryLimitBytes = 8 << 30 },
		"another process ceiling":   func(s *hostpb.HostSpec) { s.PidsLimit = 1 },
		"sudo":                      func(s *hostpb.HostSpec) { s.Sudo = true },
		"no nested Docker":          func(s *hostpb.HostSpec) { s.NestedDocker = false },
		"no state disk":             func(s *hostpb.HostSpec) { s.StateDisk = false },
		"no cache":                  func(s *hostpb.HostSpec) { s.Cache = false },
		"another base commit":       func(s *hostpb.HostSpec) { s.Checkouts[0].Commit = "c2" },
		"another branch":            func(s *hostpb.HostSpec) { s.Checkouts[0].Branch = "other" },
		"another checkout target":   func(s *hostpb.HostSpec) { s.Checkouts[0].Target = "/src" },
		"another checkout owner":    func(s *hostpb.HostSpec) { s.Checkouts[0].Uid = 0 },
		"one part of the home less": func(s *hostpb.HostSpec) { s.Home = s.Home[:1] },
		"a part no longer pinned":   func(s *hostpb.HostSpec) { s.Home[1].Pinned = false },
		"a part read-only":          func(s *hostpb.HostSpec) { s.Home[0].ReadOnly = true },
		"the home in another order": func(s *hostpb.HostSpec) { s.Home[0], s.Home[1] = s.Home[1], s.Home[0] },
		"another socket port":       func(s *hostpb.HostSpec) { s.Sockets[0].Port = 1026 },
		"another socket path":       func(s *hostpb.HostSpec) { s.Sockets[0].Path = "/run/cloudfield/other.sock" },
		"no socket":                 func(s *hostpb.HostSpec) { s.Sockets = nil },
	} {
		if got := layout(change); got == want {
			t.Errorf("%s: the layout is the same", name)
		}
	}
	if _, err := Layout(nil); err == nil {
		t.Error("no spec has a layout")
	}
}

// Prepare gives what a create at that generation sends and serves, and
// asks its machine nothing. The runtime keeps the layout of what a create
// of its own sent, and none for a session it did not create.
func TestPrepareIsWhatACreateWouldSendAndAsksNothing(t *testing.T) {
	hosts := newStagerHosts()
	coord := socketDir(t, coordtransport.SocketName)
	r := stagedRuntime(t, hosts, coord)
	spec := stagedSessionSpec(t)
	spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: coord, ContainerPath: coordtransport.MountDir, ReadOnly: true})
	p, err := r.Prepare(t.Context(), spec, 3)
	if err != nil {
		t.Fatal(err)
	}
	if calls := hosts.sent(); len(calls) != 0 {
		t.Fatalf("Prepare called %v; want nothing sent and nothing served", calls)
	}
	if _, ok := r.remote.on("run-a"); ok {
		t.Fatal("Prepare routed the session to a machine")
	}
	if _, known := r.Layout("vm-run-a"); known {
		t.Fatal("the runtime holds a layout for a session it never created")
	}
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(p.Spec, hosts.specs[0]) || p.Ports[1025] != hosts.ports[1025] || len(p.Ports) != len(hosts.ports) || (p.Files == nil) != (hosts.files == nil) {
		t.Errorf("Prepare gave another spec, home or sockets than the create sent and served")
	}
	sent, ok := r.Layout(id)
	if want, _ := Layout(hosts.specs[0]); !ok || sent != want || p.Layout != want {
		t.Errorf("layouts: prepared %q, kept %q (%v), of the spec sent %q", p.Layout, sent, ok, want)
	}

	// A session with other secrets and another command has the layout it
	// had, and one with another image does not.
	again := stagedSessionSpec(t)
	again.Mounts = append(again.Mounts, runtime.Mount{HostPath: coord, ContainerPath: coordtransport.MountDir, ReadOnly: true})
	again.Env["TOKEN"], again.Command = "another", []string{"/bin/sh", "-c", "agent resume"}
	if next, prepErr := r.Prepare(t.Context(), again, 3); prepErr != nil || next.Layout != sent {
		t.Errorf("a session with new secrets: layout %q, %v; want %q", next.Layout, prepErr, sent)
	}
	again.Image = "cloudfield/standard:2"
	if next, prepErr := r.Prepare(t.Context(), again, 3); prepErr != nil || next.Layout == sent {
		t.Errorf("a session with another image: layout %q, %v; want another", next.Layout, prepErr)
	}

	again.Egress = true
	if _, err = r.Prepare(t.Context(), again, 3); err == nil {
		t.Error("prepared a session its create would refuse")
	}
	plain := stagedRuntime(t, newFakeHosts("run-a"))
	if _, err = plain.Prepare(t.Context(), spec, 3); err == nil {
		t.Error("prepared a session for machines that stage no disks")
	}
}

// A replacement is prepared only with the layout its session's VM was
// created with. Each call gives its own value and the runtime keeps none:
// a refused call after a good one leaves nothing to use, and the VM that
// would be replaced stays routed where it is.
func TestAReplacementIsPreparedOnlyWithTheLayoutItReplaces(t *testing.T) {
	hosts := newStagerHosts()
	r := stagedRuntime(t, hosts)
	spec := stagedSessionSpec(t)
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	layout, _ := r.Layout(id)
	source, _ := r.remote.on("run-a")
	host, generation, calls := source.host, source.generation, len(hosts.sent())

	spec.Env["TOKEN"] = "rotated"
	first, err := r.PrepareReplacement(t.Context(), spec, 3, layout)
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.PrepareReplacement(t.Context(), spec, 3, layout)
	if err != nil || !proto.Equal(first.Spec, again.Spec) || first.Layout != layout || !slices.Contains(first.Spec.GetEnv(), "TOKEN=rotated") {
		t.Fatalf("preparing again: %v; the same spec %v, layout %q", err, proto.Equal(first.Spec, again.Spec), first.Layout)
	}
	if first.Spec == again.Spec {
		t.Error("two calls share one spec")
	}

	other := stagedSessionSpec(t)
	other.Image = "cloudfield/standard:2"
	for name, prepare := range map[string]func() (Prepared, error){
		"no layout kept":      func() (Prepared, error) { return r.PrepareReplacement(t.Context(), spec, 3, "") },
		"another layout kept": func() (Prepared, error) { return r.PrepareReplacement(t.Context(), spec, 3, "sum of another layout") },
		"another image":       func() (Prepared, error) { return r.PrepareReplacement(t.Context(), other, 3, layout) },
	} {
		if p, refused := prepare(); refused == nil || p.Spec != nil || p.Files != nil || p.Ports != nil || p.Layout != "" {
			t.Errorf("%s: prepared %+v, %v; want an error and nothing", name, p, refused)
		}
	}
	if now, ok := r.remote.on("run-a"); !ok || now.host != host || now.generation != generation || len(hosts.sent()) != calls {
		t.Errorf("preparing changed the route of the VM it would replace, or called its machine: %v", hosts.sent())
	}
}

type listedHosts struct{ *builtHosts }

func (listedHosts) StateDirs() bool { return true }

// Where machines take a list, an agent with no state directory and one
// with several and files of the home both run there. The state disk is
// there for each, and what other machines are sent does not change.
func TestAStagedSessionListsItsAgentsStateDirectories(t *testing.T) {
	home := t.TempDir()
	base := func() runtime.Spec {
		spec := stagedSessionSpec(t)
		spec.Mounts = append(spec.Mounts[:2:2], spec.Mounts[3:]...)
		spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: home, ContainerPath: "/home/agent"})
		return spec
	}
	several := base()
	several.Mounts = append(several.Mounts,
		runtime.Mount{HostPath: "/srv/state/run-a", Subpath: "1", ContainerPath: "/home/agent/.a", Kind: runtime.MountState},
		runtime.Mount{HostPath: "/srv/state/run-a", ContainerPath: "/home/agent/.a/login.json", Kind: runtime.MountSeed},
		runtime.Mount{HostPath: "/srv/state/run-a", Subpath: "0", ContainerPath: "/home/agent/.b", Kind: runtime.MountState},
	)
	for name, c := range map[string]struct {
		spec runtime.Spec
		want []*hostpb.StateDir
	}{
		"none": {base(), nil},
		"several": {several, []*hostpb.StateDir{
			{Name: "1", Target: "/home/agent/.a", Seed: []string{"login.json"}, After: 1}, {Name: "0", Target: "/home/agent/.b", After: 1},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			hosts := newStagerHosts()
			hosts.target = "/var/lib/state"
			if _, err := stagedRuntime(t, listedHosts{hosts}).Create(t.Context(), c.spec); err != nil {
				t.Fatal(err)
			}
			got := hosts.specs[0]
			if want := (&hostpb.HostSpec{StateDisk: true, StateDirs: c.want}); !proto.Equal(&hostpb.HostSpec{StateDisk: got.GetStateDisk(), StateDirs: got.GetStateDirs()}, want) {
				t.Fatalf("state = %v; want %v", got.GetStateDirs(), want)
			}
			hosted := newStagerHosts()
			if _, err := stagedRuntime(t, hosted).Create(t.Context(), c.spec); err == nil || len(hosted.sent()) != 0 {
				t.Fatalf("create on machines that take no list = %v; want a refusal", err)
			}
		})
	}
}

// The memory events of a VM on another machine are its machine's. Here
// they read as a counter that is not there, which a watcher passes over.
func TestAVMElsewhereHasNoMemoryEventsHere(t *testing.T) {
	r := stagedRuntime(t, newStagerHosts())
	if _, err := r.Create(t.Context(), stagedSessionSpec(t)); err != nil {
		t.Fatal(err)
	}
	if _, own, err := r.MemoryEvents(t.Context(), idPrefix+"run-a"); !own || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("MemoryEvents = %v, %v; want the runtime's own answer that there is none", own, err)
	}
}

// A session that sleeps on its machine, and one whose agent has finished,
// is ready to have its work committed while its VM is up. One whose VM is
// off, or that its machine holds, is not.
func TestASleepingVMElsewhereIsReadyForCapture(t *testing.T) {
	hosts := newStagerHosts()
	r := stagedRuntime(t, hosts)
	id, err := r.Create(t.Context(), stagedSessionSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		state *hostpb.VMState
		ready bool
	}{
		"asleep":  {&hostpb.VMState{UnitActive: true, Booted: true, Paused: true}, true},
		"exited":  {&hostpb.VMState{UnitActive: true, Booted: true, Exited: true}, true},
		"off":     {&hostpb.VMState{Booted: true}, false},
		"on hold": {&hostpb.VMState{UnitActive: true, Booted: true, Paused: true, Holds: []string{"memory"}}, false},
	} {
		c.state.RunId, c.state.Generation = "run-a", 3
		hosts.mu.Lock()
		hosts.vms["run-a"] = c.state
		hosts.mu.Unlock()
		if err = r.BootForCapture(t.Context(), id); (err == nil) != c.ready {
			t.Errorf("%s: BootForCapture = %v; want ready %v", name, err, c.ready)
		}
		// The git service, which commits the work, answers wherever the VM
		// is up, and the agent's own calls only while its Main runs.
		if _, gitErr := r.Git(t.Context(), "run-a"); (gitErr == nil) != c.state.GetUnitActive() {
			t.Errorf("%s: Git = %v; want it to answer: %v", name, gitErr, c.state.GetUnitActive())
		}
		if _, runErr := r.remote.running(t.Context(), r.remote.vms["run-a"], "attach to"); (runErr == nil) != (c.state.GetUnitActive() && !c.state.GetExited()) {
			t.Errorf("%s: running = %v", name, runErr)
		}
	}
}

type environmentHosts struct {
	*builtHosts
	digests    map[string]string
	defaults   func(string, string, string) ([]string, string, error)
	emptyState bool
}

func (h environmentHosts) EmptyStateDisk() bool { return h.emptyState }

func (h environmentHosts) EnvironmentDefaults(_ context.Context, run, image, digest string) ([]string, string, error) {
	if h.defaults == nil {
		return nil, "", nil
	}
	return h.defaults(run, image, digest)
}

func (h environmentHosts) Environment(_ context.Context, run, image string) (string, error) {
	if run != "run-a" {
		return "", errors.New("wrong session")
	}
	digest, saved := h.digests[image]
	if saved && digest == "" {
		return "", errors.New("no copy yet")
	}
	return digest, nil
}

func TestSelectedWorkerStateDisk(t *testing.T) {
	const state, database = "/var/lib/state", "/home/agent/.codex/vm-sqlite"
	digest := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name, target, digest string
		enabled              bool
		mounts               []runtime.Mount
		checkout             string
		accept               bool
	}{
		{name: "no agent state", target: state, digest: digest, enabled: true, accept: true},
		{name: "disabled", target: state, digest: digest},
		{name: "no selection", target: state, enabled: true},
		{name: "invalid digest", target: state, enabled: true, digest: "invalid"},
		{name: "a login", target: "/home/agent/.claude", digest: digest, enabled: true},
		{name: "a database", target: database, digest: digest, enabled: true},
		{name: "over checkout", target: state, digest: digest, enabled: true, checkout: state + "/repo"},
		{name: "inside a share", target: state, digest: digest, enabled: true, mounts: []runtime.Mount{{ContainerPath: "/var/lib"}}},
		{name: "a seed", target: state, digest: digest, enabled: true, mounts: []runtime.Mount{{Kind: runtime.MountSeed, ContainerPath: "/home/agent/settings"}}},
		{name: "one database", target: database, digest: digest, accept: true, mounts: []runtime.Mount{{Kind: runtime.MountState, ContainerPath: database, Subpath: "0"}}},
		{name: "wrong target", target: state, digest: digest, enabled: true, mounts: []runtime.Mount{{Kind: runtime.MountState, ContainerPath: database, Subpath: "0"}}},
		{name: "wrong subpath", target: database, digest: digest, mounts: []runtime.Mount{{Kind: runtime.MountState, ContainerPath: database, Subpath: "1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := stagedSessionSpec(t)
			spec.Mounts = append(spec.Mounts[:2:2], spec.Mounts[3:]...)
			for _, mount := range tc.mounts {
				mount.HostPath = t.TempDir()
				spec.Mounts = append(spec.Mounts, mount)
			}
			if tc.checkout != "" {
				spec.WorktreeMountPath = tc.checkout
			}
			hosts := environmentHosts{builtHosts: newStagerHosts(), emptyState: tc.enabled}
			hosts.target = tc.target
			if tc.digest != "" {
				hosts.digests = map[string]string{spec.Image: tc.digest}
			}
			rt := stagedRuntime(t, hosts)
			id, err := rt.Create(t.Context(), spec)
			if !tc.accept {
				if err == nil || hosts.checkouts != 0 || len(hosts.sent()) != 0 {
					t.Fatalf("unexpected staging: %d checkouts, calls %v, err %v", hosts.checkouts, hosts.sent(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := hosts.specs[0]
			if !got.GetStateDisk() || len(got.GetStateDirs()) != 0 || len(got.GetHome()) != 0 {
				t.Fatal("expected the worker's own disk without extra mounts")
			}
			layout, _ := rt.Layout(id)
			replacement, err := rt.PrepareReplacement(t.Context(), spec, 3, layout)
			if err != nil || !proto.Equal(replacement.Spec, got) {
				t.Fatalf("replacement changed the layout, err %v", err)
			}
		})
	}
}

// A saved environment is named to its machine by its digest, and a session
// that starts from one with no digest yet sends no create.
func TestAStagedSessionNamesItsSavedEnvironment(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for name, c := range map[string]struct {
		digests map[string]string
		want    string
		refused bool
	}{
		"an image":              {nil, "", false},
		"a saved one":           {map[string]string{"cloudfield/member-a:1": digest}, digest, false},
		"a saved one, uncopied": {map[string]string{"cloudfield/member-a:1": ""}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			hosts := environmentHosts{builtHosts: newStagerHosts(), digests: c.digests}
			spec := stagedSessionSpec(t)
			if c.digests != nil {
				spec.Image = "cloudfield/member-a:1"
			}
			rt := stagedRuntime(t, hosts)
			_, err := rt.Create(t.Context(), spec)
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), "no copy yet") || len(hosts.sent()) != 0 {
					t.Fatalf("create = %v, sent %v; want it refused before any call", err, hosts.sent())
				}
				hosts.digests[spec.Image] = digest
				c.want = digest
				_, err = rt.Create(t.Context(), spec)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := hosts.specs[0].GetImageDigest(); got != c.want {
				t.Errorf("image digest = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStagedEnvironmentDefaults(t *testing.T) {
	const image = "cloudfield/member-a:1"
	digest := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name, dir, sessionDir, wantDir string
		env                            []string
		err                            error
		refuse                         bool
	}{
		{"defaults", "/app", "", "/app", []string{"A=one", "A=two", "B=base"}, nil, false},
		{"override", "/app", "/work", "/work", []string{"A=two", "B=base"}, nil, false},
		{"missing", "", "", "", nil, errors.New("unavailable"), true},
		{"relative", "app", "/work", "", nil, nil, true},
		{"invalid", "", "", "", []string{"oops"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hosts := environmentHosts{builtHosts: newStagerHosts(), digests: map[string]string{image: digest}}
			hosts.defaults = func(run, ref, sum string) ([]string, string, error) {
				if run != "run-a" || ref != image || sum != digest {
					t.Fatal("different selection")
				}
				return tc.env, tc.dir, tc.err
			}
			spec := stagedSessionSpec(t)
			spec.Image, spec.WorkingDir, spec.Env["B"] = image, tc.sessionDir, "session"
			_, err := stagedRuntime(t, hosts).Create(t.Context(), spec)
			if tc.refuse {
				if err == nil || len(hosts.sent()) != 0 {
					t.Fatalf("create sent with incomplete defaults: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := hosts.specs[0]
			if got.GetWorkingDir() != tc.wantDir || runtime.EnvValue(got.GetEnv(), "A") != "two" || runtime.EnvValue(got.GetEnv(), "B") != "session" {
				t.Fatal("selected spec did not preserve the image defaults and the session overrides")
			}
		})
	}
}
