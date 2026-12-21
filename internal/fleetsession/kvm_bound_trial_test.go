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
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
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

// kvmTrialEnv is the engine's data directory, the guest kernel and the
// server binary a trial with real VMs was given. It skips the test where
// one is missing, or the test cannot boot a VM at all.
func kvmTrialEnv(t *testing.T) (dir, kernel, server string) {
	t.Helper()
	dir = os.Getenv("AETHER_VM_TEST_DIR")
	kernel, server = os.Getenv("AETHER_VM_TEST_KERNEL"), os.Getenv("AETHER_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	return dir, kernel, server
}

// kvmEngine is a worker's real VM engine, one that keeps teams apart, and
// the trial disk provider it takes session disks from, over one data
// directory. It is no worker: it holds no checks, no link and no order.
type kvmEngine struct {
	dir      string
	host     *vm.Host
	provider *trialdisks.Provider
	// owned has the team folders that were not there when the test took
	// them, and made the VMs this test asked the engine for. The engine's
	// cleanup destroys and removes these alone.
	owned []string
	made  []string
}

// newKVMEngine makes the engine over dir. It makes dir's image store and
// its empty folder of teams and nothing else: no VM, no unit, no file of a
// VM, no disk and nothing under dir's host folder, so it may be made
// before a worker joins from dir or after that worker started. Its
// cleanup, which runs after those of everything made later, destroys the
// VMs in made, closes the provider and removes the folders in owned. It
// never removes dir, nor anything a join or a worker wrote there.
func newKVMEngine(t *testing.T, dir, kernel, server string) *kvmEngine {
	t.Helper()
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
	e := &kvmEngine{dir: dir, provider: trialdisks.New(dir, images, kvmStatedState)}
	e.host, err = vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{server, vm.MonitorCommand}, Helper: server, MinFreeDisk: -1,
		HostCheck:     func() error { return nil },
		CheckoutDisks: e.provider,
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
		_ = e.provider.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, key := range e.made {
			_ = e.host.Destroy(context.Background(), key)
		}
		_ = e.provider.Close()
		for _, folder := range e.owned {
			_ = os.RemoveAll(folder)
		}
	})
	return e
}

// own takes team's folder under the engine's directory for the test. The
// folder must not be there: a trial starts with no history of its team,
// and removes nothing it did not make. Only a team taken here gets a
// session from kvmStatedGuest.
func (e *kvmEngine) own(t *testing.T, team teamkey.Key) {
	t.Helper()
	folder := e.teamDir(team)
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Fatalf("%s is left from an earlier run, or cannot be read: %v", folder, err)
	}
	e.owned = append(e.owned, folder)
}

func (e *kvmEngine) teamDir(team teamkey.Key) string {
	return filepath.Join(e.dir, "teams", team.String())
}

// bind gives the worker of h its VMs: the engine and its disks behind the
// session path h.s that the worker already started, as h.teams and
// h.service. It starts no worker and assigns, limits and settles nothing:
// h.s, its checks and its orders are whatever the caller made of them, in
// the engine's own directory. h.service and e.host.VsockPath are then what
// the worker's one connection serves.
func (e *kvmEngine) bind(t *testing.T, h *house) {
	t.Helper()
	switch {
	case h.s == nil:
		t.Fatal("the worker has not started: there is no session path to bind the engine to")
	case h.dir != e.dir:
		t.Fatalf("the worker's data directory is %s and the engine's is %s", h.dir, e.dir)
	case h.egress == nil || h.group == nil:
		t.Fatal("the house has no egress or group stand-in")
	case h.teams != nil || h.service != nil:
		t.Fatal("the worker's VMs are bound already")
	}
	room := scheduler.MachineStatus{
		MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 32 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20,
		StartDiskBytes: 1 << 30, Filesystems: []scheduler.MachineFilesystem{{Name: "trial data", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
	}
	h.teams = hostvm.NewTeams(e.host, h.egress, h.group, func() scheduler.MachineStatus { return room },
		e.dir, h.s.Team, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = h.teams.Close() })
	h.teams.BindDisks(e.provider)
	h.service = h.s.Residents(h.teams)
}

// kvmStatedCreate is one create its caller has already chosen, and the one
// live connection it goes on. kvmStatedGuest selects nothing and changes
// nothing here.
type kvmStatedCreate struct {
	// Peer is the stand-in controller the worker dialed, Wire that
	// connection and its link, and Calls the Host client Peer got on it,
	// from Peer.linked.
	Peer  *peer
	Wire  *dialedLink
	Calls hostpb.HostClient
	// Controller is the stand-in controller's key, made in this process:
	// the host key of Peer and the key of the link's team certificate. It
	// signs Statement and nothing else.
	Controller ed25519.PrivateKey
	// Order is the worker's order for the team as the caller checked it,
	// under which Wire was dialed.
	Order workercheck.DialTarget
	// Statement is the create statement as the caller chose it, unsigned,
	// with its Controller set.
	Statement placementv1.Statement
	// Created, where it is set, is called once the create has answered
	// done and before the boot is asked, with the signed statement exactly
	// as the create carried it and the trailer of the create's own reply.
	// An error from it fails the test before anything boots.
	Created func(ctx context.Context, statement string, trailer metadata.MD) error
}

// A trial's session has the one shape its spec asks for, and a run ID the
// VM's names have room for.
const (
	kvmStatedCPU    = 1
	kvmStatedMemory = 1 << 30
	kvmStatedClass  = "standard"
)

var kvmStatedRun = regexp.MustCompile(`^run-[a-z0-9]{1,28}$`)

// kvmStatedGuest makes the one session c names on the live worker of h,
// under its controller's signed create statement, on disks bound to its
// team: a checkout made from a pack the team staged and a state disk of
// its own. The create, the boot and the guest's answer all cross c.Wire,
// the connection the worker dialed.
//
// It chooses nothing. The worker, team, run, generation, create ID, shape
// and window are c.Statement's, and the statement is signed as it was
// given, with placementv1.SignStatement, only once it agrees with what is
// live: the worker h joined as, the link of c.Wire and its controller and
// epoch, and the order the worker holds for the team now, which must be
// c.Order, with the statement under that order at exactly its epoch and
// seq. Nothing is staged, prepared or routed before that, and only the
// statement's run is routed on the peer.
//
// Once the guest has answered from both disks, and the worker's link,
// records, VM and disks have been read back and agree, then is called with
// what was seen, where then is not nil. It runs on the test's goroutine
// with no lock of the worker, the session path or the test held, while the
// same worker and VM are alive: h is that worker, its session path at h.s
// and its data directory at h.dir. An error from then fails the test.
// Nothing is released, drained or deleted before or after it, and nothing
// here allows a drain or a removal: the engine's cleanup removes what the
// trial made, and is no release.
func kvmStatedGuest(ctx context.Context, t *testing.T, h *house, e *kvmEngine, c kvmStatedCreate, then func(ctx context.Context, h *house, seen kvmStatedSeen) error) {
	t.Helper()
	stated := c.Statement
	run := stated.Session
	if h.joined == nil || h.joined.WorkerID == "" || h.teams == nil || h.service == nil || h.dir != e.dir {
		t.Fatal("the worker has not joined, or the engine is not bound to it")
	}
	if c.Peer == nil || c.Wire == nil || c.Wire.link == nil || c.Calls == nil || len(c.Controller) != ed25519.PrivateKeySize {
		t.Fatal("the create has no peer, no connection, no Host client or no controller key")
	}
	team, err := teamkey.Parse(stated.Team)
	if err != nil || team.String() != stated.Team {
		t.Fatalf("the statement's team %q: %v", stated.Team, err)
	}
	teamDir := e.teamDir(team)
	if !slices.Contains(e.owned, teamDir) {
		t.Fatalf("the test did not take %s: the team had a folder before the trial, or own was not called", teamDir)
	}
	controller := placementv1.ControllerName(c.Controller.Public().(ed25519.PublicKey))
	shape := placementv1.Shape{CPUMillis: kvmStatedCPU * 1000, MemoryBytes: kvmStatedMemory}
	l := c.Wire.link
	select {
	case <-c.Wire.ended:
		t.Fatal("the worker's connection ended before the create")
	default:
	}
	loopback(t, c.Order.Address)
	switch {
	case !kvmStatedRun.MatchString(run):
		t.Fatalf("the statement's session %q is not run- and 1 to 28 of a-z and 0-9", run)
	case stated.Version != 1 || stated.Kind != kindSession || stated.Class != kvmStatedClass || stated.Generation != 1 || stated.Shape != shape:
		t.Fatalf("the statement is version %d for generation %d of a %q of class %q and shape %+v; the trial makes generation 1 of a %q of class %q and shape %+v", stated.Version, stated.Generation, stated.Kind, stated.Class, stated.Shape, kindSession, kvmStatedClass, shape)
	case stated.Controller != controller:
		t.Fatalf("the statement names controller %q, and the key to sign it with is %q", stated.Controller, controller)
	case stated.Worker != h.joined.WorkerID || stated.Cell != h.joined.CellID:
		t.Fatalf("the statement is for worker %q of cell %q, and this worker joined as %q of cell %q", stated.Worker, stated.Cell, h.joined.WorkerID, h.joined.CellID)
	case c.Peer.shook() != 1:
		t.Fatalf("the peer saw %d handshakes, and the trial's worker makes one connection", c.Peer.shook())
	case !h.s.worker.Current(l) || l.Team != team || l.Controller != controller || l.Epoch != stated.Epoch:
		t.Fatalf("the link: current %t, team %s, controller %q, epoch %d; the statement is for team %s and controller %q at epoch %d", h.s.worker.Current(l), l.Team, l.Controller, l.Epoch, team, controller, stated.Epoch)
	case stated.Under != placementv1.UnderOrder || c.Order.Ref == "" || stated.Epoch != c.Order.Epoch || stated.Seq != c.Order.Seq:
		t.Fatalf("the statement is under a %s at epoch %d, seq %d; the order checked has reference %q, epoch %d, seq %d", stated.Under, stated.Epoch, stated.Seq, c.Order.Ref, c.Order.Epoch, c.Order.Seq)
	}
	if now := target(t, h.s, team.String()); now != c.Order {
		t.Fatalf("the worker's order for team %s is seq %d at epoch %d now, and the one checked was seq %d at epoch %d", team, now.Seq, now.Epoch, c.Order.Seq, c.Order.Epoch)
	}
	statement, err := placementv1.SignStatement(c.Controller, stated)
	if err != nil {
		t.Fatalf("signing the statement: %v", err)
	}

	key := team.String() + "-" + run
	e.made = append(e.made, key)
	c.Peer.primary.Route(run, domain.HostID(stated.Worker), stated.Generation, nil)
	g := &kvmGuest{t: t, team: team.String(), key: c.Controller, ctx: ctx, reach: c.Peer}
	stage := kvmStatedStage(t, e.dir, team)
	// The session writes its state and its checkout itself, then stays.
	spec := &hostpb.HostSpec{
		Image: cmp.Or(os.Getenv("AETHER_TEST_IMAGE"), kvmStatedImage), User: kvmStatedUser, Tty: true,
		Env:        []string{"AETHER_RUN_ID=" + run, "HOME=/home/aether"},
		Command:    []string{"/bin/sh", "-c", fmt.Sprintf(`git -C %[1]s rev-parse HEAD > %[2]s/head && echo written > %[1]s/trial.txt && exec sleep infinity`, kvmStatedTarget, kvmStatedState)},
		WorkingDir: kvmStatedTarget, CpuLimit: kvmStatedCPU, MemoryLimitBytes: kvmStatedMemory, PidsLimit: 512,
		Checkouts: []*hostpb.CheckoutStage{stage}, StateDisk: true,
	}
	// The worker's disks are prepared for exactly this create, by the ID
	// its statement carries.
	if err = e.provider.Prepare(ctx, hostvm.Binding{Team: team, Run: run, Generation: stated.Generation, Create: stated.CreateID, Checkout: stage}); err != nil {
		t.Fatalf("preparing the session's disks: %v", err)
	}

	asked := time.Now()
	var trailer metadata.MD
	reply, err := c.Calls.Call(stating(ctx, statement), &hostpb.CallRequest{OpId: "op-create", RunId: run, Generation: stated.Generation, Seq: 2, Op: "create", Spec: spec}, grpc.Trailer(&trailer))
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the create: status %q, repeat %t, %q, %v", reply.GetStatus(), reply.GetRepeat(), reply.GetError(), err)
	}
	if c.Created != nil {
		if err = c.Created(ctx, statement, trailer); err != nil {
			t.Fatalf("what follows the create, before any boot: %v", err)
		}
	}
	reply, err = c.Calls.Call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: run, Generation: stated.Generation, Seq: 3, Op: "boot"})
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
	case <-c.Wire.ended:
		t.Fatal("the worker's connection ended before the session was seen")
	default:
	}
	if !h.s.worker.Current(l) || l.Team != team || l.Controller != controller || l.Epoch != c.Order.Epoch {
		t.Fatalf("the link: current %t, team %s, epoch %d; the order is for team %s at epoch %d", h.s.worker.Current(l), l.Team, l.Epoch, team, c.Order.Epoch)
	}
	if now := target(t, h.s, team.String()); now != c.Order {
		t.Fatalf("the worker's order for team %s is seq %d at epoch %d, and the link was dialed under seq %d at epoch %d", team, now.Seq, now.Epoch, c.Order.Seq, c.Order.Epoch)
	}
	if c.Peer.shook() != 1 {
		t.Fatalf("the peer saw %d handshakes by the time the session was seen", c.Peer.shook())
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
	case admission.Under != placementv1.UnderOrder || admission.LeaseID != "" || admission.GrantID != c.Order.Ref:
		t.Fatalf("the admission is under %q with reference %q and lease %q; the order's reference is %q", admission.Under, admission.GrantID, admission.LeaseID, c.Order.Ref)
	case admission.Epoch != c.Order.Epoch || admission.Seq != c.Order.Seq || admission.CreateID != stated.CreateID || admission.CreatedAt.IsZero():
		t.Fatalf("the admission: epoch %d, seq %d, create %q, created %s", admission.Epoch, admission.Seq, admission.CreateID, admission.CreatedAt)
	}
	list, err := c.Calls.List(ctx, &hostpb.ListRequest{})
	if err != nil || len(list.GetVms()) != 1 || list.GetVms()[0].GetRunId() != run {
		t.Fatalf("the controller's list has %d VMs, %v", len(list.GetVms()), err)
	}
	if got, keyErr := h.teams.VMKey(WithLink(ctx, l), run, stated.Generation); keyErr != nil || got != key {
		t.Fatalf("the machine's VM of the session is %q, %v", got, keyErr)
	}
	state, err := e.host.State(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Booted || !state.UnitActive || state.Exited || state.Boots != 1 || state.WakeCount == 0 || !state.EndsAt.Equal(stated.EndBy.Time) {
		t.Fatalf("the VM: booted %t, unit active %t, exited %t, %d boots, wake count %d, ends %s", state.Booted, state.UnitActive, state.Exited, state.Boots, state.WakeCount, state.EndsAt)
	}
	held, err := e.provider.Held(team, run, stated.Generation)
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
	t.Logf("synthetic: worker %s made session %s of team %s at generation %d under create %s, a statement its caller chose and the trial only signed; admitted under the %s with reference %s, seq %d, epoch %d",
		seen.Worker, seen.Run, seen.Team, seen.Generation, seen.CreateID, seen.Admission.Under, seen.Admission.GrantID, seen.Admission.Seq, seen.Admission.Epoch)
	t.Logf("synthetic: the guest answered from both disks %s after the create was asked; wake count %d, a receipt names its checkout %s. No selection, receipt, drain, removal or deletion is shown or allowed here",
		seen.Answered.Sub(asked).Round(time.Millisecond), seen.Wake, seen.ReceiptCheckout)
	if then == nil {
		return
	}
	if err = then(ctx, h, seen); err != nil {
		t.Fatalf("what follows the session's first answer: %v", err)
	}
}

// kvmStatedSession is the isolated trial of kvmStatedGuest with nothing
// joined and nothing selected. A serve order the test signs assigns one
// team to the fixture worker, so the worker is chosen before the trial
// starts and no placement is shown. The controller is an SSH peer on
// loopback that holds the team's key and checks nothing a controller must.
// The statement is the fixture's, made here unsigned for that worker, team
// and order.
//
// The worker is real: its checks, the session path, a VM engine that keeps
// teams apart and the trial disk provider, in the test's process. What it
// serves is synthetic. then is kvmStatedGuest's.
func kvmStatedSession(t *testing.T, then func(ctx context.Context, h *house, seen kvmStatedSeen) error) {
	t.Helper()
	kvmStatedSessionAs(t, kvmStatedVariant{}, then)
}

// kvmStatedVariant is where a trial departs from kvmStatedSession. The
// zero variant departs nowhere.
type kvmStatedVariant struct {
	// Serve, where it is set, gives the Host service the worker's one
	// connection serves in place of the tests' statementHost, once the
	// engine is bound to the worker of h.
	Serve func(h *house, e *kvmEngine) hostpb.HostServer
	// Create, where it is set, sees the create before it is made, with its
	// connection and Host client, and may set its Created.
	Create func(c *kvmStatedCreate)
}

// kvmStatedSessionAs is kvmStatedSession as v changes it.
func kvmStatedSessionAs(t *testing.T, v kvmStatedVariant, then func(ctx context.Context, h *house, seen kvmStatedSeen) error) {
	t.Helper()
	dir, kernel, server := kvmTrialEnv(t)
	team, err := teamkey.Parse(teamA)
	if err != nil {
		t.Fatal(err)
	}
	controllerKey := firstOfA
	run := fmt.Sprintf("run-stated%x", time.Now().Unix())
	// The trial starts a worker with no history, and removes nothing it
	// did not make.
	checks := filepath.Join(dir, "host", "checks.json")
	if _, err = os.Lstat(checks); !os.IsNotExist(err) {
		t.Fatalf("%s is left from an earlier run, or cannot be read: %v", checks, err)
	}
	if _, err = os.Lstat(filepath.Join(dir, "teams", team.String())); !os.IsNotExist(err) {
		t.Fatalf("team %s has a folder left from an earlier run, or it cannot be read: %v", team, err)
	}
	e := newKVMEngine(t, dir, kernel, server)
	e.own(t, team)
	// This worker never joined: its host folder is the fixture's own, made
	// here and removed with the trial. One that is there already is some
	// other worker's, and is neither used nor removed.
	if err = os.Mkdir(filepath.Join(dir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.owned = append(e.owned, filepath.Join(dir, "host"))

	// The engine's sockets need a short path, so the worker's data
	// directory is the engine's and not a folder of the test's own.
	h := &house{bench: newBench(t), engine: &engine{}, egress: &lists{}, group: &group{}}
	h.dir, h.statements = dir, true
	h.s = h.start()
	if err = h.settings(h.s, 1); err != nil {
		t.Fatal(err)
	}
	e.bind(t, h)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	p := newPeer(t, controllerKey)
	h.assigned(p, team.String(), 1)
	if err = h.limit(h.s, team.String(), 1); err != nil {
		t.Fatal(err)
	}
	order := target(t, h.s, team.String())
	certificate := h.certificate(h.identity, team.String(), order.Epoch, controllerKey)
	var wire *dialedLink
	if v.Serve == nil {
		wire, err = h.wired(team.String(), certificate, e.host.VsockPath)
	} else {
		var signer ssh.Signer
		if signer, err = ssh.NewSignerFromKey(workerKey); err != nil {
			t.Fatal(err)
		}
		wire, err = h.wiredServing(signer, h.now, team.String(), certificate, e.host.VsockPath, v.Serve(h, e))
	}
	if err != nil {
		t.Fatalf("the worker's connection: %v", err)
	}
	calls := p.linked()
	t.Logf("synthetic: a serve order the test signed assigns team %s to worker %s at epoch %d, seq %d; the worker, chosen before the trial, dialed a synthetic controller on loopback. No join and no placement is shown", team, h.joined.WorkerID, order.Epoch, order.Seq)

	// The first create fetches the image, so the statement is dated when
	// it is made.
	now := time.Now().UTC().Truncate(time.Second)
	create := kvmStatedCreate{
		Peer: p, Wire: wire, Calls: calls, Controller: controllerKey, Order: order,
		Statement: placementv1.Statement{
			Version: 1, Cell: testCell, Worker: testWorker, Team: team.String(),
			Controller: placementv1.ControllerName(controllerKey.Public().(ed25519.PublicKey)),
			Epoch:      order.Epoch, Under: placementv1.UnderOrder, Seq: order.Seq,
			Session: run, Kind: kindSession, Class: kvmStatedClass, Generation: 1,
			Shape:    placementv1.Shape{CPUMillis: kvmStatedCPU * 1000, MemoryBytes: kvmStatedMemory},
			EndBy:    signed.At(now.Add(time.Hour)),
			CreateID: "create0000000001",
			IssuedAt: signed.At(now.Add(-10 * time.Second)), CreateBy: signed.At(now.Add(50 * time.Second)),
		},
	}
	if v.Create != nil {
		v.Create(&create)
	}
	kvmStatedGuest(ctx, t, h, e, create, then)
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
