package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"strings"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// signedServer is a server that asked the edge to sign its control
// messages and checks each one as the server does.
type signedServer struct {
	t        *testing.T
	ws       *websocket.Conn
	key      ed25519.PublicKey
	id       string
	origin   string
	nonce    []byte
	protocol int
	seq      uint64
}

// enrollSigned enrolls a claimed server at protocol, asking the edge to
// sign, and reads the signed ready.
func enrollSigned(t *testing.T, e *env, protocol int) *signedServer {
	t.Helper()
	nonce := bytes.Repeat([]byte{7}, edgeproto.NonceSize)
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.owners[id] = true
	e.dir.ownerOf[id] = edgeproto.AccountPrincipal(account("owner"))
	e.dir.mu.Unlock()
	ws := dialControl(t, e)
	c := challenge(t, ws)
	hello := helloFor(t, signer, e.origin, c.Nonce)
	hello.Version, hello.NoticeNonce, hello.SignFrames = protocol, nonce, true
	send(t, ws, hello)
	s := &signedServer{t: t, ws: ws, key: e.edgeKey.Public().(ed25519.PublicKey), id: id, origin: e.origin, nonce: nonce, protocol: protocol}
	ready, ok := s.next().(edgeproto.Ready)
	if !ok || ready.ServerID != id || !ready.EdgeKey.Equal(s.key) {
		t.Fatalf("message 0 = %+v, want the ready for %s with the edge key", ready, id)
	}
	return s
}

// next reads the next message, which must verify as number s.seq.
func (s *signedServer) next() edgeproto.Message {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := s.ws.Read(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	frame, err := edgeproto.VerifyFrame(s.key, s.id, s.origin, s.nonce, s.protocol, s.seq, data)
	if err != nil {
		s.t.Fatalf("message %d: %v (%s)", s.seq, err, data)
	}
	s.seq++
	m, err := edgeproto.DecodeControl(frame)
	if err != nil {
		s.t.Fatal(err)
	}
	return m
}

// The edge signs the ready and every later message to a server that asks,
// at the protocol both use, numbered in the order they reach the wire,
// whichever goroutine sends them. Carried, message 1, goes only to a
// server at VersionRegionalRelay or above.
func TestSignedControlMessagesToAServerThatAsks(t *testing.T) {
	for _, protocol := range []int{edgeproto.Version, edgeproto.VersionRelayOrigin} {
		e := newEnv(t)
		s := enrollSigned(t, e, protocol)
		if protocol >= edgeproto.VersionRegionalRelay {
			if _, ok := s.next().(edgeproto.Carried); !ok {
				t.Fatal("message 1 is not carried")
			}
		}
		e.r.mu.Lock()
		reg := e.r.servers[s.id]
		e.r.mu.Unlock()
		const senders = 16
		var wg sync.WaitGroup
		for range senders {
			wg.Go(func() {
				if err := reg.send(edgeproto.DeviceRevoked{DeviceID: "dev-1"}); err != nil {
					t.Error(err)
				}
			})
		}
		for range senders {
			if _, ok := s.next().(edgeproto.DeviceRevoked); !ok {
				t.Fatal("want each device revoked message in order")
			}
		}
		wg.Wait()
		send(t, s.ws, edgeproto.Ping{})
		if _, ok := s.next().(edgeproto.Pong); !ok {
			t.Fatal("the answer to a ping is not the next signed message")
		}
	}
}

// A server that does not ask, or asks without a nonce of NonceSize, gets
// plain messages, as before.
func TestPlainControlMessagesToAServerThatDoesNotAsk(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		name  string
		asks  bool
		nonce []byte
	}{
		{"no request", false, bytes.Repeat([]byte{7}, edgeproto.NonceSize)},
		{"no nonce", true, nil},
		{"a short nonce", true, bytes.Repeat([]byte{7}, 16)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signer := newSigner(t)
			e.dir.mu.Lock()
			e.dir.owners[edgeproto.ServerID(signer.PublicKey())] = true
			e.dir.mu.Unlock()
			ws := dialControl(t, e)
			c := challenge(t, ws)
			hello := helloFor(t, signer, e.origin, c.Nonce)
			hello.NoticeNonce, hello.SignFrames = tc.nonce, tc.asks
			send(t, ws, hello)
			for _, want := range []string{"ready", "carried"} {
				m, err := recv(t.Context(), ws)
				if err != nil {
					t.Fatalf("%s: %v", want, err)
				}
				if got, _ := edgeproto.EncodeControl(m); !strings.HasPrefix(string(got), `{"type":"`+want+`"`) {
					t.Fatalf("got %T, want a plain %s", m, want)
				}
			}
		})
	}
}

// A write waits for the one in progress only until its own deadline, and
// after a signed write fails the registration sends nothing more.
func TestSignedWritesHoldTheirDeadlineAndStopAfterAFailure(t *testing.T) {
	e := newEnv(t)
	s := enrollSigned(t, e, edgeproto.Version)
	e.r.mu.Lock()
	reg := e.r.servers[s.id]
	e.r.mu.Unlock()

	reg.writing <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	err := reg.sendWithin(ctx, edgeproto.Ping{})
	cancel()
	<-reg.writing
	if err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("send while another write holds the connection = %v, want its deadline", err)
	}

	_ = s.ws.CloseNow()
	_ = reg.ws.CloseNow()
	if _, err := reg.write(edgeproto.Ping{}); err == nil {
		t.Fatal("write on a closed connection succeeded")
	}
	if _, err := reg.write(edgeproto.Ping{}); err == nil || !strings.Contains(err.Error(), "an earlier signed message failed") {
		t.Fatalf("send after a failed signed write = %v, want refused", err)
	}
}
