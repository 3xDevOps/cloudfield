package edgeagent

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const waitFor = 5 * time.Second

// fakeEdge is an edge that enrolls servers with the real protocol and
// hands each enrolled control connection and data socket to the test.
type fakeEdge struct {
	t        *testing.T
	srv      *httptest.Server
	origin   string
	priv     ed25519.PrivateKey
	pub      ed25519.PublicKey
	state    string
	controls chan *edgeControl
	data     chan *websocket.Conn
	hellos   chan edgeproto.Hello
	// relayOrigins and regionalRelays are Ready's.
	relayOrigins, regionalRelays []string
	// infoDelay is how long the edge takes to answer its info, so a server
	// measuring it chooses a regional relay that answers faster.
	infoDelay time.Duration
	// refuseBadSignatures closes a connection whose enrollment signature
	// does not verify with a policy violation, as a relay does, instead of
	// failing the test.
	refuseBadSignatures bool
	// dropBadSignatures drops such a connection without a close frame;
	// refusal, when set, refuses every enrollment with it as the relay's
	// close reason.
	dropBadSignatures bool
	refusal           string
	// readyKey, when set, is the edge key the ready names instead of pub;
	// rawReady, when set, is sent instead of the ready.
	readyKey ed25519.PublicKey
	rawReady string
	// unchecked writes the ready without the encoder's checks, as a later
	// edge's ready with notices this build does not know; noticesJSON,
	// when set, is the raw text of its notices members instead.
	unchecked   bool
	noticesJSON string
	// afterReady is written right after the ready, on the same connection.
	afterReady []edgeproto.Message
	// signFrames sends the ready and every later message signed to a
	// server whose hello asks for it; signReady, when set, signs the
	// ready's frame in place of the edge.
	signFrames bool
	signReady  func(f frameSigner, frame []byte) ([]byte, error)
	// askSigned asks the server, in the ready, to sign its messages.
	askSigned bool
	// leaveClose is the close an Unenroll gets, the relay's close of an
	// applied leave when unset; silentLeave leaves the connection open.
	leaveClose  *websocket.CloseError
	silentLeave bool

	mu      sync.Mutex
	tickets map[string]string
	// version, when set, replaces edgeproto.Version in the challenge.
	version int
	// notices, when set, gives each ready its Notices and their
	// signature, from the hello's notice nonce.
	notices func(serverID string, nonce []byte) ([]edgeproto.Notice, []byte)
}

type edgeControl struct {
	t        *testing.T
	c        *websocket.Conn
	serverID string
	msgs     chan edgeproto.Message
	// signer is set on a connection the edge signs: send signs each
	// message as number seq, then counts it.
	signer *frameSigner
	seq    uint64
	// from checks the server's messages on a connection whose ready asked
	// it to sign them.
	from *serverFrames
}

// frameSigner signs frames as the edge does for one enrollment.
type frameSigner struct {
	key              ed25519.PrivateKey
	serverID, origin string
	nonce            []byte
	protocol         int
}

func (f frameSigner) sign(seq uint64, frame []byte) ([]byte, error) {
	return edgeproto.SignFrame(f.key, f.serverID, f.origin, f.nonce, f.protocol, seq, frame)
}

func newFakeEdge(t *testing.T) *fakeEdge {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return newFakeEdgeWithKey(t, priv)
}

// newFakeEdgeWithKey is an edge that signs with priv, on an origin of its
// own: another host name of the edge holding priv.
func newFakeEdgeWithKey(t *testing.T, priv ed25519.PrivateKey) *fakeEdge {
	t.Helper()
	pub := priv.Public().(ed25519.PublicKey)
	e := &fakeEdge{
		t: t, priv: priv, pub: pub, state: edgeproto.StateUnclaimed,
		controls: make(chan *edgeControl, 64),
		data:     make(chan *websocket.Conn, 8),
		hellos:   make(chan edgeproto.Hello, 64),
		tickets:  map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(edgeproto.PathServerControl, e.control)
	mux.HandleFunc(edgeproto.PathServerData, e.dataSocket)
	mux.HandleFunc(edgeproto.PathEdgeInfo, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(e.infoDelay)
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: e.origin, Key: e.pub,
			Fingerprint: edgeproto.EdgeKeyFingerprint(e.pub), Version: edgeproto.Version, MinVersion: edgeproto.MinVersion})
	})
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	var err error
	e.origin, err = edgeproto.Origin(e.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *fakeEdge) control(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		e.t.Error(err)
		return
	}
	defer c.CloseNow() //nolint:errcheck // test edge
	ctx := context.Background()
	nonce := make([]byte, edgeproto.NonceSize)
	_, _ = rand.Read(nonce)
	e.mu.Lock()
	version := cmp.Or(e.version, edgeproto.Version)
	e.mu.Unlock()
	challenge, err := edgeproto.EncodeControl(edgeproto.Challenge{Version: version, Nonce: nonce, Origin: e.origin})
	if err != nil {
		e.t.Error(err)
		return
	}
	_ = c.Write(ctx, websocket.MessageText, challenge)
	_, data, err := c.Read(ctx)
	if err != nil {
		return
	}
	m, err := edgeproto.DecodeControl(data)
	if err != nil {
		e.t.Errorf("hello: %v", err)
		return
	}
	hello := m.(edgeproto.Hello)
	select {
	case e.hellos <- hello:
	default:
	}
	key, err := hello.PublicKey()
	if err != nil {
		e.t.Error(err)
		return
	}
	id, err := edgeproto.VerifyEnrollment(key, e.origin, nonce, hello.Signature)
	if err != nil {
		if !e.refuseBadSignatures {
			e.t.Errorf("enrollment signature: %v", err)
		}
		if !e.dropBadSignatures {
			_ = c.Close(websocket.StatusPolicyViolation, err.Error())
		}
		return
	}
	e.mu.Lock()
	refusal := e.refusal
	e.mu.Unlock()
	if refusal != "" {
		_ = c.Close(websocket.StatusPolicyViolation, refusal)
		return
	}
	e.mu.Lock()
	notices := e.notices
	e.mu.Unlock()
	ready := edgeproto.Ready{ServerID: id, State: e.state, EdgeKey: e.pub, RelayOrigins: e.relayOrigins, RegionalRelays: e.regionalRelays,
		SignFrames: e.askSigned}
	if e.readyKey != nil {
		ready.EdgeKey = e.readyKey
	}
	if e.rawReady != "" {
		_ = c.Write(ctx, websocket.MessageText, []byte(e.rawReady))
		_, _, _ = c.Read(ctx)
		return
	}
	if notices != nil {
		ready.Notices.Sent, ready.NoticesSignature = notices(id, hello.NoticeNonce)
	}
	ec := &edgeControl{t: e.t, c: c, serverID: id, msgs: make(chan edgeproto.Message, 64)}
	helloData := data
	var readyData []byte
	if e.signFrames && hello.SignFrames && len(hello.NoticeNonce) == edgeproto.NonceSize {
		ec.signer = &frameSigner{key: e.priv, serverID: id, origin: e.origin, nonce: hello.NoticeNonce, protocol: min(hello.Version, version)}
		frame, err := edgeproto.EncodeControl(ready)
		if err != nil {
			e.t.Error(err)
			return
		}
		sign := e.signReady
		if sign == nil {
			sign = func(f frameSigner, frame []byte) ([]byte, error) { return f.sign(0, frame) }
		}
		env, err := sign(*ec.signer, frame)
		if err != nil {
			e.t.Error(err)
			return
		}
		ec.seq = 1
		readyData = env
		_ = c.Write(ctx, websocket.MessageText, env)
	} else if e.unchecked {
		sent := ready.Notices.Sent
		ready.Notices = edgeproto.Notices{}
		body, err := json.Marshal(ready)
		if err != nil {
			e.t.Error(err)
			return
		}
		members, err := json.Marshal(sent)
		if err != nil {
			e.t.Error(err)
			return
		}
		head := `{"type":"ready",`
		if e.noticesJSON != "" {
			head += e.noticesJSON + ","
		} else if len(sent) > 0 {
			head += `"notices":` + string(members) + ","
		}
		_ = c.Write(ctx, websocket.MessageText, append([]byte(head), body[1:]...))
	} else {
		plain, err := edgeproto.EncodeControl(ready)
		if err != nil {
			e.t.Error(err)
			return
		}
		readyData = plain
		_ = c.Write(ctx, websocket.MessageText, plain)
	}
	if ready.SignFrames {
		ec.from = &serverFrames{key: key, origin: e.origin, nonce: nonce, protocol: min(hello.Version, version),
			transcript: edgeproto.ServerFrameTranscript(challenge, helloData, readyData)}
	}
	for _, m := range e.afterReady {
		ec.send(m)
	}
	select {
	case e.controls <- ec:
	default:
		return
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			close(ec.msgs)
			return
		}
		if data, err = ec.from.read(data); err != nil {
			e.t.Error(err)
			continue
		}
		m, err := edgeproto.DecodeControl(data)
		if err != nil {
			e.t.Errorf("server sent an invalid message: %v", err)
			continue
		}
		select {
		case ec.msgs <- m:
		default:
		}
		if _, ok := m.(edgeproto.Unenroll); ok && !e.silentLeave {
			answer := websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "server is no longer enrolled at this edge"}
			if e.leaveClose != nil {
				answer = *e.leaveClose
			}
			_ = c.Close(answer.Code, answer.Reason)
		}
	}
}

func (e *fakeEdge) dataSocket(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	ticket, ok := e.tickets[r.PathValue("conn_id")]
	e.mu.Unlock()
	if !ok || r.Header.Get("Authorization") != "Bearer "+ticket {
		http.Error(w, `{"error":"bad ticket"}`, http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		e.t.Error(err)
		return
	}
	select {
	case e.data <- c:
	default:
		_ = c.CloseNow()
	}
}

// open sends an ssh open for a fresh ticket.
func (e *fakeEdge) open(ec *edgeControl, connID, grant string) {
	e.openKind(ec, edgeproto.KindSSH, connID, grant)
}

// openKind sends an open of kind for a fresh ticket.
func (e *fakeEdge) openKind(ec *edgeControl, kind, connID, grant string) {
	ticket := edgeproto.NewToken()
	e.mu.Lock()
	e.tickets[connID] = ticket
	e.mu.Unlock()
	ec.send(edgeproto.Open{ConnID: connID, Ticket: ticket, Kind: kind, Grant: grant, ClientAddr: "192.0.2.10:4242"})
}

func (e *fakeEdge) nextControl(t *testing.T) *edgeControl {
	t.Helper()
	select {
	case ec := <-e.controls:
		return ec
	case <-time.After(waitFor):
		t.Fatal("server did not enroll")
		return nil
	}
}

func (e *fakeEdge) nextData(t *testing.T) *websocket.Conn {
	t.Helper()
	select {
	case c := <-e.data:
		return c
	case <-time.After(waitFor):
		t.Fatal("server did not attach a data socket")
		return nil
	}
}

func (e *fakeEdge) grant(t *testing.T, g edgeproto.Grant) string {
	t.Helper()
	signed, err := edgeproto.SignGrant(e.priv, g)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func writeMsg(t *testing.T, c *websocket.Conn, m edgeproto.Message) {
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		t.Error(err)
		return
	}
	_ = c.Write(context.Background(), websocket.MessageText, data)
}

func (ec *edgeControl) send(m edgeproto.Message) {
	if ec.signer == nil {
		writeMsg(ec.t, ec.c, m)
		return
	}
	frame, err := edgeproto.EncodeControl(m)
	if err != nil {
		ec.t.Error(err)
		return
	}
	env, err := ec.signer.sign(ec.seq, frame)
	if err != nil {
		ec.t.Error(err)
		return
	}
	ec.seq++
	ec.write(env)
}

// write sends data as it is.
func (ec *edgeControl) write(data []byte) {
	_ = ec.c.Write(context.Background(), websocket.MessageText, data)
}

// expect returns the next message of type T, skipping pings and
// directory pushes the test is not asking for.
func expect[T edgeproto.Message](t *testing.T, ec *edgeControl) T {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		select {
		case m, ok := <-ec.msgs:
			if !ok {
				var zero T
				t.Fatalf("control connection closed while waiting for %T", zero)
			}
			if v, ok := m.(T); ok {
				return v
			}
		case <-deadline:
			var zero T
			t.Fatalf("no %T from the server", zero)
		}
	}
}

type fakeSSH struct {
	mu      sync.Mutex
	entries []edgeproto.DirectoryEntry
	changed chan struct{}
	served  chan edgeproto.Grant
	// claims receives each claim connection; the test answers it.
	claims  chan fakeClaim
	deleted chan edgeproto.AccountDeleted
	// deleteErr is what EdgeAccountDeleted returns.
	deleteErr error
	// dirErr is what EdgeDirectory returns.
	dirErr error
}

// fakeClaim is one claim connection: the test calls attempt with the code
// the client would present.
type fakeClaim struct {
	grant   edgeproto.Grant
	attempt func(code string, claim func(admin string, admit func() error) error) error
	done    chan struct{}
}

func newFakeSSH() *fakeSSH {
	return &fakeSSH{
		changed: make(chan struct{}, 1),
		served:  make(chan edgeproto.Grant, 8),
		claims:  make(chan fakeClaim, 8),
		deleted: make(chan edgeproto.AccountDeleted, 8),
	}
}

func (f *fakeSSH) ServeEdgeConn(_ context.Context, nc net.Conn, g edgeproto.Grant) {
	f.served <- g
	_, _ = io.Copy(nc, nc)
}

func (f *fakeSSH) ServeEdgeClaim(_ context.Context, _ net.Conn, g edgeproto.Grant, attempt func(string, func(string, func() error) error) error) {
	c := fakeClaim{grant: g, attempt: attempt, done: make(chan struct{})}
	f.claims <- c
	<-c.done
}

func (f *fakeSSH) EdgeAccountDeleted(_ context.Context, provider, subject string) error {
	f.deleted <- edgeproto.AccountDeleted{Provider: provider, Subject: subject}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleteErr
}

func (f *fakeSSH) EdgeDirectory(context.Context) ([]edgeproto.DirectoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.entries, f.dirErr
}

func (f *fakeSSH) EdgeDirectoryChanged() <-chan struct{} { return f.changed }

func (f *fakeSSH) setDirectory(entries []edgeproto.DirectoryEntry) {
	f.mu.Lock()
	f.entries = entries
	f.mu.Unlock()
	f.changed <- struct{}{}
}

func newHostKey(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func newAgent(t *testing.T, edgeURL, dataDir string, sshd SSH) *Agent {
	t.Helper()
	return newAgentWith(t, Config{EdgeURL: edgeURL, DataDir: dataDir, SSH: sshd})
}

func newAgentWith(t *testing.T, cfg Config) *Agent {
	t.Helper()
	cfg.HostKey = newHostKey(t)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.minBackoff, a.maxBackoff = 10*time.Millisecond, 50*time.Millisecond
	return a
}

// run starts a.Run and stops it when the test ends, before the edge
// closes.
func run(t *testing.T, a *Agent) (stop func(), done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		a.Run(ctx)
	}()
	stop = func() {
		cancel()
		select {
		case <-ch:
		case <-time.After(waitFor):
			t.Error("Run did not return after cancel")
		}
	}
	t.Cleanup(stop)
	return stop, ch
}

func TestEnrollPinsEdgeKeyPrivately(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	a := newAgent(t, edge.srv.URL, dir, newFakeSSH())
	run(t, a)
	ec := edge.nextControl(t)
	if ec.serverID != a.serverID {
		t.Fatalf("edge derived %s, agent is %s", ec.serverID, a.serverID)
	}
	expect[edgeproto.Directory](t, ec)
	pinned, err := a.state.PinnedKey()
	if err != nil || !pinned.Equal(edge.pub) {
		t.Fatalf("pinned %x, %v; want the edge key", pinned, err)
	}
	for path, want := range map[string]os.FileMode{StateDir(dir): 0o700, a.state.dir: 0o700, a.state.path(pinFile): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode %o, want %o", path, got, want)
		}
	}
}

func TestChangedEdgeKeyIsRefused(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := trustKey(OpenState(dir), old); err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, edge.srv.URL, dir, newFakeSSH())
	run(t, a)
	ec := edge.nextControl(t)
	for m := range ec.msgs {
		t.Errorf("server sent %T to an edge whose key changed", m)
	}
	st := waitStatus(t, a.state, func(st Status) bool { return strings.Contains(st.Error, "edge key changed") })
	for _, want := range []string{edgeproto.EdgeKeyFingerprint(old), edgeproto.EdgeKeyFingerprint(edge.pub), "cloudfield-server edge trust"} {
		if !strings.Contains(st.Error, want) {
			t.Errorf("refusal %q does not name %s", st.Error, want)
		}
	}
	if pinned, _ := a.state.PinnedKey(); !pinned.Equal(old) {
		t.Error("a changed edge key replaced the pin")
	}
}

// A server whose only pin is in the per-origin directory of an earlier
// development build refuses to pin the key the edge presents, and names
// the file and both ways out. `edge trust` pinning a key resolves it.
func TestEarlierLayoutPinIsNotSilentlyReplaced(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	earlier := filepath.Join(StateDir(dir), "https_edge.example.test")
	if err := trustKey(&State{dir: earlier}, old); err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, edge.srv.URL, dir, newFakeSSH())
	stop, _ := run(t, a)
	ec := edge.nextControl(t)
	for m := range ec.msgs {
		t.Errorf("server sent %T while an earlier pin is unread", m)
	}
	st := waitStatus(t, a.state, func(st Status) bool { return strings.Contains(st.Error, "earlier development build") })
	for _, want := range []string{filepath.Join(earlier, pinFile), "sudo cloudfield-server edge trust", "sudo rm -r " + earlier} {
		if !strings.Contains(st.Error, want) {
			t.Errorf("refusal %q does not name %s", st.Error, want)
		}
	}
	if pinned, err := a.state.PinnedKey(); pinned != nil || err != nil {
		t.Fatalf("pinned %x, %v; want nothing pinned", pinned, err)
	}
	stop()
	for len(edge.controls) > 0 {
		<-edge.controls
	}

	if err := trustKey(a.state, edge.pub); err != nil {
		t.Fatal(err)
	}
	a = newAgent(t, edge.srv.URL, dir, newFakeSSH())
	run(t, a)
	expect[edgeproto.Directory](t, edge.nextControl(t))
}

// setOwner records owner at the edge holding key, as a claim there did.
func setOwner(t *testing.T, s *State, key ed25519.PublicKey, owner edgeproto.Account) {
	t.Helper()
	if err := trustKey(s, key); err != nil {
		t.Fatal(err)
	}
	if err := s.writeOwner(owner); err != nil {
		t.Fatal(err)
	}
}

// The pin and the owner follow the edge's key, not its host name: a new
// host name of the same edge keeps both, and an edge with another key is
// refused until `aether-server edge trust` pins it, then starts without an
// owner and tells an edge recording one that the server is ownerless.
// Pinning the first key again finds its owner.
func TestPinAndOwnerFollowTheEdgeKey(t *testing.T) {
	first := newFakeEdge(t)
	first.state = edgeproto.StateClaimed
	renamed := newFakeEdgeWithKey(t, first.priv)
	renamed.state = edgeproto.StateClaimed
	other := newFakeEdge(t)
	other.state = edgeproto.StateClaimed
	dir := t.TempDir()
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
	state := OpenState(dir)
	setOwner(t, state, first.pub, owner)
	// The owner is a member, so the server stays claimed.
	sshd := newFakeSSH()
	sshd.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: owner.Provider, Subject: owner.Subject, Role: "admin"}}
	// enroll runs the server with edge until it pushed its directory, and
	// returns whether it reported itself ownerless before that.
	enroll := func(edge *fakeEdge) (ownerless bool) {
		t.Helper()
		a := newAgent(t, edge.srv.URL, dir, sshd)
		stop, _ := run(t, a)
		defer stop()
		ec := edge.nextControl(t)
		for m := range ec.msgs {
			switch m.(type) {
			case edgeproto.Ownerless:
				ownerless = true
			case edgeproto.Directory:
				return ownerless
			}
		}
		t.Fatal("control connection closed before the directory")
		return false
	}

	if enroll(renamed) {
		t.Fatal("the server reported itself ownerless to its edge under a new host name")
	}
	if pinned, err := state.PinnedKey(); err != nil || !pinned.Equal(first.pub) {
		t.Fatalf("pin under the new host name = %x, %v; want the edge's key", pinned, err)
	}
	if got, err := state.Owner(); err != nil || got == nil || *got != owner {
		t.Fatalf("owner under the new host name = %+v, %v; want %+v", got, err, owner)
	}

	a := newAgent(t, other.srv.URL, dir, sshd)
	stop, _ := run(t, a)
	waitStatus(t, state, func(st Status) bool { return strings.Contains(st.Error, "edge key changed") })
	stop()
	for len(other.controls) > 0 {
		<-other.controls
	}
	if pinned, _ := state.PinnedKey(); !pinned.Equal(first.pub) {
		t.Fatal("an edge with another key replaced the pin")
	}
	if err := trustKey(state, other.pub); err != nil {
		t.Fatal(err)
	}
	if got, err := state.Owner(); got != nil || err != nil {
		t.Fatalf("owner with another edge key = %+v, %v; want none", got, err)
	}
	if !enroll(other) {
		t.Fatal("the server did not tell an edge recording an owner it lacks that it is ownerless")
	}

	if err := trustKey(state, first.pub); err != nil {
		t.Fatal(err)
	}
	if got, err := state.Owner(); err != nil || got == nil || *got != owner {
		t.Fatalf("owner with the first key pinned again = %+v, %v; want %+v", got, err, owner)
	}
}

func waitStatus(t *testing.T, s *State, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		st, _, err := s.Status()
		if err != nil {
			t.Fatal(err)
		}
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never matched; last %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestHeartbeatFollowsAnsweredPings checks that only the edge answering
// a ping refreshes the heartbeat, so an edge that holds the connection
// open but stops answering leaves a status Stale reports.
func TestHeartbeatFollowsAnsweredPings(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.pingInterval = 20 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	first := waitStatus(t, a.state, func(st Status) bool { return st.Connected })
	if first.PID != os.Getpid() || first.Heartbeat.Before(first.Since) || first.Stale(time.Now()) != nil {
		t.Fatalf("status at enrollment %+v, stale: %v", first, first.Stale(time.Now()))
	}
	expect[edgeproto.Ping](t, ec)
	ec.send(edgeproto.Pong{})
	answered := waitStatus(t, a.state, func(st Status) bool { return st.Heartbeat.After(first.Heartbeat) })
	if !answered.Connected || !answered.Since.Equal(first.Since) {
		t.Fatalf("status after a pong %+v", answered)
	}
	expect[edgeproto.Ping](t, ec)
	expect[edgeproto.Ping](t, ec)
	if st, _, err := a.state.Status(); err != nil || !st.Heartbeat.Equal(answered.Heartbeat) {
		t.Fatalf("heartbeat moved without a pong: %+v, %v", st, err)
	}
	if err := answered.Stale(answered.Heartbeat.Add(HeartbeatMaxAge + time.Second)); err == nil || !strings.Contains(err.Error(), "no answer from the edge") {
		t.Fatalf("Stale after HeartbeatMaxAge without a pong = %v", err)
	}
}

func TestReconnectsAfterEdgeDropsAndOnDrain(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	run(t, a)
	_ = edge.nextControl(t).c.CloseNow()
	edge.nextControl(t).send(edgeproto.Drain{})
	edge.nextControl(t)
}

// drainWaits records the server's log until the test ends and returns a
// function that reads the waits the server logged after drains, in order.
// Tests check those rather than the time to the redial, which also holds
// the server's synced writes of its state files.
func drainWaits(t *testing.T) func() []time.Duration {
	t.Helper()
	logs := recordLogs(t)
	return func() []time.Duration {
		logs.mu.Lock()
		msgs := slices.Clone(logs.msgs)
		logs.mu.Unlock()
		var waits []time.Duration
		for _, m := range msgs {
			if s, ok := strings.CutPrefix(m, "edge: edge is restarting (drain); reconnecting in "); ok {
				wait, err := time.ParseDuration(s)
				if err != nil {
					t.Fatal(err)
				}
				waits = append(waits, wait)
			}
		}
		return waits
	}
}

// A drain's hint lengthens the wait past the backoff.
func TestDrainHintSetsTheRedial(t *testing.T) {
	waits := drainWaits(t)
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.maxBackoff = time.Minute
	run(t, a)
	edge.nextControl(t).send(edgeproto.Drain{RetryAfterMS: 300, JitterMS: 100})
	sent := time.Now()
	edge.nextControl(t)
	took, w := time.Since(sent), waits()
	if took < 300*time.Millisecond || len(w) != 1 || w[0] < 300*time.Millisecond || w[0] > 400*time.Millisecond {
		t.Fatalf("redialed %s, waiting %v, after a drain asking for 300ms plus up to 100ms", took, w)
	}
}

// A hint never shortens the wait below the shortest backoff, and one out
// of range is clamped to the longest instead of failing the message or
// parking the server.
func TestDrainHintIsBounded(t *testing.T) {
	waits := drainWaits(t)
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.minBackoff, a.maxBackoff = 300*time.Millisecond, 600*time.Millisecond
	run(t, a)
	drains := []edgeproto.Drain{{JitterMS: 1}, {RetryAfterMS: math.MaxInt64, JitterMS: -1}}
	for _, d := range drains {
		edge.nextControl(t).send(d)
		sent := time.Now()
		ec := edge.nextControl(t)
		if took := time.Since(sent); took < a.minBackoff {
			t.Fatalf("redialed %s after %+v, want %s at least", took, d, a.minBackoff)
		}
		_ = ec.c.CloseNow()
	}
	if w := waits(); len(w) != len(drains) || w[0] < a.minBackoff || w[0] > a.maxBackoff || w[1] != a.maxBackoff {
		t.Fatalf("waited %v after %+v, want one within [%s, %s], then %s", w, drains, a.minBackoff, a.maxBackoff, a.maxBackoff)
	}
}

// Servers an edge restart drops together must not redial in step: even
// the first wait, before any backoff has grown, is spread.
func TestFirstRedialIsJittered(t *testing.T) {
	const agents = 8
	firstGaps := make(chan time.Duration, agents)
	for range agents {
		var (
			mu    sync.Mutex
			dials []time.Time
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			dials = append(dials, time.Now())
			if len(dials) == 2 {
				firstGaps <- dials[1].Sub(dials[0])
			}
			mu.Unlock()
			http.Error(w, "draining", http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		a := newAgent(t, srv.URL, t.TempDir(), newFakeSSH())
		a.minBackoff, a.maxBackoff = 100*time.Millisecond, time.Second
		run(t, a)
	}
	var gaps []time.Duration
	for range agents {
		select {
		case gap := <-firstGaps:
			if gap >= 125*time.Millisecond {
				return
			}
			gaps = append(gaps, gap)
		case <-time.After(waitFor):
			t.Fatal("an agent did not redial")
		}
	}
	t.Fatalf("first redials came %v after the failure; want them spread over [100ms, 200ms)", gaps)
}

// A server the edge refused with edgeproto.RefusalBusy is not stopped:
// like any failed session it logs the edge's reason, redials on its
// backoff, and enrolls once the edge answers.
func TestEdgeBusyRefusalIsRetried(t *testing.T) {
	edge := newFakeEdge(t)
	edge.mu.Lock()
	edge.refusal = string(edgeproto.RefusalBusy)
	edge.mu.Unlock()
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	_, done := run(t, a)
	for range 3 {
		select {
		case <-edge.hellos:
		case <-time.After(waitFor):
			t.Fatal("server did not retry after an edge busy refusal")
		}
	}
	st := waitStatus(t, a.state, func(s Status) bool { return strings.Contains(s.Error, string(edgeproto.RefusalBusy)) })
	select {
	case <-done:
		t.Fatalf("Run returned after an edge busy refusal; status %+v", st)
	default:
	}
	edge.mu.Lock()
	edge.refusal = ""
	edge.mu.Unlock()
	edge.nextControl(t)
}

func TestSilentEdgeIsDroppedAndRedialed(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.pingInterval, a.idleTimeout = time.Hour, 100*time.Millisecond
	run(t, a)
	first := edge.nextControl(t)
	edge.nextControl(t)
	for range first.msgs {
	}
}

func TestRunSurvivesEdgeOutage(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + l.Addr().String()
	_ = l.Close()
	a := newAgent(t, down, t.TempDir(), newFakeSSH())
	_, done := run(t, a)
	waitStatus(t, a.state, func(st Status) bool { return !st.Connected && st.Error != "" })
	select {
	case <-done:
		t.Fatal("Run returned while the edge was down")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestDirectoryPushedOnChange(t *testing.T) {
	edge := newFakeEdge(t)
	sshd := newFakeSSH()
	sshd.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "1", Role: "admin"}}
	a := newAgent(t, edge.srv.URL, t.TempDir(), sshd)
	run(t, a)
	ec := edge.nextControl(t)
	if d := expect[edgeproto.Directory](t, ec); len(d.Entries) != 1 {
		t.Fatalf("first push %+v, want the member", d)
	}
	sshd.setDirectory(append(sshd.entries, edgeproto.DirectoryEntry{
		Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "octo", Role: "member",
		ExpiresAt: time.Now().Add(time.Hour),
	}))
	if d := expect[edgeproto.Directory](t, ec); len(d.Entries) != 2 {
		t.Fatalf("push after change %+v, want member and invitation", d)
	}
}

func TestOwnerForgottenWhenTheEdgeHasNone(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1001", Email: "owner@example.com"})
	a := newAgent(t, edge.srv.URL, dir, newFakeSSH())
	run(t, a)
	edge.nextControl(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := state.Owner()
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("owner %+v kept after an edge answered unclaimed", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnenrollForgetsTheOwner(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"})
	edge.state = edgeproto.StateClaimed
	a := newAgent(t, edge.srv.URL, dir, newFakeSSH())
	run(t, a)
	edge.nextControl(t).send(edgeproto.Unenroll{})
	edge.nextControl(t)
	if owner, err := state.Owner(); owner != nil || err != nil {
		t.Fatalf("owner after unenroll = %+v, %v", owner, err)
	}
}

func TestEdgeStateSurvivesARestart(t *testing.T) {
	edge := newFakeEdge(t)
	edge.state = edgeproto.StateUnclaimed
	cfg := Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: newFakeSSH(), HostKey: newHostKey(t)}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	run(t, a)
	ec := edge.nextControl(t)
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := restarted.EdgeState(); got != edgeproto.StateUnclaimed {
		t.Fatalf("edge state after a restart = %q, want %q", got, edgeproto.StateUnclaimed)
	}
	if got := newAgentWith(t, cfg).EdgeState(); got != "" {
		t.Fatalf("edge state after the host key changed = %q, want none", got)
	}
}

func TestLeaveUnenrollsAndForgetsTheOwner(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"})
	a := newAgent(t, edge.srv.URL, dir, nil)
	if _, _, err := state.IssueClaimCode(a.serverID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if answer, err := a.Leave(context.Background(), waitFor); err != nil || answer != LeaveApplied {
		t.Fatalf("leave = %v, %v; want applied", answer, err)
	}
	expect[edgeproto.Unenroll](t, edge.nextControl(t))
	if owner, _ := state.Owner(); owner != nil {
		t.Error("owner kept after leave")
	}
	if _, ok, _ := state.ClaimCode(); ok {
		t.Error("claim code kept after leave")
	}
}

// Leave reads the edge's answer from the close of its connection: the
// edge removed the server, had already removed it, or kept it, the owner
// and the claim code then kept and the edge's reason returned.
func TestLeaveAnswers(t *testing.T) {
	for _, row := range []struct {
		name     string
		close    websocket.CloseError
		answer   LeaveAnswer
		kept     error
		unsigned bool
	}{
		{"applied", websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "server is no longer enrolled at this edge"}, LeaveApplied, nil, false},
		{"applied by an older edge", websocket.CloseError{Code: websocket.StatusNormalClosure}, LeaveApplied, nil, false},
		{"already removed", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "server is no longer enrolled at this edge"}, LeaveNotListed, nil, false},
		{"replaced", websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "replaced by a newer connection of this server"}, 0, ErrLeaveRefused, false},
		{"not forgotten", websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "relay: forget server s1: database is locked"}, 0, ErrLeaveRefused, false},
		{"not signed", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "leave refused: control messages not signed (sign_frames)"}, 0, ErrLeaveUnsigned, true},
		{"signed since", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "unsigned; signed since 2026-12-01: update the server again, or edge operator: accept-unsigned"}, 0, ErrLeaveRefused, false},
		{"other refusal", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "frame 0: bad signature"}, 0, ErrLeaveRefused, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			edge := newFakeEdge(t)
			edge.leaveClose = &row.close
			dir := t.TempDir()
			state := OpenState(dir)
			owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
			setOwner(t, state, edge.pub, owner)
			a := newAgent(t, edge.srv.URL, dir, nil)
			if _, _, err := state.IssueClaimCode(a.serverID, "", time.Now()); err != nil {
				t.Fatal(err)
			}
			answer, err := a.Leave(context.Background(), waitFor)
			expect[edgeproto.Unenroll](t, edge.nextControl(t))
			got, _ := state.Owner()
			_, code, _ := state.ClaimCode()
			if row.kept == nil {
				if err != nil || answer != row.answer {
					t.Fatalf("leave = %v, %v; want %v", answer, err, row.answer)
				}
				if got != nil || code {
					t.Errorf("owner %+v, claim code %v after a leave the edge removed", got, code)
				}
				return
			}
			if !errors.Is(err, row.kept) || errors.Is(err, ErrLeaveUnsigned) != row.unsigned || !strings.Contains(err.Error(), row.close.Reason) {
				t.Fatalf("leave = %v, want %v with the edge's reason", err, row.kept)
			}
			if got == nil || *got != owner || !code {
				t.Errorf("owner %+v, claim code %v after a leave the edge kept; want both kept", got, code)
			}
		})
	}
}

// A leave whose caller gives up before the edge answers fails and keeps
// the owner and the claim code.
func TestLeaveCancelledKeepsTheOwner(t *testing.T) {
	edge := newFakeEdge(t)
	edge.silentLeave = true
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"})
	a := newAgent(t, edge.srv.URL, dir, nil)
	if _, _, err := state.IssueClaimCode(a.serverID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.Leave(ctx, waitFor)
		done <- err
	}()
	expect[edgeproto.Unenroll](t, edge.nextControl(t))
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("leave = %v, want cancelled", err)
	}
	if got, _ := state.Owner(); got == nil {
		t.Error("owner forgotten after a cancelled leave")
	}
	if _, code, _ := state.ClaimCode(); !code {
		t.Error("claim code removed after a cancelled leave")
	}
}

// An edge that does not answer within the wait gets today's leave: the
// owner is forgotten, and Leave says the edge did not answer.
func TestLeaveTheEdgeDoesNotAnswer(t *testing.T) {
	edge := newFakeEdge(t)
	edge.silentLeave = true
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"})
	a := newAgent(t, edge.srv.URL, dir, nil)
	start := time.Now()
	answer, err := a.Leave(context.Background(), 200*time.Millisecond)
	if err != nil || answer != LeaveUnanswered {
		t.Fatalf("leave = %v, %v; want done and not answered", answer, err)
	}
	if took := time.Since(start); took > waitFor {
		t.Errorf("leave took %s, want about its wait", took)
	}
	expect[edgeproto.Unenroll](t, edge.nextControl(t))
	if owner, _ := state.Owner(); owner != nil {
		t.Error("owner kept after a leave the edge did not answer")
	}
}

// Leave prints each local cleanup error that follows the edge's yes on
// its own line.
func TestLeavePrintsEachCleanupErrorOnItsOwnLine(t *testing.T) {
	edge := newFakeEdge(t)
	dir := t.TempDir()
	state := OpenState(dir)
	setOwner(t, state, edge.pub, edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"})
	a := newAgent(t, edge.srv.URL, dir, nil)
	for _, name := range []string{keyDirFile(edge.pub, edgeStateFile), claimFile} {
		if err := os.MkdirAll(filepath.Join(state.path(name), "kept"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := a.Leave(context.Background(), waitFor)
	expect[edgeproto.Unenroll](t, edge.nextControl(t))
	if err == nil {
		t.Fatal("leave succeeded with the edge state and claim code paths unwritable")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], edgeStateFile) || !strings.Contains(lines[1], claimFile) {
		t.Errorf("leave: %q; want the edge state error and the claim code error on two lines", err)
	}
}

func TestFetchEdgeInfo(t *testing.T) {
	edge := newFakeEdge(t)
	info, err := FetchEdgeInfo(context.Background(), edge.srv.URL)
	if err != nil || !info.Key.Equal(edge.pub) {
		t.Fatalf("FetchEdgeInfo = %+v, %v", info, err)
	}
}

// An edge whose stated fingerprint is not its key's is refused rather
// than shown to the person asked to compare fingerprints.
func TestFetchEdgeInfoRefusesAnInconsistentAnswer(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: "https://auth.example.test", Key: pub,
			Fingerprint: edgeproto.EdgeKeyFingerprint(other), Version: 1, MinVersion: 1})
	}))
	t.Cleanup(srv.Close)
	if _, err := FetchEdgeInfo(context.Background(), srv.URL); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("FetchEdgeInfo of a mismatched fingerprint = %v, want refused", err)
	}
}

func TestHelloAnnouncesThePolicy(t *testing.T) {
	for configured, want := range map[edgeproto.AccessPolicy]edgeproto.AccessPolicy{
		"":                              edgeproto.PolicyApprovedDevices,
		edgeproto.PolicyAccount:         edgeproto.PolicyAccount,
		edgeproto.PolicyApprovedDevices: edgeproto.PolicyApprovedDevices,
	} {
		edge := newFakeEdge(t)
		a := newAgentWith(t, Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: newFakeSSH(), AccessPolicy: configured})
		stop, _ := run(t, a)
		edge.nextControl(t)
		if got := nextHello(t, edge); got.AccessPolicy != want {
			t.Errorf("configured %q: hello announced %q, want %q", configured, got.AccessPolicy, want)
		}
		stop()
	}
	if _, err := New(Config{EdgeURL: "https://edge.example.test", DataDir: t.TempDir(), HostKey: newHostKey(t),
		AccessPolicy: "anyone"}); err == nil {
		t.Error("New accepted an unknown access policy")
	}
}

// The policy is logged with its previous value when it changed since the
// last start.
func TestPolicyChangesAreRecorded(t *testing.T) {
	dir := t.TempDir()
	for i, step := range []struct{ set, prev edgeproto.AccessPolicy }{
		{edgeproto.PolicyApprovedDevices, ""},
		{edgeproto.PolicyAccount, edgeproto.PolicyApprovedDevices},
		{edgeproto.PolicyAccount, edgeproto.PolicyAccount},
	} {
		prev, err := swapPolicy(dir, step.set)
		if err != nil || prev != step.prev {
			t.Fatalf("start %d with %s: previous = %q, %v; want %q", i, step.set, prev, err, step.prev)
		}
	}
	info, err := os.Stat(filepath.Join(StateDir(dir), policyFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("policy record = %v, %v; want mode 600", info, err)
	}
}

func nextHello(t *testing.T, e *fakeEdge) edgeproto.Hello {
	t.Helper()
	select {
	case h := <-e.hellos:
		return h
	case <-time.After(waitFor):
		t.Fatal("server did not say hello")
		return edgeproto.Hello{}
	}
}
