//go:build linux

package fleetsession_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// teamEnd is the release tests' machine with its end of a controller's
// streams on one real SSH connection, bound to the bench's own link. The
// controller's side is the connection's other end, written out by hand in
// each test as linkwire has it.
type teamEnd struct {
	b          *fleetsession.ReleaseBench
	disks      *prepared
	room       *room
	scratch    string
	controller ssh.Conn
}

func newTeamEnd(t *testing.T, checkout []byte) *teamEnd {
	t.Helper()
	return newTeamEndWith(t, checkout, func(*teamend.Stage) {})
}

// newTeamEndWith is newTeamEnd with its stage end changed by change
// before any stream is served.
func newTeamEndWith(t *testing.T, checkout []byte, change func(*teamend.Stage)) *teamEnd {
	t.Helper()
	b := fleetsession.NewReleaseBench(t)
	exports, err := b.Residents().Exports(flattened{checkout}, b.Dir())
	if err != nil {
		t.Fatal(err)
	}
	budgets := linkwire.ExportBudgets{Header: time.Minute, Idle: time.Minute, Answer: time.Minute}
	disks, packs := &prepared{}, &hoststage.Stager{Dir: t.TempDir(), MinFree: -1}
	space, scratch := &room{}, t.TempDir()
	stage := &teamend.Stage{
		Sessions: b.Sessions(), Disks: disks, Scratch: scratch, Turn: b.Residents().Staged, Room: space.book,
		Packs: func(teamkey.Key) (*hoststage.Stager, error) { return packs, nil },
	}
	change(stage)
	tunnel := teamend.Streams{
		Residents: b.Residents(), Stage: stage, Export: &teamend.Export{Source: exports, Budgets: budgets},
		Admitted: func(context.Context, string, int64) (workercheck.Admission, error) {
			return workercheck.Admission{CreateID: "admitted"}, nil
		},
		Made: func(_ context.Context, run string, _ int64) (workercheck.Admission, error) {
			if run != "run-made" {
				return workercheck.Admission{}, errors.New("the create was not answered as made")
			}
			return workercheck.Admission{CreateID: "made"}, nil
		},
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
		_, chans, reqs, dialErr := ssh.NewClientConn(far, "controller", &ssh.ClientConfig{
			User: linkwire.UserWorker, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		})
		if dialErr != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		// Not ssh.NewClient: it rejects a channel that opens before
		// HandleChannelOpen has named its type.
		for nc := range chans {
			if nc.ChannelType() != hostproto.ChannelGuest {
				_ = nc.Reject(ssh.UnknownChannelType, nc.ChannelType())
				continue
			}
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
	return &teamEnd{b: b, disks: disks, room: space, scratch: scratch, controller: controller}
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

// prepared stands in for the machine's disks: it keeps each binding a
// fresh checkout was made for and makes nothing.
type prepared struct {
	mu     sync.Mutex
	fresh  []hostvm.Binding
	states int
	// state is the bytes of the last state disk staged.
	state []byte
	// checkout is the last checkout staged.
	checkout workerdisks.Image
}

func (p *prepared) Prepare(_ context.Context, b hostvm.Binding) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh = append(p.fresh, b)
	return nil
}

func (p *prepared) made() []hostvm.Binding {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]hostvm.Binding(nil), p.fresh...)
}

func (p *prepared) Bound(_ context.Context, b hostvm.Binding) (hostvm.Bound, error) {
	for _, held := range p.made() {
		if held.Team == b.Team && held.Run == b.Run && held.Generation == b.Generation && held.Create == b.Create && proto.Equal(held.Checkout, b.Checkout) {
			return hostvm.Bound{}, nil
		}
	}
	return hostvm.Bound{}, errors.New("no matching staged checkout")
}

func (p *prepared) StageState(_ context.Context, _ hostvm.Binding, _ []string, image workerdisks.Image) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states++
	var err error
	p.state, err = io.ReadAll(image.Data)
	return err
}

func (p *prepared) staged() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.states
}

func (p *prepared) StageCheckout(_ context.Context, _ hostvm.Binding, image workerdisks.Image) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checkout = image
	return nil
}

func (*prepared) Discard(context.Context, hostvm.Binding) error {
	return errors.New("nothing is discarded in this test")
}

func (*prepared) Held(teamkey.Key, string, int64) (workerdisks.Held, error) {
	return workerdisks.Held{}, errors.New("no disks are held in this test")
}

// A stage stream is kept only while the machine takes a new VM for the
// team: with its self-test not passed, as on a build the fleet does not
// pin, the header is answered as refused before its bytes, and nothing
// is made. What the controller already has on the machine is
// still read meanwhile. Once the self-test passed the same stream is
// kept, for the link's own team.
func TestAStageStreamIsKeptOnlyWhileTheMachineTakesANewVM(t *testing.T) {
	e := newTeamEnd(t, nil)
	pack := []byte("the pack of the base commit")
	sum := sha256.Sum256(pack)
	checkout, err := proto.Marshal(&hostpb.CheckoutStage{
		Commit: strings.Repeat("c", 40), PackDigest: "sha256:" + hex.EncodeToString(sum[:]),
		Branch: "cloudfield/run-77", BaseBranch: "main", Target: "/workspace",
	})
	if err != nil {
		t.Fatal(err)
	}
	header := linkwire.Header{
		Op: linkwire.OpFresh, Run: "run-77", Generation: 1, Create: "create0000000002",
		Checkout: checkout, Pack: linkwire.ImageOf(int64(len(pack)), sum),
	}
	// stage sends the step and returns the machine's two answers.
	stage := func() (received, kept string) {
		ch := e.open(t, linkwire.StageStream)
		if writeErr := linkwire.WriteHeader(ch, header); writeErr != nil {
			t.Fatal(writeErr)
		}
		if _, writeErr := ch.Write(pack); writeErr != nil {
			t.Fatal(writeErr)
		}
		if received, err = linkwire.ReadLine(ch); err != nil {
			t.Fatalf("the machine's first answer was lost: %v", err)
		}
		if received != linkwire.Taken {
			return received, ""
		}
		if writeErr := linkwire.WriteLine(ch, linkwire.Commit); writeErr != nil {
			t.Fatal(writeErr)
		}
		if kept, err = linkwire.ReadLine(ch); err != nil {
			t.Fatalf("the machine's answer to the commit was lost: %v", err)
		}
		return received, kept
	}

	if err = e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(false)
	unready := e.open(t, linkwire.StageStream)
	if err = linkwire.WriteHeader(unready, header); err != nil {
		t.Fatal(err)
	}
	if received := answered(t, unready); received != linkwire.Refused {
		t.Fatalf("a stage on a machine that takes no new VM was answered %q", received)
	}
	if made := e.disks.made(); len(made) != 0 {
		t.Fatalf("a refused stage made %+v", made)
	}
	_, epoch := e.b.Link()
	resident := e.open(t, linkwire.ExportAsk{
		Export: 1, Run: fleetsession.ReleaseRun, Generation: 2, Create: fleetsession.ReleaseCreate,
		Epoch: epoch, Kind: int(fleetsession.ExportStopped),
	})
	var size uint32
	if err = binary.Read(resident, binary.BigEndian, &size); err != nil || size == 0 {
		t.Fatalf("an export of a VM the machine holds was not answered while it takes no new VM: %d, %v", size, err)
	}

	e.b.Sessions().LocalReady(true)
	if received, kept := stage(); received != linkwire.Taken || kept != linkwire.Taken {
		t.Fatalf("a stage on a ready machine was answered %q then %q", received, kept)
	}
	made := e.disks.made()
	if len(made) != 1 || made[0].Team != fleetsession.ReleaseTeam || made[0].Run != "run-77" || made[0].Generation != 1 || made[0].Create != "create0000000002" {
		t.Fatalf("a kept stage made %+v", made)
	}
}

// counted counts the bytes written to it.
type counted struct {
	io.Writer
	n int
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.Writer.Write(p)
	c.n += n
	return n, err
}

// A machine of its own team takes a state disk that comes in blocks, which
// crosses the link without what is zero in it, and keeps it only where all
// of it is of the digest the header names. A shared one refuses the header.
func TestADiskThatIsStagedInBlocksIsKeptWhole(t *testing.T) {
	state := make([]byte, 3*artifact.BlockSize+5)
	copy(state[artifact.BlockSize+7:], "a conversation")
	checkout, err := proto.Marshal(&hostpb.CheckoutStage{
		Commit: strings.Repeat("c", 40), PackDigest: "sha256:" + strings.Repeat("ab", 32),
		Branch: "cloudfield/run-77", BaseBranch: "main", Target: "/workspace",
	})
	if err != nil {
		t.Fatal(err)
	}
	header := linkwire.Header{
		Op: linkwire.OpStage, Run: "run-77", Generation: 1, Create: "create0000000002", Dirs: []string{"var/lib/state"},
		Checkout: checkout, State: linkwire.ImageOf(int64(len(state)), sha256.Sum256(state)), Blocks: artifact.BlockSize,
	}
	for _, own := range []bool{false, true} {
		e := newTeamEndWith(t, nil, func(s *teamend.Stage) { s.Blocks = own })
		if err := e.b.Limit(); err != nil {
			t.Fatal(err)
		}
		e.b.Sessions().LocalReady(true)
		e.b.Residents().BindStages(filepath.Join(e.b.Dir(), "staged"), func(context.Context, hostvm.Binding) error { return nil })
		send := func(disk []byte) (ch ssh.Channel, sent int) {
			t.Helper()
			ch = e.open(t, linkwire.StageStream)
			if err := linkwire.WriteHeader(ch, header); err != nil {
				t.Fatal(err)
			}
			w := &counted{Writer: ch}
			if err := linkwire.SendBlocks(w, bytes.NewReader(disk), int64(len(disk)), nil); err != nil && own {
				t.Fatal(err)
			}
			return ch, w.n
		}
		ch, sent := send(state)
		received := answered(t, ch)
		if !own {
			if asked, _ := e.room.booked(); received != linkwire.Refused || len(asked) != 0 {
				t.Fatalf("a shared machine answered blocks %q and booked %d", received, asked)
			}
			continue
		}
		if received != linkwire.Taken || sent > artifact.BlockSize/100 {
			t.Fatalf("a disk of %d bytes that is nearly all zero took %d and was answered %q", len(state), sent, received)
		}
		if err := linkwire.WriteLine(ch, linkwire.Commit); err != nil {
			t.Fatal(err)
		}
		if kept := answered(t, ch); kept != linkwire.Taken || !bytes.Equal(e.disks.state, state) {
			t.Fatalf("the commit was answered %q with %d bytes staged; want the disk as it was", kept, len(e.disks.state))
		}
		other := bytes.Clone(state)
		other[0] = 1
		header.Create = "create0000000003"
		ch, _ = send(other)
		received = answered(t, ch)
		if asked, _ := e.room.booked(); received != linkwire.Refused || len(asked) != 4 || e.disks.staged() != 1 {
			t.Fatalf("a disk of another digest was answered %q, with %d booked and %d staged", received, asked, e.disks.staged())
		}
	}
}
