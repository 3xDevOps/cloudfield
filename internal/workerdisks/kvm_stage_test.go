//go:build kvm

package workerdisks

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

const (
	kvmTeam      = teamkey.Key("tworkerdiska2")
	kvmImage     = "docker.io/library/buildpack-deps:bookworm-scm"
	kvmStateName = "var/lib/state"
	kvmState     = "/var/lib/state"
	kvmTarget    = "/workspace"
	kvmUser      = "1000:1000"
)

type noEgress struct{}

func (noEgress) Set(*hostpb.EgressRequest) (int64, error) { return 1, nil }
func (noEgress) Remove(string)                            {}

// kvmMachine is one worker as a host's agent makes it: the VM engine of a
// host that keeps teams apart, the call service over it, and the provider
// as both the engine's checkout disks and the service's bound disks. Its
// data directory, image store and prepared disks are its own.
type kvmMachine struct {
	dir      string
	host     *vm.Host
	teams    *hostvm.Teams
	provider *Provider
}

// newKVMMachine needs what the VM tests of internal/runtime/vm need:
// CLOUDFIELD_VM_TEST_DIR, CLOUDFIELD_VM_TEST_KERNEL and CLOUDFIELD_VM_TEST_SERVER, root
// and /dev/kvm. Every call it serves is kvmTeam's.
func newKVMMachine(t *testing.T, name string) *kvmMachine {
	t.Helper()
	root, kernel, server := os.Getenv("CLOUDFIELD_VM_TEST_DIR"), os.Getenv("CLOUDFIELD_VM_TEST_KERNEL"), os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if root == "" || kernel == "" || server == "" {
		t.Skip("set CLOUDFIELD_VM_TEST_DIR, CLOUDFIELD_VM_TEST_KERNEL and CLOUDFIELD_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	if _, err := vm.AllowGuestHugePages(vm.HugePagesDir); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, name)
	for _, made := range []string{filepath.Join(dir, "vm"), filepath.Join(dir, "teams")} {
		if err := os.MkdirAll(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	m := &kvmMachine{dir: dir, provider: New(dir, images, kvmStateName, kvmState)}
	t.Cleanup(func() { _ = m.provider.Close() })
	m.host, err = vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{server, vm.MonitorCommand}, Helper: server, MinFreeDisk: -1,
		HostCheck:     func() error { return nil },
		CheckoutDisks: m.provider,
		Teams: &vm.TeamLayout{
			Root: filepath.Join(dir, "teams"),
			Slice: func(team teamkey.Key) string {
				slice, _ := teamslice.Name(team)
				return slice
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
		StartDiskBytes: 1 << 30, Filesystems: []scheduler.MachineFilesystem{{Name: "test data", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
	}
	m.teams = hostvm.NewTeams(m.host, noEgress{}, nil, func() scheduler.MachineStatus { return room }, dir,
		func(context.Context) (teamkey.Key, error) { return kvmTeam, nil }, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = m.teams.Close() })
	m.teams.BindDisks(m.provider)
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

// seedPack makes a repository of one commit and returns its pack with the
// checkout a create of that commit names.
func seedPack(t *testing.T) ([]byte, *hostpb.CheckoutStage) {
	t.Helper()
	return seedPackOf(t, "a staged checkout\n")
}

// seedPackOf is seedPack for a commit whose one file holds readme.
func seedPackOf(t *testing.T, readme string) ([]byte, *hostpb.CheckoutStage) {
	t.Helper()
	seed := t.TempDir()
	seedGit(t, seed, nil, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte(readme), 0o644); err != nil {
		t.Fatal(err)
	}
	seedGit(t, seed, nil, "add", ".")
	seedGit(t, seed, nil, "-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "commit", "--quiet", "-m", "seed")
	commit := strings.TrimSpace(string(seedGit(t, seed, nil, "rev-parse", "HEAD")))
	pack := seedGit(t, seed, []byte(commit+"\n"), "pack-objects", "--stdout", "--revs", "--quiet")
	sum := sha256.Sum256(pack)
	return pack, &hostpb.CheckoutStage{
		PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: commit, Branch: "work/session", Target: kvmTarget, Uid: 1000, Gid: 1000, BaseBranch: "main",
	}
}

// receive stages pack for the machine's team as a controller's transfer
// does, through the team's own stager.
func (m *kvmMachine) receive(t *testing.T, pack []byte, stage *hostpb.CheckoutStage) {
	t.Helper()
	dir, err := sharedhost.StageDir(m.dir, kvmTeam)
	if err != nil {
		t.Fatal(err)
	}
	receive := (&hoststage.Stager{Dir: dir, MinFree: -1}).Receive(t.Context())
	if err = receive(hoststage.Header{Kind: hoststage.KindPack, Digest: stage.GetPackDigest(), Size: int64(len(pack)), Commit: stage.GetCommit()}, bytes.NewReader(pack)); err != nil {
		t.Fatal(err)
	}
}

// onBranch is stage for a session whose branch is branch: a team's
// sessions on one machine each have their own.
func onBranch(stage *hostpb.CheckoutStage, branch string) *hostpb.CheckoutStage {
	c := proto.CloneOf(stage)
	c.Branch = branch
	return c
}

func kvmSpec(run string, stage *hostpb.CheckoutStage, script string) *hostpb.HostSpec {
	return &hostpb.HostSpec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), kvmImage), User: kvmUser, Tty: true,
		Env:     []string{"CLOUDFIELD_RUN_ID=" + run, "HOME=/home/cloudfield"},
		Command: []string{"/bin/sh", "-c", script}, WorkingDir: kvmTarget,
		CpuLimit: 1, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
		Checkouts: []*hostpb.CheckoutStage{stage}, StateDisk: true,
	}
}

// kvmCalls makes the numbered calls of one generation of one session.
type kvmCalls struct {
	t          *testing.T
	m          *kvmMachine
	run        string
	generation int64
	seq        int64
}

func (c *kvmCalls) do(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	c.t.Helper()
	c.seq++
	req.OpId, req.RunId, req.Generation, req.Seq = fmt.Sprintf("disks-%s-%d-%d", c.run, c.generation, c.seq), c.run, c.generation, c.seq
	reply, err := c.m.teams.Call(ctx, req)
	if err != nil {
		c.t.Fatalf("%s: %v", req.GetOp(), err)
	}
	return reply
}

// start makes the session's VM under the create statement create, boots
// it and returns its vsock device.
func (c *kvmCalls) start(create string, spec *hostpb.HostSpec) string {
	c.t.Helper()
	ctx := c.t.Context()
	admitted := c.do(ctx, &hostpb.CallRequest{Op: "admit"})
	if admitted.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("admit = %v", admitted)
	}
	key := checkoutKey(kvmTeam, c.run)
	c.t.Cleanup(func() { _ = c.m.host.Destroy(context.Background(), key) })
	if r := c.do(hostvm.Stated(ctx, create), &hostpb.CallRequest{Op: "create", Spec: spec, Reservation: admitted.GetReservation()}); r.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("create = %v", r)
	}
	if r := c.do(ctx, &hostpb.CallRequest{Op: "boot"}); r.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("boot = %v", r)
	}
	vsock, err := c.m.host.VsockPath(key)
	if err != nil {
		c.t.Fatal(err)
	}
	return vsock
}

// down ends the session and powers its VM off. A VM with a checkout disk
// lingers after its session ended, with its git service up and its disks
// mounted, and is neither released nor to be read as stopped until it is
// off. The machine's calls power no lingering VM off, so the test asks
// the guest.
func (c *kvmCalls) down(vsock string) {
	c.t.Helper()
	ctx := c.t.Context()
	if r := c.do(ctx, &hostpb.CallRequest{Op: "stop"}); r.GetStatus() != hostcall.StatusDone {
		c.t.Fatalf("stop = %v", r)
	}
	if err := c.m.teams.Release(ctx, c.run, c.generation, func(hostvm.Held) (string, error) { return strings.Repeat("ef", 32), nil }); err == nil {
		c.t.Fatal("a VM that lingers after its session ended was released")
	}
	client, err := guest.Dial(vsock)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if err = client.PowerOff(ctx); err != nil {
		c.t.Fatal(err)
	}
	key := checkoutKey(kvmTeam, c.run)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		state, stateErr := c.m.host.State(ctx, key)
		if stateErr != nil {
			c.t.Fatal(stateErr)
		}
		if !state.UnitActive {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("the VM is still up a minute after its guest powered off: %+v", state)
		}
	}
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
		p, spawnErr := client.Spawn(t.Context(), guest.ProcessSpec{ID: fmt.Sprintf("disks-%d-%d", time.Now().UnixNano(), i), Argv: []string{"/bin/sh", "-c", script}, User: kvmUser})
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

// imageOf opens the raw image at path as a controller would send it.
func imageOf(t *testing.T, path string) Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		t.Fatal(err)
	}
	return Image{Data: f, Size: size, Digest: [sha256.Size]byte(sum.Sum(nil))}
}

// flatImage opens a flattened checkout disk under the length and digest
// its flattening counted: the image is as long as the disk may grow, and
// is read whole as seldom as the test can.
func flatImage(t *testing.T, flat gitengine.FlatDisk) Image {
	t.Helper()
	f, err := os.Open(flat.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	digest, err := hex.DecodeString(flat.Digest)
	if err != nil || len(digest) != sha256.Size {
		t.Fatalf("the flattened disk's digest %q: %v", flat.Digest, err)
	}
	return Image{Data: f, Size: flat.Size, Digest: [sha256.Size]byte(digest)}
}

// release removes the stopped VM of run's generation with all the machine
// keeps of it, as the machine's own removal does.
func (m *kvmMachine) release(t *testing.T, run string, generation int64, mark string) {
	t.Helper()
	err := m.teams.Release(t.Context(), run, generation, func(h hostvm.Held) (string, error) {
		if h.Instance == "" || !h.Booted || !h.Stopped || h.Wake == 0 || h.State == nil || !slices.Equal(h.Checkouts, []string{run}) {
			return "", fmt.Errorf("the removal was shown %+v", h)
		}
		return mark, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if held, heldErr := m.provider.Held(kvmTeam, run, generation); heldErr == nil {
		t.Fatalf("after its release the machine holds %+v", held)
	}
	if _, stateErr := m.host.State(t.Context(), checkoutKey(kvmTeam, run)); stateErr == nil {
		t.Fatal("after its release the VM is still there")
	}
}

// A session that ran on one machine is stopped there, its checkout disk
// flattened to one raw image and its state disk read, and released. The
// two images make its next generation's disks on another machine, which
// has nothing of the first: the VM made on them finds the state the
// session wrote, and its checkout with the file it staged and the file it
// left loose. An unrelated session runs on that machine throughout, and a
// third checkout is prepared while the images are installed. The session
// is known never to have been confined, so its checkout takes no reset.
func TestKVMWorkerDisksRestoreAReleasedSessionOnAnotherMachine(t *testing.T) {
	src, dst := newKVMMachine(t, "src"), newKVMMachine(t, "dst")
	ctx := t.Context()
	pack, stage := seedPack(t)
	src.receive(t, pack, stage)
	dst.receive(t, pack, stage)
	stamp := time.Now().Unix()
	run, other, third := fmt.Sprintf("run-a%x", stamp), fmt.Sprintf("run-b%x", stamp), fmt.Sprintf("run-c%x", stamp)
	key := domain.RunID(checkoutKey(kvmTeam, run))

	// Generation 1 on the source writes its state, stages one file and
	// leaves another loose.
	first := hostvm.Binding{Team: kvmTeam, Run: run, Generation: 1, Create: "create-1", Checkout: stage}
	if err := src.provider.Prepare(ctx, first); err != nil {
		t.Fatal(err)
	}
	wrote := fmt.Sprintf(`git -C %[1]s rev-parse HEAD > %[2]s/head && echo staged > %[1]s/staged.txt && git -C %[1]s add staged.txt && echo loose > %[1]s/loose.txt && sync && exec sleep infinity`, kvmTarget, kvmState)
	one := &kvmCalls{t: t, m: src, run: run, generation: 1}
	vsock := one.start(first.Create, kvmSpec(run, stage, wrote))
	inGuest(t, vsock, fmt.Sprintf(`test "$(cat %s/head)" = %s && test "$(cat %s/loose.txt)" = loose`, kvmState, stage.GetCommit(), kvmTarget))
	inGuest(t, vsock, fmt.Sprintf(`test "$(findmnt -n -o FSTYPE --target %s)" != virtiofs && test "$(findmnt -n -o FSTYPE --target %s)" != virtiofs`, kvmTarget, kvmState))
	observed, err := guest.DialGit(vsock)
	if err != nil {
		t.Fatal(err)
	}
	// In its VM the checkout has the machine's own key for it.
	if head, _, observeErr := observed.Observe(ctx, string(key)); observeErr != nil || head != stage.GetCommit() {
		t.Fatalf("the guest's git service observes %q, %v", head, observeErr)
	}
	_ = observed.Close()

	// A running VM is neither released nor flattened.
	if err = src.teams.Release(ctx, run, 1, func(hostvm.Held) (string, error) { return strings.Repeat("ab", 32), nil }); err == nil {
		t.Fatal("a running VM was released")
	}
	git, _, err := src.provider.git(kvmTeam)
	if err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	if _, err = git.FlattenVMCheckout(ctx, key, filepath.Join(scratch, "running.raw")); err == nil {
		t.Fatal("the checkout of a VM nobody said was stopped was flattened")
	}
	one.down(vsock)
	held, err := src.provider.Held(kvmTeam, run, 1)
	if err != nil {
		t.Fatal(err)
	}
	var flat gitengine.FlatDisk
	err = src.provider.whileStopped(key, func() (flatErr error) {
		flat, flatErr = git.FlattenVMCheckout(ctx, key, filepath.Join(scratch, "checkout.raw"))
		return flatErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(flat.Path); statErr != nil || info.Size() != flat.Size {
		t.Fatalf("the flattened disk is %d bytes, and its file: %v, %v", flat.Size, info, statErr)
	}
	// The state disk is copied before the release removes it.
	stateCopy := filepath.Join(scratch, "state.img")
	if out, copyErr := exec.Command("cp", "--sparse=always", held.StateDisk, stateCopy).CombinedOutput(); copyErr != nil {
		t.Fatalf("copy the state disk: %v: %s", copyErr, out)
	}
	src.release(t, run, 1, strings.Repeat("ab", 32))

	// The destination runs an unrelated session of the team from before
	// the images arrive.
	// Neither it nor the third session is released: each run of the test
	// has branches of its own for them.
	unrelated := hostvm.Binding{Team: kvmTeam, Run: other, Generation: 1, Create: "create-other", Checkout: onBranch(stage, "work/"+other)}
	if err = dst.provider.Prepare(ctx, unrelated); err != nil {
		t.Fatal(err)
	}
	otherVsock := (&kvmCalls{t: t, m: dst, run: other, generation: 1}).start(unrelated.Create, kvmSpec(other, unrelated.Checkout, `echo theirs > `+kvmTarget+`/theirs.txt && exec sleep infinity`))
	inGuest(t, otherVsock, `test "$(cat `+kvmTarget+`/theirs.txt)" = theirs`)

	// A state image of another name than the machine's own, and a
	// checkout image of other bytes than it names, make no disks.
	second := hostvm.Binding{Team: kvmTeam, Run: run, Generation: 2, Create: "create-2", Checkout: stage}
	if err = dst.provider.StageState(ctx, second, []string{"home"}, imageOf(t, stateCopy)); err == nil {
		t.Fatal("a state image of another directory was staged")
	}
	forged := imageOf(t, stateCopy)
	forged.Digest[0] ^= 1
	if err = dst.provider.StageCheckout(ctx, second, forged); err == nil {
		t.Fatal("a checkout image of another digest was installed")
	}
	if _, err = dst.provider.Bound(ctx, second); err == nil {
		t.Fatal("disks are bound after two refused images")
	}
	if err = dst.provider.Discard(ctx, second); err != nil {
		t.Fatal(err)
	}

	// The images are installed while a third checkout is prepared.
	prepared := make(chan error, 1)
	go func() {
		prepared <- dst.provider.Prepare(ctx, hostvm.Binding{Team: kvmTeam, Run: third, Generation: 1, Create: "create-third", Checkout: onBranch(stage, "work/"+third)})
	}()
	if err = dst.provider.StageState(ctx, second, []string{kvmStateName}, imageOf(t, stateCopy)); err != nil {
		t.Fatal(err)
	}
	staging := time.Now()
	if err = dst.provider.StageCheckout(ctx, second, flatImage(t, flat)); err != nil {
		t.Fatal(err)
	}
	t.Logf("a checkout image of %d bytes was installed in %s", flat.Size, time.Since(staging).Round(time.Second))
	if err = <-prepared; err != nil {
		t.Fatalf("a checkout prepared beside the installed images: %v", err)
	}
	if _, err = dst.provider.Bound(ctx, hostvm.Binding{Team: kvmTeam, Run: run, Generation: 2, Create: "create-3", Checkout: stage}); err == nil {
		t.Fatal("another create got the staged disks")
	}
	// The running session's checkout was never said to be stopped.
	if _, guestErr := dst.provider.guest(ctx, domain.RunID(checkoutKey(kvmTeam, other))); errors.Is(guestErr, guest.ErrVMNotRunning) {
		t.Fatal("installing one session's images said another session's VM was stopped")
	}

	// Generation 2 writes nothing itself: what it finds is what the
	// images held.
	two := &kvmCalls{t: t, m: dst, run: run, generation: 2}
	vsock = two.start(second.Create, kvmSpec(run, stage, "exec sleep infinity"))
	inGuest(t, vsock, fmt.Sprintf(`test "$(cat %s/head)" = %s`, kvmState, stage.GetCommit()))
	inGuest(t, vsock, fmt.Sprintf(`cd %s && test "$(git rev-parse --abbrev-ref HEAD)" = %s && test "$(git rev-parse HEAD)" = %s && test "$(cat README.md)" = "a staged checkout"`, kvmTarget, stage.GetBranch(), stage.GetCommit()))
	inGuest(t, vsock, fmt.Sprintf(`cd %s && test "$(git status --porcelain | sort | tr '\n' ,)" = "?? loose.txt,A  staged.txt," && test "$(cat loose.txt)" = loose && test "$(cat staged.txt)" = staged`, kvmTarget))
	observed, err = guest.DialGit(vsock)
	if err != nil {
		t.Fatal(err)
	}
	if head, _, observeErr := observed.Observe(ctx, string(key)); observeErr != nil || head != stage.GetCommit() {
		t.Fatalf("on the destination the guest's git service observes %q, %v", head, observeErr)
	}
	_ = observed.Close()
	state, err := dst.host.State(ctx, string(key))
	if err != nil || !state.Booted || state.WakeCount == 0 {
		t.Fatalf("after its boot on the destination the VM is %+v, %v", state, err)
	}

	// Its release there removes its disks and leaves the other two
	// sessions' as they are.
	two.down(vsock)
	dst.release(t, run, 2, strings.Repeat("cd", 32))
	inGuest(t, otherVsock, `test "$(cat `+kvmTarget+`/theirs.txt)" = theirs && test "$(cat `+kvmTarget+`/README.md)" = "a staged checkout"`)
	if _, err = dst.provider.Held(kvmTeam, other, 1); err != nil {
		t.Fatalf("after the release the running session's disks: %v", err)
	}
	if _, err = dst.provider.Held(kvmTeam, third, 1); err != nil {
		t.Fatalf("after the release the prepared checkout: %v", err)
	}

	// The released session's branch is free on the destination again, from
	// a base branch that has moved on and with the other two sessions held:
	// its next create is prepared, discarded and prepared again.
	newer, moved := seedPackOf(t, fmt.Sprintf("a later commit %d\n", stamp))
	dst.receive(t, newer, moved)
	again := hostvm.Binding{Team: kvmTeam, Run: run, Generation: 3, Create: "create-4", Checkout: moved}
	for range 2 {
		if err = dst.provider.Prepare(ctx, again); err != nil {
			t.Fatalf("the released session's next generation on its branch: %v", err)
		}
		if _, err = dst.provider.Bound(ctx, again); err != nil {
			t.Fatal(err)
		}
		if err = dst.provider.Discard(ctx, again); err != nil {
			t.Fatal(err)
		}
	}
	inGuest(t, otherVsock, `test "$(cat `+kvmTarget+`/theirs.txt)" = theirs && test "$(cat `+kvmTarget+`/README.md)" = "a staged checkout"`)
	for _, kept := range []string{other, third} {
		if _, err = dst.provider.Held(kvmTeam, kept, 1); err != nil {
			t.Fatalf("after the discards the disks of %s: %v", kept, err)
		}
	}
}
