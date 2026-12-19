package vm

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// rescueGuest is the git service of a rescue VM's guest: it records what
// Setup was asked.
type rescueGuest struct {
	guestpb.UnimplementedGitServer
	mu     sync.Mutex
	setups [][]*guestpb.Checkout
}

func (g *rescueGuest) Setup(_ context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.setups = append(g.setups, req.GetCheckouts())
	return &guestpb.SetupReply{}, nil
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

// rescueHarness is a harness whose session VM run-a has stopped with its
// checkout on disk, a qcow2 over the base link beside it, and whose
// rescue VM's git service is guest.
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
	unlock := h.engine.lock("run-a")
	rec, err := h.engine.load("run-a")
	if err == nil {
		rec.CheckoutDisks = []checkoutDisk{{
			Target: "/workspace", Disk: vmimage.Disk{Path: h.disk, Format: vmimage.FormatQcow2},
			Checkout: guest.Checkout{Key: "run-a", Workspace: "ws", Branch: "aether/a", Base: "c1", BaseBranch: "main", UID: 1000, GID: 1000, Head: "c2"},
		}}
		err = h.engine.store(rec)
	}
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	return h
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

// TestCheckoutRescueServesCopiesOfAStoppedVMsCheckouts rescues a stopped
// session VM: a VM with nothing of the session serves a copy of its
// checkout disk to the visit alone, for that run alone, and the source is
// as it was afterwards.
func TestCheckoutRescueServesCopiesOfAStoppedVMsCheckouts(t *testing.T) {
	h := newRescueHarness(t)
	h.stopSource()
	before, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	var visitCtx context.Context
	err = h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", func(ctx context.Context, wake uint64) error {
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
		if startErr := h.engine.stop(short, "run-a", 0); !errors.Is(startErr, context.DeadlineExceeded) {
			t.Errorf("a stop of the source during its rescue = %v, want it to wait", startErr)
		}
		second, cancelSecond := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancelSecond()
		again := h.rt.WithCheckoutRescue(second, "vm-run-a", func(context.Context, uint64) error { return nil })
		if !errors.Is(again, context.DeadlineExceeded) || !strings.Contains(again.Error(), "the rescue that runs now") {
			t.Errorf("a second rescue during the first = %v, want it to wait for the first", again)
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
		if i := slices.Index(args, "--memory"); i < 0 || args[i+1] != "size=1488M,shared=on" {
			t.Errorf("the rescue VM's memory: %v", args)
		}
		if len(starts[0].launch.Shares) != 0 || starts[0].launch.Home != nil {
			t.Errorf("the rescue VM shares %v and serves home %v", starts[0].launch.Shares, starts[0].launch.Home)
		}
		reveal := starts[0].launch.Reveal
		want := map[string]bool{
			h.engine.dir("rescue"): true, h.base: false, "/k/vmlinux": false,
			h.engine.path("rescue", recordFile): false, h.engine.path("rescue", launchFile): false, h.engine.path("rescue", helperImage): false,
		}
		for path, writable := range reveal {
			if w, ok := want[path]; !ok || w != writable {
				t.Errorf("the rescue VM's unit sees %s, writable %v", path, writable)
			}
			delete(want, path)
		}
		if len(want) != 0 {
			t.Errorf("the rescue VM's unit does not see %v", want)
		}
		if !slices.Contains(props, "RuntimeMaxSec=600") || !slices.Contains(props, "CPUQuota=100%") {
			t.Errorf("the rescue VM's unit has no lifetime of 10 minutes or CPU limit of one: %v", props)
		}
		rec, loadErr := h.engine.load("rescue")
		if loadErr != nil {
			t.Fatal(loadErr)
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
	if _, err = h.rt.Git(visitCtx, "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("Git under the visit's context after the rescue = %v, want ErrVMNotRunning", err)
	}

	h.guest.mu.Lock()
	setups := h.guest.setups
	h.guest.mu.Unlock()
	if len(setups) != 1 || len(setups[0]) != 1 {
		t.Fatalf("the rescue VM's guest was set up with %v", setups)
	}
	if c := setups[0][0]; c.GetKey() != "run-a" || c.GetWorkspace() != "ws" || c.GetBranch() != "aether/a" || c.GetBase() != "c1" || c.GetUid() != 1000 ||
		c.GetHead() != "" || len(c.GetSettings()) != 0 || c.GetResetToken() != "" {
		t.Errorf("the copy was set up as %v", c)
	}
	g := h.harness.guest("rescue")
	g.mu.Lock()
	if len(g.boots) != 0 || len(g.procs) != 0 {
		t.Errorf("the rescue VM's guest booted %d times and ran %d processes", len(g.boots), len(g.procs))
	}
	g.mu.Unlock()

	if data, readErr := os.ReadFile(h.disk); readErr != nil || string(data) != "the session's work" {
		t.Errorf("the source's checkout disk after the rescue = %q, %v", data, readErr)
	}
	after, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if after.WakeCount != before.WakeCount || after.Boots != before.Boots || !after.Exited || after.CheckoutDisks[0].Checkout.Head != "c2" {
		t.Errorf("the source's record after the rescue: %+v", after)
	}
	if up, upErr := h.engine.running(t.Context(), "run-a"); upErr != nil || up {
		t.Errorf("the source after the rescue: running %v, %v", up, upErr)
	}
}

// TestCheckoutRescueRefusesASourceThatIsNotStopped leaves a VM that runs,
// lingers, is saved, has no recorded stop or still has processes as it
// is, and starts no rescue VM for it.
func TestCheckoutRescueRefusesASourceThatIsNotStopped(t *testing.T) {
	visit := func(context.Context, uint64) error {
		t.Error("the visit ran")
		return nil
	}
	refused := func(t *testing.T, h *rescueHarness, id runtime.ID, want string) {
		t.Helper()
		err := h.rt.WithCheckoutRescue(t.Context(), id, visit)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("rescue = %v, want it refused: %s", err, want)
		}
		if len(h.rescueStarts()) != 0 {
			t.Error("a rescue VM started")
		}
		if data, readErr := os.ReadFile(h.disk); readErr != nil || string(data) != "the session's work" {
			t.Errorf("the source's checkout disk = %q, %v", data, readErr)
		}
	}
	edit := func(t *testing.T, h *rescueHarness, change func(*record)) {
		t.Helper()
		unlock := h.engine.lock("run-a")
		defer unlock()
		rec, err := h.engine.load("run-a")
		if err != nil {
			t.Fatal(err)
		}
		change(rec)
		if err = h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("running", func(t *testing.T) {
		h := newRescueHarness(t)
		refused(t, h, "vm-run-a", "it runs")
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
		refused(t, h, "vm-run-a", "it runs")
		if up, err := h.engine.running(t.Context(), "run-a"); err != nil || !up {
			t.Errorf("the lingering source after the refusal: running %v, %v", up, err)
		}
	})
	t.Run("saved", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		edit(t, h, func(rec *record) { rec.Saved = true })
		refused(t, h, "vm-run-a", "it is saved")
	})
	t.Run("no recorded stop", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		edit(t, h, func(rec *record) { rec.Exited = false })
		refused(t, h, "vm-run-a", "no recorded stop")
	})
	t.Run("processes left", func(t *testing.T) {
		h := newRescueHarness(t)
		h.units.lingers = true
		h.stopSource()
		refused(t, h, "vm-run-a", "still has processes")
	})
	t.Run("no checkout disk", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		edit(t, h, func(rec *record) { rec.CheckoutDisks = nil })
		refused(t, h, "vm-run-a", "not a session VM with its checkouts on disks")
	})
	t.Run("not a VM", func(t *testing.T) {
		h := newRescueHarness(t)
		refused(t, h, "0123abcd", "only a session VM's checkouts")
	})
}

// TestCheckoutRescueLeavesNothingWhenItFails ends the rescue VM and keeps
// the source as it was when the rescue VM's guest fails to boot, when the
// visit fails, and when the rescue VM stops under the visit.
func TestCheckoutRescueLeavesNothingWhenItFails(t *testing.T) {
	unchanged := func(t *testing.T, h *rescueHarness) {
		t.Helper()
		h.noRescueLeft()
		if data, err := os.ReadFile(h.disk); err != nil || string(data) != "the session's work" {
			t.Errorf("the source's checkout disk = %q, %v", data, err)
		}
		if base, err := os.ReadFile(h.base); err != nil || !bytes.Equal(base, []byte("the base")) {
			t.Errorf("the source's base = %q, %v", base, err)
		}
	}
	t.Run("boot", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		h.harness.guest("rescue").bootError = "mount checkout run-a at /workspace: no such device"
		err := h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", func(context.Context, uint64) error {
			t.Error("the visit ran")
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "no such device") {
			t.Errorf("rescue with a guest that failed to boot = %v", err)
		}
		unchanged(t, h)
	})
	t.Run("visit", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		failed := errors.New("the archive refused the tree")
		if err := h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", func(context.Context, uint64) error { return failed }); !errors.Is(err, failed) {
			t.Errorf("rescue = %v, want the visit's error", err)
		}
		unchanged(t, h)
	})
	t.Run("rescue VM stops", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		err := h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", func(ctx context.Context, _ uint64) error {
			if stopErr := h.units.Stop(context.Background(), unitName("rescue")); stopErr != nil {
				t.Fatal(stopErr)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				t.Error("the visit's context outlived the rescue VM")
				return nil
			}
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("rescue whose VM stopped = %v", err)
		}
		unchanged(t, h)
	})
	t.Run("a rescue VM a server left", func(t *testing.T) {
		h := newRescueHarness(t)
		h.stopSource()
		left := h.engine.path("rescue", "repo0.img")
		if err := os.MkdirAll(filepath.Dir(left), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(left, []byte("an older copy"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := h.rt.WithCheckoutRescue(t.Context(), "vm-run-a", func(context.Context, uint64) error {
			if data, err := os.ReadFile(left); err != nil || string(data) != "the session's work" {
				t.Errorf("the copy after a rescue VM a server left = %q, %v", data, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(left), 0o700); err != nil {
			t.Fatal(err)
		}
		h.engine.dropRescue(t.Context())
		unchanged(t, h)
	})
}
