//go:build kvm

package fleetsession

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/hostvm/trialdisks"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/sharedhost"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	kvmStatedImage  = "docker.io/library/buildpack-deps:bookworm-scm"
	kvmStatedState  = "/var/lib/trial-state"
	kvmStatedTarget = "/workspace"
	kvmStatedUser   = "1000:1000"
	kvmStatedBranch = "trial/work"
)

// kvmStatedSeen is what kvmStatedSession saw of the one session it made,
// once its guest had answered from both disks. Every member is read back
// from the worker: its checks, its VM engine and its disks. None is copied
// from what the test asked for.
type kvmStatedSeen struct {
	// Worker is the ID of the enrolment the worker was started with.
	Worker string
	Team   teamkey.Key
	Run    string
	// Controller is the key of the team certificate the link was opened
	// for, as the certificate writes it.
	Controller string
	Generation int64
	// CreateID is the create ID of the statement the create carried.
	CreateID string
	// Admission is the worker's stored record of what the generation was
	// admitted under. Its GrantID is the reference of the serve order.
	Admission workercheck.Admission
	// Wake is the wake count the VM's record holds, above zero.
	Wake uint64
	// ReceiptCheckout is the ID a receipt names the session's checkout by.
	ReceiptCheckout string
	// Answered is when the guest's answer from both disks arrived. It
	// keeps this process's monotonic reading: take elapsed times with Sub
	// or Since, and do not round it or write it out first.
	Answered time.Time
}

// kvmStatedStage makes a repository of one commit and stages its pack for
// team through the team's own stager, as a primary's transfer does.
func kvmStatedStage(t *testing.T, dataDir string, team teamkey.Key) *hostpb.CheckoutStage {
	t.Helper()
	seed := t.TempDir()
	git := func(stdin []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", seed, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...)
		cmd.Stdin = bytes.NewReader(stdin)
		var errOut bytes.Buffer
		cmd.Stderr = &errOut
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, errOut.String())
		}
		return out
	}
	git(nil, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(nil, "add", ".")
	git(nil, "-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "commit", "--quiet", "-m", "seed")
	commit := strings.TrimSpace(string(git(nil, "rev-parse", "HEAD")))
	pack := git([]byte(commit+"\n"), "pack-objects", "--stdout", "--revs", "--quiet")
	sum := sha256.Sum256(pack)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	dir, err := sharedhost.StageDir(dataDir, team)
	if err != nil {
		t.Fatal(err)
	}
	receive := (&hoststage.Stager{Dir: dir, MinFree: -1}).Receive(t.Context())
	if err = receive(hoststage.Header{Kind: hoststage.KindPack, Digest: digest, Size: int64(len(pack)), Commit: commit}, bytes.NewReader(pack)); err != nil {
		t.Fatal(err)
	}
	return &hostpb.CheckoutStage{PackDigest: digest, Commit: commit, Branch: kvmStatedBranch, Target: kvmStatedTarget, Uid: 1000, Gid: 1000, BaseBranch: "main"}
}

// kvmStatedAnswer runs script as the session's user in the VM of run and
// returns what it wrote. It reaches the guest as g's controller does:
// through the guest channel its peer opens on the connection the worker
// dialed.
func kvmStatedAnswer(ctx context.Context, g *kvmGuest, run, script string) (string, error) {
	conn, err := guest.NewClient(func(dialCtx context.Context) (net.Conn, error) {
		return g.reach.DialGuest(dialCtx, run, 1, guest.APIPort)
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	spawnCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, err := conn.Spawn(spawnCtx, guest.ProcessSpec{
		ID: fmt.Sprintf("answer-%d", time.Now().UnixNano()), User: kvmStatedUser, Env: []string{runtime.RootPath}, Dir: "/", Lossless: true,
		Argv: []string{"/bin/sh", "-c", script},
	})
	if err != nil {
		return "", err
	}
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(spawnCtx); err != nil {
		return "", err
	}
	go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
	out, err := io.ReadAll(att.Stdout())
	return string(out), err
}

// kvmStatedSession is the isolated trial of one session made on a worker
// under its controller's signed create statement, on disks bound to its
// team: a checkout made from a pack the team staged and a state disk of
// its own.
//
// The worker is real: its checks, the session path, a VM engine that keeps
// teams apart and the trial disk provider, in the test's process. What it
// serves is synthetic. A serve order the test signs assigns one team to
// this worker, so the worker is chosen before the trial starts and no
// placement is shown. The controller is an SSH peer on loopback that holds
// the team's key and checks nothing a controller must. The worker dials
// it, and the create, the boot and the guest's answer all cross that
// connection.
//
// Once the guest has answered from both disks, and the worker's link,
// records, VM and disks have been read back and agree, then is called with
// what was seen, where then is not nil. It runs on the test's goroutine
// with no lock of the worker, the session path or the test held, while the
// same worker and VM are alive: h is that worker, its session path at h.s
// and its data directory at h.dir. An error from then fails the test.
// Nothing is released, drained or deleted before or after it: the test's
// cleanup removes what the trial made, and is no release.
func kvmStatedSession(t *testing.T, then func(ctx context.Context, h *house, seen kvmStatedSeen) error) {
	t.Helper()
	dir := os.Getenv("AETHER_VM_TEST_DIR")
	kernel, server := os.Getenv("AETHER_VM_TEST_KERNEL"), os.Getenv("AETHER_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	team, err := teamkey.Parse(teamA)
	if err != nil {
		t.Fatal(err)
	}
	controllerKey := firstOfA
	run := fmt.Sprintf("run-stated%x", time.Now().Unix())
	key := team.String() + "-" + run
	teamDir, checks := filepath.Join(dir, "teams", team.String()), filepath.Join(dir, "host", "checks.json")
	// The trial starts a worker with no history, and removes nothing it
	// did not make.
	for _, left := range []string{teamDir, checks} {
		if _, err = os.Lstat(left); !os.IsNotExist(err) {
			t.Fatalf("%s is left from an earlier run, or cannot be read: %v", left, err)
		}
	}
	if _, err = vm.AllowGuestHugePages(vm.HugePagesDir); err != nil {
		t.Fatal(err)
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, made := range []string{filepath.Join(dir, "vm"), filepath.Join(dir, "teams"), filepath.Join(dir, "host")} {
		if err = os.MkdirAll(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	provider := trialdisks.New(dir, images, kvmStatedState)
	host, err := vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{server, vm.MonitorCommand}, Helper: server, MinFreeDisk: -1,
		HostCheck:     func() error { return nil },
		CheckoutDisks: provider,
		Teams: &vm.TeamLayout{
			Root: filepath.Join(dir, "teams"),
			Slice: func(of teamkey.Key) string {
				name, _ := teamslice.Name(of)
				return name
			},
			Cgroup: func(cgroupRoot string, of teamkey.Key) string {
				path, _ := teamslice.Path(cgroupRoot, of)
				return path
			},
			SameFilesystem: disk.SameFilesystem,
		},
	})
	if err != nil {
		_ = provider.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = host.Destroy(context.Background(), key)
		_ = provider.Close()
		_ = os.RemoveAll(teamDir)
		_ = os.RemoveAll(filepath.Join(dir, "host"))
	})

	// The engine's sockets need a short path, so the worker's data
	// directory is the engine's and not a folder of the test's own.
	h := &house{bench: newBench(t), engine: &engine{}, egress: &lists{}, group: &group{}}
	h.dir, h.statements = dir, true
	h.s = h.start()
	if err = h.settings(h.s, 1); err != nil {
		t.Fatal(err)
	}
	if err = h.limit(h.s, team.String(), 1); err != nil {
		t.Fatal(err)
	}
	room := scheduler.MachineStatus{
		MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 32 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20,
		StartDiskBytes: 1 << 30, Filesystems: []scheduler.MachineFilesystem{{Name: "trial data", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
	}
	h.teams = hostvm.NewTeams(host, h.egress, h.group, func() scheduler.MachineStatus { return room },
		dir, h.s.Team, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = h.teams.Close() })
	h.teams.BindDisks(provider)
	h.service = h.s.Residents(h.teams)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	controller := placementv1.ControllerName(controllerKey.Public().(ed25519.PublicKey))
	p := newPeer(t, controllerKey)
	h.assigned(p, team.String(), 1)
	order := target(t, h.s, team.String())
	wire, err := h.wired(team.String(), h.certificate(h.identity, team.String(), order.Epoch, controllerKey), host.VsockPath)
	if err != nil {
		t.Fatalf("the worker's connection: %v", err)
	}
	calls := p.linked()
	p.primary.Route(run, "worker", 1, nil)
	g := &kvmGuest{t: t, team: team.String(), key: controllerKey, ctx: ctx, reach: p}
	t.Logf("synthetic: a serve order the test signed assigns team %s to worker %s at epoch %d, seq %d; the worker dialed a synthetic controller on loopback", team, h.joined.WorkerID, order.Epoch, order.Seq)

	stage := kvmStatedStage(t, dir, team)
	// The session writes its state and its checkout itself, then stays.
	spec := &hostpb.HostSpec{
		Image: cmp.Or(os.Getenv("AETHER_TEST_IMAGE"), kvmStatedImage), User: kvmStatedUser, Tty: true,
		Env:        []string{"AETHER_RUN_ID=" + run, "HOME=/home/aether"},
		Command:    []string{"/bin/sh", "-c", fmt.Sprintf(`git -C %[1]s rev-parse HEAD > %[2]s/head && echo written > %[1]s/trial.txt && exec sleep infinity`, kvmStatedTarget, kvmStatedState)},
		WorkingDir: kvmStatedTarget, CpuLimit: 1, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
		Checkouts: []*hostpb.CheckoutStage{stage}, StateDisk: true,
	}
	// The first create fetches the image, so the statement is dated when
	// it is made. stated is the statement as it was signed.
	var stated placementv1.Statement
	statement := h.stated(controllerKey, team.String(), run, 1, 1, func(s *placementv1.Statement) {
		now := time.Now().UTC().Truncate(time.Second)
		s.IssuedAt, s.CreateBy, s.EndBy = signed.At(now.Add(-10*time.Second)), signed.At(now.Add(50*time.Second)), signed.At(now.Add(time.Hour))
		s.Seq = order.Seq
		s.Shape = placementv1.Shape{CPUMillis: int64(spec.GetCpuLimit() * 1000), MemoryBytes: spec.GetMemoryLimitBytes()}
		stated = *s
	})
	// The worker's disks are prepared for exactly this create, by the ID
	// its statement carries.
	if err = provider.Prepare(ctx, hostvm.Binding{Team: team, Run: run, Generation: stated.Generation, Create: stated.CreateID, Checkout: stage}); err != nil {
		t.Fatalf("preparing the session's disks: %v", err)
	}

	asked := time.Now()
	reply, err := calls.Call(stating(ctx, statement), &hostpb.CallRequest{OpId: "op-create", RunId: run, Generation: stated.Generation, Seq: 2, Op: "create", Spec: spec})
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the create: status %q, repeat %t, %q, %v", reply.GetStatus(), reply.GetRepeat(), reply.GetError(), err)
	}
	reply, err = calls.Call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: run, Generation: stated.Generation, Seq: 3, Op: "boot"})
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the boot: status %q, repeat %t, %q, %v", reply.GetStatus(), reply.GetRepeat(), reply.GetError(), err)
	}

	// The guest answers from both disks: the state the session wrote, the
	// file it added to its checkout, the checkout's branch, what each is
	// mounted from, and the file the staged commit holds.
	script := fmt.Sprintf(`cat %[2]s/head && cat %[1]s/trial.txt && git -C %[1]s rev-parse --abbrev-ref HEAD && findmnt -n -o FSTYPE --target %[1]s && findmnt -n -o FSTYPE --target %[2]s && cat %[1]s/README.md`, kvmStatedTarget, kvmStatedState)
	var answer []string
	var answered time.Time
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
		out, answerErr := kvmStatedAnswer(ctx, g, run, script)
		if answerErr != nil {
			t.Fatalf("reading the guest's answer: %v", answerErr)
		}
		answered = time.Now()
		if answer = strings.Fields(out); len(answer) == 6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the guest answered %q a minute after its boot", out)
		}
	}
	switch {
	case answer[0] != stage.GetCommit():
		t.Fatalf("the state disk holds %q, the staged commit is %s", answer[0], stage.GetCommit())
	case answer[1] != "written" || answer[2] != kvmStatedBranch || answer[5] != "staged":
		t.Fatalf("the checkout holds %q on branch %q with the staged file %q", answer[1], answer[2], answer[5])
	case answer[3] == "virtiofs" || answer[4] == "virtiofs":
		t.Fatalf("the checkout is on %s and the state on %s: not both on disks of the VM", answer[3], answer[4])
	}

	// Nothing is reported that the worker does not hold now: its link, its
	// checks' record, its engine's VM and its disks are read back first.
	select {
	case <-wire.ended:
		t.Fatal("the worker's connection ended before the session was seen")
	default:
	}
	l := wire.link
	if !h.s.worker.Current(l) || l.Team != team || l.Controller != controller || l.Epoch != order.Epoch {
		t.Fatalf("the link: current %t, team %s, epoch %d; the order is for team %s at epoch %d", h.s.worker.Current(l), l.Team, l.Epoch, team, order.Epoch)
	}
	if now := target(t, h.s, team.String()); now != order {
		t.Fatalf("the worker's order for team %s is seq %d at epoch %d, and the link was dialed under seq %d at epoch %d", team, now.Seq, now.Epoch, order.Seq, order.Epoch)
	}
	record, err := h.s.worker.VM(l, run)
	if err != nil || record.Team != team.String() || record.Session != run || record.Controller != controller ||
		record.Generation != stated.Generation || record.Grant != stated.CreateID {
		t.Fatalf("the checks' record: team %q, session %q, generation %d, create %q, %v", record.Team, record.Session, record.Generation, record.Grant, err)
	}
	admission, err := h.s.worker.Admitted(l, run, stated.Generation)
	switch {
	case err != nil:
		t.Fatalf("the admission: %v", err)
	case admission != record.Admission:
		t.Fatalf("the admission %+v is not the record's %+v", admission, record.Admission)
	case admission.Under != placementv1.UnderOrder || admission.LeaseID != "" || order.Ref == "" || admission.GrantID != order.Ref:
		t.Fatalf("the admission is under %q with reference %q and lease %q; the order's reference is %q", admission.Under, admission.GrantID, admission.LeaseID, order.Ref)
	case admission.Epoch != order.Epoch || admission.Seq != order.Seq || admission.CreateID != stated.CreateID || admission.CreatedAt.IsZero():
		t.Fatalf("the admission: epoch %d, seq %d, create %q, created %s", admission.Epoch, admission.Seq, admission.CreateID, admission.CreatedAt)
	}
	list, err := calls.List(ctx, &hostpb.ListRequest{})
	if err != nil || len(list.GetVms()) != 1 || list.GetVms()[0].GetRunId() != run {
		t.Fatalf("the controller's list has %d VMs, %v", len(list.GetVms()), err)
	}
	if got, keyErr := h.teams.VMKey(WithLink(ctx, l), run, stated.Generation); keyErr != nil || got != key {
		t.Fatalf("the machine's VM of the session is %q, %v", got, keyErr)
	}
	state, err := host.State(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Booted || !state.UnitActive || state.Exited || state.Boots != 1 || state.WakeCount == 0 || !state.EndsAt.Equal(stated.EndBy.Time) {
		t.Fatalf("the VM: booted %t, unit active %t, exited %t, %d boots, wake count %d, ends %s", state.Booted, state.UnitActive, state.Exited, state.Boots, state.WakeCount, state.EndsAt)
	}
	held, err := provider.Held(team, run, stated.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if held.Create != stated.CreateID || held.Run != run || held.Checkout.Key != key || held.Checkout.Base != stage.GetCommit() || held.Checkout.Branch != stage.GetBranch() {
		t.Fatalf("the disks are held as %+v", held)
	}
	for _, path := range []string{held.CheckoutDisk, held.StateDisk} {
		if info, statErr := os.Lstat(path); statErr != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s: %v", path, statErr)
		}
		if !strings.HasPrefix(path, teamDir+"/") || strings.HasPrefix(path, filepath.Join(teamDir, "vm")+"/") {
			t.Fatalf("%s is not in the team's folder outside its VMs", path)
		}
	}

	seen := kvmStatedSeen{
		Worker: h.joined.WorkerID, Team: l.Team, Run: record.Session, Controller: l.Controller, Generation: record.Generation,
		CreateID: admission.CreateID, Admission: admission, Wake: state.WakeCount, ReceiptCheckout: held.Run, Answered: answered,
	}
	t.Logf("synthetic: worker %s, chosen before the trial, made session %s of team %s at generation %d under create %s; admitted under the %s with reference %s, seq %d, epoch %d",
		seen.Worker, seen.Run, seen.Team, seen.Generation, seen.CreateID, seen.Admission.Under, seen.Admission.GrantID, seen.Admission.Seq, seen.Admission.Epoch)
	t.Logf("synthetic: the guest answered from both disks %s after the create was asked; wake count %d, a receipt names its checkout %s. No join, placement, receipt, drain or deletion is shown",
		seen.Answered.Sub(asked).Round(time.Millisecond), seen.Wake, seen.ReceiptCheckout)
	if then == nil {
		return
	}
	if err = then(ctx, h, seen); err != nil {
		t.Fatalf("what follows the session's first answer: %v", err)
	}
}

// A synthetic controller's signed create statement, carried on the link
// the worker dialed to it, makes its team's session on a worker a serve
// order already assigned: a real VM on a checkout disk made from the pack
// the team staged and a state disk of its own. The guest writes both and
// answers from both over the controller's own guest channel, and the
// worker's checks, engine and disks name the same team, generation, create
// and order afterwards.
func TestKVMStatedSessionWritesBothDisks(t *testing.T) {
	var seen []kvmStatedSeen
	kvmStatedSession(t, func(_ context.Context, _ *house, s kvmStatedSeen) error {
		seen = append(seen, s)
		return nil
	})
	if len(seen) != 1 {
		t.Fatalf("what follows the session's first answer ran %d times", len(seen))
	}
	if s := seen[0]; s.Worker != testWorker || s.Generation != 1 || s.Wake == 0 || s.ReceiptCheckout != s.Run || s.Answered.IsZero() {
		t.Errorf("the session was seen as %+v", s)
	}
}
