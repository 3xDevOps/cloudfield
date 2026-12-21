//go:build kvm && inventorytrial

package fleetsession

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm/trialdisks"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
)

// release599Case is a release599Host over a worker with real checks and a
// stand-in machine: one session a create made for team A, two files that
// stand for its disks, and hooks that write down the order they run in.
// Nothing is a VM, and nothing here shows a release.
type release599Case struct {
	t    *testing.T
	h    *house
	peer *peer
	wire *dialedLink
	// ctx is a call's context on the link the create came on.
	ctx  context.Context
	host *release599Host

	run     string
	record  workercheck.VMRecord
	first   workercheck.Admission
	planned placementv1.Statement
	held    trialdisks.Held
	request workerrelease.Request

	// gone is the stand-in VM having been destroyed.
	gone bool
	// log is every step in the order it ran, fails the error a step of
	// that name returns, and wrong what a step found out of order.
	log   []string
	fails map[string]error
	wrong []string
	// during, where set, runs inside the step of that name.
	during    map[string]func()
	inventory workerrelease.Inventory
	reply     *hostpb.CallReply
	replyErr  error
}

const release599Worker = "worker-599"

func (c *release599Case) step(name string) error {
	c.log = append(c.log, name)
	if run := c.during[name]; run != nil {
		run()
	}
	return c.fails[name]
}

// received writes down a hook that was handed another request than the one
// Receive returned.
func (c *release599Case) received(hook string, request workerrelease.Request) {
	if !reflect.DeepEqual(request, c.request) {
		c.wrong = append(c.wrong, hook+" was handed another request than Receive returned")
	}
}

func (c *release599Case) count(name string) int {
	n := 0
	for _, step := range c.log {
		if step == name {
			n++
		}
	}
	return n
}

// ask is the release call as the trial's controller makes it.
func (c *release599Case) ask() *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: release599ID, RunId: c.run, Generation: 1, Seq: release599Seq, Op: release599Op}
}

func (c *release599Case) disksLeft() bool {
	for _, path := range []string{c.held.CheckoutDisk, c.held.StateDisk} {
		if _, err := os.Lstat(path); err != nil {
			return false
		}
	}
	return true
}

// driver is a driver whose two calls of the release trial are steps.
func (c *release599Case) driver() SelectedDriver602 {
	return SelectedDriver602{
		BeforeDrained: func(context.Context, placementv1.Statement, workercheck.Admission, uint64) error {
			return c.step("before drained")
		},
		AfterRelease: func(context.Context, placementv1.Statement, workercheck.Admission) error {
			return c.step("after release")
		},
	}
}

// rebound has the stand-in provider answer, from now on, with the holding
// the capture was handed after change: the disks, the create and every
// reading of the provider agree, and only the capture differs.
func (c *release599Case) rebound(change func(*trialdisks.Held)) {
	disks := c.host.machine.disks
	c.host.machine.disks = func(team teamkey.Key, run string, generation int64, record workercheck.VMRecord) (trialdisks.Held, error) {
		held, err := disks(team, run, generation, record)
		if err == nil {
			change(&held)
		}
		return held, err
	}
}

func (c *release599Case) handoff() error {
	return c.host.handoff(c.ctx, c.driver(), c.peer, nil, c.planned, c.first, 1)
}

func newRelease599Case(t *testing.T) *release599Case {
	t.Helper()
	h := newCreateHouse(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	c := &release599Case{t: t, h: h, run: "run-8", fails: map[string]error{}, during: map[string]func(){}}
	c.peer = newPeer(t, firstOfA)
	h.assigned(c.peer, teamA, 2)
	wire, err := h.wired(teamA, h.certificate(h.identity, teamA, 3, firstOfA), nil)
	if err != nil {
		t.Fatalf("the worker's connection: %v", err)
	}
	c.wire, c.ctx = wire, WithLink(ctx, wire.link)
	c.peer.linked()
	statement := h.stated(firstOfA, teamA, c.run, 1, 1, func(st *placementv1.Statement) { st.Seq = 2 })
	if c.planned, err = placementv1.OpenStatement(statement, firstOfA.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	reply, err := h.service.create(c.ctx, statement, asks(c.run, 1), &c.first)
	if err != nil || reply.GetStatus() != hostcall.StatusDone || c.first == (workercheck.Admission{}) {
		t.Fatalf("the create: %v, %v, first admission %+v", reply, err, c.first)
	}
	if c.record, err = standing599(h.service, wire.link, c.run, 1, c.first); err != nil {
		t.Fatalf("the session of the link that made it: %v", err)
	}

	folder := t.TempDir()
	content := []byte("the stand-in state disk")
	c.held = trialdisks.Held{
		Create: c.record.Grant, Run: c.run,
		CheckoutDisk: filepath.Join(folder, "checkout.img"), StateDisk: filepath.Join(folder, "state.img"),
	}
	for path, data := range map[string][]byte{c.held.StateDisk: content, c.held.CheckoutDisk: []byte("the stand-in checkout")} {
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	receipt := func(kind string, checkout domain.RunID, id byte) artifact.Receipt {
		return artifact.Receipt{
			Run: domain.RunID(c.run), Generation: 1, Wake: 1, Kind: kind, Checkout: checkout,
			Manifest: artifact.Digest{id}, Size: int64(len(content)), At: time.Now(),
		}
	}
	stored := receipt("state", "", 1)
	stored.Disk = artifact.Digest(sha256.Sum256(content))
	c.request = workerrelease.Request{
		Worker: release599Worker, Team: c.record.Team, Controller: c.record.Controller, CreateID: c.first.CreateID,
		Run: domain.RunID(c.run), Generation: 1, Admission: c.first,
		Receipts: []artifact.Receipt{stored, receipt("tree", domain.RunID(c.run), 2), receipt("carry", domain.RunID(c.run), 3)},
	}

	charged := func() bool {
		now, vmErr := h.s.worker.VM(wire.link, c.run)
		return vmErr == nil && sameRecord599(now, c.record)
	}
	c.host = &release599Host{
		capture599Host: &capture599Host{
			Residents: h.service, run: c.run, generation: 1, first: c.first, wake: 1,
			captured: &captured599{Record: c.record, Held: c.held, Wake: 1},
		},
		worker: release599Worker,
		checks: workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")},
		link:   wire.link,
		machine: machine599{
			disks: func(teamkey.Key, string, int64, workercheck.VMRecord) (trialdisks.Held, error) {
				if !c.disksLeft() {
					return trialdisks.Held{}, errors.New("the stand-in disks are gone")
				}
				return c.held, nil
			},
			state: func(_ context.Context, key string) (vm.VM, error) {
				if c.gone {
					return vm.VM{}, runtime.ErrNotFound
				}
				return vm.VM{Key: key, Boots: 1, WakeCount: 1, EndsAt: c.record.EndsAt}, nil
			},
			remove: func(_ context.Context, _, statePath, _ string, wake uint64, verify func(*os.File, uint64, bool) error, finish func() error) error {
				if stepErr := c.step("engine"); stepErr != nil {
					return stepErr
				}
				file, openErr := os.Open(statePath)
				if openErr != nil {
					return openErr
				}
				defer func() { _ = file.Close() }()
				if verifyErr := verify(file, wake, true); verifyErr != nil {
					return verifyErr
				}
				c.gone = true
				if stepErr := c.step("vm gone"); stepErr != nil {
					return stepErr
				}
				return finish()
			},
			removeDisks: func(_ context.Context, _ teamkey.Key, _ string, _ int64, expected trialdisks.Held) error {
				if expected != c.held {
					c.wrong = append(c.wrong, "the disks were removed for another holding than the capture's")
				}
				if stepErr := c.step("disks gone"); stepErr != nil {
					return stepErr
				}
				return errors.Join(os.Remove(c.held.CheckoutDisk), os.Remove(c.held.StateDisk))
			},
		},
	}
	c.host.hooks = ReleaseHooks599{
		Hooks599: Hooks599{
			OnCreated: func(context.Context, string, workercheck.Admission) error { return nil },
			Capture:   func(*trialdisks.Provider) Capture599 { return nil },
		},
		Deliver: func(context.Context, hostpb.HostClient) error {
			if stepErr := c.step("deliver"); stepErr != nil {
				return stepErr
			}
			c.reply, c.replyErr = c.host.Call(c.ctx, c.ask())
			if c.replyErr != nil || c.reply.GetStatus() != hostcall.StatusDone {
				return errors.New("the stand-in controller's release was not answered done")
			}
			return nil
		},
		Receive: func(context.Context, *hostpb.CallRequest) (workerrelease.Request, error) {
			return c.request, c.step("receive")
		},
		Prepare: func(_ workercheck.VMRecord, request workerrelease.Request, inventory workerrelease.Inventory) error {
			c.inventory = inventory
			c.received("Prepare", request)
			if c.gone || !c.disksLeft() || !charged() {
				c.wrong = append(c.wrong, "Prepare ran after something was removed or retired")
			}
			return c.step("prepare")
		},
		Confirm: func(_ workercheck.VMRecord, request workerrelease.Request, _ workerrelease.Inventory) error {
			c.received("Confirm", request)
			if !c.gone || c.disksLeft() || !charged() {
				c.wrong = append(c.wrong, "Confirm ran before the VM and its disks were gone, or after the generation was retired")
			}
			return c.step("confirm")
		},
		Reply: func(_ context.Context, request workerrelease.Request) error {
			c.received("Reply", request)
			if journalErr := ended599(c.host.checks, c.record); journalErr != nil {
				c.wrong = append(c.wrong, "Reply ran before the journal held the generation as ended: "+journalErr.Error())
			}
			return c.step("reply")
		},
		Reopened: func(statement placementv1.Statement, first workercheck.Admission, wake uint64) error {
			if !sameStatement(statement, c.planned) || !sameAdmission(first, c.first) || wake != 1 || c.count("confirm") != 1 {
				c.wrong = append(c.wrong, "Reopened ran before Confirm, or for another create, admission or wake count")
			}
			return c.step("reopened")
		},
	}
	c.host.stoppedFor(c.planned)
	t.Cleanup(func() {
		for _, found := range c.wrong {
			t.Error(found)
		}
	})
	return c
}

// closed fails the test unless Released refuses with its one fixed answer.
func (c *release599Case) closed(when string) {
	c.t.Helper()
	if err := c.host.released(); err == nil || err.Error() != release599Closed {
		c.t.Errorf("Released %s: %v", when, err)
	}
}

// untouched fails the test unless the VM, its disks and the checks' record
// are all as the create left them.
func (c *release599Case) untouched(when string) {
	c.t.Helper()
	now, err := c.h.s.worker.VM(c.wire.link, c.run)
	if c.gone || !c.disksLeft() || err != nil || !sameRecord599(now, c.record) {
		c.t.Errorf("%s: VM gone %t, disks left %t, the checks' record: %v", when, c.gone, c.disksLeft(), err)
	}
}

// The release trial runs with every hook and with both of the driver's
// calls, or not at all.
func TestRelease599NeedsEveryHookAndBothDriverCalls(t *testing.T) {
	whole := func() ReleaseHooks599 {
		return ReleaseHooks599{
			Hooks599: Hooks599{
				OnCreated: func(context.Context, string, workercheck.Admission) error { return nil },
				Capture:   func(*trialdisks.Provider) Capture599 { return nil },
			},
			Deliver: func(context.Context, hostpb.HostClient) error { return nil },
			Receive: func(context.Context, *hostpb.CallRequest) (workerrelease.Request, error) {
				return workerrelease.Request{}, nil
			},
			Prepare:  func(workercheck.VMRecord, workerrelease.Request, workerrelease.Inventory) error { return nil },
			Confirm:  func(workercheck.VMRecord, workerrelease.Request, workerrelease.Inventory) error { return nil },
			Reply:    func(context.Context, workerrelease.Request) error { return nil },
			Reopened: func(placementv1.Statement, workercheck.Admission, uint64) error { return nil },
		}
	}
	if err := whole().complete(); err != nil {
		t.Fatalf("every hook: %v", err)
	}
	for name, cut := range map[string]func(*ReleaseHooks599){
		"no OnCreated": func(h *ReleaseHooks599) { h.OnCreated = nil },
		"no Capture":   func(h *ReleaseHooks599) { h.Capture = nil },
		"no Deliver":   func(h *ReleaseHooks599) { h.Deliver = nil },
		"no Receive":   func(h *ReleaseHooks599) { h.Receive = nil },
		"no Prepare":   func(h *ReleaseHooks599) { h.Prepare = nil },
		"no Confirm":   func(h *ReleaseHooks599) { h.Confirm = nil },
		"no Reply":     func(h *ReleaseHooks599) { h.Reply = nil },
		"no Reopened":  func(h *ReleaseHooks599) { h.Reopened = nil },
	} {
		h := whole()
		cut(&h)
		if err := h.complete(); err == nil {
			t.Errorf("hooks with %s were taken", name)
		}
		if err := runSelectedRelease599(t, t.Context(), nil, SelectedDriver602{}, h); err == nil {
			t.Errorf("the release trial began with %s", name)
		}
	}
	before := func(context.Context, placementv1.Statement, workercheck.Admission, uint64) error { return nil }
	after := func(context.Context, placementv1.Statement, workercheck.Admission) error { return nil }
	for name, d := range map[string]SelectedDriver602{
		"neither call":     {},
		"no BeforeDrained": {AfterRelease: after},
		"no AfterRelease":  {BeforeDrained: before},
	} {
		err := runSelectedRelease599(t, t.Context(), nil, d, whole())
		if err == nil || !strings.Contains(err.Error(), "BeforeDrained or AfterRelease") {
			t.Errorf("the release trial with %s: %v", name, err)
		}
	}
}

// A call that is not the trial's own is answered with one fixed refusal and
// spends nothing: Receive is never asked. A call with no link the checks
// hold open is refused before that. The trial's own call is taken once,
// and a second one, asked while the first runs or after it, is not.
func TestRelease599TakesOnlyItsOwnCallOnce(t *testing.T) {
	c := newRelease599Case(t)
	notTaken := func(ctx context.Context, what string, req *hostpb.CallRequest) {
		t.Helper()
		reply, err := c.host.Call(ctx, req)
		if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != release599NotTaken || reply.GetOpId() != req.GetOpId() || reply.GetRepeat() {
			t.Errorf("%s: %v, %v", what, reply, err)
		}
	}
	for name, change := range map[string]func(*hostpb.CallRequest){
		"another ID":         func(r *hostpb.CallRequest) { r.OpId = "op-release" },
		"another seq":        func(r *hostpb.CallRequest) { r.Seq = release599Seq + 1 },
		"another session":    func(r *hostpb.CallRequest) { r.RunId = "run-9" },
		"another generation": func(r *hostpb.CallRequest) { r.Generation = 2 },
	} {
		req := c.ask()
		change(req)
		notTaken(c.ctx, "a release with "+name, req)
	}
	ended, cancel := context.WithCancel(c.ctx)
	cancel()
	notTaken(ended, "a release whose call had ended", c.ask())

	original := c.host.link
	c.host.link = &workercheck.Link{}
	notTaken(c.ctx, "a release on another link than the create came on", c.ask())
	c.host.link = original
	c.host.stopped = false
	notTaken(c.ctx, "a release before the stop returned", c.ask())
	c.host.stopped = true
	captured := c.host.captured
	c.host.captured = nil
	notTaken(c.ctx, "a release with no capture", c.ask())
	c.host.captured = captured
	c.host.failure = errors.New("the test's capture failed")
	notTaken(c.ctx, "a release after a capture that failed", c.ask())
	c.host.failure = nil
	c.host.wake = 0
	notTaken(c.ctx, "a release with no wake count taken", c.ask())
	c.host.wake = 1

	if reply, err := c.host.Call(t.Context(), c.ask()); reply != nil || status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "this link speaks for no team" {
		t.Errorf("a release on no link: %v, %v", reply, err)
	}
	if got := c.count("receive"); got != 0 {
		t.Fatalf("Receive was asked %d times for calls that were not taken", got)
	}
	c.untouched("after the calls that were not taken")

	c.during["prepare"] = func() { notTaken(c.ctx, "a second release during the first", c.ask()) }
	reply, err := c.host.Call(c.ctx, c.ask())
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetError() != "" || reply.GetOpId() != release599ID {
		t.Fatalf("the trial's own release: %v, %v", reply, err)
	}
	notTaken(c.ctx, "the release asked again", c.ask())
	if got := c.count("receive"); got != 1 {
		t.Errorf("Receive was asked %d times", got)
	}

	c.peer.proxy.Cut()
	select {
	case <-c.wire.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker's connection did not end 10s after it was cut")
	}
	if reply, err = c.host.Call(c.ctx, c.ask()); reply != nil || status.Code(err) != codes.PermissionDenied {
		t.Errorf("a release on a link whose connection ended: %v, %v", reply, err)
	}
}

// The one release runs in one order: the request is received, the engine
// verifies under its lock and Prepare runs before anything goes, the VM and
// then its disks are removed, Confirm runs while the checks still record
// the generation, and Reply runs only once their journal holds it as ended.
// Reopened is not asked before Confirm, and Released stays closed until the
// driver's BeforeDrained returned: from then on each time it is asked it
// reads the confirmation again.
func TestRelease599ConfirmsAfterRemovalAndOpensAfterBeforeDrained(t *testing.T) {
	c := newRelease599Case(t)
	c.closed("before anything was delivered")
	for _, name := range []string{"receive", "prepare", "confirm", "reply", "before drained"} {
		c.during[name] = func() { c.closed("during " + name) }
	}
	var probe error
	c.during["after release"] = func() { probe = c.host.released() }
	if err := c.handoff(); err != nil {
		t.Fatalf("the handoff: %v", err)
	}
	want := []string{"deliver", "receive", "engine", "prepare", "vm gone", "disks gone", "confirm", "reply", "reopened", "before drained", "after release", "reopened"}
	if !slices.Equal(c.log, want) {
		t.Errorf("the steps ran as %q, and the release runs as %q", c.log, want)
	}
	if probe != nil {
		t.Errorf("Released, asked while AfterRelease ran: %v", probe)
	}
	if c.reply.GetOpId() != release599ID || c.reply.GetStatus() != hostcall.StatusDone || c.reply.GetRepeat() || c.reply.GetError() != "" {
		t.Errorf("the release's answer: %v", c.reply)
	}
	content, err := os.ReadFile(c.held.StateDisk)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the state disk after the release: %d bytes, %v", len(content), err)
	}
	inv := c.inventory
	if inv.Worker != release599Worker || !inv.Booted || !inv.Stopped || inv.Wake != 1 || inv.Disk != c.request.Receipts[0].Disk ||
		!slices.Equal(inv.Checkouts, []domain.RunID{domain.RunID(c.run)}) {
		t.Errorf("the inventory the worker verified with: %+v", inv)
	}
	if _, err = c.h.s.worker.VM(c.wire.link, c.run); !errors.Is(err, workercheck.ErrNoSuchSession) {
		t.Errorf("the checks' record after the release: %v", err)
	}
	if err = c.host.released(); err != nil || c.count("reopened") != 3 {
		t.Errorf("Released asked again read the confirmation %d times in all: %v", c.count("reopened"), err)
	}
}

// A request the worker's own readings do not bear out is refused with one
// fixed answer and nothing is removed or retired. The one attempt is spent:
// Released stays closed and the call is not taken again.
func TestRelease599RefusesWithNothingRemoved(t *testing.T) {
	refuses := errors.New("the test's hook refuses")
	for name, arrange := range map[string]func(*release599Case){
		"Receive failing":           func(c *release599Case) { c.fails["receive"] = refuses },
		"Prepare failing":           func(c *release599Case) { c.fails["prepare"] = refuses },
		"a request for another run": func(c *release599Case) { c.request.Run = "run-9" },
		"another worker addressed":  func(c *release599Case) { c.request.Worker = "worker-600" },
		"another team":              func(c *release599Case) { c.request.Team = teamB },
		"another controller":        func(c *release599Case) { c.request.Controller = "another-controller" },
		"another generation":        func(c *release599Case) { c.request.Generation = 2 },
		"another create":            func(c *release599Case) { c.request.CreateID = "another-create" },
		"an admission a second on":  func(c *release599Case) { c.request.Admission.CreatedAt.Time = c.first.CreatedAt.Add(time.Second) },
		"no state receipt":          func(c *release599Case) { c.request.Receipts = c.request.Receipts[1:] },
		"no carry receipt":          func(c *release599Case) { c.request.Receipts = c.request.Receipts[:2] },
		"receipts of another wake":  func(c *release599Case) { c.request.Receipts[0].Wake = 2 },
		"a state disk written since": func(c *release599Case) {
			c.during["engine"] = func() { _ = os.WriteFile(c.held.StateDisk, []byte("written after the receipt"), 0o600) }
		},
		"an order replaced since": func(c *release599Case) { c.during["receive"] = func() { c.h.assigned(c.peer, teamA, 3) } },
		"the engine at another wake": func(c *release599Case) {
			c.host.machine.state = func(context.Context, string) (vm.VM, error) {
				return vm.VM{Boots: 1, WakeCount: 2, EndsAt: c.record.EndsAt}, nil
			}
		},
		"the engine refusing": func(c *release599Case) { c.fails["engine"] = refuses },
		"a checkout of another user since its capture": func(c *release599Case) {
			c.rebound(func(held *trialdisks.Held) { held.Checkout.UID++ })
		},
		"a checkout on another base since its capture": func(c *release599Case) {
			c.rebound(func(held *trialdisks.Held) { held.Checkout.Base += "0" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newRelease599Case(t)
			arrange(c)
			reply, err := c.host.Call(c.ctx, c.ask())
			if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != release599Refused || reply.GetOpId() != release599ID || reply.GetRepeat() {
				t.Errorf("the release: %v, %v", reply, err)
			}
			c.untouched("after the refusal")
			if done, fault := c.host.result(); done != nil || fault == nil {
				t.Errorf("the worker counts a release that was refused: %t, %v", done != nil, fault)
			}
			if c.count("confirm")+c.count("reply")+c.count("reopened")+c.count("vm gone")+c.count("disks gone") != 0 {
				t.Errorf("a refused release went on: %q", c.log)
			}
			if name != "Prepare failing" && c.count("prepare") != 0 {
				t.Errorf("Prepare ran for a release the worker's own readings refused: %q", c.log)
			}
			c.closed("after the refusal")
			c.fails, c.during = map[string]error{}, map[string]func(){}
			if reply, err = c.host.Call(c.ctx, c.ask()); err != nil || reply.GetError() != release599NotTaken {
				t.Errorf("the release asked again after its refusal: %v, %v", reply, err)
			}
			if c.count("receive") != 1 {
				t.Errorf("Receive was asked %d times", c.count("receive"))
			}
		})
	}
}

// Whatever fails once the engine was let remove the VM is answered with one
// fixed error and ends the trial: nothing that had not run yet runs, the
// call is not taken again, the driver is not asked and Released stays
// closed. A Confirm that fails leaves the generation in the checks.
func TestRelease599AFailureAfterRemovalBeganKeepsTheGateClosed(t *testing.T) {
	refuses := errors.New("the test's step fails")
	for name, tc := range map[string]struct {
		fails   string
		never   []string
		charged bool
	}{
		"the engine after its verify":  {fails: "vm gone", never: []string{"disks gone", "confirm", "reply"}, charged: true},
		"the disks' removal":           {fails: "disks gone", never: []string{"confirm", "reply"}, charged: true},
		"Confirm":                      {fails: "confirm", never: []string{"reply"}, charged: true},
		"Reply":                        {fails: "reply"},
		"Reopened before the driver":   {fails: "reopened"},
		"the driver's BeforeDrained":   {fails: "before drained"},
		"a Deliver that asked nothing": {fails: "deliver", never: []string{"receive", "engine"}, charged: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newRelease599Case(t)
			c.fails[tc.fails] = refuses
			if err := c.handoff(); err == nil {
				t.Fatal("the handoff passed")
			}
			began := c.count("vm gone") == 1
			if began && c.count("reply") == 0 || tc.fails == "reply" {
				if c.reply != nil || status.Code(c.replyErr) != codes.Aborted || status.Convert(c.replyErr).Message() != "this machine began the release and did not finish it" {
					t.Errorf("the release's answer: %v, %v", c.reply, c.replyErr)
				}
			}
			for _, step := range append(tc.never, "after release") {
				if c.count(step) != 0 {
					t.Errorf("%s ran after the failure: %q", step, c.log)
				}
			}
			if tc.fails != "reopened" && tc.fails != "before drained" && c.count("reopened") != 0 {
				t.Errorf("Reopened was asked with no release that answered done: %q", c.log)
			}
			now, err := c.h.s.worker.VM(c.wire.link, c.run)
			if charged := err == nil && sameRecord599(now, c.record); charged != tc.charged {
				t.Errorf("the checks still record the generation %t, %v; a failure of %s leaves it %t", charged, err, name, tc.charged)
			}
			if tc.charged {
				if journalErr := ended599(c.host.checks, c.record); journalErr == nil {
					t.Error("the journal holds the generation as ended, and the checks never retired it")
				}
			}
			steps := len(c.log)
			c.fails = map[string]error{}
			c.closed("after the failure")
			c.closed("asked again")
			if len(c.log) != steps {
				t.Errorf("Released, closed for good, still asked: %q", c.log[steps:])
			}
			if tc.fails == "deliver" {
				return
			}
			if reply, callErr := c.host.Call(c.ctx, c.ask()); callErr != nil || reply.GetError() != release599NotTaken {
				t.Errorf("the release asked again after it failed: %v, %v", reply, callErr)
			}
		})
	}
}

// Released reads the evidence again each time it is asked, and the first
// reading that fails closes it for good: nothing is read after that, and
// the handoff that was open fails.
func TestRelease599ReleasedClosesForGoodOnEvidenceThatFails(t *testing.T) {
	for name, spoil := range map[string]func(*release599Case){
		"Reopened failing": func(c *release599Case) { c.fails["reopened"] = errors.New("the test's confirmation is gone") },
		"the journal file gone": func(c *release599Case) {
			if err := os.Remove(c.host.checks.Path); err != nil {
				c.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newRelease599Case(t)
			c.during["after release"] = func() {
				if err := c.host.released(); err != nil {
					t.Errorf("Released with the evidence standing: %v", err)
				}
				spoil(c)
				c.closed("with the evidence spoiled")
				c.fails = map[string]error{}
				read := c.count("reopened")
				c.closed("asked again")
				if c.count("reopened") != read {
					t.Error("Reopened was asked after Released closed for good")
				}
			}
			if err := c.handoff(); err == nil {
				t.Error("the handoff passed with evidence that did not stand while the worker reported")
			}
		})
	}
}

// An AfterRelease that fails ends the trial as every step before it does,
// with the confirmation still standing: Released, open until then, closes
// for good and reads nothing again.
func TestRelease599AFailedAfterReleaseClosesTheGateForGood(t *testing.T) {
	c := newRelease599Case(t)
	c.fails["after release"] = errors.New("the test's finish fails")
	if err := c.handoff(); err == nil {
		t.Fatal("the handoff passed")
	}
	if c.count("after release") != 1 {
		t.Fatalf("AfterRelease ran %d times: %q", c.count("after release"), c.log)
	}
	steps := len(c.log)
	c.closed("after the failure")
	c.closed("asked again")
	if len(c.log) != steps {
		t.Errorf("Released, closed for good, still asked: %q", c.log[steps:])
	}
}

// A probe of Released that Serve began before the handoff read what the
// release kept, and that fails only while the worker stops, fails the
// trial: stopSelected reads what the release kept once Serve has returned.
//
// Serve is a stand-in that asks Released once, as the fleet link does for a
// worker that drains with no VM, takes its refusal as a receipt that is
// missing and returns nil when it is told to stop. The probe's Reopened
// waits for that stop, so nothing here depends on time: the handoff ends
// while the probe reads, and the probe fails after Close began.
func TestRelease599AProbeThatFailsWhileTheWorkerStopsFailsTheTrial(t *testing.T) {
	c := newRelease599Case(t)
	serving, stop := context.WithCancel(c.ctx)
	w := &selectedWorker{cancel: stop, ended: make(chan struct{})}
	reading := make(chan struct{})
	var probe error
	started := false
	c.during["after release"] = func() {
		started = true
		c.during["reopened"] = func() {
			close(reading)
			<-serving.Done()
		}
		c.fails["reopened"] = errors.New("the test's confirmation is gone")
		go func() {
			defer close(w.ended)
			probe = c.host.released()
			<-serving.Done()
		}()
		// serving ends by itself only with the case's own minute.
		select {
		case <-reading:
		case <-serving.Done():
		}
	}
	handed := c.handoff()
	if !started {
		t.Fatalf("the handoff ended before AfterRelease: %v", handed)
	}
	if handed != nil {
		t.Errorf("the handoff, with the last probe still reading: %v", handed)
	}
	select {
	case <-w.ended:
		t.Fatal("the stand-in Serve returned before the worker was stopped")
	default:
	}
	err := stopSelected(w, c.host, handed)
	if probe == nil || probe.Error() != release599Closed {
		t.Errorf("the probe that read a confirmation that was gone: %v", probe)
	}
	if err == nil || !strings.Contains(err.Error(), "the test's confirmation is gone") {
		t.Errorf("the trial, whose last probe failed while the worker stopped: %v", err)
	}
	if want := []string{"reopened", "before drained", "after release", "reopened"}; !slices.Equal(c.log[len(c.log)-len(want):], want) {
		t.Errorf("the steps ended as %q", c.log)
	}
	c.closed("after the worker stopped")
}

// What stopSelected returns where nothing of a release failed late: the
// trial's own error first, then Serve's, and nil where neither is.
func TestStopSelectedReturnsTheTrialsErrorThenServes(t *testing.T) {
	trial, served := errors.New("the test's trial failed"), errors.New("the test's Serve failed")
	for name, tc := range map[string]struct {
		trial, served, want error
		over                *release599Host
	}{
		"nothing failed":           {},
		"nothing failed, released": {over: &release599Host{}},
		"the trial failed":         {trial: trial, served: served, want: trial},
		"Serve failed":             {served: served, want: served},
	} {
		w := &selectedWorker{cancel: func() {}, ended: make(chan struct{}), served: tc.served}
		close(w.ended)
		if err := stopSelected(w, tc.over, tc.trial); !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The journal bears a release out only where its file holds the released
// generation as its session's one ended record, none of the session
// standing and that generation as the session's highest.
func TestEnded599ReadsTheJournalFile(t *testing.T) {
	record := workercheck.VMRecord{
		Team: "team-a", Session: "run-8", Controller: "controller-a", Kind: kindSession, Class: "standard", Generation: 1, Grant: "create-1",
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, GrantID: "order-reference", Epoch: 3, Seq: 2, CreateID: "create-1"},
		EndsAt:    time.Unix(1_800_000_000, 0).UTC(),
	}
	floor := record.Team + "/" + record.Session
	whole := func() workercheck.State {
		return workercheck.State{
			Ended:       []workercheck.VMRecord{record},
			Generations: map[string]int64{floor: 1},
			VMs:         []workercheck.VMRecord{{Team: "team-b", Session: record.Session, Controller: "controller-b", Generation: 1}},
		}
	}
	store := workercheck.FileStore{Path: filepath.Join(t.TempDir(), "checks.json")}
	if err := ended599(store, record); err == nil {
		t.Error("a journal file that is not there bore a release out")
	}
	save := func(s workercheck.State) {
		t.Helper()
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	save(whole())
	if err := ended599(store, record); err != nil {
		t.Fatalf("a journal that holds the generation as ended: %v", err)
	}
	later := record
	later.Generation = 2
	other := record
	other.Controller = "controller-b"
	another := record
	another.Admission.CreateID = "create-2"
	for name, change := range map[string]func(*workercheck.State){
		"nothing ended":                     func(s *workercheck.State) { s.Ended = nil },
		"the generation ended twice":        func(s *workercheck.State) { s.Ended = append(s.Ended, record) },
		"a later generation ended too":      func(s *workercheck.State) { s.Ended = append(s.Ended, later) },
		"another admission ended":           func(s *workercheck.State) { s.Ended = []workercheck.VMRecord{another} },
		"the generation still standing":     func(s *workercheck.State) { s.VMs = append(s.VMs, record) },
		"a successor standing":              func(s *workercheck.State) { s.VMs = append(s.VMs, later) },
		"another controller's of the team":  func(s *workercheck.State) { s.VMs = append(s.VMs, other) },
		"a higher generation once admitted": func(s *workercheck.State) { s.Generations[floor] = 2 },
		"no highest generation":             func(s *workercheck.State) { s.Generations = nil },
	} {
		s := whole()
		change(&s)
		save(s)
		if err := ended599(store, record); err == nil {
			t.Errorf("a journal with %s bore the release out", name)
		}
	}
	if err := os.Remove(store.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(store.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ended599(store, record); err == nil {
		t.Error("a folder in the journal's place bore a release out")
	}
}

// The state disk's digest is of everything the file holds, and is taken
// only from a file open to read alone that holds something.
func TestStateDigest599ReadsTheWholeFileOpenToReadAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.img")
	content := []byte(strings.Repeat("state", 1<<16))
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	open := func(flag int) *os.File {
		t.Helper()
		file, err := os.OpenFile(path, flag, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	got, err := stateDigest599(open(os.O_RDONLY))
	if err != nil || got != artifact.Digest(sha256.Sum256(content)) {
		t.Errorf("the digest of the whole file: %v", err)
	}
	if _, err = stateDigest599(open(os.O_RDWR)); err == nil {
		t.Error("a digest was taken from a file open to write")
	}
	if err = os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = stateDigest599(open(os.O_RDONLY)); err == nil {
		t.Error("a digest was taken from an empty file")
	}
}
