//go:build linux

package fleetsession_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/hostlink/teamend"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// teamEnd is the release tests' machine with its end of a controller's
// streams on one real SSH connection, bound to the bench's own link. The
// controller's side is the connection's other end, written out by hand in
// each test as linkwire has it.
type teamEnd struct {
	b          *fleetsession.ReleaseBench
	controller ssh.Conn
}

func newTeamEnd(t *testing.T, checkout []byte) *teamEnd {
	t.Helper()
	return newTeamEndWith(t, checkout, func(*fleetsession.ReleaseBench) *teamend.Stage { return nil })
}

// newTeamEndWith is newTeamEnd with the stage end that staged makes for
// the bench.
func newTeamEndWith(t *testing.T, checkout []byte, staged func(*fleetsession.ReleaseBench) *teamend.Stage) *teamEnd {
	t.Helper()
	b := fleetsession.NewReleaseBench(t)
	exports, err := b.Residents().Exports(flattened{checkout}, b.Dir())
	if err != nil {
		t.Fatal(err)
	}
	budgets := linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute, Answer: time.Minute}
	tunnel := teamend.Streams{
		Residents: b.Residents(), Export: &teamend.Export{Source: exports, Budgets: budgets}, Stage: staged(b),
	}.Tunnel(b.Handle())

	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	// A loopback socket: both ends of a handshake write first, which a
	// pipe with no buffer cannot take.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// The worker dials, so it is the connection's client.
	go func() {
		far, dialErr := net.Dial("tcp", listener.Addr().String())
		if dialErr != nil {
			return
		}
		conn, chans, reqs, dialErr := ssh.NewClientConn(far, "controller", &ssh.ClientConfig{
			User: linkwire.UserWorker, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		})
		if dialErr != nil {
			return
		}
		client := ssh.NewClient(conn, chans, reqs)
		for nc := range client.HandleChannelOpen(hostproto.ChannelGuest) {
			go tunnel.Guest(ctx, nc)
		}
	}()
	near, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	controller, chans, reqs, err := ssh.NewServerConn(near, server)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		for nc := range chans {
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}()
	t.Cleanup(func() { _ = controller.Close() })
	return &teamEnd{b: b, controller: controller}
}

// open opens one guest stream to the machine with payload.
func (e *teamEnd) open(t *testing.T, payload any) ssh.Channel {
	t.Helper()
	raw, ok := payload.(string)
	if !ok {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(encoded)
	}
	ch, reqs, err := e.controller.OpenChannel(hostproto.ChannelGuest, []byte(raw))
	if err != nil {
		t.Fatalf("open a stream of %s: %v", raw, err)
	}
	go ssh.DiscardRequests(reqs)
	t.Cleanup(func() { _ = ch.Close() })
	return ch
}

// The machine's end of an export stream reads the stopped VM through the
// session path under the stream's own link: the header is the machine's
// inventory, the bytes are the state disk's, and the VM is still there
// after the controller said it kept them. An ask the link's record does
// not hold is answered with the stream's end and no header.
func TestAnExportStreamEndsInTheSessionPath(t *testing.T) {
	e := newTeamEnd(t, bytes.Repeat([]byte("flattened checkout\n"), 64))
	_, epoch := e.b.Link()
	ask := linkwire.ExportAsk{
		Export: 1, Run: fleetsession.ReleaseRun, Generation: 2, Create: fleetsession.ReleaseCreate,
		Epoch: epoch, Kind: int(fleetsession.ExportStopped),
	}

	ch := e.open(t, ask)
	var size uint32
	if err := binary.Read(ch, binary.BigEndian, &size); err != nil || size == 0 || size > linkwire.ExportMaxHeader {
		t.Fatalf("the export's header length = %d, %v", size, err)
	}
	head := make([]byte, size)
	if _, err := io.ReadFull(ch, head); err != nil {
		t.Fatal(err)
	}
	var h linkwire.ExportHeader
	if err := json.Unmarshal(head, &h); err != nil {
		t.Fatal(err)
	}
	state := e.b.State()
	if h.Kind != ask.Kind || h.Size != int64(len(state)) || h.CheckoutSize != 0 || h.Instance == "" ||
		h.Inventory.Worker != fleetsession.ReleaseWorker || h.Inventory.Wake != e.b.Wake() || !h.Inventory.Stopped {
		t.Fatalf("the export's header: %+v", h)
	}
	if err := linkwire.WriteExportLine(ch, linkwire.ExportLine{Body: true}); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, h.Size)
	if _, err := io.ReadFull(ch, got); err != nil || !bytes.Equal(got, state) {
		t.Fatalf("the export's bytes are not the state disk's: %v", err)
	}
	if err := linkwire.WriteExportLine(ch, linkwire.ExportLine{OK: true}); err != nil {
		t.Fatal(err)
	}
	ended, err := io.ReadAll(ch)
	if err != nil || !bytes.Equal(ended, []byte{linkwire.ExportEnded}) {
		t.Fatalf("the machine ended the export with %x, %v", ended, err)
	}
	if held, recorded := e.b.Left(); !held || !recorded {
		t.Fatalf("after an export the machine holds the VM %v and the checks record it %v", held, recorded)
	}

	for name, change := range map[string]func(a *linkwire.ExportAsk){
		"another generation": func(a *linkwire.ExportAsk) { a.Generation = 3 },
		"another create":     func(a *linkwire.ExportAsk) { a.Create = "create0000000002" },
		"another epoch":      func(a *linkwire.ExportAsk) { a.Epoch++ },
		"another session":    func(a *linkwire.ExportAsk) { a.Run = "run-nobody-has" },
	} {
		other := ask
		change(&other)
		refused := e.open(t, other)
		if answer, readErr := io.ReadAll(refused); readErr != nil || len(answer) != 0 {
			t.Errorf("an export of %s was answered %d bytes, %v", name, len(answer), readErr)
		}
	}
}

// A release stream's operation is checked by the session path against
// the stream's own link. One that is not of the link's team and
// controller is answered as refused, with no word of why, and removes
// nothing.
func TestAReleaseStreamEndsInTheSessionPath(t *testing.T) {
	e := newTeamEnd(t, nil)
	_, epoch := e.b.Link()
	asked := len(e.b.Asked())
	ch := e.open(t, linkwire.ReleaseStream)
	op := workerrelease.Operation{
		ID: "release-1", Epoch: epoch, Wake: e.b.Wake(), InventoryDigest: [32]byte{1},
		Request: workerrelease.Request{
			Worker: fleetsession.ReleaseWorker, Team: "tbbbbbbbbbbbb", Controller: "another-controller",
			CreateID: fleetsession.ReleaseCreate, Run: fleetsession.ReleaseRun, Generation: 2, Admission: e.b.Admission(),
		},
	}
	if err := linkwire.WriteFrame(ch, op); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(bufio.NewReader(ch))
	if err != nil || len(raw) < 4 {
		t.Fatalf("the machine answered %d bytes, %v", len(raw), err)
	}
	if answer := string(raw[4:]); answer != `{"refused":true}` {
		t.Fatalf("the machine answered %s", answer)
	}
	if held, recorded := e.b.Left(); !held || !recorded || len(e.b.Asked()) != asked {
		t.Fatalf("a refused release left the VM held %v, recorded %v, after %d calls on the engine", held, recorded, len(e.b.Asked())-asked)
	}
}
