//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/sshd/workerlink"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

type bedCopies struct {
	stop               atomic.Bool
	bytes              atomic.Int64
	controller, worker *linkwire.CopyConfig
	dial, other        func(io.Reader) *linkwire.Copies
	keyPath            string
	order              workeradmission.Entry
	frozen             func(*linkwire.Copies, linkwire.ExportAsk, linkwire.ExportHeader, []byte) error
}

type measuredCopy struct {
	net.Conn
	read *atomic.Int64
}

func (c measuredCopy) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func testCopyConfig(t *testing.T) *linkwire.CopyConfig {
	t.Helper()
	dir := t.TempDir()
	var key [32]byte
	_, _ = rand.Read(key[:])
	return &linkwire.CopyConfig{Timeout: time.Minute, Cache: func(_ context.Context, team string) (string, [32]byte, error) {
		if team != stageTeam.String() {
			return "", [32]byte{}, errors.New("unexpected team")
		}
		return dir, key, nil
	}}
}

type stageSource struct {
	*bytes.Reader
	offsets    []int64
	stopAtTail bool
}

func (s *stageSource) ReadAt(p []byte, at int64) (int, error) {
	s.offsets = append(s.offsets, at)
	if s.stopAtTail && at != 0 {
		return 0, io.ErrUnexpectedEOF
	}
	return s.Reader.ReadAt(p, at)
}

func newCopyBed(t *testing.T) *residentBed {
	t.Helper()
	b := &residentBed{state: make([]byte, artifact.BlockSize+5)}
	_, _ = rand.Read(b.state[:artifact.BlockSize])
	b.state[artifact.BlockSize] = 2
	b.size = int64(len(b.state))
	b.copies.controller, b.copies.worker = testCopyConfig(t), testCopyConfig(t)
	b.links, b.scope, b.row, b.client = newWorkerBed(t, &b.copies, b.guest, b)
	return b
}

func TestWorkerEnvironmentTransfer(t *testing.T) {
	direct, _ := newResidentBed(t)
	for _, b := range []*residentBed{direct, newCopyBed(t)} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		lost := errors.New("placement changed")
		checks, fail := 0, 0
		f := sshd.FirstCheckout{
			Links: b.links, Scope: b.scope, Order: b.row, Run: "run-1", Generation: 2, Create: "create-2",
			Checkout: &hostpb.CheckoutStage{Branch: "session", BaseBranch: "main", Target: "/workspace"},
			Check: func(context.Context) error {
				checks++
				if checks == fail {
					return lost
				}
				return nil
			},
		}
		base := linkwire.ImageOf(4, sha256.Sum256([]byte("base")))
		program := linkwire.ImageOf(7, sha256.Sum256([]byte("program")))
		send := func(at int, data *bytes.Reader) error {
			checks, fail = 0, at
			return f.SendEnvironment(ctx, "member-1", 7, base, program, data, bytes.NewReader([]byte("program")))
		}
		b.mu.Lock()
		b.noStage = true
		b.mu.Unlock()
		data := bytes.NewReader([]byte("base"))
		if err := send(0, data); err == nil || data.Len() != 4 {
			t.Fatalf("refusal before images: %v, %d bytes left", err, data.Len())
		}
		b.mu.Lock()
		b.noStage = false
		b.mu.Unlock()
		if err := send(2, data); !errors.Is(err, lost) || data.Len() != 4 {
			t.Fatalf("placement changed before transfer: %v, %d bytes left", err, data.Len())
		}
		if err := send(0, bytes.NewReader([]byte("else"))); err == nil {
			t.Fatal("sent an environment with the wrong base digest")
		}
		if err := send(0, data); err != nil {
			t.Fatal(err)
		}
		step := b.steps(t, 1)[0]
		h := step.header
		if h.Op != linkwire.OpEnvironment || h.Copy != (b != direct) || h.Run != string(f.Run) || h.Generation != f.Generation ||
			h.Create != f.Create || h.Member != "member-1" || h.Version != 7 || *h.Base != *base || *h.Program != *program ||
			!step.committed || string(step.bytes) != "baseprogram" {
			t.Fatal("unexpected environment transfer")
		}
		for i, at := range []int{4, 5} {
			if err := send(at, bytes.NewReader([]byte("base"))); !errors.Is(err, lost) {
				t.Fatalf("placement changed at check %d: %v", at, err)
			}
			if b.steps(t, i+2)[i+1].committed != (at == 5) {
				t.Fatalf("unexpected commit at check %d", at)
			}
		}
	}
}

func TestWorkerImageCopies(t *testing.T) {
	b := newCopyBed(t)
	defer func() { _ = b.client.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dst := workerrecovery.Target{Source: workerrecovery.Session{Team: b.scope.Team, Worker: "w0", Run: "run-1", Generation: 1}, Worker: b.row.Worker, Generation: 2}
	send := func(context.Context) (*hostpb.CallReply, error) { return nil, errors.New("unexpected create") }
	w, err := (sshd.Replacement{Links: b.links, Scope: b.scope, Order: b.row, Dst: dst, Create: "create-2",
		SendCreate: send, SendFirstBoot: send, Checkout: &hostpb.CheckoutStage{}, Check: func(context.Context) error { return nil }}).Worker()
	if err != nil {
		t.Fatal(err)
	}
	stage := func(src *stageSource) error {
		return w.Stage(ctx, dst, workerrecovery.Restore{Point: artifact.Point{Size: b.size, Disk: sha256.Sum256(b.state)}, State: src})
	}
	first := &stageSource{Reader: bytes.NewReader(b.state), stopAtTail: true}
	if err = stage(first); err == nil || !slices.Equal(first.offsets, []int64{0, artifact.BlockSize}) {
		t.Fatalf("first copy at %v: %v", first.offsets, err)
	}
	retry := &stageSource{Reader: bytes.NewReader(b.state)}
	if err = stage(retry); err != nil || !slices.Equal(retry.offsets, []int64{artifact.BlockSize}) {
		t.Fatalf("retry at %v: %v", retry.offsets, err)
	}
	step := b.steps(t, 1)[0]
	if !step.header.Copy || !step.committed || !bytes.Equal(step.bytes, b.state) {
		t.Fatal("stage did not commit the image")
	}

	before := b.copies.bytes.Load()
	b.state[artifact.BlockSize]++
	changed := &stageSource{Reader: bytes.NewReader(b.state)}
	if err = stage(changed); err != nil || !slices.Equal(changed.offsets, []int64{artifact.BlockSize}) {
		t.Fatalf("changed image at %v: %v", changed.offsets, err)
	}
	step = b.steps(t, 2)[1]
	delta := b.copies.bytes.Load() - before
	if !step.committed || !bytes.Equal(step.bytes, b.state) || delta < 5 || delta > 4096 {
		t.Fatalf("changed image took %d bytes", delta)
	}
	t.Logf("changed image took %d bytes on the copy channel", delta)

	r := workerlink.Resident{Links: b.links, Scope: b.scope, Worker: b.row.Worker, Budgets: linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute}}
	req := fleetsession.ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-2", Epoch: 3, Kind: fleetsession.ExportStopped}
	if err = r.Export(ctx, req, func(e fleetsession.Export) error {
		got, readErr := io.ReadAll(e.State)
		if readErr == nil && !bytes.Equal(got, b.state) {
			return errors.New("different export bytes")
		}
		return readErr
	}); err != nil {
		t.Fatal(err)
	}
}

// The fixture supplies the frozen bytes and their independent ordered roots.
// Only the worker links, block stores and transfer are exercised here.
func TestFrozenStateTransfer(t *testing.T) {
	const block = artifact.BlockSize
	initial := make([]byte, block+5)
	_, _ = rand.Read(initial[:block])
	copy(initial[block:], "first")
	final := bytes.Clone(initial)
	copy(final[block:], "final")
	size := int64(len(initial))
	keyPath := filepath.Join(t.TempDir(), "controller")
	src := &residentBed{state: initial, size: size}
	src.copies = bedCopies{controller: testCopyConfig(t), worker: testCopyConfig(t), keyPath: keyPath}
	src.links, src.scope, src.row, src.client = newWorkerBed(t, &src.copies, src.guest, src)
	defer func() { _ = src.client.Close() }()
	link, _, err := src.links.ForResident(src.scope, src.row.Worker)
	if err != nil {
		t.Fatal(err)
	}
	worker := sha256.Sum256(link.Conn.PeerKey())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	var key [32]byte
	_, _ = rand.Read(key[:])
	objects, err := artifact.Open(dir, src.scope.Team, key)
	if err != nil {
		t.Fatal(err)
	}
	r := workerlink.Resident{Links: src.links, Scope: src.scope, Worker: src.row.Worker,
		Budgets: linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute, Answer: time.Minute}}
	req := fleetsession.ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-2", Epoch: 3, Kind: fleetsession.ExportFrozen}
	dirs := []string{"var/lib/state"}
	export := func() artifact.Point {
		t.Helper()
		var point artifact.Point
		exportErr := r.Export(ctx, req, func(e fleetsession.Export) error {
			if e.Inventory.Worker != src.row.Worker || e.Inventory.Wake != 5 || e.Clean || e.Inventory.Stopped {
				return errors.New("unexpected state inventory")
			}
			var saveErr error
			point, saveErr = objects.SaveState(ctx, artifact.Capture{
				Run: req.Run, Generation: req.Generation, Wake: e.Inventory.Wake, At: time.Now(),
			}, dirs, e.State)
			return saveErr
		})
		if exportErr != nil {
			t.Fatal(exportErr)
		}
		return point
	}
	prior := export()
	blocks, err := objects.KeptBlocks(ctx, prior)
	if err != nil || len(blocks) != 2 || prior.Disk != sha256.Sum256(initial) {
		t.Fatalf("base: %v", err)
	}
	root := artifact.BlocksDigest(size, []artifact.Digest{sha256.Sum256(final[:block]), sha256.Sum256(final[block:])})
	sent := make(chan linkwire.SendCounts, 1)
	src.mu.Lock()
	src.state = final
	src.copies.frozen = func(c *linkwire.Copies, ask linkwire.ExportAsk, h linkwire.ExportHeader, state []byte) error {
		old := h
		old.Inventory.Disk = prior.Disk
		prev, sendErr := c.FrozenPin(ask, old, worker, artifact.BlocksDigest(size, blocks))
		if sendErr != nil {
			return sendErr
		}
		current, sendErr := c.FrozenPin(ask, h, worker, root)
		if sendErr != nil {
			return sendErr
		}
		counts, sendErr := c.SendChanged(ctx, ask, h, io.NewSectionReader(bytes.NewReader(state), 0, size),
			current, linkwire.BlockBase{Pin: prev, Blocks: blocks}, []bool{false, true})
		sent <- counts
		return sendErr
	}
	src.mu.Unlock()
	start := time.Now()
	point := export()
	var counts linkwire.SendCounts
	select {
	case counts = <-sent:
	default:
		t.Fatal("missing changed-block sender counts")
	}
	if point.Disk != sha256.Sum256(final) || counts.ChangedBytes != 5 || counts.ReusedBytes != block ||
		counts.SourceBytes != 10 || counts.TransferBytes != 5 || counts.TransferReads != 1 || counts.WireBytes > 4096 {
		t.Fatalf("frozen transfer: %+v", counts)
	}
	t.Logf("warm export in %s, sender %+v (excludes fixture inventory and receiver verification)", time.Since(start), counts)
	src.links.Close(link)
	objects, err = artifact.Open(dir, src.scope.Team, key)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	if err = objects.RestoreState(ctx, point, restored); err != nil {
		t.Fatal(err)
	}
	disk, err := os.Open(filepath.Join(restored, "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()

	next := &residentBed{}
	next.copies = bedCopies{controller: testCopyConfig(t), worker: testCopyConfig(t), keyPath: keyPath,
		order: workeradmission.Entry{Worker: "w2", Action: workeradmission.Assign, OrderEpoch: 4, OrderSeq: 1, OrderRef: strings.Repeat("cd", 32)}}
	next.links, next.scope, next.row, next.client = newWorkerBed(t, &next.copies, next.guest, next)
	defer func() { _ = next.client.Close() }()
	if next.scope.ControllerKey != src.scope.ControllerKey || next.scope.Team != src.scope.Team || next.scope.Epoch <= src.scope.Epoch {
		t.Fatal("unexpected replacement scope")
	}
	dst := workerrecovery.Target{Source: workerrecovery.Session{Team: src.scope.Team, Worker: src.row.Worker,
		Run: point.Run, Generation: point.Generation}, Worker: next.row.Worker, Generation: point.Generation + 1}
	noCreate := func(context.Context) (*hostpb.CallReply, error) { return nil, errors.New("unexpected create") }
	w, err := (sshd.Replacement{Links: next.links, Scope: next.scope, Order: next.row, Dst: dst, Create: "create-3",
		SendCreate: noCreate, SendFirstBoot: noCreate, Checkout: &hostpb.CheckoutStage{}, Dirs: dirs, Check: func(context.Context) error { return nil }}).Worker()
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if err = w.Stage(ctx, dst, workerrecovery.Restore{Point: point, Dirs: dirs, State: disk}); err != nil {
		t.Fatal(err)
	}
	step := next.steps(t, 1)[0]
	if !step.committed || !step.header.Copy || step.header.Generation != 3 || step.header.Create != "create-3" ||
		!bytes.Equal(step.bytes, final) || next.copies.bytes.Load() < size {
		t.Fatal("incomplete cold stage")
	}
	t.Logf("cold stage in %s, %d bytes on the copy channel", time.Since(start), next.copies.bytes.Load())
}

func TestWorkerCopyAndControl(t *testing.T) {
	b := newCopyBed(t)
	link, err := b.links.ForCreate(b.scope, b.row)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	read, write := io.Pipe()
	defer func() { _ = read.Close() }()
	opened := make(chan linkwire.CopyStream, 1)
	go func() {
		stream, openErr := link.Conn.Copies(b.scope, write, nil).Open(ctx)
		_ = write.CloseWithError(openErr)
		opened <- stream
	}()
	var nonce [32]byte
	if _, err = io.ReadFull(read, nonce[:]); err != nil {
		t.Fatal(err)
	}
	dial := func() (linkwire.CopyStream, error) { return b.copies.dial(bytes.NewReader(nonce[:])).Open(ctx) }
	if extra, dialErr := b.copies.other(bytes.NewReader(nonce[:])).Open(ctx); dialErr == nil {
		extra.Abort()
		t.Fatal("unexpected worker")
	}
	peer, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Abort()
	stream := <-opened
	if stream.Conn == nil {
		t.Fatal("copy was not opened")
	}
	defer stream.Abort()
	if stream.Conn.RemoteAddr().String() == b.client.LocalAddr().String() {
		t.Fatal("shared control transport")
	}
	if again, dialErr := dial(); dialErr == nil {
		again.Abort()
		t.Fatal("opened twice")
	}
	// Leave the copy peer unread, beyond the SSH channel's window.
	busy := make(chan error, 1)
	go func() {
		_, writeErr := stream.Conn.Write(make([]byte, 8<<20))
		busy <- writeErr
	}()
	select {
	case writeErr := <-busy:
		t.Fatalf("copy ended before a control call: %v", writeErr)
	case <-time.After(100 * time.Millisecond):
	}
	call, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if _, err = link.Conn.List(call); err != nil {
		t.Fatal(err)
	}
	link.Conn.Abort()
	select {
	case err = <-busy:
		if err == nil {
			t.Fatal("copy completed after the link ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("copy outlived its link")
	}
}

func TestWorkerCopyControlEnd(t *testing.T) {
	b := newCopyBed(t)
	defer func() { _ = b.client.Close() }()
	b.copies.stop.Store(true)
	dst := workerrecovery.Target{Source: workerrecovery.Session{Team: b.scope.Team, Worker: "w0", Run: "run-1", Generation: 1}, Worker: b.row.Worker, Generation: 2}
	send := func(context.Context) (*hostpb.CallReply, error) { return nil, errors.New("unexpected create") }
	w, err := (sshd.Replacement{Links: b.links, Scope: b.scope, Order: b.row, Dst: dst, Create: "create-2", Pack: []byte("pack"),
		SendCreate: send, SendFirstBoot: send, Checkout: &hostpb.CheckoutStage{}, Check: func(context.Context) error { return nil }}).Worker()
	if err != nil {
		t.Fatal(err)
	}
	r := workerlink.Resident{Links: b.links, Scope: b.scope, Worker: b.row.Worker, Budgets: linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute}}
	req := fleetsession.ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-2", Epoch: 3, Kind: fleetsession.ExportStopped}
	check := func(ctx context.Context, action string, stepErr error) {
		t.Helper()
		if stepErr == nil || ctx.Err() != nil {
			t.Errorf("%s: copy ended with %v, context %v", action, stepErr, ctx.Err())
		}
	}
	stage, stop := context.WithTimeout(t.Context(), 3*time.Second)
	check(stage, "stage", w.Fresh(stage, dst))
	stop()
	export, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	check(export, "export", r.Export(export, req, func(e fleetsession.Export) error {
		_, readErr := io.Copy(io.Discard, e.State)
		return readErr
	}))
	cancel()
	if _, err = r.List(t.Context()); err != nil {
		t.Fatalf("control after copy: %v", err)
	}
}
