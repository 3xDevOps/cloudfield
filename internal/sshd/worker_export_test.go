//go:build linux

package sshd_test

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// An export rides one guest stream of the connection its link was
// admitted on. The stream's payload is the request alone. On the stream
// the worker writes a header, the controller answers a line that asks for
// the bytes or ends the export, the worker writes exactly the bytes the
// header named, and the controller's last line says whether it kept them.
// The worker then writes one byte, so the controller knows its answer
// arrived. Nothing outside this test speaks it.
const (
	exportMaxAsk    = 512
	exportMaxHeader = 4096
	exportMaxLine   = 1024
	// exportMaxState and exportMaxCheckout bound the image a header may
	// name of each disk, by the size the engine makes that disk at:
	// stateDiskBytes in internal/runtime/vm, and vmCheckoutDiskBytes in
	// internal/gitengine, which a flattened checkout has in full.
	exportMaxState    = 1 << 30
	exportMaxCheckout = 128 << 30
	exportEnded       = 0x06
)

// exportBudgets bounds the waits of one export. Header is how long the
// controller waits for the worker's header, which the worker writes only
// once it has flattened the checkout and read every byte of both images
// for their digests. Idle is how long either end waits for the other
// while header, request and bytes are exchanged. Answer is how long the
// worker waits, once it sent its last byte, for the controller to store
// and check what it received.
type exportBudgets struct{ header, idle, answer time.Duration }

type exportAsk struct {
	Export     int    `json:"export"`
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
	Create     string `json:"create"`
	Epoch      int64  `json:"epoch"`
	Kind       int    `json:"kind"`
	Finish     uint64 `json:"finish,omitempty"`
}

type exportHeader struct {
	Kind           int                     `json:"kind"`
	Inventory      workerrelease.Inventory `json:"inventory"`
	Instance       string                  `json:"instance"`
	Clean          bool                    `json:"clean"`
	StateName      string                  `json:"state_name"`
	StateTarget    string                  `json:"state_target"`
	Size           int64                   `json:"size"`
	CheckoutSize   int64                   `json:"checkout_size"`
	CheckoutDigest artifact.Digest         `json:"checkout_digest"`
}

// exportLine is one answer of the controller: Body asks for the bytes,
// and OK or Error ends the export.
type exportLine struct {
	Body  bool   `json:"body,omitempty"`
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

func exportWriteLine(w io.Writer, line exportLine) error {
	raw, err := json.Marshal(line)
	if err == nil {
		_, err = w.Write(append(raw, '\n'))
	}
	return err
}

func exportReadLine(r *bufio.Reader) (exportLine, error) {
	raw, err := r.ReadBytes('\n')
	if err != nil {
		return exportLine{}, err
	}
	var line exportLine
	return line, json.Unmarshal(raw, &line)
}

// exportIdle is a stream that ends once a read or a write on it waited
// for the peer longer than the bound it was last given: neither end is
// left waiting on a peer that stopped. Time an end spends on its own work,
// between two calls, is not counted.
type exportIdle struct {
	ch    ssh.Channel
	wait  atomic.Int64
	timer *time.Timer
}

func newExportIdle(ch ssh.Channel, wait time.Duration) *exportIdle {
	i := &exportIdle{ch: ch, timer: time.AfterFunc(time.Hour, func() { _ = ch.Close() })}
	i.timer.Stop()
	i.wait.Store(int64(wait))
	return i
}

// bound sets how long the next reads and writes may wait.
func (i *exportIdle) bound(wait time.Duration) { i.wait.Store(int64(wait)) }

func (i *exportIdle) Read(p []byte) (int, error) {
	i.timer.Reset(time.Duration(i.wait.Load()))
	n, err := i.ch.Read(p)
	i.timer.Stop()
	return n, err
}

func (i *exportIdle) Write(p []byte) (int, error) {
	i.timer.Reset(time.Duration(i.wait.Load()))
	n, err := i.ch.Write(p)
	i.timer.Stop()
	return n, err
}

// exportSend is the worker's end of one export, as the take of
// fleetsession.Exports.Export: it returns nil only once the controller
// said it kept the export. Once the last byte is sent the controller has
// answer to say so.
func exportSend(ch *exportIdle, answer time.Duration, e fleetsession.Export) error {
	head, err := json.Marshal(exportHeader{
		Kind: int(e.Kind), Inventory: e.Inventory, Instance: e.Instance, Clean: e.Clean, StateName: e.StateName, StateTarget: e.StateTarget,
		Size: e.Size, CheckoutSize: e.CheckoutSize, CheckoutDigest: e.CheckoutDigest,
	})
	if err != nil {
		return err
	}
	if len(head) > exportMaxHeader {
		return fmt.Errorf("an export header of %d bytes is over %d", len(head), exportMaxHeader)
	}
	if err = binary.Write(ch, binary.BigEndian, uint32(len(head))); err == nil {
		_, err = ch.Write(head)
	}
	if err != nil {
		return fmt.Errorf("send the export's header: %w", err)
	}
	lines := bufio.NewReader(io.LimitReader(ch, 2*exportMaxLine))
	line, err := exportReadLine(lines)
	if err == nil && line.Body {
		for _, part := range []struct {
			r    io.Reader
			size int64
		}{{e.State, e.Size}, {e.Checkout, e.CheckoutSize}} {
			if part.size == 0 {
				continue
			}
			n, copyErr := io.Copy(ch, io.LimitReader(part.r, part.size))
			if copyErr == nil && n != part.size {
				copyErr = fmt.Errorf("the bytes ended after %d of %d", n, part.size)
			}
			if copyErr != nil {
				return fmt.Errorf("send the export's bytes: %w", copyErr)
			}
		}
		ch.bound(answer)
		line, err = exportReadLine(lines)
	}
	switch {
	case err != nil:
		return fmt.Errorf("the controller ended the export before its answer: %w", err)
	case line.OK:
		_, _ = ch.Write([]byte{exportEnded})
		return nil
	case line.Error != "":
		return errors.New("the controller did not keep the export: " + line.Error)
	}
	return errors.New("the controller's answer says nothing")
}

// exportSource is the worker's own reads for an export
// (*fleetsession.Exports).
type exportSource interface {
	Export(ctx context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error
}

// exportTunnel is the host's end: a guest stream whose payload asks for
// an export is answered from source, and any other is refused.
type exportTunnel struct {
	source  exportSource
	budgets exportBudgets
}

func (x exportTunnel) Guest(ctx context.Context, nc ssh.NewChannel) {
	var ask exportAsk
	if len(nc.ExtraData()) > exportMaxAsk || json.Unmarshal(nc.ExtraData(), &ask) != nil || ask.Export != 1 {
		_ = nc.Reject(ssh.Prohibited, "the stream asks for no export")
		return
	}
	raw, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = raw.Close() }()
	// A refusal writes no header: the stream's end is the answer. The
	// worker's own reads before its header are not the stream's idle time:
	// the controller bounds them, and the stream is bounded from the
	// header on.
	_ = x.source.Export(ctx, fleetsession.ExportRequest{
		Run: domain.RunID(ask.Run), Generation: ask.Generation, CreateID: ask.Create, Epoch: ask.Epoch, Kind: fleetsession.ExportKind(ask.Kind), Finish: ask.Finish,
	}, func(e fleetsession.Export) error {
		ch := newExportIdle(raw, x.budgets.idle)
		defer ch.timer.Stop()
		return exportSend(ch, x.budgets.answer, e)
	})
}

func (exportTunnel) Linked(context.Context, func([]byte) (ssh.Channel, error)) {}

// errExportUnconfirmed is an export whose bytes the controller kept, and
// whose worker was not seen to take the answer. Every other error of an
// export kept nothing.
var errExportUnconfirmed = errors.New("the export is kept, and the worker was not seen to take the answer")

// exportBody is the bytes of one export on its stream, asked for at the
// first read: left is what is still to come of the state disk and of the
// checkout.
type exportBody struct {
	ch    io.ReadWriter
	asked bool
	left  [2]int64
	err   error
}

type exportPart struct {
	b    *exportBody
	part int
}

func (p exportPart) Read(buf []byte) (int, error) {
	b := p.b
	if b.err != nil {
		return 0, b.err
	}
	if !b.asked {
		b.asked = true
		if b.err = exportWriteLine(b.ch, exportLine{Body: true}); b.err != nil {
			return 0, b.err
		}
	}
	if p.part == 1 && b.left[0] != 0 {
		b.err = errors.New("the checkout was read before the state disk's end")
		return 0, b.err
	}
	if b.left[p.part] == 0 {
		return 0, io.EOF
	}
	if int64(len(buf)) > b.left[p.part] {
		buf = buf[:b.left[p.part]]
	}
	n, err := b.ch.Read(buf)
	b.left[p.part] -= int64(n)
	if err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		b.err = err
	}
	if n > 0 {
		return n, nil
	}
	return 0, err
}

// exportWorker is a worker as workerpoint reaches it: every export asks
// the admission gate for the link the worker's residents are reached on,
// and rides one stream of the connection that link was admitted on.
type exportWorker struct {
	links   *workeradmission.Links[carrier]
	scope   workeradmission.Scope
	worker  string
	budgets exportBudgets
	// beforeAnswer, when set, runs once the export is kept and before
	// the worker is told.
	beforeAnswer func(on *sshd.Greeted)
}

func (w exportWorker) Export(ctx context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error {
	link, _, err := w.links.ForResident(w.scope, w.worker)
	if err != nil {
		return err
	}
	on := link.Conn.on
	ask, err := json.Marshal(exportAsk{Export: 1, Run: string(req.Run), Generation: req.Generation, Create: req.CreateID, Epoch: req.Epoch, Kind: int(req.Kind), Finish: req.Finish})
	if err != nil {
		return err
	}
	if len(ask) > exportMaxAsk {
		return fmt.Errorf("an export request of %d bytes is over %d", len(ask), exportMaxAsk)
	}
	raw, err := on.OpenGuest(ask)
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	ch := newExportIdle(raw, w.budgets.header)
	defer ch.timer.Stop()

	var size uint32
	if err = binary.Read(ch, binary.BigEndian, &size); err != nil {
		return fmt.Errorf("the worker answered no export: %w", err)
	}
	ch.bound(w.budgets.idle)
	if size == 0 || size > exportMaxHeader {
		return fmt.Errorf("an export header of %d bytes is not one", size)
	}
	head := make([]byte, size)
	if _, err = io.ReadFull(ch, head); err != nil {
		return fmt.Errorf("read the export's header: %w", err)
	}
	var h exportHeader
	if err = json.Unmarshal(head, &h); err != nil {
		return fmt.Errorf("read the export's header: %w", err)
	}
	// Every bound is checked before a byte of an image is asked for.
	parked := req.Kind == fleetsession.ExportParked
	switch {
	case h.Kind != int(req.Kind):
		err = errors.New("the header is of another kind of export")
	case h.Size <= 0 || h.Size > exportMaxState:
		err = fmt.Errorf("a state disk of %d bytes is out of bounds", h.Size)
	case parked && (h.CheckoutSize <= 0 || h.CheckoutSize > exportMaxCheckout), !parked && h.CheckoutSize != 0:
		err = fmt.Errorf("a checkout of %d bytes is out of bounds", h.CheckoutSize)
	}
	if err != nil {
		_ = exportWriteLine(ch, exportLine{Error: "the header is refused"})
		return err
	}
	body := &exportBody{ch: ch, left: [2]int64{h.Size, h.CheckoutSize}}
	e := fleetsession.Export{
		Kind: fleetsession.ExportKind(h.Kind), Inventory: h.Inventory, Instance: h.Instance, Clean: h.Clean,
		StateName: h.StateName, StateTarget: h.StateTarget, Size: h.Size, State: exportPart{body, 0},
	}
	if parked {
		e.Checkout, e.CheckoutSize, e.CheckoutDigest = exportPart{body, 1}, h.CheckoutSize, h.CheckoutDigest
	}
	if err = take(e); err == nil && body.asked && body.left != [2]int64{} {
		err = errors.New("the export's bytes were not read to their end")
	}
	if err != nil {
		_ = exportWriteLine(ch, exportLine{Error: "the export was not kept"})
		return err
	}
	if w.beforeAnswer != nil {
		w.beforeAnswer(on)
	}
	ended := make([]byte, 1)
	if err = exportWriteLine(ch, exportLine{OK: true}); err == nil {
		_, err = io.ReadFull(ch, ended)
	}
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", errExportUnconfirmed, err)
	case ended[0] != exportEnded:
		return fmt.Errorf("%w: it answered %#x", errExportUnconfirmed, ended[0])
	}
	return nil
}

// exportDisk is a worker's reads of one sandbox, as fleetsession.Exports
// makes them: it keeps its hold of the sandbox until take has returned.
type exportDisk struct {
	mu      sync.Mutex
	worker  string
	run     domain.RunID
	data    []byte
	wake    uint64
	stopped bool
	clean   bool
	// checkout is the flattened checkout a parked export sends.
	checkout string
	// finishes is the wake each export named as the one its checkout's
	// work was done at, and zero for one that named none.
	finishes []uint64
	// held says an export holds the sandbox now; exports counts them,
	// sent the state bytes the stream read, and ended each take's error.
	held    bool
	exports int
	sent    int64
	ended   []error
	// change alters an answer before take is given it; block, when set,
	// is waited for before an export answers; reading runs at each read
	// of the state disk, with the bytes read before it.
	change  func(*fleetsession.Export)
	block   chan struct{}
	reading func(before int64)
}

type exportCounted struct {
	d *exportDisk
	r io.Reader
}

func (c exportCounted) Read(p []byte) (int, error) {
	c.d.mu.Lock()
	before, reading := c.d.sent, c.d.reading
	c.d.mu.Unlock()
	if reading != nil {
		reading(before)
	}
	n, err := c.r.Read(p)
	c.d.mu.Lock()
	c.d.sent += int64(n)
	c.d.mu.Unlock()
	return n, err
}

func (d *exportDisk) Export(_ context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error {
	d.mu.Lock()
	stopped := req.Kind == fleetsession.ExportStopped || req.Kind == fleetsession.ExportParked
	if req.Run != d.run || stopped != d.stopped {
		d.mu.Unlock()
		return errors.New("no sandbox in that state")
	}
	d.finishes = append(d.finishes, req.Finish)
	d.held, d.exports = true, d.exports+1
	e := fleetsession.Export{
		Kind: req.Kind, Instance: "instance-1", Clean: d.stopped && d.clean, StateName: "var/lib/state", StateTarget: "/var/lib/state",
		Inventory: workerrelease.Inventory{
			Worker: d.worker, Booted: true, Stopped: d.stopped, Wake: d.wake, Disk: sha256.Sum256(d.data), Checkouts: []domain.RunID{d.run},
		},
		Size: int64(len(d.data)), State: exportCounted{d, strings.NewReader(string(d.data))},
	}
	if req.Kind == fleetsession.ExportParked {
		e.Checkout, e.CheckoutSize, e.CheckoutDigest = strings.NewReader(d.checkout), int64(len(d.checkout)), sha256.Sum256([]byte(d.checkout))
	}
	if d.change != nil {
		d.change(&e)
	}
	block := d.block
	d.mu.Unlock()
	if block != nil {
		<-block
	}
	err := take(e)
	d.mu.Lock()
	d.held, d.ended = false, append(d.ended, err)
	d.mu.Unlock()
	return err
}

func (d *exportDisk) set(change func(d *exportDisk)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(d)
}

// read is the exports the disk answered, the state bytes it sent, and
// whether an export holds the sandbox now.
func (d *exportDisk) read() (exports int, sent int64, held bool, ended []error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.exports, d.sent, d.held, append([]error(nil), d.ended...)
}

// freed waits for the disk to hold no export and to have ended n of them.
func (d *exportDisk) freed(t *testing.T, n int) []error {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, _, held, ended := d.read(); !held && len(ended) >= n {
			return ended
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker kept its hold of the sandbox after the stream ended")
		}
	}
}

// exportRoomy is the budgets of a test that stalls nothing.
var exportRoomy = exportBudgets{header: 30 * time.Second, idle: 30 * time.Second, answer: 30 * time.Second}

// exportBed is a server and a host joined to it, linked on a pinned
// connection, with the admission gate and a controller's records of one
// session on that host.
type exportBed struct {
	t      *testing.T
	env    *sshd.AdmissionEnv
	host   domain.HostID
	links  *workeradmission.Links[carrier]
	scope  workeradmission.Scope
	disk   *exportDisk
	db     *store.DB
	s      workerpoint.Session
	now    time.Time
	admit  func(on *sshd.Greeted) error
	worker exportWorker
	points func() workerpoint.Points
	// held counts the session's holds that were not released.
	held int
}

func newExportBed(t *testing.T, budgets exportBudgets) *exportBed {
	t.Helper()
	b := &exportBed{t: t, env: sshd.NewAdmissionEnv(t), now: time.Unix(600, 0).UTC()}
	dir := t.TempDir()
	joined, err := hostlink.Join(t.Context(), dir, b.env.Addr(), b.env.JoinCode(t), "", false)
	if err != nil || joined.HelloErr != nil {
		t.Fatalf("join = %v, hello %v", err, joined.HelloErr)
	}
	host, pinned := b.env.TurnOn(t)
	b.host = host

	identity := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	issued := time.Now()
	b.scope = workeradmission.Scope{
		Operator: "op", Cell: "cell-1", Team: "taaaaaaaaaaaa",
		ControllerKey: placementv1.ControllerName(ed25519Key(t, b.env.HostKey())), Epoch: 3,
	}
	row := workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 1, OrderRef: strings.Repeat("ab", 32)}
	reader, err := workeradmission.New(workeradmission.Config{
		Scope: b.scope, Reader: "reader-1", Store: &memory{}, Rand: rand.Reader, RequestTimeout: time.Minute,
		Now: time.Now, Denied: func(string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	b.links, err = workeradmission.NewLinks[carrier](workeradmission.LinksConfig{
		Reader:   reader,
		Identity: func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{identity.Public().(ed25519.PublicKey)} },
		Controller: func(time.Time) (workeradmission.Scope, workeradmission.Validity, error) {
			return b.scope, workeradmission.Validity{NotBefore: issued.Add(-time.Hour), NotAfter: issued.Add(time.Hour)}, nil
		},
		Held: func() bool { return false },
		Now:  time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := reader.Begin("channel-1")
	if err != nil {
		t.Fatal(err)
	}
	view := &workeradmission.View{
		Scope: b.scope, Head: workeradmission.Head{Revision: 1, Issuance: 1, Digest: [32]byte{1}},
		IssuedAt: issued.Add(-time.Minute), ExpiresAt: issued.Add(time.Hour), Complete: true, Workers: []workeradmission.Entry{row},
	}
	if err = reader.Apply(workeradmission.Response{
		Channel: req.Channel, Peer: "reader-1", Nonce: req.Nonce, Scope: b.scope, Kind: workeradmission.Current, Head: view.Head, View: view,
	}); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: b.scope.Operator, CellID: b.scope.Cell, WorkerID: row.Worker,
		PublicKey: placementv1.ControllerName(ed25519Key(t, pinned)), Classes: []string{},
		IssuedAt: signed.At(issued.Add(-time.Hour)), NotAfter: signed.At(issued.Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := signed.Seal(identity, signed.MachineCertificate, payload)
	if err != nil {
		t.Fatal(err)
	}
	presented := workeradmission.Presented{
		PeerKey: ed25519Key(t, pinned), MachineCertificate: certificate,
		OrderAction: row.Action, OrderRef: row.OrderRef, OrderEpoch: row.OrderEpoch, OrderSeq: row.OrderSeq,
	}
	b.admit = func(on *sshd.Greeted) error {
		_, openErr := b.links.Open(presented, carrier{on}, on.Abort)
		if openErr != nil {
			on.Abort()
		}
		return openErr
	}

	// The controller's records: one session whose sandbox is on the host.
	root := t.TempDir()
	if b.db, err = storetest.OpenDurable(filepath.Join(root, "server.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.db.Close() })
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = b.db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", TailnetLogin: "trial@example.invalid", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = b.db.CreateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "trial", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning, Machine: row.Worker, VMGeneration: 3}
	if err = b.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	b.s = workerpoint.Session{
		Session:  workerrecovery.Session{Team: b.scope.Team, Worker: row.Worker, Run: r.ID, Generation: 3},
		CreateID: "create-1", Epoch: int64(b.scope.Epoch),
	}
	b.disk = &exportDisk{worker: row.Worker, run: r.ID, data: []byte("agent database, first"), wake: 2}
	b.worker = exportWorker{links: b.links, scope: b.scope, worker: row.Worker, budgets: budgets}

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Calls: &hostEnd{}, Tunnel: exportTunnel{source: b.disk, budgets: budgets}})
	}()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
	})
	objects, err := artifact.Open(root, b.s.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := workerrecovery.New(b.s.Team, b.db, objects, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.points = func() workerpoint.Points {
		return workerpoint.Points{
			Recovery: recovery, Records: b.db, State: workerpoint.Mapping{Dir: "var/lib/state", Target: "/var/lib/state"},
			Reach: func(context.Context, string) (workerpoint.Worker, error) { return b.worker, nil },
			Hold: func(context.Context, domain.RunID) (func(), error) {
				b.held++
				return func() { b.held-- }, nil
			},
			Now: func() time.Time { return b.now },
		}
	}
	return b
}

// kept fails the test unless the session's points are want, newest first.
func (b *exportBed) kept(want ...artifact.Point) {
	b.t.Helper()
	points, err := b.db.StatePoints(b.t.Context(), b.s.Run)
	if err != nil || len(points) != len(want) {
		b.t.Fatalf("points = %+v, %v, want %+v", points, err, want)
	}
	for i := range want {
		if points[i] != want[i] {
			b.t.Fatalf("points = %+v, want %+v", points, want)
		}
	}
	if b.held != 0 {
		b.t.Fatalf("the session is still held %d times", b.held)
	}
}

// linked admits the host's connection other than not, and returns it.
func (b *exportBed) linked(not *sshd.Greeted) *sshd.Greeted {
	b.t.Helper()
	on := greeted(b.t, b.env, b.host, not)
	if err := b.admit(on); err != nil {
		b.t.Fatal(err)
	}
	return on
}

func TestAnExportStreamStoresAWorkersPointsOnItsController(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportRoomy)
	p := b.points()

	// Greeted and not admitted: nothing is asked of the host.
	greeted(t, b.env, b.host, nil)
	if _, err := p.Live(t.Context(), b.s); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a point before any admission = %v", err)
	}
	if exports, _, _, _ := b.disk.read(); exports != 0 {
		t.Fatalf("the host answered %d exports before any admission", exports)
	}
	b.kept()

	b.linked(nil)
	live, err := p.Live(t.Context(), b.s)
	if err != nil {
		t.Fatal(err)
	}
	if !live.Live || live.Clean || live.Wake != 2 || live.Disk != artifact.Digest(sha256.Sum256(b.disk.data)) || live.Size != int64(len(b.disk.data)) {
		t.Fatalf("the live point = %+v", live)
	}
	if ended := b.disk.freed(t, 1); ended[0] != nil {
		t.Fatalf("the worker's end of a kept export ended with %v", ended[0])
	}
	b.kept(live)

	// The stopped disk is stored once. Asked again, the worker sends its
	// header and no byte of the disk, and is told the export is kept.
	b.disk.set(func(d *exportDisk) { d.stopped, d.clean, d.data = true, true, []byte("agent database, at its stop") })
	b.now = b.now.Add(time.Minute)
	stopped, err := p.Stopped(t.Context(), b.s)
	if err != nil || stopped.Live || !stopped.Clean || stopped.Size != int64(len(b.disk.data)) {
		t.Fatalf("the stopped point = %+v, %v", stopped, err)
	}
	b.disk.freed(t, 2)
	b.kept(stopped, live)
	_, sent, _, _ := b.disk.read()
	b.now = b.now.Add(time.Hour)
	again, err := p.Stopped(t.Context(), b.s)
	if err != nil || again != stopped {
		t.Fatalf("the same stopped disk again = %+v, %v", again, err)
	}
	ended := b.disk.freed(t, 3)
	if exports, after, _, _ := b.disk.read(); exports != 3 || after != sent || ended[2] != nil {
		t.Fatalf("the repeat: %d exports, %d more bytes of the disk sent, the worker's end ended with %v", exports, after-sent, ended[2])
	}
	b.kept(stopped, live)

	// A request that names the wake its checkout's work was done at
	// reaches the host with it, and no other request names one.
	finished := fleetsession.ExportRequest{Run: b.s.Run, Generation: 3, CreateID: "create-1", Epoch: b.s.Epoch, Kind: fleetsession.ExportStopped, Finish: 2}
	if err = b.worker.Export(t.Context(), finished, func(fleetsession.Export) error { return nil }); err != nil {
		t.Fatal(err)
	}
	b.disk.freed(t, 4)
	b.disk.mu.Lock()
	finishes := append([]uint64(nil), b.disk.finishes...)
	b.disk.mu.Unlock()
	if len(finishes) != 4 || finishes[0] != 0 || finishes[1] != 0 || finishes[2] != 0 || finishes[3] != 2 {
		t.Fatalf("the wakes the host's exports were finished at: %v", finishes)
	}

	// The link closed, nothing more is asked of the host.
	admitted, _, err := b.links.ForResident(b.scope, b.s.Worker)
	if err != nil {
		t.Fatal(err)
	}
	b.links.Close(admitted)
	if _, err = p.Stopped(t.Context(), b.s); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a point on a closed link = %v", err)
	}
	if exports, _, _, _ := b.disk.read(); exports != 4 {
		t.Fatalf("the host answered %d exports, want 4", exports)
	}
}

func TestAnExportCutMidStreamKeepsNothingAndFreesTheWorker(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportRoomy)
	p := b.points()
	first := b.linked(nil)
	// A disk of several stream windows, cut once half of it was read.
	data := make([]byte, 6<<20)
	for i := range data {
		data[i] = byte(i % 251)
	}
	b.disk.set(func(d *exportDisk) { d.data = data })
	var once sync.Once
	b.disk.set(func(d *exportDisk) {
		d.reading = func(before int64) {
			if before >= int64(len(data))/2 {
				once.Do(first.Abort)
			}
		}
	})
	point, err := p.Live(t.Context(), b.s)
	if err == nil || errors.Is(err, errExportUnconfirmed) || point != (artifact.Point{}) {
		t.Fatalf("a point whose stream was cut = %+v, %v", point, err)
	}
	if ended := b.disk.freed(t, 1); ended[0] == nil {
		t.Fatal("the worker's end of a cut export ended as if it was kept")
	}
	b.kept()

	// The host links again, and the export goes on its new connection.
	b.disk.set(func(d *exportDisk) { d.reading = nil })
	second := b.linked(first)
	if first.Current() || !second.Current() {
		t.Fatal("the cut connection is still the host's")
	}
	live, err := p.Live(t.Context(), b.s)
	if err != nil || live.Disk != artifact.Digest(sha256.Sum256(data)) {
		t.Fatalf("a point on the new connection = %+v, %v", live, err)
	}
	b.disk.freed(t, 2)
	b.kept(live)

	// A caller that gives up mid-stream ends both ends the same way.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.now = b.now.Add(time.Hour)
	var twice sync.Once
	b.disk.set(func(d *exportDisk) {
		d.sent = 0
		// An unchanged disk would not be sent at all.
		d.data = append([]byte("changed"), data[len("changed"):]...)
		d.reading = func(before int64) {
			if before >= int64(len(data))/2 {
				twice.Do(cancel)
			}
		}
	})
	if point, err = p.Live(ctx, b.s); err == nil || point != (artifact.Point{}) {
		t.Fatalf("a point whose caller gave up = %+v, %v", point, err)
	}
	if ended := b.disk.freed(t, 3); ended[2] == nil {
		t.Fatal("the worker's end of an abandoned export ended as if it was kept")
	}
	b.kept(live)
	if !second.Current() {
		t.Fatal("a caller that gave up ended the host's connection")
	}
}

func TestAStalledExportEndsOnBothEnds(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportBudgets{header: 2 * time.Second, idle: 2 * time.Second, answer: 2 * time.Second})
	p := b.points()
	on := b.linked(nil)

	// A worker that answers nothing is not waited for past the bound.
	block := make(chan struct{})
	b.disk.set(func(d *exportDisk) { d.block = block })
	began := time.Now()
	if _, err := p.Live(t.Context(), b.s); err == nil || errors.Is(err, errExportUnconfirmed) {
		t.Fatalf("a point of a worker that answers nothing = %v", err)
	}
	if waited := time.Since(began); waited > 20*time.Second {
		t.Fatalf("the controller waited %v for a worker that answers nothing", waited)
	}
	close(block)
	b.disk.set(func(d *exportDisk) { d.block = nil })
	if ended := b.disk.freed(t, 1); ended[0] == nil {
		t.Fatal("the worker's end of a stream its controller closed ended as if it was kept")
	}
	b.kept()

	// A controller that takes the header and then nothing does not keep
	// the worker's hold of the sandbox past the bound.
	stall, answered := make(chan struct{}), make(chan error, 1)
	go func() {
		answered <- b.worker.Export(t.Context(), fleetsession.ExportRequest{Run: b.s.Run, Generation: 3, CreateID: "create-1", Epoch: b.s.Epoch, Kind: fleetsession.ExportLive},
			func(fleetsession.Export) error {
				<-stall
				return nil
			})
	}()
	if ended := b.disk.freed(t, 2); ended[1] == nil {
		t.Fatal("the worker's end of a stalled export ended as if it was kept")
	}
	close(stall)
	if err := <-answered; err == nil {
		t.Fatal("an export whose worker gave up was answered as kept")
	}
	if !on.Current() {
		t.Fatal("a stalled stream ended the host's connection")
	}

	// The connection carries the next export.
	live, err := p.Live(t.Context(), b.s)
	if err != nil {
		t.Fatal(err)
	}
	b.disk.freed(t, 3)
	b.kept(live)
}

func TestAnAnswerLostAfterAStoredPointIsToldFromAFailedTransfer(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportRoomy)
	first := b.linked(nil)
	b.disk.set(func(d *exportDisk) { d.stopped, d.clean = true, true })
	// The connection ends once the point is stored, before the worker is
	// told.
	b.worker.beforeAnswer = func(on *sshd.Greeted) { on.Abort() }
	point, err := b.points().Stopped(t.Context(), b.s)
	if !errors.Is(err, errExportUnconfirmed) || point != (artifact.Point{}) {
		t.Fatalf("a point whose answer was lost = %+v, %v", point, err)
	}
	if ended := b.disk.freed(t, 1); ended[0] == nil {
		t.Fatal("the worker's end ended as if it had the answer")
	}
	points, err := b.db.StatePoints(t.Context(), b.s.Run)
	if err != nil || len(points) != 1 || points[0].Live || !points[0].Clean || points[0].Disk != artifact.Digest(sha256.Sum256(b.disk.data)) {
		t.Fatalf("the point stored before the answer was lost: %+v, %v", points, err)
	}

	// Asked again on the next connection, the stored point is answered
	// and no byte of the disk is sent a second time.
	b.worker.beforeAnswer = nil
	b.linked(first)
	_, sent, _, _ := b.disk.read()
	b.now = b.now.Add(time.Hour)
	again, err := b.points().Stopped(t.Context(), b.s)
	if err != nil || again != points[0] {
		t.Fatalf("the stopped disk after a lost answer = %+v, %v", again, err)
	}
	ended := b.disk.freed(t, 2)
	if _, after, _, _ := b.disk.read(); after != sent || ended[1] != nil {
		t.Fatalf("the repeat sent %d more bytes and the worker's end ended with %v", after-sent, ended[1])
	}
	b.kept(points[0])
}

func TestAnExportHeaderIsBoundedBeforeAnyByteIsAskedFor(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportRoomy)
	p := b.points()
	b.linked(nil)
	n := 0
	for name, change := range map[string]func(e *fleetsession.Export){
		"a state disk over the bound":      func(e *fleetsession.Export) { e.Size = exportMaxState + 1 },
		"a state disk of no bytes":         func(e *fleetsession.Export) { e.Size = 0 },
		"a state disk of a negative size":  func(e *fleetsession.Export) { e.Size = -1 },
		"a checkout nobody asked for":      func(e *fleetsession.Export) { e.CheckoutSize = 1 },
		"another kind of export":           func(e *fleetsession.Export) { e.Kind = fleetsession.ExportFrozen },
		"a header over its bound":          func(e *fleetsession.Export) { e.StateName = strings.Repeat("n", exportMaxHeader) },
		"another worker's inventory":       func(e *fleetsession.Export) { e.Inventory.Worker = "w2" },
		"another name for the state":       func(e *fleetsession.Export) { e.StateName = "var/lib/other" },
		"a digest the bytes do not have":   func(e *fleetsession.Export) { e.Inventory.Disk[0]++ },
		"fewer bytes than the header says": func(e *fleetsession.Export) { e.Size++ },
	} {
		b.disk.set(func(d *exportDisk) { d.change, d.sent = change, 0 })
		point, err := p.Live(t.Context(), b.s)
		if err == nil || errors.Is(err, errExportUnconfirmed) || point != (artifact.Point{}) {
			t.Errorf("%s: a point was answered: %+v, %v", name, point, err)
		}
		n++
		ended := b.disk.freed(t, n)
		_, sent, _, _ := b.disk.read()
		transferred := name == "a digest the bytes do not have" || name == "fewer bytes than the header says"
		if ended[n-1] == nil || !transferred && sent != 0 {
			t.Errorf("%s: the worker's end ended with %v after sending %d bytes of the disk", name, ended[n-1], sent)
		}
		b.kept()
	}
}

// The bound of each image is the size the engine makes its disk at: a
// header is taken at exactly that length and refused a byte above it,
// before any byte of an image is asked for.
func TestAnExportHeaderIsBoundedByTheSizeOfEachDisk(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportRoomy)
	b.linked(nil)
	b.disk.set(func(d *exportDisk) { d.stopped, d.clean, d.checkout = true, true, "the session's checkout, flattened" })
	n := 0
	ask := func(kind fleetsession.ExportKind, state, checkout int64) (*fleetsession.Export, error) {
		t.Helper()
		b.disk.set(func(d *exportDisk) {
			d.sent = 0
			d.change = func(e *fleetsession.Export) { e.Size, e.CheckoutSize = state, checkout }
		})
		var seen *fleetsession.Export
		err := b.worker.Export(t.Context(), fleetsession.ExportRequest{Run: b.s.Run, Generation: 3, CreateID: "create-1", Epoch: b.s.Epoch, Kind: kind},
			func(e fleetsession.Export) error {
				seen = &e
				return nil
			})
		n++
		b.disk.freed(t, n)
		if _, sent, _, _ := b.disk.read(); sent != 0 {
			t.Fatalf("%d bytes of a disk were sent for a header alone", sent)
		}
		return seen, err
	}

	// The lengths are written out: they are the disks' own, whatever the
	// stream's bounds are set to.
	const state, checkout = 1 << 30, 128 << 30
	whole, err := ask(fleetsession.ExportParked, state, checkout)
	if err != nil || whole == nil || whole.Size != state || whole.CheckoutSize != checkout {
		t.Fatalf("a header of a whole state disk and a whole checkout = %+v, %v", whole, err)
	}
	for name, sizes := range map[string]struct {
		kind            fleetsession.ExportKind
		state, checkout int64
	}{
		"a checkout a byte over its disk":     {fleetsession.ExportParked, state, checkout + 1},
		"a state disk a byte over its disk":   {fleetsession.ExportParked, state + 1, checkout},
		"a state disk the size of a checkout": {fleetsession.ExportStopped, checkout, 0},
		"a checkout of no bytes":              {fleetsession.ExportParked, state, 0},
	} {
		if seen, askErr := ask(sizes.kind, sizes.state, sizes.checkout); askErr == nil || seen != nil {
			t.Errorf("%s: the header was taken: %+v, %v", name, seen, askErr)
		}
	}
}

// A worker that needs longer than the stream may stay idle before it can
// write its header, as one that flattens a checkout does, is waited for
// up to the header's own bound.
func TestAnExportWaitsForItsHeaderLongerThanForItsBytes(t *testing.T) {
	t.Parallel()
	b := newExportBed(t, exportBudgets{header: 30 * time.Second, idle: time.Second, answer: 30 * time.Second})
	b.linked(nil)
	block := make(chan struct{})
	b.disk.set(func(d *exportDisk) { d.block = block })
	time.AfterFunc(3*time.Second, func() { close(block) })
	live, err := b.points().Live(t.Context(), b.s)
	if err != nil {
		t.Fatalf("a point whose worker took three idle bounds to answer = %v", err)
	}
	if ended := b.disk.freed(t, 1); ended[0] != nil {
		t.Fatalf("the worker's end ended with %v", ended[0])
	}
	b.kept(live)
}
