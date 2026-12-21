//go:build kvm && inventorytrial

package fleetsession

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// The one assignment the selected trial runs under: the fixture team, at
// the epoch and seq its caller's signer writes.
const (
	selected602Epoch = 3
	selected602Seq   = 1
)

// SelectedDriver602 is the far side of the selected trial, which its
// caller holds: the fleet service the worker joined, and whoever selects.
// Nothing here is that side. Every member but BeforeDrained and
// AfterRelease is required, and runSelectedRelease599 requires those two.
type SelectedDriver602 struct {
	// WorkerKey is the public key the join enrolled, and Enrolment that
	// enrolment as the fleet service holds it.
	WorkerKey ed25519.PublicKey
	Enrolment inventoryv1.Enrolment
	// Assign publishes a serve order that assigns team to this worker at
	// epoch, with address as its controller's, and returns the team
	// certificate of controller with that signed order.
	Assign func(ctx context.Context, address, controller, team string, epoch int64) (certificate, order string, err error)
	// ServeOptions has the Machine and Capacity the worker serves with.
	// The trial sets every other member itself.
	ServeOptions fleetlink.Options
	// Select returns planned unchanged where exactly that create is
	// selected for exactly this enrolment, applied inventory and order.
	Select func(ctx context.Context, e inventoryv1.Enrolment, applied inventoryv1.Applied, orderRef string, planned placementv1.Statement) (placementv1.Statement, error)
	// RegisterCurrent takes the worker's own check of its link, before the
	// first inventory is sent.
	RegisterCurrent func(func(context.Context) (inventoryv1.Link, error)) error
	// WhileResident runs once the guest answered, while the worker and the
	// VM are alive, with the time of that answer.
	WhileResident func(context.Context, time.Time, placementv1.Statement, workercheck.Admission) error
	// BeforeDrained and AfterRelease are called by runSelectedRelease599
	// alone: runSelected602 and runSelectedCapture599 place and release
	// nothing, and hold no receipt a release could rest on.
	//
	// BeforeDrained runs once, after the worker removed the session's VM
	// and its confirmation was read again, with the planned create, its
	// first admission and the wake count the VM was removed at. Until it
	// returns nil the worker's Released refuses.
	BeforeDrained func(context.Context, placementv1.Statement, workercheck.Admission, uint64) error
	// AfterRelease runs once after that, while the worker still serves and
	// reports, with the planned create and its first admission.
	AfterRelease func(context.Context, placementv1.Statement, workercheck.Admission) error
}

// complete refuses a driver the trial cannot run with, and one whose
// machine is not the worker's at dir.
func (d SelectedDriver602) complete(dir string) error {
	switch {
	case len(d.WorkerKey) != ed25519.PublicKeySize:
		return fmt.Errorf("the driver names no Ed25519 worker key: %d bytes", len(d.WorkerKey))
	case d.Assign == nil || d.Select == nil || d.RegisterCurrent == nil || d.WhileResident == nil:
		return errors.New("the driver lacks Assign, Select, RegisterCurrent or WhileResident")
	case d.ServeOptions.Capacity == nil || d.ServeOptions.Machine.DataDir != dir:
		return fmt.Errorf("the driver's machine is at %q with capacity set %t; the worker is at %s", d.ServeOptions.Machine.DataDir, d.ServeOptions.Capacity != nil, dir)
	case d.ServeOptions.VMs != nil || d.ServeOptions.Released != nil:
		return errors.New("the driver counts VMs or answers for releases: the trial does both from its own engine")
	}
	return nil
}

// selected602Pristine refuses a data directory that holds a team's folder
// or anything of a VM engine. It reads and changes nothing else.
func selected602Pristine(dir string) error {
	for _, folder := range []string{filepath.Join(dir, "teams"), filepath.Join(dir, "vm")} {
		entries, err := os.ReadDir(folder)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if len(entries) != 0 {
			return fmt.Errorf("%s holds %q and %d more: the worker's storage is not fresh", folder, entries[0].Name(), len(entries)-1)
		}
	}
	return nil
}

// selected602NoUnits refuses a machine systemd knows a VM unit on, loaded
// or not. It only lists.
func selected602NoUnits(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "systemctl", "list-units", "--all", "--no-legend", "--plain", "aether-vm-*.service").Output()
	if err != nil {
		return fmt.Errorf("listing the VM units: %w", err)
	}
	if left := strings.TrimSpace(string(out)); left != "" {
		return fmt.Errorf("VM units are left on this machine: %s", left)
	}
	return nil
}

// sameStatement is whether a and b are one statement: every member equal,
// the times as instants.
func sameStatement(a, b placementv1.Statement) bool {
	if !a.EndBy.Equal(b.EndBy.Time) || !a.IssuedAt.Equal(b.IssuedAt.Time) || !a.CreateBy.Equal(b.CreateBy.Time) {
		return false
	}
	b.EndBy, b.IssuedAt, b.CreateBy = a.EndBy, a.IssuedAt, a.CreateBy
	return a == b
}

// runSelected602 is the worker's half of the selected trial: a worker that
// joined from the child folder "w" of AETHER_VM_TEST_DIR makes one session
// in a real VM, on the one connection it dialed, under a create its
// caller's side selected for it.
//
// What is real: the worker's checks and session path as selectedTrial
// starts them, its first inventory, the SSH connection with the key the
// join enrolled, the VM engine and the trial disks, and the checks
// kvmStatedGuest makes before it signs. What stands in: the controller is
// a peer on loopback with a key made here, which checks nothing a
// controller must; the machine's room, egress and group are the house's
// fixtures; d is whatever its caller made it. The trial shows no drain, no
// release and no removal, and Released refuses every one.
//
// It must run on the test's goroutine, and selectedTrial must call Connect
// on it: the engine and the connection are made by helpers that end the
// test where they fail. The worker is closed when it returns; the VM and
// the team's folder go with the test's cleanup, the joined folder stays.
func runSelected602(t *testing.T, ctx context.Context, fresh *selectedFresh, d SelectedDriver602) error {
	t.Helper()
	return runSelected(t, ctx, fresh, d, nil, nil)
}

// runSelectedCapture599 is runSelected602 with the capture trial after it,
// for a caller that holds both of hooks; runSelected602 runs none of it.
//
// The worker serves its one connection through capture599Host. The create's
// reply must carry the one admission the worker's checks returned for its
// first use, for exactly the planned create under the settled order, and
// hooks.OnCreated gets it with the signed statement as sent, before the
// boot. Once the guest has answered, the admission read back is that one
// and d.WhileResident has returned nil, the controller's peer asks the stop
// on the same connection, and the worker hands the stopped VM to
// hooks.Capture's Capture599 under the session's and the engine's locks:
// see capture599Host and trial599.stop.
//
// It shows no receipt, no release and no removal: Released refuses every
// one as before, AfterRelease is never called, and the stopped VM and its
// disks go with the test's cleanup alone.
func runSelectedCapture599(t *testing.T, ctx context.Context, fresh *selectedFresh, d SelectedDriver602, hooks Hooks599) error {
	t.Helper()
	if err := hooks.complete(); err != nil {
		return err
	}
	return runSelected(t, ctx, fresh, d, &hooks, nil)
}

// runSelected is runSelected602 where hooks is nil, runSelectedCapture599
// with hooks where it is not, and runSelectedRelease599 where release is
// set as well, with hooks its Hooks599.
func runSelected(t *testing.T, ctx context.Context, fresh *selectedFresh, d SelectedDriver602, hooks *Hooks599, release *ReleaseHooks599) (err error) {
	t.Helper()
	base, kernel, server := kvmTrialEnv(t)
	dir := filepath.Join(base, "w")
	if err = d.complete(dir); err != nil {
		return err
	}
	j, err := fleetlink.ReadJoined(dir)
	if err != nil {
		return err
	}
	if joined := (inventoryv1.Enrolment{Operator: j.Operator, Cell: j.CellID, Worker: j.WorkerID, Certificate: inventoryv1.CertificateDigest(j.MachineCertificate)}); d.Enrolment != joined {
		return fmt.Errorf("the driver's enrolment %+v is not what this worker joined as, %+v", d.Enrolment, joined)
	}
	// The worker dials with the key its join made, loaded as the worker
	// loads it. A key file that is not there is not made here.
	keyPath := hostlink.KeyPath(dir)
	if info, statErr := os.Lstat(keyPath); statErr != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the join left no key file at %s: %v", keyPath, statErr)
	}
	signer, err := sshd.LoadOrCreateHostKey(keyPath)
	if err != nil {
		return err
	}
	pin, err := ssh.NewPublicKey(d.WorkerKey)
	if err != nil {
		return err
	}
	if !bytes.Equal(signer.PublicKey().Marshal(), pin.Marshal()) {
		return errors.New("the key this worker joined with is not the one the driver names")
	}
	if err = selected602Pristine(dir); err != nil {
		return err
	}

	team, err := teamkey.Parse(teamA)
	if err != nil {
		return err
	}
	_, controllerKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	controller := placementv1.ControllerName(controllerKey.Public().(ed25519.PublicKey))
	p := newPeerFor(t, controllerKey, d.WorkerKey, true)
	loopback(t, p.proxy.Addr())
	certificate, orderDoc, err := d.Assign(ctx, p.proxy.Addr(), controller, team.String(), selected602Epoch)
	if err != nil {
		return fmt.Errorf("the assignment: %w", err)
	}
	order := workercheck.DialTarget{Team: team, Address: p.proxy.Addr(), Epoch: selected602Epoch, Seq: selected602Seq, Ref: workercheck.Reference(orderDoc)}

	h := &house{bench: &bench{t: t, dir: dir, joined: j, now: time.Now().UTC(), machine: &machine{}}, egress: &lists{}, group: &group{}}
	// The engine is made only once the worker has started, in Connect:
	// until then the worker's storage is as the join left it. mu guards
	// what Connect publishes to the worker's own count of its VMs.
	var (
		mu        sync.Mutex
		e         *kvmEngine
		wire      *dialedLink
		connected bool
		// host is the worker's Host service in the capture trial, and
		// releasing the one over it in the release trial alone.
		host      *capture599Host
		releasing *release599Host
	)
	gate := func() *release599Host {
		mu.Lock()
		defer mu.Unlock()
		return releasing
	}
	published := func() *kvmEngine {
		mu.Lock()
		defer mu.Unlock()
		return e
	}
	noVMFiles := func(checkCtx context.Context) error {
		made := published()
		if made == nil {
			return selected602Pristine(dir)
		}
		vms, listErr := made.host.List(checkCtx)
		if listErr != nil {
			return listErr
		}
		entries, readErr := os.ReadDir(filepath.Join(dir, "teams"))
		if readErr != nil {
			return readErr
		}
		if len(vms) != 0 || len(entries) != 0 {
			return fmt.Errorf("the worker holds %d VMs and %d team folders before any create", len(vms), len(entries))
		}
		return nil
	}
	serve := d.ServeOptions
	serve.VMs = func(countCtx context.Context) (int, error) {
		made := published()
		if made == nil {
			return 0, selected602Pristine(dir)
		}
		vms, listErr := made.host.List(countCtx)
		return len(vms), listErr
	}
	serve.Released = func() error {
		if over := gate(); over != nil {
			return over.released()
		}
		return errors.New("this trial holds no receipt of any release: nothing that left this worker is shown to be released")
	}
	w, err := selectedTrial(ctx, fresh, selectedConfig{
		Enforcer: h.machine, Serve: serve, NoVMFiles: noVMFiles, Order: order, Controller: controller,
		ReadyWithin: time.Minute, RegisterCurrent: d.RegisterCurrent,
		Connect: func(dialCtx context.Context, s *Sessions, at workercheck.DialTarget) (*workercheck.Link, error) {
			mu.Lock()
			again := connected
			connected = true
			mu.Unlock()
			switch {
			case again:
				return nil, errors.New("the trial's worker makes one connection, and was asked for another")
			case s == nil || at != order:
				return nil, fmt.Errorf("the worker would dial under %+v, and the order pinned is %+v", at, order)
			}
			if now := target(t, s, team.String()); now != order {
				return nil, fmt.Errorf("the worker holds %+v for team %s, and the order pinned is %+v", now, team, order)
			}
			if checkErr := selected602Pristine(dir); checkErr != nil {
				return nil, checkErr
			}
			if checkErr := selected602NoUnits(dialCtx); checkErr != nil {
				return nil, checkErr
			}
			made := newKVMEngine(t, dir, kernel, server)
			made.own(t, team)
			h.s = s
			made.bind(t, h)
			var (
				dialed  *dialedLink
				dialErr error
				serving *capture599Host
				over    *release599Host
			)
			switch {
			case hooks == nil:
				dialed, dialErr = h.wiredJoined(signer, team.String(), certificate, made.host.VsockPath)
			case release == nil:
				serving = &capture599Host{Residents: h.service, engine: made, capture: hooks.Capture}
				dialed, dialErr = h.wiredServing(signer, time.Now().UTC(), team.String(), certificate, made.host.VsockPath, serving)
			default:
				serving = &capture599Host{Residents: h.service, engine: made, capture: hooks.Capture}
				over = &release599Host{
					capture599Host: serving, hooks: *release, machine: engine599(made), worker: j.WorkerID,
					checks: workercheck.FileStore{Path: filepath.Join(dir, "host", "checks.json")},
				}
				dialed, dialErr = h.wiredServing(signer, time.Now().UTC(), team.String(), certificate, made.host.VsockPath, over)
			}
			if dialErr != nil {
				return nil, dialErr
			}
			mu.Lock()
			e, wire, host, releasing = made, dialed, serving, over
			mu.Unlock()
			return dialed.link, nil
		},
	})
	if err != nil {
		return fmt.Errorf("the worker's start and first inventory: %w", err)
	}
	defer func() { err = stopSelected(w, gate(), err) }()

	made := published()
	settled := w.Settled
	switch {
	case made == nil || wire == nil:
		return errors.New("the worker settled its first inventory with no connection made")
	case w.Sessions != h.s || w.Link != wire.link || w.DataDir != dir:
		return errors.New("the worker that settled is not the one that dialed: another session path, link or directory")
	case settled.Enrolment != d.Enrolment || settled.Order != order || settled.Controller != controller:
		return fmt.Errorf("the worker settled %+v under %+v for controller %q; the trial runs as %+v under %+v for %q", settled.Enrolment, settled.Order, settled.Controller, d.Enrolment, order, controller)
	}

	// Each trial uses the agreed session and a fresh create ID.
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	planned := placementv1.Statement{
		Version: 1, Cell: j.CellID, Worker: j.WorkerID, Team: team.String(), Controller: controller,
		Epoch: order.Epoch, Under: placementv1.UnderOrder, Seq: order.Seq,
		Session: "run-trial602a", Kind: kindSession, Class: kvmStatedClass, Generation: 1,
		Shape:    placementv1.Shape{CPUMillis: kvmStatedCPU * 1000, MemoryBytes: kvmStatedMemory},
		EndBy:    signed.At(now.Add(time.Hour)),
		CreateID: hex.EncodeToString(random[:]),
		IssuedAt: signed.At(now.Add(-10 * time.Second)), CreateBy: signed.At(now.Add(50 * time.Second)),
	}
	selected, err := d.Select(ctx, settled.Enrolment, settled.Applied, order.Ref, planned)
	if err != nil {
		return fmt.Errorf("the selection: %w", err)
	}
	if !sameStatement(selected, planned) {
		return fmt.Errorf("the selection returned %+v for the planned %+v", selected, planned)
	}
	// Only now is the worker's gate opened, and asked before the create.
	if err = w.Select(ctx, settled); err != nil {
		return fmt.Errorf("opening the worker for the selected create: %w", err)
	}
	if err = w.MayCreate(); err != nil {
		return fmt.Errorf("the create is not allowed: %w", err)
	}

	create := kvmStatedCreate{
		Peer: p, Wire: wire, Calls: p.linked(), Controller: controllerKey, Order: order, Statement: planned,
	}
	var capture *trial599
	if hooks != nil {
		if host == nil {
			return errors.New("the capture trial's worker serves no capture")
		}
		capture = &trial599{hooks: *hooks, host: host, peer: p, calls: create.Calls, order: order, planned: planned}
		create.Created = capture.onCreated
	}
	over := gate()
	if release != nil && over == nil {
		return errors.New("the release trial's worker serves no release")
	}
	resident, handed := 0, 0
	kvmStatedGuest(ctx, t, h, made, create, func(thenCtx context.Context, _ *house, seen kvmStatedSeen) error {
		resident++
		if seen.Worker != planned.Worker || seen.Team != team || seen.Run != planned.Session || seen.Controller != controller ||
			seen.Generation != planned.Generation || seen.CreateID != planned.CreateID {
			return fmt.Errorf("the session was seen as %+v, and the selected create is %+v", seen, planned)
		}
		if residentErr := d.WhileResident(thenCtx, seen.Answered, planned, seen.Admission); residentErr != nil || capture == nil {
			return residentErr
		}
		if stopErr := capture.stop(thenCtx, made, seen); stopErr != nil || over == nil {
			return stopErr
		}
		handed++
		return over.handoff(thenCtx, d, p, create.Calls, planned, capture.first, seen.Wake)
	})
	switch {
	case resident != 1:
		return fmt.Errorf("what follows the guest's answer ran %d times", resident)
	case over != nil && handed != 1:
		return fmt.Errorf("the release was handed over %d times", handed)
	case capture != nil && (capture.created != 1 || !capture.stopped):
		return fmt.Errorf("the capture trial's create answered %d times and its stop was asked %t", capture.created, capture.stopped)
	}
	return nil
}

// stopSelected stops the worker of a trial that ended with err and returns
// what the trial ends with. Close returns only once Serve has, and Serve
// asks Released to its end: a probe that began before the handoff read what
// the release kept can fail after it, and Serve does not return that. So
// what over kept is read once more here, with no probe left to add to it.
// over is nil outside the release trial.
func stopSelected(w *selectedWorker, over *release599Host, err error) error {
	closeErr := w.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		err = fmt.Errorf("stopping the worker: %w", closeErr)
	}
	if over != nil {
		if _, fault := over.result(); fault != nil {
			err = errors.Join(err, fmt.Errorf("the release's evidence did not stand until the worker stopped: %w", fault))
		}
	}
	return err
}

// A driver that could not carry the trial is refused before anything is
// read, dialed or made.
func TestSelected602RefusesAnIncompleteDriver(t *testing.T) {
	whole := func() SelectedDriver602 {
		return SelectedDriver602{
			WorkerKey: make(ed25519.PublicKey, ed25519.PublicKeySize),
			Assign: func(context.Context, string, string, string, int64) (string, string, error) {
				return "", "", nil
			},
			ServeOptions: fleetlink.Options{
				Machine:  fleetlink.Machine{DataDir: "/w"},
				Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
			},
			Select: func(_ context.Context, _ inventoryv1.Enrolment, _ inventoryv1.Applied, _ string, planned placementv1.Statement) (placementv1.Statement, error) {
				return planned, nil
			},
			RegisterCurrent: func(func(context.Context) (inventoryv1.Link, error)) error { return nil },
			WhileResident: func(context.Context, time.Time, placementv1.Statement, workercheck.Admission) error {
				return nil
			},
		}
	}
	if err := whole().complete("/w"); err != nil {
		t.Fatalf("a whole driver: %v", err)
	}
	for name, cut := range map[string]func(*SelectedDriver602){
		"no worker key":      func(d *SelectedDriver602) { d.WorkerKey = nil },
		"no Assign":          func(d *SelectedDriver602) { d.Assign = nil },
		"no Select":          func(d *SelectedDriver602) { d.Select = nil },
		"no RegisterCurrent": func(d *SelectedDriver602) { d.RegisterCurrent = nil },
		"no WhileResident":   func(d *SelectedDriver602) { d.WhileResident = nil },
		"no Capacity":        func(d *SelectedDriver602) { d.ServeOptions.Capacity = nil },
		"another machine":    func(d *SelectedDriver602) { d.ServeOptions.Machine.DataDir = "/other" },
		"its own VM count":   func(d *SelectedDriver602) { d.ServeOptions.VMs = func(context.Context) (int, error) { return 0, nil } },
		"its own releases":   func(d *SelectedDriver602) { d.ServeOptions.Released = func() error { return nil } },
	} {
		d := whole()
		cut(&d)
		if err := d.complete("/w"); err == nil {
			t.Errorf("a driver with %s was taken", name)
		}
	}
}

// The placement caller supplies no capture hooks. It must reach its own
// driver checks before reading the worker's joined identity.
func TestKVMSelected602NeedsNoCaptureHooks(t *testing.T) {
	err := runSelected602(t, t.Context(), nil, SelectedDriver602{})
	if err == nil || !strings.Contains(err.Error(), "no Ed25519 worker key") {
		t.Fatalf("placement without a worker key: %v", err)
	}
}
