//go:build inventorytrial

package fleetsession

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostprobe"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// selectedRefusal is why a trial did not go on. Its text is the trial's
// own and holds nothing a cause wrote, which may be an address or a key:
// errors.Is and errors.As reach the cause.
type selectedRefusal struct {
	what  string
	cause error
}

func (r *selectedRefusal) Error() string { return "selected trial: " + r.what }
func (r *selectedRefusal) Unwrap() error { return r.cause }

func selectedRefused(what string, cause error) error {
	return &selectedRefusal{what: what, cause: cause}
}

// selectedFresh is what selectedTrialJoin saw of one data directory: it
// made the directory, so nothing was in it before the join. One trial
// takes it, once. Joined is what fleetlink.Join returned for DataDir.
type selectedFresh struct {
	DataDir string
	Joined  *fleetlink.Joined
	made    os.FileInfo

	mu   sync.Mutex
	used bool
}

// selectedTrialJoin makes dir, which must not exist, joins it to the fleet
// service at e with token alone, and checks what the join left there.
func selectedTrialJoin(ctx context.Context, dir string, e fleetlink.Endpoint, token string) (*selectedFresh, error) {
	if token == "" {
		return nil, selectedRefused("a join by token needs the token", nil)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, selectedRefused("the data directory is not a new one", err)
	}
	made, err := os.Lstat(dir)
	if err != nil {
		return nil, selectedRefused("the new data directory does not read", err)
	}
	joined, err := fleetlink.Join(ctx, dir, e, fleetlink.Credential{Token: token}, time.Now())
	if err != nil {
		return nil, selectedRefused("the join by token failed", err)
	}
	f := &selectedFresh{DataDir: dir, Joined: joined, made: made}
	if err = f.joinedOnly(); err != nil {
		return nil, err
	}
	return f, nil
}

// joinedOnly is nil while the directory is the one selectedTrialJoin made
// and holds what a join leaves and no more: host and ssh, regular files
// in each, and no state of the worker's checks.
func (f *selectedFresh) joinedOnly() error {
	now, err := os.Lstat(f.DataDir)
	if err != nil || !os.SameFile(f.made, now) {
		return selectedRefused("the data directory is not the one the join was made in", err)
	}
	top, err := os.ReadDir(f.DataDir)
	if err != nil {
		return selectedRefused("the data directory does not read", err)
	}
	if len(top) != 2 || top[0].Name() != "host" || top[1].Name() != "ssh" {
		return selectedRefused("the data directory holds more or less than the host and ssh directories of a join", nil)
	}
	for _, d := range top {
		if !d.IsDir() {
			return selectedRefused("the host or ssh entry of the data directory is not a directory", nil)
		}
		files, readErr := os.ReadDir(filepath.Join(f.DataDir, d.Name()))
		if readErr != nil {
			return selectedRefused("a directory of the join does not read", readErr)
		}
		for _, file := range files {
			if !file.Type().IsRegular() {
				return selectedRefused("the join's directories hold something that is not a regular file", nil)
			}
			if d.Name() == "host" && file.Name() == "checks.json" {
				return selectedRefused("the data directory already holds state of the worker's checks", nil)
			}
		}
	}
	return nil
}

// take hands the evidence to the one trial that may use it.
func (f *selectedFresh) take() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.used {
		return selectedRefused("a trial already took this data directory", nil)
	}
	f.used = true
	return f.joinedOnly()
}

// selectedCapture and selectedSend are the two halves of
// fleetlink.SendFirstInventory.
type (
	selectedCapture = func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error)
	selectedSend    func(ctx context.Context, dataDir string, capture selectedCapture) (inventoryv1.Applied, error)
)

// selectedConfig is what the harness of a trial holds itself. Every member
// is required.
type selectedConfig struct {
	Enforcer workercheck.Enforcer
	// Serve is the machine as the fleet link's Serve reads it: Machine,
	// whose DataDir is the trial's, VMs, Released and Capacity. The
	// session path sets the rest.
	Serve fleetlink.Options
	// NoVMFiles is the harness's own check, apart from VMs, that the
	// machine has no VM directory, disk, unit or record of any team.
	NoVMFiles func(context.Context) error
	// Order is the one assignment the harness's service issues, as the
	// worker will hold it: Ref is workercheck.Reference of the signed
	// order. Controller is the key of the controller's team certificate,
	// as the certificate writes it.
	Order      workercheck.DialTarget
	Controller string
	// ReadyWithin bounds the wait for that assignment and for the fleet
	// service to take a report that the machine is ready.
	ReadyWithin time.Duration
	// Connect dials the controller of target, which is Order, on s and
	// returns the link Dialed.Open gave it. It runs with no lock held.
	Connect func(ctx context.Context, s *Sessions, target workercheck.DialTarget) (*workercheck.Link, error)
	// RegisterCurrent takes, just before the first inventory is sent, what
	// tells the receiver whether the worker is still as that inventory
	// says, and nil once the trial no longer answers it: after Select, or
	// when the trial ended. It runs with no lock held.
	RegisterCurrent func(current func(context.Context) (inventoryv1.Link, error)) error
}

func (c selectedConfig) check() error {
	m := c.Serve.Machine
	switch {
	case c.Enforcer == nil || c.Connect == nil || c.RegisterCurrent == nil || c.ReadyWithin <= 0:
		return selectedRefused("the trial lacks its enforcer, its link, its live check or its time to be ready", nil)
	case m.KVM == nil || m.Clock == nil || m.Build == nil || m.Dial == nil || c.Serve.VMs == nil || c.Serve.Released == nil || c.Serve.Capacity == nil:
		return selectedRefused("the trial lacks one of the machine's own checks, its VM count, its release check or its capacity", nil)
	case c.NoVMFiles == nil:
		return selectedRefused("nothing checked that this machine holds no VM storage or unit", nil)
	case c.Order.Team == "" || c.Order.Address == "" || c.Order.Ref == "" || c.Order.Epoch < 1 || c.Order.Seq < 1 || c.Order.Withdrawn || c.Controller == "":
		return selectedRefused("the trial was given no assignment and controller to hold the worker to", nil)
	}
	return nil
}

// selectedTuple is what a trial settled: the enrolled worker, the order
// and controller it was held to, and the snapshot the fleet service
// applied for it.
type selectedTuple struct {
	Enrolment  inventoryv1.Enrolment
	Order      workercheck.DialTarget
	Controller string
	Applied    inventoryv1.Applied
}

// String leaves out the controller's key and address.
func (t selectedTuple) String() string {
	return fmt.Sprintf("worker %s in cell %s of operator %s, team %s at epoch %d under order %d (%s), snapshot %d (%s) at cursor %d",
		t.Enrolment.Worker, t.Enrolment.Cell, t.Enrolment.Operator, t.Order.Team, t.Order.Epoch, t.Order.Seq, t.Order.Ref,
		t.Applied.Seq, t.Applied.Digest, t.Applied.Cursor)
}

const (
	selectedGated = iota
	selectedOpen
	selectedVoid
)

// selectedWorker is a new worker a trial holds: joined, served by the
// fleet link's Serve, with one checked link and its first inventory
// settled. Its gate is shut until Select: the acknowledgement of the
// inventory opens nothing. Sessions, Link and DataDir are the ones the
// trial ran on, for whatever goes on with them.
type selectedWorker struct {
	Sessions *Sessions
	Link     *workercheck.Link
	DataDir  string
	Settled  selectedTuple

	// scope does not change once Recheck is registered.
	scope    workercheck.FirstInventoryScope
	register func(current func(context.Context) (inventoryv1.Link, error)) error
	cancel   context.CancelFunc
	// ended closes once Serve returned, with served, and the session path
	// is shut.
	ended  chan struct{}
	served error

	mu         sync.Mutex
	state      int
	captures   int
	registered bool
}

func selectedEnrolment(j *fleetlink.Joined) inventoryv1.Enrolment {
	return inventoryv1.Enrolment{Operator: j.Operator, Cell: j.CellID, Worker: j.WorkerID, Certificate: inventoryv1.CertificateDigest(j.MachineCertificate)}
}

// selectedTrial holds the worker that fresh joined from its join until the
// fleet service applied its first inventory, sent by
// fleetlink.SendFirstInventory, and returns it with its gate shut. On any
// refusal the fleet link's Serve is stopped and the session path closed
// before it returns, and so they are when ctx ends or Serve does.
func selectedTrial(ctx context.Context, fresh *selectedFresh, cfg selectedConfig) (*selectedWorker, error) {
	return selectedTrialVia(ctx, fresh, cfg, fleetlink.SendFirstInventory)
}

// selectedTrialVia is selectedTrial with what sends the inventory, for a
// test of this file that has no fleet service to take one.
func selectedTrialVia(ctx context.Context, fresh *selectedFresh, cfg selectedConfig, send selectedSend) (*selectedWorker, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if fresh == nil {
		return nil, selectedRefused("nothing shows the data directory was new at its join", nil)
	}
	if err := fresh.take(); err != nil {
		return nil, err
	}
	if cfg.Serve.Machine.DataDir != fresh.DataDir {
		return nil, selectedRefused("the machine to serve is not the data directory that joined", nil)
	}
	if err := cfg.NoVMFiles(ctx); err != nil {
		return nil, selectedRefused("the machine was not shown to hold no VM storage or unit", err)
	}
	if vms, err := cfg.Serve.VMs(ctx); err != nil || vms != 0 {
		return nil, selectedRefused("the machine does not count zero VMs", err)
	}
	joined, err := fleetlink.ReadJoined(fresh.DataDir)
	if err != nil {
		return nil, selectedRefused("the join does not read", err)
	}
	if joined.MachineCertificate == "" {
		return nil, selectedRefused("the join left no machine certificate", nil)
	}
	keys := &fleetlink.LiveKeys{}
	s, err := Start(ctx, fresh.DataDir, joined, Parts{Identity: keys.Identity, Placement: keys.Placement, Enforcer: cfg.Enforcer, StatementCreates: true})
	if err != nil {
		return nil, selectedRefused("the session path did not start", err)
	}
	s.keys = keys

	serving, cancel := context.WithCancel(ctx)
	w := &selectedWorker{
		Sessions: s, DataDir: fresh.DataDir, register: cfg.RegisterCurrent, cancel: cancel, ended: make(chan struct{}),
		scope: workercheck.FirstInventoryScope{
			Enrolment: selectedEnrolment(joined), Order: cfg.Order, Controller: cfg.Controller,
			Start: workercheck.FirstStart{
				Store:      workercheck.FileStore{Path: filepath.Join(fresh.DataDir, "host", "checks.json")},
				NewStorage: true, NoVMFiles: true, Gated: true,
			},
		},
	}
	go w.serve(serving, s.Options(cfg.Serve))
	if err = w.settle(ctx, cfg, send); err != nil {
		_ = w.Close()
		// Serve may have ended before the registration was known.
		w.unregister()
		return nil, err
	}
	return w, nil
}

// serve runs the fleet link's Serve, and ends the trial when it returns.
func (w *selectedWorker) serve(ctx context.Context, opts fleetlink.Options) {
	w.served = fleetlink.Serve(ctx, w.DataDir, opts)
	w.mu.Lock()
	w.voidLocked()
	w.mu.Unlock()
	w.Sessions.Close()
	w.unregister()
	close(w.ended)
}

// unregister takes Recheck back from the receiver, if it has it. It is
// called with no lock held.
func (w *selectedWorker) unregister() {
	w.mu.Lock()
	registered := w.registered
	w.registered = false
	w.mu.Unlock()
	if registered {
		_ = w.register(nil)
	}
}

// voidLocked ends the trial: its gate never opens, and Serve is told to
// stop, which closes the session path. w.mu is held.
func (w *selectedWorker) voidLocked() {
	w.state = selectedVoid
	w.cancel()
}

// Close stops Serve, waits until the session path is shut, every link
// with it, and returns what Serve returned.
func (w *selectedWorker) Close() error {
	w.cancel()
	<-w.ended
	return w.served
}

// settle takes the worker from a running Serve to its settled first
// inventory.
func (w *selectedWorker) settle(ctx context.Context, cfg selectedConfig, send selectedSend) error {
	if err := w.assigned(ctx, cfg); err != nil {
		return err
	}
	l, err := cfg.Connect(ctx, w.Sessions, cfg.Order)
	if err != nil {
		return selectedRefused("the controller's link was not made", err)
	}
	s := w.Sessions
	s.linksMu.Lock()
	_, kept := s.links[l]
	s.linksMu.Unlock()
	switch {
	case l == nil || !kept || !s.worker.Current(l):
		return selectedRefused("the link handed over is not one this session path opened and holds live", workercheck.ErrLinkClosed)
	case l.Team != cfg.Order.Team || l.Epoch != cfg.Order.Epoch || l.Controller != cfg.Controller:
		return selectedRefused("the link is not of the team, epoch and controller this trial was given", workercheck.ErrScope)
	}
	w.Link, w.scope.Link = l, l
	if err = cfg.RegisterCurrent(w.Recheck); err != nil {
		return selectedRefused("the live check was not registered", err)
	}
	w.mu.Lock()
	w.registered = true
	w.mu.Unlock()

	applied, err := send(ctx, w.DataDir, w.capture)
	if err != nil {
		return selectedRefused("the first inventory was not settled", err)
	}
	w.mu.Lock()
	captures := w.captures
	w.mu.Unlock()
	switch {
	case captures != 1:
		return selectedRefused("the acknowledgement is not of one capture of this worker", nil)
	case applied.Seq != 1 || applied.Cursor != 0 || applied.Digest == "":
		return selectedRefused("the acknowledgement is not of a first snapshot", nil)
	}
	if _, err = w.Recheck(ctx); err != nil {
		return err
	}
	w.Settled = selectedTuple{Enrolment: w.scope.Enrolment, Order: cfg.Order, Controller: cfg.Controller, Applied: applied}
	return nil
}

// assigned waits until the worker holds the order the trial was given and
// no other, the fleet service took a report that the machine is ready, and
// the machine may start a VM of the order's team.
func (w *selectedWorker) assigned(ctx context.Context, cfg selectedConfig) error {
	end := time.NewTimer(cfg.ReadyWithin)
	defer end.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if targets := w.Sessions.Targets(); len(targets) != 0 {
			if len(targets) != 1 || targets[0] != cfg.Order {
				return selectedRefused("the worker holds an assignment that is not the one this trial was given", workercheck.ErrScope)
			}
			status, err := fleetlink.ReadStatus(w.DataDir)
			if err == nil && status.State == fleet.StateReady && status.Accepted && w.Sessions.MayStart(cfg.Order.Team) == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return selectedRefused("the trial was cancelled before the worker was assigned and ready", ctx.Err())
		case <-w.ended:
			return selectedRefused("the fleet link stopped before the worker was assigned and ready", w.served)
		case <-end.C:
			return selectedRefused("the worker was not assigned and ready in time", context.DeadlineExceeded)
		case <-tick.C:
		}
	}
}

// capture is what SendFirstInventory captures with. The scope is the one
// the trial kept: e only has to be its enrolment.
func (w *selectedWorker) capture(ctx context.Context, e inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
	if e != w.scope.Enrolment {
		w.mu.Lock()
		w.voidLocked()
		w.mu.Unlock()
		return inventoryv1.Snapshot{}, time.Time{}, 0, selectedRefused("the capture was asked under an enrolment that is not the one this trial kept", workercheck.ErrScope)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	snapshot, at, cursor, err := w.firstLocked(ctx)
	if err == nil {
		w.captures++
	}
	return snapshot, at, cursor, err
}

// Recheck is the one link of the worker's first inventory, taken again
// now. It answers only while the gate is shut and the trial goes on: once
// a selection opened the gate the worker is no longer held to having
// nothing.
func (w *selectedWorker) Recheck(ctx context.Context) (inventoryv1.Link, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	snapshot, _, _, err := w.firstLocked(ctx)
	if err != nil {
		return inventoryv1.Link{}, err
	}
	return snapshot.Links[0], nil
}

// firstLocked takes the worker's first inventory under the scope the trial
// kept, while the gate is shut and the enrolment on disk is still that
// scope's. A worker that no longer gives one ends the trial. w.mu is held:
// it reads a file and asks the worker's checks, and calls nothing else.
func (w *selectedWorker) firstLocked(ctx context.Context) (inventoryv1.Snapshot, time.Time, uint64, error) {
	none := func(what string, cause error) (inventoryv1.Snapshot, time.Time, uint64, error) {
		if ctx.Err() == nil {
			w.voidLocked()
		}
		return inventoryv1.Snapshot{}, time.Time{}, 0, selectedRefused(what, cause)
	}
	if w.state != selectedGated {
		return inventoryv1.Snapshot{}, time.Time{}, 0, selectedRefused("the trial is not held before its selection", nil)
	}
	joined, err := fleetlink.ReadJoined(w.DataDir)
	if err != nil {
		return none("the enrolment does not read again", err)
	}
	if selectedEnrolment(joined) != w.scope.Enrolment {
		return none("the enrolment changed since the trial began", workercheck.ErrScope)
	}
	snapshot, at, cursor, err := w.Sessions.worker.FirstInventory(ctx, w.scope.Enrolment, w.scope)
	if err != nil {
		return none("the worker is not as a first inventory needs it", err)
	}
	return snapshot, at, cursor, nil
}

// Select opens the gate for the selection the harness holds, and only for
// one of exactly what the trial settled, while the worker still gives its
// first inventory. Any other selection ends the trial.
func (w *selectedWorker) Select(ctx context.Context, chosen selectedTuple) error {
	if err := w.choose(ctx, chosen); err != nil {
		return err
	}
	w.unregister()
	return nil
}

func (w *selectedWorker) choose(ctx context.Context, chosen selectedTuple) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state != selectedGated {
		return selectedRefused("the trial is not waiting for its selection", nil)
	}
	if chosen != w.Settled {
		w.voidLocked()
		return selectedRefused("the selection is not of the worker, order, controller and snapshot this trial settled", workercheck.ErrScope)
	}
	if _, _, _, err := w.firstLocked(ctx); err != nil {
		return err
	}
	w.state = selectedOpen
	return nil
}

// MayCreate is what the one controller of the trial asks before it
// stages, prepares or sends each create or lease: nil once Select opened
// the gate, while Serve runs, the link is live and the machine may start a
// VM of the team. Asked before the selection, it ends the trial.
func (w *selectedWorker) MayCreate() error {
	w.mu.Lock()
	state := w.state
	if state == selectedGated {
		w.voidLocked()
	}
	w.mu.Unlock()
	switch {
	case state == selectedGated:
		return selectedRefused("a create was asked before the selection, which ends the trial", nil)
	case state != selectedOpen:
		return selectedRefused("the trial is over", nil)
	case !w.Sessions.worker.Current(w.Link):
		return selectedRefused("the link the selection was made on is closed", workercheck.ErrLinkClosed)
	}
	if err := w.Sessions.MayStart(w.Settled.Order.Team); err != nil {
		return selectedRefused("the machine may not start a VM of the team now", err)
	}
	return nil
}

// selectedBench is a fleet service a new machine joins by token, with the
// one order and controller a trial there is held to, and what the trial's
// hooks saw.
type selectedBench struct {
	*service
	ctx      context.Context
	endpoint fleetlink.Endpoint
	envelope string
	target   workercheck.DialTarget
	host     ed25519.PrivateKey
	// unassigned keeps the service from assigning the team.
	unassigned bool

	seen     sync.Mutex
	sessions *Sessions
	connects int
	// registered is the check the trial registered, kept after current,
	// the one the receiver holds, was taken back.
	registered, current func(context.Context) (inventoryv1.Link, error)
	snapshots           []inventoryv1.Snapshot
	acked               []inventoryv1.Applied
}

func newSelectedBench(t *testing.T) *selectedBench {
	t.Helper()
	f := &service{bench: newBench(t), root: testKey(9)}
	f.dir = filepath.Join(t.TempDir(), "worker")
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, f.join)
	mux.HandleFunc(fleet.ReportPath, f.report)
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	sum := sha256.Sum256(f.srv.Certificate().RawSubjectPublicKeyInfo)
	b := &selectedBench{service: f, ctx: t.Context(), endpoint: fleetlink.Endpoint{URL: f.srv.URL, Pin: "sha256:" + encodeKey(sum[:])}, host: testKey(11)}
	b.envelope = f.serveOrder(teamA, workercheck.ActionAssign, 3, 1)
	b.target = workercheck.DialTarget{Team: teamA, Address: "controller.test:2222", Epoch: 3, Seq: 1, Ref: workercheck.Reference(b.envelope)}
	return b
}

func (b *selectedBench) controller() string {
	return encodeKey(b.host.Public().(ed25519.PublicKey))
}

func (b *selectedBench) joinNew() *selectedFresh {
	b.t.Helper()
	fresh, err := selectedTrialJoin(b.ctx, b.dir, b.endpoint, "token-for-tests")
	if err != nil {
		b.t.Fatalf("the join: %v", err)
	}
	return fresh
}

func (b *selectedBench) config() selectedConfig {
	return selectedConfig{
		Enforcer: b.machine,
		Serve: fleetlink.Options{
			Machine: fleetlink.Machine{
				DataDir: b.dir, Host: hostprobe.Host{Root: b.t.TempDir()},
				KVM:   func() error { return nil },
				Clock: func() error { return nil },
				Build: func() (string, error) { return testBuild, nil },
				Dial:  func(context.Context, string) (time.Duration, error) { return time.Millisecond, nil },
			},
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 },
		},
		NoVMFiles: func(context.Context) error { return nil },
		Order:     b.target, Controller: b.controller(), ReadyWithin: 10 * time.Second,
		Connect: b.connect,
		RegisterCurrent: func(current func(context.Context) (inventoryv1.Link, error)) error {
			b.seen.Lock()
			defer b.seen.Unlock()
			if b.current = current; current != nil {
				b.registered = current
			}
			return nil
		},
	}
}

// checks is the check the trial registered, and whether the receiver
// still holds it.
func (b *selectedBench) checks() (registered func(context.Context) (inventoryv1.Link, error), held bool) {
	b.seen.Lock()
	defer b.seen.Unlock()
	return b.registered, b.current != nil
}

// connect opens the link of a connection dialed to target, on which the
// controller that holds b.host proved its key.
func (b *selectedBench) connect(_ context.Context, s *Sessions, target workercheck.DialTarget) (*workercheck.Link, error) {
	b.seen.Lock()
	b.sessions = s
	b.connects++
	b.seen.Unlock()
	return open(s.Dial(target), b.host.Public().(ed25519.PublicKey), b.certificate(b.identity, teamA, 3, b.host), b.now, func() {})
}

// acknowledge stands in for fleetlink.SendFirstInventory and a fleet
// service that applies what it sends: it captures once under the enrolment
// on disk and answers with the tuple of a first snapshot.
func (b *selectedBench) acknowledge(ctx context.Context, dataDir string, capture selectedCapture) (inventoryv1.Applied, error) {
	joined, err := fleetlink.ReadJoined(dataDir)
	if err != nil {
		return inventoryv1.Applied{}, err
	}
	snapshot, at, cursor, err := capture(ctx, selectedEnrolment(joined))
	if err != nil {
		return inventoryv1.Applied{}, err
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%v %s", snapshot, at.Format(time.RFC3339)))
	applied := inventoryv1.Applied{Seq: 1, Digest: hex.EncodeToString(sum[:]), Cursor: cursor}
	b.seen.Lock()
	defer b.seen.Unlock()
	b.snapshots, b.acked = append(b.snapshots, snapshot), append(b.acked, applied)
	return applied, nil
}

// run has the service assign and limit team A at the worker's first
// report, and runs a trial of fresh.
func (b *selectedBench) run(fresh *selectedFresh, cfg selectedConfig, send selectedSend) (*selectedWorker, error) {
	if !b.unassigned {
		b.queue(documents(string(signed.ServeOrder), b.envelope, string(signed.Limits), b.limits(teamA, 1)))
	}
	w, err := selectedTrialVia(b.ctx, fresh, cfg, send)
	if w != nil {
		b.t.Cleanup(func() { _ = w.Close() })
	}
	return w, err
}

// settled is a trial that went through.
func (b *selectedBench) settled() *selectedWorker {
	b.t.Helper()
	w, err := b.run(b.joinNew(), b.config(), b.acknowledge)
	if err != nil {
		b.t.Fatalf("the trial: %v", err)
	}
	return w
}

// over checks that nothing goes on with the session path a trial started,
// if it started one.
func (b *selectedBench) over(when string) {
	b.t.Helper()
	b.seen.Lock()
	s := b.sessions
	b.seen.Unlock()
	if s == nil {
		return
	}
	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "shut down") {
		b.t.Errorf("%s: a VM on the trial's session path: %v", when, err)
	}
	if _, err := open(s.Dial(b.target), b.host.Public().(ed25519.PublicKey), b.certificate(b.identity, teamA, 3, b.host), b.now, func() {}); err == nil {
		b.t.Errorf("%s: a link opened on the trial's session path", when)
	}
}

func (b *selectedBench) reported() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.reports)
}

// A machine that joins by token alone in a directory the trial made, is
// served by the real fleet link, takes one assignment and one checked
// link, and has its first inventory applied, is handed back with what it
// settled and its gate shut. The selection of exactly that opens the gate
// on the same session path and link.
func TestSelectedTrialHoldsANewWorkerToItsFirstSettledSnapshot(t *testing.T) {
	b := newSelectedBench(t)
	fresh := b.joinNew()
	w, err := b.run(fresh, b.config(), b.acknowledge)
	if err != nil {
		t.Fatalf("the trial: %v", err)
	}
	joined, err := fleetlink.ReadJoined(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.connects != 1 || len(b.acked) != 1 || len(b.snapshots) != 1 {
		t.Fatalf("the trial made %d links and settled %d snapshots", b.connects, len(b.acked))
	}
	want := selectedTuple{
		Enrolment: inventoryv1.Enrolment{Operator: testOperator, Cell: testCell, Worker: testWorker, Certificate: inventoryv1.CertificateDigest(joined.MachineCertificate)},
		Order:     b.target, Controller: b.controller(), Applied: b.acked[0],
	}
	if w.Settled != want {
		t.Errorf("the trial settled %v, not %v", w.Settled, want)
	}
	if text := w.Settled.String(); strings.Contains(text, b.controller()) || strings.Contains(text, b.target.Address) {
		t.Errorf("what the trial settled prints a key or an address: %s", text)
	}
	link := inventoryv1.Link{Team: teamA, Controller: b.controller(), Epoch: 3, State: inventoryv1.LinkUp}
	if got := b.snapshots[0]; len(got.Links) != 1 || got.Links[0] != link || len(got.Holdings)+len(got.Leases)+len(got.Events) != 0 {
		t.Errorf("the first inventory was %+v", got)
	}
	if w.Sessions != b.sessions || w.DataDir != b.dir {
		t.Error("the trial handed back another session path or data directory than it ran on")
	}
	acts := func(when string) {
		t.Helper()
		if team, teamErr := w.Sessions.Team(WithLink(t.Context(), w.Link)); teamErr != nil || team != teamA {
			t.Errorf("%s: a call on the trial's link acts for %q, %v", when, team, teamErr)
		}
		if startErr := w.Sessions.MayStart(teamA); startErr != nil {
			t.Errorf("%s: a VM for the assigned team: %v", when, startErr)
		}
	}
	acts("once the inventory is settled")
	current, held := b.checks()
	if again, recheckErr := current(t.Context()); !held || recheckErr != nil || again != link {
		t.Errorf("the registered check before the selection: held %v, %+v, %v", held, again, recheckErr)
	}
	if _, err = selectedTrialVia(t.Context(), fresh, b.config(), b.acknowledge); err == nil {
		t.Error("a second trial took the same data directory")
	}

	if err = w.Select(t.Context(), want); err != nil {
		t.Fatalf("the selection of what the trial settled: %v", err)
	}
	if err = w.MayCreate(); err != nil {
		t.Errorf("a create after the selection: %v", err)
	}
	if _, err = current(t.Context()); err == nil {
		t.Error("the registered check still answers after the selection")
	}
	if _, held = b.checks(); held {
		t.Error("the receiver still holds the check after the selection")
	}
	if err = w.Select(t.Context(), want); err == nil {
		t.Error("the gate took a second selection")
	}
	acts("after the selection")

	if err = w.Close(); err != nil {
		t.Errorf("Serve: %v", err)
	}
	if err = w.MayCreate(); err == nil {
		t.Error("a create after the trial was closed")
	}
	b.over("after the trial was closed")
}

// A trial starts nothing on a machine that is not shown to be new: no
// session path, no Serve, no link and no inventory.
func TestSelectedTrialRefusesAMachineNotShownToBeNew(t *testing.T) {
	plant := func(name string, dir bool) func(*selectedBench, **selectedFresh, *selectedConfig) {
		return func(b *selectedBench, _ **selectedFresh, _ *selectedConfig) {
			path := filepath.Join(b.dir, name)
			err := os.Mkdir(path, 0o700)
			if !dir {
				err = os.WriteFile(path, []byte("{}\n"), 0o600)
			}
			if err != nil {
				b.t.Fatal(err)
			}
		}
	}
	for name, spoil := range map[string]func(*selectedBench, **selectedFresh, *selectedConfig){
		"nothing shows the directory was new":  func(_ *selectedBench, fresh **selectedFresh, _ *selectedConfig) { *fresh = nil },
		"state of the checks is there already": plant(filepath.Join("host", "checks.json"), false),
		"a directory among the join's files":   plant(filepath.Join("ssh", "kept"), true),
		"an entry beside the join's":           plant("vms", true),
		"nothing checked for VM storage":       func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) { cfg.NoVMFiles = nil },
		"the check found VM storage": func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) {
			cfg.NoVMFiles = func(context.Context) error { return errors.New("a disk is there") }
		},
		"the machine counts a VM": func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) {
			cfg.Serve.VMs = func(context.Context) (int, error) { return 1, nil }
		},
		"nothing says what was released": func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) { cfg.Serve.Released = nil },
		"another data directory is served": func(b *selectedBench, _ **selectedFresh, cfg *selectedConfig) {
			cfg.Serve.Machine.DataDir = b.t.TempDir()
		},
		"no controller is given":                 func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) { cfg.Controller = "" },
		"the order given is a withdrawal":        func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) { cfg.Order.Withdrawn = true },
		"nothing registers the receiver's check": func(_ *selectedBench, _ **selectedFresh, cfg *selectedConfig) { cfg.RegisterCurrent = nil },
	} {
		t.Run(name, func(t *testing.T) {
			b := newSelectedBench(t)
			fresh, cfg := b.joinNew(), b.config()
			spoil(b, &fresh, &cfg)
			w, err := b.run(fresh, cfg, b.acknowledge)
			var refusal *selectedRefusal
			if w != nil || !errors.As(err, &refusal) {
				t.Fatalf("the trial = %v, %v", w, err)
			}
			if b.connects != 0 || len(b.acked) != 0 || b.reported() != 0 {
				t.Errorf("a refused trial made %d links, settled %d snapshots and sent %d reports", b.connects, len(b.acked), b.reported())
			}
		})
	}

	b := newSelectedBench(t)
	if w, err := selectedTrial(t.Context(), nil, b.config()); w != nil || err == nil {
		t.Errorf("a trial of no joined directory, sent for real = %v, %v", w, err)
	}
	if err := os.Mkdir(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if fresh, err := selectedTrialJoin(t.Context(), b.dir, b.endpoint, "token-for-tests"); fresh != nil || err == nil {
		t.Errorf("a join in a directory that was there = %v, %v", fresh, err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.worker != nil {
		t.Error("a machine joined from a directory that was there before")
	}
}

// A link that is closed, that the checks did not open, or that is not of
// the order and controller the trial was given settles nothing, and
// neither does an inventory asked under another enrolment or acknowledged
// without a capture. After each the session path is shut.
func TestSelectedTrialRefusesAStaleLinkOrAnotherScope(t *testing.T) {
	type attempt struct {
		spoil func(b *selectedBench, cfg *selectedConfig)
		send  func(b *selectedBench) selectedSend
		want  error
	}
	for name, a := range map[string]attempt{
		"a link closed since it was opened": {want: workercheck.ErrLinkClosed, spoil: func(b *selectedBench, cfg *selectedConfig) {
			cfg.Connect = func(ctx context.Context, s *Sessions, target workercheck.DialTarget) (*workercheck.Link, error) {
				l, err := b.connect(ctx, s, target)
				s.CloseLink(l)
				return l, err
			}
		}},
		"a link the checks did not open": {want: workercheck.ErrLinkClosed, spoil: func(b *selectedBench, cfg *selectedConfig) {
			cfg.Connect = func(ctx context.Context, s *Sessions, target workercheck.DialTarget) (*workercheck.Link, error) {
				l, err := b.connect(ctx, s, target)
				if err != nil {
					return nil, err
				}
				return &workercheck.Link{Team: l.Team, Controller: l.Controller, Epoch: l.Epoch}, nil
			}
		}},
		"a link of another controller":     {want: workercheck.ErrScope, spoil: func(b *selectedBench, _ *selectedConfig) { b.host = testKey(12) }},
		"another order than the one given": {want: workercheck.ErrScope, spoil: func(_ *selectedBench, cfg *selectedConfig) { cfg.Order.Seq = 2 }},
		"no assignment in time": {want: context.DeadlineExceeded, spoil: func(b *selectedBench, cfg *selectedConfig) {
			b.unassigned, cfg.ReadyWithin = true, 200*time.Millisecond
		}},
		"a second link beside the trial's": {want: workercheck.ErrNotFirst, spoil: func(b *selectedBench, cfg *selectedConfig) {
			cfg.Connect = func(ctx context.Context, s *Sessions, target workercheck.DialTarget) (*workercheck.Link, error) {
				if _, err := b.open(s, teamA, testKey(12)); err != nil {
					return nil, err
				}
				return b.connect(ctx, s, target)
			}
		}},
		"a receiver's check that is not registered": {spoil: func(_ *selectedBench, cfg *selectedConfig) {
			cfg.RegisterCurrent = func(func(context.Context) (inventoryv1.Link, error)) error { return errors.New("no receiver") }
		}},
		"a capture asked under another enrolment": {want: workercheck.ErrScope, send: func(b *selectedBench) selectedSend {
			return func(ctx context.Context, dataDir string, capture selectedCapture) (inventoryv1.Applied, error) {
				return b.acknowledge(ctx, dataDir, func(ctx context.Context, e inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
					e.Worker = "worker-2"
					return capture(ctx, e)
				})
			}
		}},
		"an acknowledgement of no capture": {send: func(*selectedBench) selectedSend {
			return func(context.Context, string, selectedCapture) (inventoryv1.Applied, error) {
				return inventoryv1.Applied{Seq: 1, Digest: strings.Repeat("0", 64)}, nil
			}
		}},
		"an acknowledgement of a later snapshot": {send: func(b *selectedBench) selectedSend {
			return func(ctx context.Context, dataDir string, capture selectedCapture) (inventoryv1.Applied, error) {
				applied, err := b.acknowledge(ctx, dataDir, capture)
				applied.Seq = 2
				return applied, err
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSelectedBench(t)
			fresh, cfg, send := b.joinNew(), b.config(), selectedSend(b.acknowledge)
			if a.spoil != nil {
				a.spoil(b, &cfg)
			}
			if a.send != nil {
				send = a.send(b)
			}
			w, err := b.run(fresh, cfg, send)
			var refusal *selectedRefusal
			if w != nil || !errors.As(err, &refusal) || (a.want != nil && !errors.Is(err, a.want)) {
				t.Fatalf("the trial = %v, %v, and not a refusal for %v", w, err, a.want)
			}
			if text := err.Error(); strings.Contains(text, b.srv.URL) || strings.Contains(text, b.controller()) || strings.Contains(text, b.target.Address) {
				t.Errorf("the refusal prints an address or a key: %s", text)
			}
			b.over("after the refusal")
			if _, held := b.checks(); held {
				t.Error("the receiver still holds the check after the refusal")
			}
		})
	}
}

// The acknowledgement of the first inventory opens nothing. The gate opens
// for the selection of exactly what the trial settled, on a worker that
// still gives its first inventory; anything else ends the trial, and so
// does a create that does not wait for the selection.
func TestSelectedTrialOpensItsGateOnlyForTheSettledSelection(t *testing.T) {
	for name, attempt := range map[string]func(t *testing.T, b *selectedBench, w *selectedWorker) error{
		"a create before the selection": func(_ *testing.T, _ *selectedBench, w *selectedWorker) error {
			return w.MayCreate()
		},
		"no selection": func(t *testing.T, _ *selectedBench, w *selectedWorker) error {
			return w.Select(t.Context(), selectedTuple{})
		},
		"the selection of another snapshot": func(t *testing.T, _ *selectedBench, w *selectedWorker) error {
			chosen := w.Settled
			chosen.Applied.Digest = strings.Repeat("0", 64)
			return w.Select(t.Context(), chosen)
		},
		"the selection under another order": func(t *testing.T, _ *selectedBench, w *selectedWorker) error {
			chosen := w.Settled
			chosen.Order.Ref = workercheck.Reference("another order")
			return w.Select(t.Context(), chosen)
		},
		"a selection after the link closed": func(t *testing.T, _ *selectedBench, w *selectedWorker) error {
			w.Sessions.CloseLink(w.Link)
			err := w.Select(t.Context(), w.Settled)
			if !errors.Is(err, workercheck.ErrLinkClosed) {
				t.Errorf("the selection on a closed link: %v", err)
			}
			return err
		},
		"a selection after a second link opened": func(t *testing.T, b *selectedBench, w *selectedWorker) error {
			if _, err := b.open(w.Sessions, teamA, testKey(12)); err != nil {
				t.Fatal(err)
			}
			err := w.Select(t.Context(), w.Settled)
			if !errors.Is(err, workercheck.ErrNotFirst) {
				t.Errorf("the selection beside a second link: %v", err)
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSelectedBench(t)
			w := b.settled()
			if err := attempt(t, b, w); err == nil {
				t.Fatal("the gate opened")
			}
			if err := w.Select(t.Context(), w.Settled); err == nil {
				t.Error("the gate opened after the trial had ended")
			}
			if err := w.MayCreate(); err == nil {
				t.Error("a create after the trial had ended")
			}
			current, _ := b.checks()
			if _, err := current(t.Context()); err == nil {
				t.Error("the registered check answers after the trial had ended")
			}
			if err := w.Close(); err != nil {
				t.Errorf("Serve: %v", err)
			}
			if _, held := b.checks(); held {
				t.Error("the receiver still holds the check after the trial had ended")
			}
			b.over("after the trial had ended")
		})
	}

	// A trial whose context ends is over without a call to Close.
	b := newSelectedBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	b.ctx = ctx
	w := b.settled()
	cancel()
	select {
	case <-w.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve and the session path did not end with the trial's context")
	}
	if err := w.Select(t.Context(), w.Settled); err == nil {
		t.Error("the gate opened after the trial's context ended")
	}
	b.over("after the trial's context ended")
}
