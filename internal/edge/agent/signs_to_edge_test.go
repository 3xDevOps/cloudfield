package edgeagent

import (
	"crypto/dsa" //nolint:staticcheck // a DSA host key still loads, and must sign no control message
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// serverFrames checks the messages of a server a fake edge asked to sign
// them, as the edge does: each signed one must verify as the next number.
type serverFrames struct {
	key               ssh.PublicKey
	origin            string
	nonce, transcript []byte
	protocol          int

	mu     sync.Mutex
	signed uint64
	plain  int
}

// read returns the frame data carries, verified when it is signed.
func (f *serverFrames) read(data []byte) ([]byte, error) {
	if f == nil {
		return data, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !edgeproto.IsSignedFrame(data) {
		f.plain++
		return data, nil
	}
	frame, err := edgeproto.VerifyServerFrame(f.key, f.origin, f.nonce, f.transcript, f.protocol, f.signed, data)
	if err != nil {
		return nil, fmt.Errorf("server message %d: %w", f.signed, err)
	}
	f.signed++
	return frame, nil
}

func (f *serverFrames) counts() (signed uint64, plain int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signed, f.plain
}

// askingEdge is an edge that signs its messages and asks the server to
// sign its own, as the edge release does.
func askingEdge(t *testing.T) *fakeEdge {
	t.Helper()
	e := signingEdge(t, newEdgeKey(t))
	e.askSigned = true
	return e
}

// nextMessage is the server's next message on ec, in order.
func nextMessage(t *testing.T, ec *edgeControl) edgeproto.Message {
	t.Helper()
	select {
	case m, ok := <-ec.msgs:
		if !ok {
			t.Fatal("control connection closed")
		}
		return m
	case <-time.After(waitFor):
		t.Fatal("no message from the server")
		return nil
	}
}

// messagesFor collects what the server sends on ec for d.
func messagesFor(ec *edgeControl, d time.Duration) []edgeproto.Message {
	var got []edgeproto.Message
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-ec.msgs:
			if !ok {
				return got
			}
			got = append(got, m)
		case <-deadline:
			return got
		}
	}
}

func countSigning(ms []edgeproto.Message) int {
	n := 0
	for _, m := range ms {
		if _, ok := m.(edgeproto.Signing); ok {
			n++
		}
	}
	return n
}

// A server whose edge asks signs every message it sends there, in
// order: its committed start's Signing first, then its owner, its
// directory and its answers.
func TestControlMessagesToAnEdgeThatAsksAreSigned(t *testing.T) {
	edge := askingEdge(t)
	edge.state = edgeproto.StateClaimed
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
	dir, sshd := claimedServer(t, edge.pub, owner)
	a := serverWith(t, edge.srv.URL, dir, sshd, newHostKey(t))
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	if m := nextMessage(t, ec); m != (edgeproto.Signing{}) {
		t.Fatalf("first message = %#v, want signing", m)
	}
	expect[edgeproto.OwnerTransferred](t, ec)
	expect[edgeproto.Directory](t, ec)
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
	if signed, plain := ec.from.counts(); plain != 0 || signed < 4 {
		t.Fatalf("signed %d, plain %d; want every message signed", signed, plain)
	}
}

// The first message after the ready is signed and goes out at once, even
// when nothing else would: an unclaimed server whose directory cannot be
// read, in a start that has not committed, sends a ping.
func TestFirstSignedMessageFollowsTheReadyWhenTheDirectoryFails(t *testing.T) {
	edge := askingEdge(t)
	sshd := newFakeSSH()
	sshd.dirErr = errors.New("directory unreadable")
	a, err := New(Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: sshd, HostKey: newHostKey(t), Committed: func() bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	if m := nextMessage(t, ec); m != (edgeproto.Ping{}) {
		t.Fatalf("first message = %#v, want ping", m)
	}
	if signed, plain := ec.from.counts(); signed != 1 || plain != 0 {
		t.Fatalf("signed %d, plain %d; want the ping signed", signed, plain)
	}
}

// Signing waits for the start to commit, goes out once on the connection
// then, and first on every later connection.
func TestSigningWaitsForTheCommit(t *testing.T) {
	edge := askingEdge(t)
	var committed atomic.Bool
	a, err := New(Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: newFakeSSH(), HostKey: newHostKey(t), Committed: committed.Load})
	if err != nil {
		t.Fatal(err)
	}
	a.minBackoff, a.maxBackoff = 10*time.Millisecond, 50*time.Millisecond
	a.pingInterval = 20 * time.Millisecond
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	if got := messagesFor(ec, 300*time.Millisecond); countSigning(got) != 0 {
		t.Fatalf("signing sent before the commit: %#v", got)
	}
	committed.Store(true)
	expect[edgeproto.Signing](t, ec)
	if got := messagesFor(ec, 300*time.Millisecond); countSigning(got) != 0 {
		t.Fatalf("signing sent again on the connection: %#v", got)
	}
	if _, plain := ec.from.counts(); plain != 0 {
		t.Fatalf("%d plain messages", plain)
	}
	_ = ec.c.Close(websocket.StatusNormalClosure, "")
	ec = edge.nextControl(t)
	if m := nextMessage(t, ec); m != (edgeproto.Signing{}) {
		t.Fatalf("first message after the commit = %#v, want signing", m)
	}
}

// Signing goes out at the next ping after the commit while the work that
// follows the first message is still waiting.
func TestSigningDoesNotWaitForSlowSetup(t *testing.T) {
	edge := askingEdge(t)
	var committed atomic.Bool
	a, err := New(Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: newFakeSSH(), HostKey: newHostKey(t), Committed: committed.Load})
	if err != nil {
		t.Fatal(err)
	}
	a.pingInterval = 20 * time.Millisecond
	a.edgeStateMu.Lock()
	held := true
	defer func() {
		if held {
			a.edgeStateMu.Unlock()
		}
	}()
	run(t, a)
	ec := edge.nextControl(t)
	if m := nextMessage(t, ec); m != (edgeproto.Ping{}) {
		t.Fatalf("first message = %#v, want ping", m)
	}
	committed.Store(true)
	deadline := time.After(waitFor)
	for signing := false; !signing; {
		select {
		case m, ok := <-ec.msgs:
			if !ok {
				t.Fatal("control connection closed")
			}
			signing = m == (edgeproto.Signing{})
			if !signing && m != (edgeproto.Ping{}) {
				t.Fatalf("message %#v before signing, while the setup waits", m)
			}
		case <-deadline:
			t.Fatal("no signing from the server")
		}
	}
	held = false
	a.edgeStateMu.Unlock()
	expect[edgeproto.Directory](t, ec)
}

// A refusal before the ready reads as one after it, with the edge's
// status and reason, and a refused signature is still an enrollment
// that got no ready.
func TestRefusalBeforeTheReadyNamesTheReason(t *testing.T) {
	edge := newFakeEdge(t)
	edge.refusal = "relay: server is blocked at this edge"
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	run(t, a)
	want := "the edge closed the control connection (status 1008): " + edge.refusal
	waitStatus(t, a.state, func(st Status) bool { return st.Error == want })

	edge = newFakeEdge(t)
	edge.refusal = edgeproto.ErrEnrollmentSignature.Error() + ": test"
	a = newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	_, _, _, err := a.enroll(t.Context(), a.origin, nil)
	if want := "the edge closed the control connection (status 1008): " + edge.refusal; err == nil || err.Error() != want || !errors.Is(err, errNoReady) {
		t.Fatalf("refused signature: %v; want %q, an enrollment without a ready", err, want)
	}
}

// The edge's close reason is printed without its control characters,
// before the ready and after it.
func TestEdgeCloseReasonIsPrintable(t *testing.T) {
	const reason = "line one\nline two\x1b[31m"
	want := "the edge closed the control connection (status 1008): line one?line two?[31m"

	edge := newFakeEdge(t)
	edge.refusal = reason
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	if _, _, _, err := a.enroll(t.Context(), a.origin, nil); err == nil || err.Error() != want {
		t.Fatalf("refusal before the ready: %v; want %q", err, want)
	}

	edge = newFakeEdge(t)
	a = newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.minBackoff, a.maxBackoff = time.Minute, time.Minute
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	_ = ec.c.Close(websocket.StatusPolicyViolation, reason)
	waitStatus(t, a.state, func(st Status) bool { return st.Error == want })
}

func newDSAHostKey(t *testing.T) ssh.Signer {
	t.Helper()
	var key dsa.PrivateKey
	if err := dsa.GenerateParameters(&key.Parameters, rand.Reader, dsa.L1024N160); err != nil {
		t.Fatal(err)
	}
	if err := dsa.GenerateKey(&key, rand.Reader); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(&key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// A server whose host key is DSA enrolls, and sends its messages plain to
// an edge that asks: it never signs with that key.
func TestDSAHostKeyNeverSigns(t *testing.T) {
	edge := askingEdge(t)
	a := serverWith(t, edge.srv.URL, t.TempDir(), newFakeSSH(), newDSAHostKey(t))
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	expect[edgeproto.Directory](t, ec)
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
	if signed, plain := ec.from.counts(); signed != 0 || plain < 2 {
		t.Fatalf("signed %d, plain %d; want every message plain", signed, plain)
	}
}

// An edge that does not ask gets every message plain, and no Signing: an
// older edge skips an envelope it does not know.
func TestEdgeThatDoesNotAskGetsPlainMessages(t *testing.T) {
	edge := signingEdge(t, newEdgeKey(t))
	edge.state = edgeproto.StateClaimed
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
	dir, sshd := claimedServer(t, edge.pub, owner)
	a := serverWith(t, edge.srv.URL, dir, sshd, newHostKey(t))
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	if m, ok := nextMessage(t, ec).(edgeproto.OwnerTransferred); !ok {
		t.Fatalf("first message = %#v, want the owner", m)
	}
	expect[edgeproto.Directory](t, ec)
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
}

// Leave signs its Unenroll, the first message of its connection, for an
// edge that asks.
func TestLeaveSignsItsUnenroll(t *testing.T) {
	edge := askingEdge(t)
	a := serverWith(t, edge.srv.URL, t.TempDir(), newFakeSSH(), newHostKey(t))
	if err := a.Leave(t.Context()); err != nil {
		t.Fatal(err)
	}
	ec := edge.nextControl(t)
	expect[edgeproto.Unenroll](t, ec)
	if signed, plain := ec.from.counts(); signed != 1 || plain != 0 {
		t.Fatalf("signed %d, plain %d; want the unenroll signed", signed, plain)
	}
}
