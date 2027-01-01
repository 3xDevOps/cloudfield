//go:build linux

package sshd_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/sshd/workerlink"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// residentBed is a controller that admits certified workers through the
// real Links, and one worker's end written out by hand as linkwire has
// it. Typed synthetic evidence stands in for the signed view and its
// reader, as in the admission test.
type residentBed struct {
	hostpb.UnimplementedHostServer
	links  *workeradmission.Links[*sshd.HostConn]
	scope  workeradmission.Scope
	row    workeradmission.Entry
	client *ssh.Client
	state  []byte
	copies bedCopies

	mu sync.Mutex
	// refuse has the worker refuse the next release, and size is the
	// state disk's size as its next export header gives it.
	refuse bool
	size   int64
	thaws  int
	calls  []string
	ops    []workerrelease.Operation
	asks   []linkwire.ExportAsk
	bodies int
	// staged is each stage stream the worker took, and noStage has it
	// refuse the next one once its bytes arrived. noRoom has it answer so
	// at the first byte of an image.
	staged         []stagedStep
	noStage        bool
	noRoom         bool
	noRoomAtCommit bool
}

func (b *residentBed) Call(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, req.GetOpId())
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (b *residentBed) List(context.Context, *hostpb.ListRequest) (*hostpb.ListReply, error) {
	return &hostpb.ListReply{Vms: []*hostpb.VMState{{RunId: "run-1", Generation: 2}}}, nil
}

func (b *residentBed) Group(_ context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if req.GetAction() == "thaw" {
		b.thaws++
	}
	return &hostpb.GroupReply{}, nil
}

// guest is the worker's end of one stream the controller opened.
func (b *residentBed) guest(nc ssh.NewChannel) {
	if string(nc.ExtraData()) == linkwire.StageStream {
		b.stage(nc)
		return
	}
	var ask linkwire.ExportAsk
	isExport := json.Unmarshal(nc.ExtraData(), &ask) == nil && ask.Export == 1
	if !isExport && string(nc.ExtraData()) != linkwire.ReleaseStream {
		_ = nc.Reject(ssh.Prohibited, "not a stream this end takes")
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	if !isExport {
		var op workerrelease.Operation
		if linkwire.ReadFrame(ch, &op) != nil {
			return
		}
		b.mu.Lock()
		b.ops = append(b.ops, op)
		answer := linkwire.ReleaseAnswer{Refused: b.refuse}
		b.mu.Unlock()
		if !answer.Refused {
			answer.Confirmation = &workerrelease.Confirmation{ID: op.ID, OperationDigest: op.InventoryDigest}
		}
		_ = linkwire.WriteFrame(ch, answer)
		return
	}
	b.mu.Lock()
	b.asks = append(b.asks, ask)
	size, state, frozen := b.size, b.state, b.copies.frozen
	b.mu.Unlock()
	h := linkwire.ExportHeader{Kind: ask.Kind, Instance: "instance-1", Size: size, Blocks: artifact.BlockSize, StateName: "var/lib/state", StateTarget: "/var/lib/state"}
	if b.copies.dial != nil {
		h.Copy, h.Blocks, h.Inventory.Disk = true, 0, sha256.Sum256(state)
		if fleetsession.ExportKind(ask.Kind) == fleetsession.ExportFrozen {
			h.Inventory.Worker, h.Inventory.Booted, h.Inventory.Wake = "w1", true, 5
		}
	}
	head, err := json.Marshal(h)
	if err != nil || binary.Write(ch, binary.BigEndian, uint32(len(head))) != nil {
		return
	}
	if _, err = ch.Write(head); err != nil {
		return
	}
	lines := bufio.NewReader(ch)
	line, err := linkwire.ReadExportLine(lines)
	if err != nil || line.Copy != h.Copy || line.Body == h.Copy {
		return
	}
	b.mu.Lock()
	b.bodies++
	b.mu.Unlock()
	if line.Copy && frozen != nil {
		err = frozen(b.copies.dial(lines), ask, h, state)
	} else if line.Copy {
		err = b.copies.dial(lines).Send(context.Background(), h.ExportImage(ask, false), bytes.NewReader(state))
	} else {
		_, err = ch.Write(state)
	}
	if err != nil {
		return
	}
	if line, err = linkwire.ReadExportLine(lines); err == nil && line.OK {
		_, _ = ch.Write([]byte{linkwire.ExportEnded})
	}
}

// newWorkerBed is a controller that admits certified workers through the
// real Links and one admitted worker, whose end of the streams the
// controller opens is guest and whose down channel serves host. It
// returns once the controller has the worker's down channel.
func newWorkerBed(t *testing.T, copies *bedCopies, guest func(ssh.NewChannel), host hostpb.HostServer) (
	links *workeradmission.Links[*sshd.HostConn], scope workeradmission.Scope, row workeradmission.Entry, client *ssh.Client,
) {
	t.Helper()
	return newWorkerBedVia(t, copies, guest, host, nil)
}

func newWorkerBedVia(t *testing.T, copies *bedCopies, guest func(ssh.NewChannel), host hostpb.HostServer, via func(string) string) (
	links *workeradmission.Links[*sshd.HostConn], scope workeradmission.Scope, row workeradmission.Entry, client *ssh.Client,
) {
	t.Helper()
	var err error
	identity := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	now := time.Now()
	admit := func(_ context.Context, conn *sshd.HostConn, p workeradmission.Presented) (string, func(), error) {
		link, openErr := links.Open(p, conn, conn.Abort)
		if openErr != nil {
			return "", nil, openErr
		}
		return "team-certificate", func() { links.Close(link) }, nil
	}
	var cfg *linkwire.CopyConfig
	var keyPath string
	row = workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 1, OrderRef: strings.Repeat("ab", 32)}
	if copies != nil {
		cfg = copies.controller
		keyPath = copies.keyPath
		if copies.order.Worker != "" {
			row = copies.order
		}
	}
	addr, hostKey := sshd.NewWorkerEnvAt(t, keyPath, cfg, admit)
	if via != nil {
		addr = via(addr)
	}
	scope = workeradmission.Scope{
		Operator: "op", Cell: "cell-1", Team: "taaaaaaaaaaaa",
		ControllerKey: placementv1.ControllerName(ed25519Key(t, hostKey)), Epoch: row.OrderEpoch,
	}
	reader, err := workeradmission.New(workeradmission.Config{
		Scope: scope, Reader: "reader-1", Store: &memory{}, Rand: rand.Reader, RequestTimeout: time.Minute,
		Now: time.Now, Denied: func(string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	links, err = workeradmission.NewLinks[*sshd.HostConn](workeradmission.LinksConfig{
		Reader:   reader,
		Identity: func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{identity.Public().(ed25519.PublicKey)} },
		Controller: func(time.Time) (workeradmission.Scope, workeradmission.Validity, error) {
			return scope, workeradmission.Validity{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, nil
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
		Scope: scope, Head: workeradmission.Head{Revision: 1, Issuance: 1, Digest: [32]byte{1}},
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), Complete: true, Workers: []workeradmission.Entry{row},
	}
	if err = reader.Apply(workeradmission.Response{
		Channel: req.Channel, Peer: "reader-1", Nonce: req.Nonce, Scope: scope, Kind: workeradmission.Current, Head: view.Head, View: view,
	}); err != nil {
		t.Fatal(err)
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: scope.Operator, CellID: scope.Cell, WorkerID: row.Worker,
		PublicKey: placementv1.ControllerName(public), Classes: []string{},
		IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := signed.Seal(identity, signed.MachineCertificate, payload)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if copies != nil {
		end := teamend.Conn{Key: private, Target: workercheck.DialTarget{Address: addr}, Copies: copies.worker}
		link := &workercheck.Link{Team: stageTeam, Epoch: int64(scope.Epoch)}
		dial := end.CopyDialer(link, signer, hostKey)
		_, other, keyErr := ed25519.GenerateKey(rand.Reader)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		second, keyErr := ssh.NewSignerFromKey(other)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		end.Key = other
		copies.other = end.CopyDialer(link, second, hostKey)
		copies.dial = func(ch io.Reader) *linkwire.Copies {
			c := dial(ch)
			open := c.Open
			c.Open = func(ctx context.Context) (linkwire.CopyStream, error) {
				if copies.stop.Load() {
					if _, readErr := io.CopyN(io.Discard, ch, 32); readErr != nil {
						return linkwire.CopyStream{}, readErr
					}
					return linkwire.CopyStream{}, io.ErrUnexpectedEOF
				}
				s, openErr := open(ctx)
				if openErr == nil {
					s.Conn = measuredCopy{s.Conn, &copies.bytes}
				}
				return s, openErr
			}
			return c
		}
	}
	client, err = ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User: linkwire.UserWorker, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(hostKey), Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	guests := client.HandleChannelOpen(hostproto.ChannelGuest)
	go func() {
		for nc := range guests {
			go guest(nc)
		}
	}()
	claim, err := json.Marshal(linkwire.Claim{Certificate: certificate, Ref: row.OrderRef, Epoch: row.OrderEpoch, Seq: row.OrderSeq})
	if err != nil {
		t.Fatal(err)
	}
	admitted, reqs, err := client.OpenChannel(linkwire.ChannelAdmit, claim)
	if err != nil {
		t.Fatalf("the controller did not admit the worker: %v", err)
	}
	go ssh.DiscardRequests(reqs)
	var answer linkwire.Admitted
	if err = linkwire.ReadFrame(admitted, &answer); err != nil || answer.Certificate != "team-certificate" {
		t.Fatalf("the admission answered %+v, %v", answer, err)
	}
	down, reqs, err := client.OpenChannel(hostproto.ChannelDown, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	served := grpc.NewServer()
	hostpb.RegisterHostServer(served, host)
	go func() {
		_ = served.Serve(chanconn.Listen(chanconn.New(down, client.LocalAddr(), client.RemoteAddr())))
	}()
	t.Cleanup(served.Stop)

	link, _, err := links.ForResident(scope, row.Worker)
	if err != nil {
		t.Fatal(err)
	}
	wait, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	if err = link.Conn.Linked(wait); err != nil {
		t.Fatal(err)
	}
	return links, scope, row, client
}

func newResidentBed(t *testing.T) (*residentBed, workerlink.Resident) {
	t.Helper()
	b := &residentBed{state: bytes.Repeat([]byte("state disk\n"), 512)}
	b.size = int64(len(b.state))
	b.links, b.scope, b.row, b.client = newWorkerBed(t, nil, b.guest, b)
	budgets := linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute, Answer: time.Minute}
	return b, workerlink.Resident{Links: b.links, Scope: b.scope, Worker: b.row.Worker, Budgets: budgets}
}

// A controller reaches what a worker holds for its team through the link
// the real admission gate opened for the worker's connection: a thaw, a
// call and a list on its down channel, a release and an export each on
// one stream. A release the worker refuses is told from one whose answer
// was lost, an export header out of bounds is refused before a byte is
// asked for, and once the worker's connection is gone nothing is reached.
func TestAControllerReachesAWorkersResidentsOnItsAdmittedLink(t *testing.T) {
	t.Parallel()
	b, resident := newResidentBed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := resident.Thaw(ctx); err != nil {
		t.Fatal(err)
	}
	if reply, err := resident.Call(ctx, &hostpb.CallRequest{OpId: "pause-1"}); err != nil || reply.GetOpId() != "pause-1" {
		t.Fatalf("a call = %v, %v", reply, err)
	}
	if listed, err := resident.List(ctx); err != nil || len(listed.GetVms()) != 1 || listed.GetVms()[0].GetRunId() != "run-1" {
		t.Fatalf("a list = %v, %v", listed, err)
	}

	op := workerrelease.Operation{
		ID: "release-1", Epoch: 3, Wake: 5, InventoryDigest: [32]byte{7},
		Request: workerrelease.Request{Worker: "w1", Team: b.scope.Team, CreateID: "create-1", Run: "run-1", Generation: 2},
	}
	confirmed, err := resident.Release(ctx, op)
	if err != nil || confirmed.ID != op.ID || confirmed.OperationDigest != op.InventoryDigest {
		t.Fatalf("a release = %+v, %v", confirmed, err)
	}
	b.mu.Lock()
	b.refuse = true
	b.mu.Unlock()
	if _, err = resident.Release(ctx, op); !errors.Is(err, workerlink.ErrReleaseRefused) {
		t.Fatalf("a refused release = %v", err)
	}

	req := fleetsession.ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-1", Epoch: 3, Kind: fleetsession.ExportStopped}
	var got []byte
	err = resident.Export(ctx, req, func(e fleetsession.Export) error {
		if e.Kind != fleetsession.ExportStopped || e.Instance != "instance-1" || e.Size != int64(len(b.state)) || e.Checkout != nil {
			t.Errorf("the export is %+v", e)
		}
		var readErr error
		got, readErr = io.ReadAll(e.State)
		return readErr
	})
	if err != nil || !bytes.Equal(got, b.state) {
		t.Fatalf("an export brought %d bytes, %v", len(got), err)
	}
	b.mu.Lock()
	b.size = linkwire.ExportMaxState + 1
	b.mu.Unlock()
	if err = resident.Export(ctx, req, func(fleetsession.Export) error { return errors.New("taken") }); err == nil || strings.Contains(err.Error(), "taken") {
		t.Fatalf("an export with a state disk over the bound = %v", err)
	}

	b.mu.Lock()
	thaws, calls, ops, asks, bodies := b.thaws, strings.Join(b.calls, " "), b.ops, b.asks, b.bodies
	b.mu.Unlock()
	if thaws != 1 || calls != "pause-1" || len(ops) != 2 || ops[0].ID != op.ID || ops[0].Wake != op.Wake || ops[0].Request.Run != "run-1" {
		t.Fatalf("the worker took %d thaws, calls %q and operations %+v", thaws, calls, ops)
	}
	if len(asks) != 2 || asks[0].Run != "run-1" || asks[0].Generation != 2 || asks[0].Create != "create-1" || asks[0].Epoch != 3 || bodies != 1 {
		t.Fatalf("the worker took the asks %+v and sent its bytes %d times", asks, bodies)
	}

	_ = b.client.Close()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if _, err = resident.List(ctx); errors.Is(err, workeradmission.ErrNoLink) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a list after the worker's connection closed = %v", err)
		}
	}
	if _, err = resident.Release(ctx, op); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a release after the worker's connection closed = %v", err)
	}
}

// A controller asks for the next batch only if the worker offered batches.
// The last byte of the checkout is the only block of the second batch.
func TestResidentCheckoutBatches(t *testing.T) {
	const size = 256*artifact.BlockSize + 1
	checkout, createErr := os.CreateTemp(t.TempDir(), "checkout")
	if createErr != nil {
		t.Fatal(createErr)
	}
	defer func() { _ = checkout.Close() }()
	if _, writeErr := checkout.WriteAt([]byte("x"), size-1); writeErr != nil {
		t.Fatal(writeErr)
	}
	for _, offer := range []bool{false, true} {
		guest := func(nc ssh.NewChannel) {
			ch, reqs, err := nc.Accept()
			if err != nil {
				return
			}
			defer func() { _ = ch.Close() }()
			go ssh.DiscardRequests(reqs)
			head, err := json.Marshal(linkwire.ExportHeader{Kind: int(fleetsession.ExportParked), Size: 1, CheckoutSize: size, Blocks: artifact.BlockSize, Batches: offer})
			if err != nil || binary.Write(ch, binary.BigEndian, uint32(len(head))) != nil {
				return
			}
			if _, err = ch.Write(head); err != nil {
				return
			}
			lines := bufio.NewReader(ch)
			line, err := linkwire.ReadExportLine(lines)
			if err != nil || !line.Blocks || line.Batches != offer {
				return
			}
			if err = linkwire.SendBlocks(ch, strings.NewReader("s"), 1, nil); err != nil {
				return
			}
			var next io.ByteReader
			if offer {
				next = lines
			}
			if err = linkwire.SendCheckoutBlocks(ch, io.NewSectionReader(checkout, 0, size), size, next); err != nil {
				return
			}
			if line, err = linkwire.ReadExportLine(lines); err == nil && line.OK {
				_, _ = ch.Write([]byte{linkwire.ExportEnded})
			}
		}
		links, scope, row, client := newWorkerBed(t, nil, guest, &residentBed{})
		r := workerlink.Resident{Links: links, Scope: scope, Worker: row.Worker, Blocks: true, Budgets: linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute}}
		req := fleetsession.ExportRequest{Run: "run-1", Generation: 2, CreateID: "create-1", Epoch: 3, Kind: fleetsession.ExportParked}
		err := r.Export(t.Context(), req, func(e fleetsession.Export) error {
			if _, err := io.Copy(io.Discard, e.State); err != nil {
				return err
			}
			if _, err := io.CopyN(io.Discard, e.Checkout, size-1); err != nil {
				return err
			}
			last, err := io.ReadAll(e.Checkout)
			if err == nil && string(last) != "x" {
				return errors.New("wrong checkout tail")
			}
			return err
		})
		_ = client.Close()
		if err != nil {
			t.Fatalf("batches offered %t: %v", offer, err)
		}
	}
}
