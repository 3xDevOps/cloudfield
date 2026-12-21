//go:build kvm

package trialdisks

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/sharedhost"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

const (
	trialTeam   = teamkey.Key("ttrialdiskaa2")
	otherTeam   = teamkey.Key("ttrialdiskbb2")
	trialImage  = "docker.io/library/buildpack-deps:bookworm-scm"
	trialState  = "/var/lib/trial-state"
	trialTarget = "/workspace"
	trialUser   = "1000:1000"
)

type noEgress struct{}

func (noEgress) Set(*hostpb.EgressRequest) (int64, error) { return 1, nil }
func (noEgress) Remove(string)                            {}

// machine is one worker as a host's agent makes it: the VM engine of a
// host that keeps teams apart, the call service over it, and the provider
// as both the engine's checkout disks and the service's bound disks.
type machine struct {
	dir      string
	host     *vm.Host
	teams    *hostvm.Teams
	provider *Provider
}

// newMachine needs what the VM tests of internal/runtime/vm need:
// AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER, root
// and /dev/kvm. Every call it serves is trialTeam's.
func newMachine(t *testing.T) *machine {
	t.Helper()
	dir, kernel, server := os.Getenv("AETHER_VM_TEST_DIR"), os.Getenv("AETHER_VM_TEST_KERNEL"), os.Getenv("AETHER_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	if _, err := vm.AllowGuestHugePages(vm.HugePagesDir); err != nil {
		t.Fatal(err)
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, made := range []string{filepath.Join(dir, "vm"), filepath.Join(dir, "teams")} {
		if err = os.MkdirAll(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m := &machine{dir: dir, provider: New(dir, images, trialState)}
	t.Cleanup(func() { _ = m.provider.Close() })
	m.host, err = vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{server, vm.MonitorCommand}, Helper: server, MinFreeDisk: -1,
		HostCheck:     func() error { return nil },
		CheckoutDisks: m.provider,
		Teams: &vm.TeamLayout{
			Root: filepath.Join(dir, "teams"),
			Slice: func(team teamkey.Key) string {
				name, _ := teamslice.Name(team)
				return name
			},
			Cgroup: func(cgroupRoot string, team teamkey.Key) string {
				path, _ := teamslice.Path(cgroupRoot, team)
				return path
			},
			SameFilesystem: disk.SameFilesystem,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	room := scheduler.MachineStatus{
		MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 32 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20,
		StartDiskBytes: 1 << 30, Filesystems: []scheduler.MachineFilesystem{{Name: "trial data", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
	}
	m.teams = hostvm.NewTeams(m.host, noEgress{}, nil, func() scheduler.MachineStatus { return room }, dir,
		func(context.Context) (teamkey.Key, error) { return trialTeam, nil }, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = m.teams.Close() })
	return m
}

func seedGit(t *testing.T, dir string, stdin []byte, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, errOut.String())
	}
	return out
}

// stage makes a repository of one commit and stages its pack for team as
// a primary's transfer does, through the team's own stager. It returns the
// checkout a create of that commit names.
func (m *machine) stage(t *testing.T, team teamkey.Key) *hostpb.CheckoutStage {
	t.Helper()
	seed := t.TempDir()
	seedGit(t, seed, nil, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("a staged checkout\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedGit(t, seed, nil, "add", ".")
	seedGit(t, seed, nil, "-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "commit", "--quiet", "-m", "seed")
	commit := strings.TrimSpace(string(seedGit(t, seed, nil, "rev-parse", "HEAD")))
	pack := seedGit(t, seed, []byte(commit+"\n"), "pack-objects", "--stdout", "--revs", "--quiet")
	sum := sha256.Sum256(pack)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	dir, err := sharedhost.StageDir(m.dir, team)
	if err != nil {
		t.Fatal(err)
	}
	receive := (&hoststage.Stager{Dir: dir, MinFree: -1}).Receive(t.Context())
	if err = receive(hoststage.Header{Kind: hoststage.KindPack, Digest: digest, Size: int64(len(pack)), Commit: commit}, bytes.NewReader(pack)); err != nil {
		t.Fatal(err)
	}
	return &hostpb.CheckoutStage{PackDigest: digest, Commit: commit, Branch: "trial/work", Target: trialTarget, Uid: 1000, Gid: 1000, BaseBranch: "main"}
}

func trialSpec(run string, stage *hostpb.CheckoutStage) *hostpb.HostSpec {
	// The session writes its state and its checkout itself, then stays.
	script := fmt.Sprintf(`git -C %[1]s rev-parse HEAD > %[2]s/head && echo written > %[1]s/trial.txt && exec sleep infinity`, trialTarget, trialState)
	return &hostpb.HostSpec{
		Image: cmp.Or(os.Getenv("AETHER_TEST_IMAGE"), trialImage), User: trialUser, Tty: true,
		Env:     []string{"AETHER_RUN_ID=" + run, "HOME=/home/aether"},
		Command: []string{"/bin/sh", "-c", script}, WorkingDir: trialTarget,
		CpuLimit: 1, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
		Checkouts: []*hostpb.CheckoutStage{stage}, StateDisk: true,
	}
}

// calls makes the numbered calls of one session's generation 1.
type calls struct {
	t     *testing.T
	teams *hostvm.Teams
	run   string
	seq   int64
}

func (c *calls) do(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	c.t.Helper()
	c.seq++
	req.OpId, req.RunId, req.Generation, req.Seq = fmt.Sprintf("trial-%s-%d", c.run, c.seq), c.run, 1, c.seq
	reply, err := c.teams.Call(ctx, req)
	if err != nil {
		c.t.Fatalf("%s: %v", req.GetOp(), err)
	}
	return reply
}

// create admits and asks for the session's VM under ctx.
func (c *calls) create(ctx context.Context, spec *hostpb.HostSpec) *hostpb.CallReply {
	c.t.Helper()
	admitted := c.do(ctx, &hostpb.CallRequest{Op: "admit"})
	if admitted.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("admit = %v", admitted)
	}
	return c.do(ctx, &hostpb.CallRequest{Op: "create", Spec: spec, Reservation: admitted.GetReservation()})
}

// inGuest runs script in the VM as the session's user until it exits 0.
func inGuest(t *testing.T, vsock, script string) {
	t.Helper()
	client, err := guest.Dial(vsock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	var code int
	for deadline, i := time.Now().Add(time.Minute), 0; ; i++ {
		p, spawnErr := client.Spawn(t.Context(), guest.ProcessSpec{ID: fmt.Sprintf("trial-%d-%d", time.Now().UnixNano(), i), Argv: []string{"/bin/sh", "-c", script}, User: trialUser})
		if spawnErr != nil {
			t.Fatal(spawnErr)
		}
		if code, err = p.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if code == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: exit %d", script, code)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// One team's session is made on a worker under a create statement, with its
// checkout on a disk made from the pack the team staged and its state on a
// disk of its own: the guest writes both, and the machine names the
// generation's checkout, state disk and wake count afterwards.
func TestKVMTrialSessionRunsOnItsBoundDisks(t *testing.T) {
	m := newMachine(t)
	run := fmt.Sprintf("run-trial%x", time.Now().Unix())
	const create = "create-trial-1"
	stage := m.stage(t, trialTeam)
	spec := trialSpec(run, stage)
	binding := hostvm.Binding{Team: trialTeam, Run: run, Generation: 1, Create: create, Checkout: stage}
	stated := hostvm.Stated(t.Context(), create)

	// With no disks bound the machine takes no such VM, statement or not.
	if err := m.teams.Takes(run, 1, spec); err == nil {
		t.Fatal("a machine with no disks bound takes a VM on disks")
	}
	m.teams.BindDisks(m.provider)
	if err := m.teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}

	// Nothing is bound until the worker prepared exactly this create.
	if _, err := m.provider.Bound(t.Context(), binding); err == nil {
		t.Fatal("disks are bound before they were prepared")
	}
	unready := &calls{t: t, teams: m.teams, run: run + "u"}
	if r := unready.create(stated, trialSpec(unready.run, stage)); r.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a create with no disks prepared = %v", r)
	}
	forged := proto.CloneOf(stage)
	forged.PackDigest = "sha256:" + strings.Repeat("0", 64)
	if err := m.provider.Prepare(t.Context(), hostvm.Binding{Team: trialTeam, Run: run + "f", Generation: 1, Create: create, Checkout: forged}); err == nil {
		t.Fatal("a pack of another digest was unpacked")
	}
	if err := m.provider.Prepare(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]hostvm.Binding{
		"another create":     {Team: trialTeam, Run: run, Generation: 1, Create: "create-trial-2", Checkout: stage},
		"another generation": {Team: trialTeam, Run: run, Generation: 2, Create: create, Checkout: stage},
		"another team":       {Team: otherTeam, Run: run, Generation: 1, Create: create, Checkout: stage}, // staged by trialTeam alone
		"another checkout":   {Team: trialTeam, Run: run, Generation: 1, Create: create, Checkout: forged},
	} {
		if _, err := m.provider.Bound(t.Context(), other); err == nil {
			t.Errorf("%s got the session's disks", name)
		}
		if err := m.provider.Prepare(t.Context(), other); err == nil {
			t.Errorf("%s was prepared over the session's disks", name)
		}
	}

	c := &calls{t: t, teams: m.teams, run: run}
	key := trialTeam.String() + "-" + run
	t.Cleanup(func() { _ = m.host.Destroy(context.Background(), key) })
	if r := c.create(stated, spec); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if r := c.do(t.Context(), &hostpb.CallRequest{Op: "boot"}); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("boot = %v", r)
	}
	if got, err := m.teams.VMKey(t.Context(), run, 1); err != nil || got != key {
		t.Fatalf("VMKey = %q, %v", got, err)
	}

	held, err := m.provider.Held(trialTeam, run, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The checkout's key is the team's own, and maps to the run a receipt
	// names it by.
	if held.Create != create || held.Run != run || held.Checkout.Key != key || held.Checkout.Base != stage.GetCommit() || held.Checkout.Branch != stage.GetBranch() {
		t.Errorf("held = %+v", held)
	}
	own, vms := filepath.Join(m.dir, "teams", trialTeam.String())+"/", filepath.Join(m.dir, "teams", trialTeam.String(), "vm")+"/"
	for _, path := range []string{held.CheckoutDisk, held.StateDisk} {
		if info, statErr := os.Lstat(path); statErr != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: %v", path, statErr)
		}
		if !strings.HasPrefix(path, own) || strings.HasPrefix(path, vms) {
			t.Errorf("%s is not in the team's folder outside its VMs", path)
		}
	}
	if _, err = m.provider.Held(trialTeam, run, 2); err == nil {
		t.Error("another generation holds the session's disks")
	}
	if _, err = m.provider.Held(otherTeam, run, 1); err == nil {
		t.Error("another team holds the session's disks")
	}
	// Another team binds a session of the same ID from its own staged pack,
	// to disks of its own under its own key.
	theirs := hostvm.Binding{Team: otherTeam, Run: run, Generation: 1, Create: create, Checkout: m.stage(t, otherTeam)}
	if err = m.provider.Prepare(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	other, err := m.provider.Held(otherTeam, run, 1)
	if err != nil {
		t.Fatal(err)
	}
	if other.Checkout.Key == held.Checkout.Key || other.CheckoutDisk == held.CheckoutDisk || other.StateDir == held.StateDir ||
		!strings.HasPrefix(other.CheckoutDisk, filepath.Join(m.dir, "teams", otherTeam.String())+"/") {
		t.Errorf("another team's session of the same ID holds %+v beside %+v", other, held)
	}
	if again, heldErr := m.provider.Held(trialTeam, run, 1); heldErr != nil || again != held {
		t.Errorf("after another team's binding the session holds %+v, %v", again, heldErr)
	}

	vsock, err := m.host.VsockPath(key)
	if err != nil {
		t.Fatal(err)
	}
	// The guest answers from both disks: the state the session wrote names
	// the staged commit, and the checkout is on its branch with the file
	// the session added.
	inGuest(t, vsock, fmt.Sprintf(`test "$(cat %s/head)" = %s`, trialState, stage.GetCommit()))
	inGuest(t, vsock, fmt.Sprintf(`cd %s && test "$(git rev-parse --abbrev-ref HEAD)" = %s && test "$(cat trial.txt)" = written && test "$(cat README.md)" = "a staged checkout"`, trialTarget, stage.GetBranch()))
	inGuest(t, vsock, fmt.Sprintf(`test "$(findmnt -n -o FSTYPE --target %s)" != virtiofs && test "$(findmnt -n -o FSTYPE --target %s)" != virtiofs`, trialTarget, trialState))
	g, err := guest.DialGit(vsock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	head, clean, err := g.Observe(t.Context(), key)
	if err != nil || head != stage.GetCommit() {
		t.Errorf("the guest's git service observes %q, %v", head, err)
	}
	t.Logf("the guest's git service observes %s, clean %v", head, clean)

	state, err := m.host.State(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Booted || state.WakeCount == 0 {
		t.Errorf("after its boot the VM is booted %v with wake count %d", state.Booted, state.WakeCount)
	}
	t.Logf("team %s session %s generation 1 create %s: checkout %s on %s, state disk %s, wake %d", trialTeam, run, held.Create, held.Run, held.CheckoutDisk, held.StateDisk, state.WakeCount)
}
