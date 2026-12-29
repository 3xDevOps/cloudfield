//go:build linux

package sshd_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The test carries a create's statement and the mark of a first boot
// beside the existing Host.Call, as metadata of that one call. Nothing
// outside this test reads either.
const (
	statementKey = "cloudfield-test-statement"
	firstBootKey = "cloudfield-test-first-boot"
)

// arrival is one call as the host end received it.
type arrival struct {
	op, statement string
	firstBoot     bool
}

// hostEnd answers the calls of the down channel and keeps what came with
// each.
type hostEnd struct {
	hostpb.UnimplementedHostServer
	mu   sync.Mutex
	seen []arrival
}

func (h *hostEnd) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	a := arrival{op: req.GetOpId(), statement: strings.Join(md.Get(statementKey), "|"), firstBoot: len(md.Get(firstBootKey)) != 0}
	h.mu.Lock()
	h.seen = append(h.seen, a)
	h.mu.Unlock()
	return &hostpb.CallReply{OpId: req.GetOpId()}, nil
}

func (h *hostEnd) arrivals() []arrival {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]arrival(nil), h.seen...)
}

// hostTunnel answers each guest stream with its own payload and then with
// whatever is written to it.
type hostTunnel struct{}

func (hostTunnel) Guest(_ context.Context, nc ssh.NewChannel) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	if _, err = ch.Write(nc.ExtraData()); err == nil {
		_, _ = io.Copy(ch, ch)
	}
}

func (hostTunnel) Linked(context.Context, func([]byte) (ssh.Channel, error)) {}

var errStaleConnection = errors.New("the connection this link was admitted on is no longer the host's")

// carrier sends a link's calls on the one connection the link was admitted
// on, and on no later connection of the same host.
type carrier struct{ on *sshd.Greeted }

func (c carrier) call(ctx context.Context, req *hostpb.CallRequest, key, value string) (*hostpb.CallReply, error) {
	if !c.on.Current() {
		return nil, errStaleConnection
	}
	return c.on.Calls().Call(metadata.AppendToOutgoingContext(ctx, key, value), req)
}

func (c carrier) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return c.call(ctx, req, statementKey, statement)
}

func (c carrier) FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return c.call(ctx, req, firstBootKey, "1")
}

// memory keeps the Reader's state for the length of the test.
type memory struct {
	st    workeradmission.State
	found bool
}

func (m *memory) Load() (workeradmission.State, bool, error) { return m.st, m.found, nil }
func (m *memory) Save(st workeradmission.State) error {
	m.st, m.found = st, true
	return nil
}

func ed25519Key(t *testing.T, key ssh.PublicKey) ed25519.PublicKey {
	t.Helper()
	held, ok := key.(ssh.CryptoPublicKey)
	if !ok {
		t.Fatalf("a %s key is no Ed25519 key", key.Type())
	}
	public, ok := held.CryptoPublicKey().(ed25519.PublicKey)
	if !ok {
		t.Fatalf("a %s key is no Ed25519 key", key.Type())
	}
	return public
}

// greeted waits for a connection of host that said Hello and has its down
// channel, other than not.
func greeted(t *testing.T, env *sshd.AdmissionEnv, host domain.HostID, not *sshd.Greeted) *sshd.Greeted {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if g := env.Greeted(host); g != nil && !g.Same(not) {
			return g
		}
		if time.Now().After(deadline) {
			t.Fatal("the host did not link again")
		}
	}
}

// A host that joined with a code and is linked with the key its record
// pins carries a team's creates only once Links admitted that very
// connection, with each statement on its own call. Typed synthetic
// evidence stands in for the signed view and its reader.
func TestWorkerAdmissionOnAPinnedLink(t *testing.T) {
	t.Parallel()
	env := sshd.NewAdmissionEnv(t)
	dir := t.TempDir()
	joined, err := hostlink.Join(t.Context(), dir, env.Addr(), env.JoinCode(t), "", false)
	if err != nil || joined.HelloErr != nil {
		t.Fatalf("join = %v, hello %v", err, joined.HelloErr)
	}
	host, pinned := env.TurnOn(t)
	link, err := hostlink.ReadLink(dir)
	if err != nil || link.ServerID != edgeproto.ServerID(env.HostKey()) || link.HostID != string(host) {
		t.Fatalf("the host's record of its link %+v, %v: not this server's key and host id", link, err)
	}
	end := &hostEnd{}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Calls: end, Tunnel: hostTunnel{}}) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
	})

	identity := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	now := time.Now()
	scope := workeradmission.Scope{
		Operator: "op", Cell: "cell-1", Team: "taaaaaaaaaaaa",
		ControllerKey: placementv1.ControllerName(ed25519Key(t, env.HostKey())), Epoch: 3,
	}
	row := workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 1, OrderRef: strings.Repeat("ab", 32)}
	reader, err := workeradmission.New(workeradmission.Config{
		Scope: scope, Reader: "reader-1", Store: &memory{}, Rand: rand.Reader, RequestTimeout: time.Minute,
		Now: time.Now, Denied: func(string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	links, err := workeradmission.NewLinks[carrier](workeradmission.LinksConfig{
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
	certificate := func(key ed25519.PublicKey) string {
		payload, sealErr := json.Marshal(fleetv1.MachineCertificate{
			Version: fleetv1.Version, Operator: scope.Operator, CellID: scope.Cell, WorkerID: row.Worker,
			PublicKey: placementv1.ControllerName(key), Classes: []string{},
			IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour)),
		})
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		doc, sealErr := signed.Seal(identity, signed.MachineCertificate, payload)
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		return doc
	}
	presented := workeradmission.Presented{
		PeerKey: ed25519Key(t, pinned), MachineCertificate: certificate(ed25519Key(t, pinned)),
		OrderAction: row.Action, OrderRef: row.OrderRef, OrderEpoch: row.OrderEpoch, OrderSeq: row.OrderSeq,
	}
	// admit opens the link of one greeted connection and aborts the
	// connection when it is refused.
	admit := func(on *sshd.Greeted, p workeradmission.Presented) error {
		_, openErr := links.Open(p, carrier{on}, on.Abort)
		if openErr != nil {
			on.Abort()
		}
		return openErr
	}
	calls := workeradmission.Creates(links, scope, row)
	send := func(op, statement string) error {
		callCtx, done := context.WithTimeout(ctx, 30*time.Second)
		defer done()
		reply, sendErr := calls.Create(callCtx, statement, &hostpb.CallRequest{OpId: op})
		if sendErr == nil && reply.GetOpId() != op {
			sendErr = fmt.Errorf("the answer to %s is for %q", op, reply.GetOpId())
		}
		return sendErr
	}

	// Linked and greeted, with no view read: nothing is admitted and no
	// call goes out.
	first := greeted(t, env, host, nil)
	if err = send("early", "statement-early"); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a create before any admission = %v", err)
	}
	if err = admit(first, presented); !errors.Is(err, workeradmission.ErrNoLiveRead) {
		t.Fatalf("admission before a current view = %v", err)
	}
	second := greeted(t, env, host, first)
	if first.Current() {
		t.Fatal("the refused connection is still the host's")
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

	// Evidence that does not fit the connection or the view is refused,
	// and each refusal ends that connection.
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongKey := presented
	wrongKey.MachineCertificate = certificate(other)
	if err = admit(second, wrongKey); !errors.Is(err, workeradmission.ErrEvidence) {
		t.Fatalf("admission with a certificate for another key = %v", err)
	}
	third := greeted(t, env, host, second)
	wrongOrder := presented
	wrongOrder.OrderSeq = 2
	if err = admit(third, wrongOrder); !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("admission under another order = %v", err)
	}
	fourth := greeted(t, env, host, third)
	if got := end.arrivals(); len(got) != 0 {
		t.Fatalf("calls reached the host before any admission: %+v", got)
	}

	// Admitted: concurrent creates each arrive with their own statement,
	// and a first boot with its mark and none.
	if err = admit(fourth, presented); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op := fmt.Sprintf("op-%d", i)
			if sendErr := send(op, "statement-"+op); sendErr != nil {
				t.Errorf("create %s: %v", op, sendErr)
			}
		}()
	}
	wg.Wait()
	bootCtx, done := context.WithTimeout(ctx, 30*time.Second)
	defer done()
	if _, err = calls.FirstBoot(bootCtx, &hostpb.CallRequest{OpId: "boot-1"}); err != nil {
		t.Fatal(err)
	}
	got := end.arrivals()
	if len(got) != 9 {
		t.Fatalf("the host received %d calls, want 9: %+v", len(got), got)
	}
	for _, a := range got {
		switch {
		case a.op == "boot-1" && a.firstBoot && a.statement == "":
		case strings.HasPrefix(a.op, "op-") && !a.firstBoot && a.statement == "statement-"+a.op:
		default:
			t.Errorf("a call arrived with what belongs to another: %+v", a)
		}
	}

	// A stream goes out on the admitted link's own connection and comes
	// back from the host end.
	admitted, _, err := links.ForResident(scope, row.Worker)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := admitted.Conn.on.OpenGuest([]byte("stream-1 "))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Write([]byte("bytes")); err != nil {
		t.Fatal(err)
	}
	echoed := make([]byte, len("stream-1 bytes"))
	if _, err = io.ReadFull(stream, echoed); err != nil || string(echoed) != "stream-1 bytes" {
		t.Fatalf("the stream brought back %q, %v", echoed, err)
	}
	_ = stream.Close()

	// The host links again with the same key. The link admitted on the
	// earlier connection carries nothing to the new one.
	fourth.Abort()
	fifth := greeted(t, env, host, fourth)
	if err = send("stale", "statement-stale"); !errors.Is(err, errStaleConnection) {
		t.Fatalf("a create on the link of an earlier connection = %v", err)
	}
	if n := len(end.arrivals()); n != 9 {
		t.Fatalf("the host received %d calls after one was refused", n)
	}
	if _, err = fourth.OpenGuest([]byte("stream-2")); !errors.Is(err, sshd.ErrHostNotLinked) {
		t.Fatalf("a stream on an earlier connection = %v", err)
	}
	if err = admit(fifth, presented); err != nil {
		t.Fatal(err)
	}
	if err = send("again", "statement-again"); err != nil {
		t.Fatal(err)
	}
	if got = end.arrivals(); len(got) != 10 || got[9] != (arrival{op: "again", statement: "statement-again"}) {
		t.Fatalf("after admission on the new connection: %+v", got)
	}

	// Withdrawn with cover for what it holds, the worker takes no create
	// and nothing that prepares one, and its link stays for what it holds.
	withdrawn := row
	withdrawn.Action, withdrawn.OrderSeq, withdrawn.OrderRef, withdrawn.ResidentOnly = workeradmission.Withdraw, 2, strings.Repeat("cd", 32), true
	if req, err = reader.Begin("channel-2"); err != nil {
		t.Fatal(err)
	}
	view = &workeradmission.View{
		Scope: scope, Head: workeradmission.Head{Revision: 2, Issuance: 2, Digest: [32]byte{2}},
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), Complete: true, Workers: []workeradmission.Entry{withdrawn},
	}
	err = reader.Apply(workeradmission.Response{
		Channel: req.Channel, Peer: "reader-1", Nonce: req.Nonce, Scope: scope, Kind: workeradmission.Current, Head: view.Head, View: view,
	})
	links.Review()
	if err != nil {
		t.Fatal(err)
	}
	if err = send("late", "statement-late"); !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("a create for a withdrawn worker = %v", err)
	}
	if _, err = links.ForCreate(scope, row); !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("the gate of a new placement for a withdrawn worker = %v", err)
	}
	admitted, residentOnly, err := links.ForResident(scope, row.Worker)
	if err != nil || !residentOnly || !admitted.Conn.on.Same(fifth) || len(end.arrivals()) != 10 {
		t.Fatalf("the link of a withdrawn worker: %v, resident-only %v, %d calls at the host", err, residentOnly, len(end.arrivals()))
	}
}
