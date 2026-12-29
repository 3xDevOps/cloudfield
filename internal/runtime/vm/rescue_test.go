package vm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// rescueImage is the image the tests' rescues boot, which the image store
// holds; the session's own is cloudfield/standard:1.
const rescueImage = "cloudfield/rescue:1"

// rescueGuest is the git service of a rescue VM's guest: it records what
// Setup was asked, and answers setupErr.
type rescueGuest struct {
	guestpb.UnimplementedGitServer
	mu       sync.Mutex
	setups   [][]*guestpb.Checkout
	setupErr error
}

func (g *rescueGuest) Setup(_ context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.setups = append(g.setups, req.GetCheckouts())
	return &guestpb.SetupReply{}, g.setupErr
}

func (g *rescueGuest) Head(context.Context, *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	return &guestpb.HeadReply{Commit: "0a"}, nil
}

// noCheckoutRecord fails the test when a rescue asks the server's record
// of the checkouts anything, as a boot of the session does.
type noCheckoutRecord struct{ t *testing.T }

func (c noCheckoutRecord) VMCheckoutDisk(context.Context, string, string, int, int) (string, guest.Checkout, bool, error) {
	c.t.Error("the rescue asked for a checkout disk")
	return "", guest.Checkout{}, false, nil
}

func (c noCheckoutRecord) VMCheckout(domain.RunID, int, int) (guest.Checkout, bool, error) {
	c.t.Error("the rescue asked who a checkout is")
	return guest.Checkout{}, false, nil
}

func (c noCheckoutRecord) InstallVMCheckoutHead(context.Context, domain.RunID, *guest.Git) error {
	c.t.Error("the rescue installed a head")
	return nil
}

func (c noCheckoutRecord) CheckoutReset(domain.RunID, guest.Reset) error {
	c.t.Error("the rescue recorded a reset")
	return nil
}

func (c noCheckoutRecord) RestoreVMCheckoutCarry(context.Context, domain.RunID, *guest.Git) error {
	c.t.Error("the rescue restored carried work")
	return nil
}

// rescueHarness is a harness whose session VM run-a has its checkout on
// disk, a qcow2 over the base link beside it, and whose rescue VM's git
// service is guest.
type rescueHarness struct {
	*harness
	rt         *Runtime
	guest      *rescueGuest
	disk, base string
}

func newRescueHarness(t *testing.T) *rescueHarness {
	t.Helper()
	h := &rescueHarness{harness: newHarness(t), guest: &rescueGuest{}}
	h.rt = &Runtime{vms: h.engine}
	h.engine.cfg.CheckoutDisks = noCheckoutRecord{t}
	h.images.tags = map[string]vmimage.Base{rescueImage: {ID: "sha256:rescue", Path: "/images/rescue.raw"}}
	clone := cloneDisk
	cloneDisk = func(src, dst string) error {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		to, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = to.Write(data)
		return errors.Join(err, to.Close())
	}
	t.Cleanup(func() { cloneDisk = clone })

	sockDir, err := os.MkdirTemp("", "vr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	listener, err := net.Listen("unix", filepath.Join(sockDir, "git.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, h.guest)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(srv.Stop)
	h.engine.dialGit = func(vsock string) (*guest.Git, error) {
		if vsock != h.engine.path("rescue", vsockSocket) {
			t.Errorf("the git service of %s was dialed", vsock)
		}
		return guest.NewGit(func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", listener.Addr().String())
		})
	}

	h.createWithCheckoutDisk("run-a")
	checkouts := t.TempDir()
	h.disk = filepath.Join(checkouts, "disk.qcow2")
	h.base = h.disk + ".prepared-checkout-ws-c1-1000-1000.base"
	for path, data := range map[string]string{h.disk: "the session's work", h.base: "the base", filepath.Join(checkouts, "other"): ""} {
		if err = os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.edit(func(rec *record) {
		rec.User, rec.SetupScript = "1000:1000", "make setup"
		rec.CheckoutDisks = []checkoutDisk{{
			Target: "/workspace", Disk: vmimage.Disk{Path: h.disk, Format: vmimage.FormatQcow2},
			Checkout: guest.Checkout{Key: "run-a", Workspace: "ws", Branch: "cloudfield/a", Base: "c1", BaseBranch: "main", UID: 1000, GID: 1000, Head: "c2"},
		}}
	})
	return h
}

// edit changes run-a's record.
func (h *rescueHarness) edit(change func(*record)) {
	h.t.Helper()
	unlock := h.engine.lock("run-a")
	defer unlock()
	rec, err := h.engine.load("run-a")
	if err != nil {
		h.t.Fatal(err)
	}
	change(rec)
	if err = h.engine.store(rec); err != nil {
		h.t.Fatal(err)
	}
}

// stopSource stops run-a for good, as a release finds a VM it rescues.
func (h *rescueHarness) stopSource() {
	h.t.Helper()
	if err := h.engine.stop(h.t.Context(), "run-a", 0); err != nil {
		h.t.Fatal(err)
	}
	if err := h.engine.powerOffExited(h.t.Context(), "run-a"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *rescueHarness) rescue(ctx context.Context, visit func(context.Context, uint64) error) error {
	return h.rt.WithCheckoutRescue(ctx, "vm-run-a", rescueImage, visit)
}

// rescueStarts are the starts of the rescue VM's unit.
func (h *rescueHarness) rescueStarts() []startCall {
	h.units.mu.Lock()
	defer h.units.mu.Unlock()
	var calls []startCall
	for _, c := range h.units.started {
		if c.name == unitName("rescue") {
			calls = append(calls, c)
		}
	}
	return calls
}

// sourceAsItWas checks that run-a's checkout disk, its base and its record
// are what before was, and that it does not run.
func (h *rescueHarness) sourceAsItWas(before *record) {
	h.t.Helper()
	for path, want := range map[string]string{h.disk: "the session's work", h.base: "the base"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			h.t.Errorf("%s = %q, %v", path, data, err)
		}
	}
	after, err := h.engine.load("run-a")
	if err != nil {
		h.t.Fatal(err)
	}
	if after.WakeCount != before.WakeCount || after.Boots != before.Boots || after.Exited != before.Exited || after.CheckoutDisks[0] != before.CheckoutDisks[0] {
		h.t.Errorf("the source's record: %+v, and it was %+v", after, before)
	}
	if up, upErr := h.engine.running(h.t.Context(), "run-a"); upErr != nil || up {
		h.t.Errorf("the source: running %v, %v", up, upErr)
	}
}

// noRescueLeft checks that the rescue VM is gone, unit and folder.
func (h *rescueHarness) noRescueLeft() {
	h.t.Helper()
	if up, err := h.engine.running(h.t.Context(), "rescue"); err != nil || up {
		h.t.Errorf("the rescue VM's unit after the rescue: running %v, %v", up, err)
	}
	if _, err := os.Stat(h.engine.dir("rescue")); !errors.Is(err, os.ErrNotExist) {
		h.t.Errorf("the rescue VM's folder after the rescue: %v", err)
	}
}

func noVisit(t *testing.T) func(context.Context, uint64) error {
	return func(context.Context, uint64) error {
		t.Error("the visit ran")
		return nil
	}
}

// TestCheckoutRescueServesCopiesOfAStoppedVMsCheckouts rescues a stopped
// session VM: a VM of the rescue image with nothing of the session, in a
// unit held to 1 GiB and to the rescue's time, serves a copy of its
// checkout disk to the visit alone, for that run alone, and the source is
// as it was afterwards.
func TestCheckoutRescueServesCopiesOfAStoppedVMsCheckouts(t *testing.T) {
	h := newRescueHarness(t)
	h.stopSource()
	before, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	var visitCtx context.Context
	err = h.rescue(t.Context(), func(ctx context.Context, wake uint64) error {
		visitCtx = ctx
		if wake != before.WakeCount || wake == 0 {
			t.Errorf("the visit got wake %d, and the stopped VM's is %d", wake, before.WakeCount)
		}
		g, gitErr := h.rt.Git(ctx, "run-a")
		if gitErr != nil {
			t.Fatalf("Git under the visit's context: %v", gitErr)
		}
		if head, headErr := g.Head(ctx, "run-a"); headErr != nil || head != "0a" {
			t.Errorf("Head from the rescue VM = %q, %v", head, headErr)
		}
		if _, gitErr = h.rt.Git(t.Context(), "run-a"); !errors.Is(gitErr, guest.ErrVMNotRunning) {
			t.Errorf("Git of the stopped VM outside the visit's context = %v, want ErrVMNotRunning", gitErr)
		}
		if _, gitErr = h.rt.Git(ctx, "run-b"); gitErr == nil {
			t.Error("the visit's context reached the git service of another run")
		}
		// The source stays locked, and the lane taken, while the visit runs.
		short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if stopErr := h.engine.stop(short, "run-a", 0); !errors.Is(stopErr, context.DeadlineExceeded) {
			t.Errorf("a stop of the source during its rescue = %v, want it to wait", stopErr)
		}
		if again := h.rescue(t.Context(), noVisit(t)); !errors.Is(again, ErrRescueBusy) {
			t.Errorf("a second rescue during the first = %v, want ErrRescueBusy", again)
		}

		starts := h.rescueStarts()
		if len(starts) != 1 {
			t.Fatalf("the rescue VM's unit started %d times", len(starts))
		}
		args, props := starts[0].launch.Args, starts[0].properties
		disks := launchDisks(t, args)
		copied := h.engine.path("rescue", "repo0.img")
		if len(disks) != 4 || disks["repo0"]["path"] != copied || disks["repo0"]["image_type"] != "qcow2" ||
			disks["root"]["path"] != h.engine.path("rescue", rootDisk) || disks["data"]["path"] != h.engine.path("rescue", dataDisk) || disks["helper"] == nil {
			t.Errorf("the rescue VM's disks = %v", disks)
		}
		if data, readErr := os.ReadFile(copied); readErr != nil || string(data) != "the session's work" {
			t.Errorf("the copy of the checkout disk = %q, %v", data, readErr)
		}
		for _, arg := range []string{"--net", "--fs"} {
			if slices.Contains(args, arg) {
				t.Errorf("the rescue VM has %s: %v", arg, args)
			}
		}
		if i := slices.Index(args, "--cpus"); i < 0 || args[i+1] != "boot=1,nested=off" {
			t.Errorf("the rescue VM's CPUs: %v", args)
		}
		// 696 MiB of guest leave the hypervisor and the monitor 328 MiB of
		// the unit's 1024.
		if i := slices.Index(args, "--memory"); i < 0 || args[i+1] != "size=696M,shared=on" {
			t.Errorf("the rescue VM's memory: %v", args)
		}
		if !slices.Contains(props, "MemoryMax=1024M") || !slices.Contains(props, "MemorySwapMax=0") || !slices.Contains(props, "CPUQuota=100%") {
			t.Errorf("the rescue VM's unit is not held to 1 GiB and one CPU: %v", props)
		}
		if len(starts[0].launch.Shares) != 0 || starts[0].launch.Home != nil {
			t.Errorf("the rescue VM shares %v and serves home %v", starts[0].launch.Shares, starts[0].launch.Home)
		}
		want := map[string]bool{
			h.engine.dir("rescue"): true, h.base: false, "/k/vmlinux": false,
			h.engine.path("rescue", recordFile): false, h.engine.path("rescue", launchFile): false, h.engine.path("rescue", helperImage): false,
		}
		for path, writable := range starts[0].launch.Reveal {
			if w, ok := want[path]; !ok || w != writable {
				t.Errorf("the rescue VM's unit sees %s, writable %v", path, writable)
			}
			delete(want, path)
		}
		if len(want) != 0 {
			t.Errorf("the rescue VM's unit does not see %v", want)
		}
		// systemd ends the unit when the rescue's time is up: 10 minutes
		// from its turn, not from the unit's start.
		lifetime := time.Duration(-1)
		for _, p := range props {
			if ms, ok := strings.CutSuffix(strings.TrimPrefix(p, "RuntimeMaxSec="), "ms"); ok && strings.HasPrefix(p, "RuntimeMaxSec=") {
				n, _ := strconv.Atoi(ms)
				lifetime = time.Duration(n) * time.Millisecond
			}
		}
		if left := 10*time.Minute - time.Since(began); lifetime <= 0 || lifetime > 10*time.Minute || lifetime < left-time.Second {
			t.Errorf("the rescue VM's unit ends after %s, and %s of the rescue's 10 minutes are left: %v", lifetime, left, props)
		}
		rec, loadErr := h.engine.load("rescue")
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if rec.Kind != vmkind.Rescue || rec.Image != rescueImage || rec.Base.ID != "sha256:rescue" {
			t.Errorf("the rescue VM is a %q VM of image %s, base %s", rec.Kind, rec.Image, rec.Base.ID)
		}
		if rec.session() || len(rec.Env)+len(rec.Mounts)+len(rec.Checkouts)+len(rec.Programs)+len(rec.SecretEnv)+len(rec.Serves) != 0 ||
			rec.SetupScript != "" || rec.User != "" || rec.Command != nil || rec.State.Path+rec.Cache.Path+rec.Browser.Path != "" || rec.Net != offline {
			t.Errorf("the rescue VM's record holds something of the session: %+v", rec)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h.noRescueLeft()
	h.sourceAsItWas(before)
	if _, err = h.rt.Git(visitCtx, "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("Git under the visit's context after the rescue = %v, want ErrVMNotRunning", err)
	}

	h.guest.mu.Lock()
	setups := h.guest.setups
	h.guest.mu.Unlock()
	if len(setups) != 1 || len(setups[0]) != 1 {
		t.Fatalf("the rescue VM's guest was set up with %v", setups)
	}
	if c := setups[0][0]; c.GetKey() != "run-a" || c.GetWorkspace() != "ws" || c.GetBranch() != "cloudfield/a" || c.GetBase() != "c1" || c.GetUid() != 1000 ||
		c.GetHead() != "" || len(c.GetSettings()) != 0 || c.GetResetToken() != "" {
		t.Errorf("the copy was set up as %v", c)
	}
	g := h.harness.guest("rescue")
	g.mu.Lock()
	if len(g.boots) != 0 || len(g.procs) != 0 {
		t.Errorf("the rescue VM's guest booted %d times and ran %d processes", len(g.boots), len(g.procs))
	}
	g.mu.Unlock()
}

// TestCheckoutRescueTriesNothingOnASourceItDoesNotProveStopped leaves a VM
// that is no stopped session VM, or not proven one, as it is, starts no
// rescue VM for it, and says which of the two it is.
func TestCheckoutRescueTriesNothingOnASourceItDoesNotProveStopped(t *testing.T) {
	refused := func(t *testing.T, h *rescueHarness, err, class error, want string) {
		t.Helper()
		if !errors.Is(err, class) || !strings.Contains(err.Error(), want) {
			t.Errorf("rescue = %v, want %v: %s", err, class, want)
		}
		if _, unreadable := errors.AsType[*UnreadableCheckoutError](err); unreadable || errors.Is(err, ErrRescueFailed) {
			t.Errorf("rescue = %v, which reads as an attempt", err)
		}
		if len(h.rescueStarts()) != 0 {
			t.Error("a rescue VM started")
		}
		if data, readErr := os.ReadFile(h.disk); readErr != nil || string(data) != "the session's work" {
			t.Errorf("the source's checkout disk = %q, %v", data, readErr)
		}
	}
	t.Run("running", func(t *testing.T) {
		h := newRescueHarness(t)
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueIneligible, "runs")
		if up, err := h.engine.running(t.Context(), "run-a"); err != nil || !up {
			t.Errorf("the running source after the refusal: running %v, %v", up, err)
		}
		if h.harness.guest("run-a").Process(guest.MainID).(*fakeProc).exited() {
			t.Error("the refusal ended the session's main process")
		}
	})
	t.Run("lingering", func(t *testing.T) {
		h := newRescueHarness(t)
		if err := h.engine.stop(t.Context(), "run-a", 0); err != nil {
			t.Fatal(err)
		}
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueIneligible, "runs")
		if up, err := h.engine.running(t.Context(), "run-a"); err != nil || !up {
			t.Errorf("the lingering source after the refusal: running %v, %v", up, err)
		}
	})
	t.Run("saved", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		h.edit(func(rec *record) { rec.Saved = true })
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueIneligible, "is saved")
	})
	t.Run("no checkout disk", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		h.edit(func(rec *record) { rec.CheckoutDisks = nil })
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueIneligible, "not a session VM with its checkouts on disks")
	})
	t.Run("no VM", func(t *testing.T) {
		h := newRescueHarness(t)
		for _, id := range []runtime.ID{"0123abcd", "vm-run-b"} {
			refused(t, h, h.rt.WithCheckoutRescue(t.Context(), id, rescueImage, noVisit(t)), ErrRescueIneligible, "")
		}
	})
	t.Run("no recorded stop", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		h.edit(func(rec *record) { rec.Exited = false })
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueUnproven, "names no stop")
	})
	t.Run("processes left", func(t *testing.T) {
		h := newRescueHarness(t)
		h.units.lingers = true
		h.stopSource()
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueUnproven, "still has processes")
	})
	t.Run("a second base beside the disk", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		if err := os.WriteFile(h.disk+".parked-0a.base", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueUnproven, "2 bases")
	})
	t.Run("two checkouts on one disk", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		h.edit(func(rec *record) {
			second := rec.CheckoutDisks[0]
			second.Target, second.Checkout.Key = "/extra", "run-a-x"
			rec.CheckoutDisks = append(rec.CheckoutDisks, second)
		})
		refused(t, h, h.rescue(t.Context(), noVisit(t)), ErrRescueUnproven, "/extra")
	})
	t.Run("an image the machine lacks", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		// The session's own image is no rescue image unless the caller
		// names it and the store holds it.
		err := h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", "cloudfield/standard:1", noVisit(t))
		refused(t, h, err, ErrRescueImage, "cloudfield/standard:1")
		before, loadErr := h.engine.load("run-a")
		missing, ok := err.(*RescueImageError)
		if loadErr != nil || !ok || missing.Wake == 0 || missing.Wake != before.WakeCount ||
			missing.Image != "cloudfield/standard:1" || !errors.Is(err, runtime.ErrNotFound) {
			t.Errorf("rescue = %#v, want the stopped wake and missing image, load: %v", err, loadErr)
		}
		if _, statErr := os.Stat(h.engine.dir("rescue")); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the rescue VM's folder after the refusal: %v", statErr)
		}
	})
}

// TestCheckoutRescueSaysWhatFailed removes the rescue VM and keeps the
// source as it was whatever fails, and returns the visit's error only
// when the rescue VM lasted the visit and was removed: a guest that could
// not read the checkouts is told from a rescue VM that failed.
func TestCheckoutRescueSaysWhatFailed(t *testing.T) {
	stopped := func(t *testing.T) (*rescueHarness, *record) {
		t.Helper()
		h := newRescueHarness(t)
		h.stopSource()
		before, err := h.engine.load("run-a")
		if err != nil {
			t.Fatal(err)
		}
		return h, before
	}
	visitFailed := errors.New("the archive refused the tree")
	failed := func(t *testing.T, err error) {
		t.Helper()
		if _, unreadable := errors.AsType[*UnreadableCheckoutError](err); !errors.Is(err, ErrRescueFailed) || unreadable || errors.Is(err, visitFailed) {
			t.Errorf("rescue = %v, want ErrRescueFailed alone", err)
		}
	}
	for _, fstype := range []string{"ext4", "xfs"} {
		t.Run("a checkout disk the guest cannot mount as "+fstype, func(t *testing.T) {
			h, before := stopped(t)
			c := before.CheckoutDisks[0]
			h.harness.guest("rescue").bootError = fmt.Sprintf("mount checkouts: mount checkout %s at %s: mount %s at /disks/%[1]s: structure needs cleaning", c.Checkout.Key, c.Target, fstype)
			err := h.rescue(t.Context(), noVisit(t))
			var got interface {
				UnreadableCheckoutWake() uint64
				UnreadableCheckoutKeys() []string
			}
			if !errors.As(err, &got) || got.UnreadableCheckoutWake() != before.WakeCount || before.WakeCount == 0 ||
				!slices.Equal(got.UnreadableCheckoutKeys(), []string{c.Checkout.Key}) ||
				!strings.Contains(err.Error(), "structure needs cleaning") || errors.Is(err, ErrRescueFailed) {
				t.Errorf("rescue = %v, want an unreadable checkout %s at wake %d", err, c.Checkout.Key, before.WakeCount)
			}
			h.noRescueLeft()
			h.sourceAsItWas(before)
		})
	}
	const mounting = "mount checkouts: mount checkout %s at %s: "
	for name, bootError := range map[string]string{
		"a guest without its root disk":       guest.RootStep + ": no disk with serial root",
		"a guest without its data disk":       "mount checkouts: mount the data volume: no such device",
		"a guest without a checkout disk":     mounting + `no disk has serial "repo0"`,
		"a checkout the guest cannot bind":    mounting + "no such file or directory",
		"a mount failure and something else":  mounting + "mount ext4 at /disks/a: structure needs cleaning\nmkdir /git: read-only file system",
		"the same checkout twice":             mounting + "mount ext4 at /disks/a: structure needs cleaning\n" + mounting + "mount ext4 at /disks/a: structure needs cleaning",
		"a checkout the record does not have": "mount checkouts: mount checkout run-z at /elsewhere: mount ext4 at /disks/run-z: structure needs cleaning",
	} {
		t.Run(name, func(t *testing.T) {
			h, before := stopped(t)
			if c := before.CheckoutDisks[0]; strings.Contains(bootError, "%s") {
				bootError = fmt.Sprintf(strings.ReplaceAll(bootError, "%s at %s", "%[1]s at %[2]s"), c.Checkout.Key, c.Target)
			}
			h.harness.guest("rescue").bootError = bootError
			failed(t, h.rescue(t.Context(), noVisit(t)))
			h.noRescueLeft()
			h.sourceAsItWas(before)
		})
	}
	// unread is a rescue whose guest mounted every disk and still read no
	// checkout: an unreadable checkout at the source's wake that names no
	// disk.
	unread := func(t *testing.T, err error, before *record, want string) {
		t.Helper()
		got, ok := err.(*UnreadableCheckoutError)
		if !ok || got.UnreadableCheckoutWake() != before.WakeCount || before.WakeCount == 0 || len(got.UnreadableCheckoutKeys()) != 0 ||
			!strings.Contains(err.Error(), want) || errors.Is(err, ErrRescueFailed) {
			t.Errorf("rescue = %#v (%v), want checkouts no disk of which failed, unread at wake %d: %s", err, err, before.WakeCount, want)
		}
	}
	const refusal = "set up checkouts: checkout run-a: open .git/HEAD: no such file or directory"
	t.Run("checkouts the git service refuses", func(t *testing.T) {
		h, before := stopped(t)
		h.guest.setupErr = status.Error(codes.FailedPrecondition, refusal)
		err := h.rescue(t.Context(), noVisit(t))
		unread(t, err, before, refusal)
		if errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("rescue = %v, which reads as a rescue out of time", err)
		}
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("checkouts the git service refuses in a rescue VM that cannot be removed", func(t *testing.T) {
		h, before := stopped(t)
		h.guest.setupErr = status.Error(codes.FailedPrecondition, refusal)
		h.units.mu.Lock()
		h.units.lingers = true
		h.units.mu.Unlock()
		err := h.rescue(t.Context(), noVisit(t))
		failed(t, err)
		if !strings.Contains(err.Error(), "still has processes") || !strings.Contains(err.Error(), refusal) {
			t.Errorf("rescue = %v, which does not say what kept the rescue VM and what its guest refused", err)
		}
		h.sourceAsItWas(before)
	})
	t.Run("a rescue whose time ends under the visit", func(t *testing.T) {
		h, before := stopped(t)
		kind := rescueKind
		rescueKind = func() vmkind.Entry {
			k := kind()
			k.Lifetime = rescueEndTimeout + 3*time.Second
			return k
		}
		t.Cleanup(func() { rescueKind = kind })
		err := h.rescue(t.Context(), func(ctx context.Context, _ uint64) error {
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Second):
				t.Error("the visit's context outlived the rescue's time")
			}
			return visitFailed
		})
		unread(t, err, before, visitFailed.Error())
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, visitFailed) {
			t.Errorf("rescue = %v, want a rescue out of time that does not pass the visit's error on", err)
		}
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("a git service that fails", func(t *testing.T) {
		h, before := stopped(t)
		h.guest.setupErr = status.Error(codes.Internal, "out of memory")
		failed(t, h.rescue(t.Context(), noVisit(t)))
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("a rescue VM that does not start", func(t *testing.T) {
		h, before := stopped(t)
		h.units.failNext = true
		h.harness.guest("rescue").pingErr = errors.New("connection refused")
		failed(t, h.rescue(t.Context(), noVisit(t)))
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("the visit", func(t *testing.T) {
		h, before := stopped(t)
		if err := h.rescue(t.Context(), func(context.Context, uint64) error { return visitFailed }); err != visitFailed {
			t.Errorf("rescue = %v, want the visit's own error", err)
		}
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("a rescue VM that stops under the visit", func(t *testing.T) {
		h, before := stopped(t)
		err := h.rescue(t.Context(), func(ctx context.Context, _ uint64) error {
			if stopErr := h.units.Stop(context.Background(), unitName("rescue")); stopErr != nil {
				t.Fatal(stopErr)
			}
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Error("the visit's context outlived the rescue VM")
			}
			return visitFailed
		})
		failed(t, err)
		if !strings.Contains(err.Error(), visitFailed.Error()) {
			t.Errorf("rescue = %v, which does not say how the visit ended", err)
		}
		h.noRescueLeft()
		h.sourceAsItWas(before)
	})
	t.Run("a caller that gives up under the visit", func(t *testing.T) {
		for _, visitErr := range []error{visitFailed, nil} {
			h, before := stopped(t)
			ctx, cancel := context.WithCancel(t.Context())
			failed(t, h.rescue(ctx, func(ctx context.Context, _ uint64) error {
				cancel()
				<-ctx.Done()
				return visitErr
			}))
			cancel()
			h.noRescueLeft()
			h.sourceAsItWas(before)
		}
	})
	t.Run("a rescue VM that cannot be removed", func(t *testing.T) {
		h, before := stopped(t)
		for _, visitErr := range []error{visitFailed, nil} {
			err := h.rescue(t.Context(), func(context.Context, uint64) error {
				h.units.mu.Lock()
				h.units.lingers = true
				h.units.mu.Unlock()
				return visitErr
			})
			failed(t, err)
			if !strings.Contains(err.Error(), "still has processes") {
				t.Errorf("rescue = %v, which does not say what kept the rescue VM", err)
			}
			h.sourceAsItWas(before)
			h.units.mu.Lock()
			h.units.lingers = false
			h.units.mu.Unlock()
			if err = os.RemoveAll(h.units.cgroup(unitName("rescue"))); err != nil {
				t.Fatal(err)
			}
		}
		// The next rescue removes what that one left.
		if err := h.rescue(t.Context(), func(context.Context, uint64) error { return nil }); err != nil {
			t.Fatal(err)
		}
		h.noRescueLeft()
	})
}

// TestCheckoutRescueRemovesOnlyARescueVM removes what an earlier server
// left under the rescue VM's name when it is a rescue VM's or an empty
// folder, and leaves anything else there, with no rescue.
func TestCheckoutRescueRemovesOnlyARescueVM(t *testing.T) {
	left := func(h *rescueHarness, name string) string { return h.engine.path("rescue", name) }
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("an older copy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a rescue VM", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		write(t, left(h, "repo0.img"))
		if err := h.engine.store(&record{Key: "rescue", Kind: vmkind.Rescue}); err != nil {
			t.Fatal(err)
		}
		if err := h.rescue(t.Context(), func(context.Context, uint64) error {
			if data, err := os.ReadFile(left(h, "repo0.img")); err != nil || string(data) != "the session's work" {
				t.Errorf("the copy after a rescue VM a server left = %q, %v", data, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		h.noRescueLeft()
		write(t, left(h, "repo0.img"))
		if err := h.engine.store(&record{Key: "rescue", Kind: vmkind.Rescue}); err != nil {
			t.Fatal(err)
		}
		h.engine.dropRescue(t.Context())
		h.noRescueLeft()
	})
	t.Run("a rescue VM whose removal a server's stop cut short", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		before, err := h.engine.load("run-a")
		if err != nil {
			t.Fatal(err)
		}
		// The server stops while it deletes the rescue VM's files: the copy
		// of the checkout disk is still there.
		remove := removeAll
		removeAll = func(dir string) error {
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				return readErr
			}
			for _, entry := range entries {
				if entry.Name() == "repo0.img" {
					continue
				}
				if rmErr := os.RemoveAll(filepath.Join(dir, entry.Name())); rmErr != nil {
					return rmErr
				}
			}
			return errors.New("the server stopped")
		}
		t.Cleanup(func() { removeAll = remove })
		err = h.rescue(t.Context(), func(context.Context, uint64) error { return nil })
		removeAll = remove
		if !errors.Is(err, ErrRescueFailed) || !strings.Contains(err.Error(), "the server stopped") {
			t.Fatalf("a rescue whose removal was cut short = %v, want ErrRescueFailed", err)
		}
		if _, statErr := os.Stat(left(h, "repo0.img")); statErr != nil {
			t.Fatalf("the copy a cut-short removal left: %v", statErr)
		}
		h.sourceAsItWas(before)

		// The next server removes it at its start, and the lane is free.
		h.newEngine(h.engine.cfg.DataDir).dropRescue(t.Context())
		h.noRescueLeft()
		if _, loadErr := h.engine.load("rescue"); !errors.Is(loadErr, runtime.ErrNotFound) {
			t.Errorf("the rescue VM's record after the next server's start: %v", loadErr)
		}
		if err = h.rescue(t.Context(), func(context.Context, uint64) error {
			if data, readErr := os.ReadFile(left(h, "repo0.img")); readErr != nil || string(data) != "the session's work" {
				t.Errorf("the copy in the next rescue = %q, %v", data, readErr)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		h.noRescueLeft()
		h.sourceAsItWas(before)

		// With no server start between, the next rescue removes it itself.
		removeAll = func(dir string) error {
			return errors.Join(os.RemoveAll(filepath.Join(dir, rootDisk)), errors.New("the server stopped"))
		}
		err = h.rescue(t.Context(), func(context.Context, uint64) error { return nil })
		removeAll = remove
		if !errors.Is(err, ErrRescueFailed) {
			t.Fatalf("a second rescue whose removal was cut short = %v, want ErrRescueFailed", err)
		}
		if err = h.rescue(t.Context(), func(context.Context, uint64) error { return nil }); err != nil {
			t.Fatal(err)
		}
		h.noRescueLeft()
		if _, loadErr := h.engine.load("rescue"); !errors.Is(loadErr, runtime.ErrNotFound) {
			t.Errorf("the rescue VM's record after the next rescue: %v", loadErr)
		}
	})
	t.Run("an empty folder", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		if err := os.Mkdir(h.engine.dir("rescue"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := h.rescue(t.Context(), func(context.Context, uint64) error { return nil }); err != nil {
			t.Fatal(err)
		}
		h.noRescueLeft()
	})
	t.Run("a folder with no record", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		write(t, left(h, "disk.img"))
		err := h.rescue(t.Context(), noVisit(t))
		if !errors.Is(err, ErrRescueFailed) || len(h.rescueStarts()) != 0 {
			t.Errorf("rescue over a folder with no record = %v, after %d starts", err, len(h.rescueStarts()))
		}
		h.engine.dropRescue(t.Context())
		if data, readErr := os.ReadFile(left(h, "disk.img")); readErr != nil || string(data) != "an older copy" {
			t.Errorf("the folder with no record = %q, %v", data, readErr)
		}
	})
	t.Run("a VM of another kind", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		if _, err := h.engine.create(t.Context(), "rescue", sessionSpec("rescue"), options{Kind: vmkind.Session}); err != nil {
			t.Fatal(err)
		}
		err := h.rescue(t.Context(), noVisit(t))
		if !errors.Is(err, ErrRescueFailed) || !strings.Contains(err.Error(), "not a rescue VM") || len(h.rescueStarts()) != 0 {
			t.Errorf("rescue over a session VM of the rescue VM's name = %v, after %d starts", err, len(h.rescueStarts()))
		}
		h.engine.dropRescue(t.Context())
		if rec, loadErr := h.engine.load("rescue"); loadErr != nil || rec.Kind != vmkind.Session {
			t.Errorf("the session VM of the rescue VM's name = %+v, %v", rec, loadErr)
		}
	})
}

func TestCheckoutRescueAfterACaptureBootLeftNoGuest(t *testing.T) {
	h := newRescueHarness(t)
	h.stopSource()
	// startLocked reserves the wake before launch. Its failure stops
	// the unit without an exit from the placeholder process.
	h.edit(func(rec *record) {
		rec.CaptureMain, rec.Exited = true, false
		rec.WakeCount++
	})
	var read uint64
	err := h.rescue(t.Context(), func(_ context.Context, wake uint64) error {
		read = wake
		return nil
	})
	if err != nil || read == 0 {
		t.Fatalf("rescue of failed capture boot: wake %d, %v", read, err)
	}
	var stopped uint64
	err = h.rt.WithStoppedState(t.Context(), "vm-run-a", func(_ *os.File, wake uint64, clean bool) error {
		if clean {
			t.Error("failed boot marked clean")
		}
		stopped = wake
		return nil
	})
	if err != nil || stopped != read {
		t.Fatalf("stopped at %d, read at %d, %v", stopped, read, err)
	}
	h.noRescueLeft()
}

func TestCheckoutRescueProbesBeforeStoppingACaptureGuest(t *testing.T) {
	for _, name := range []string{"ordinary", "saved", "capture", "exited", "answers"} {
		t.Run(name, func(t *testing.T) {
			h := newRescueHarness(t)
			ctx := t.Context()
			h.edit(func(rec *record) {
				rec.CaptureMain = name == "capture" || name == "answers" || name == "saved"
				rec.Saved = name == "saved"
				rec.Exited = name == "exited"
			})
			h.engine.setFlag(h.engine.captured, "run-a", true)
			if name != "answers" {
				h.harness.guest("run-a").pingErr = errors.New("no answer")
			}
			err := h.rt.CheckReleaseGuest(ctx, "vm-run-a")
			silent := name != "answers" && name != "saved"
			if silent != (err != nil) {
				t.Fatalf("probe of %s guest: %v", name, err)
			}
			stopped := name == "capture" || name == "exited"
			if up, upErr := h.engine.running(ctx, "run-a"); upErr != nil || up == stopped {
				t.Fatalf("%s guest after probe: running %t, %v", name, up, upErr)
			}
			if stopped {
				if err = h.rescue(ctx, func(context.Context, uint64) error { return nil }); err != nil {
					t.Fatal(err)
				}
				h.noRescueLeft()
			}
		})
	}
}
