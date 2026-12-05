package edgetest

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
	"github.com/3xDevOps/cloudfield/internal/sshd"
)

// claimRead is the relay's view of the edge's account service, telling
// read the claim each enrollment read and holding the enrollment until
// proceed yields.
type claimRead struct {
	relay.Directory
	read    chan<- bool
	proceed <-chan struct{}
}

func (d claimRead) Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string, verified bool) (bool, time.Time, error) {
	claimed, signsSince, err := d.Directory.Enroll(ctx, serverID, name, policy, origin, agentVersion, verified)
	d.read <- claimed
	<-d.proceed
	return claimed, signsSince, err
}

// helloAs dials the control endpoint as s and sends its hello; the
// edge's answer is left to read.
func (h *harness) helloAs(s stormServer) *rawAgent {
	t := h.t
	c, _, err := websocket.Dial(t.Context(), h.relayURL+edgeproto.PathServerControl, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	a := &rawAgent{t: t, c: c}
	ch, ok := a.read().(edgeproto.Challenge)
	if !ok {
		t.Fatal("no challenge")
	}
	sig, err := edgeproto.SignEnrollment(s.signer, h.relayURL, ch.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	a.send(edgeproto.Hello{Version: ch.Version, HostKey: s.signer.PublicKey().Marshal(), Signature: sig,
		AgentVersion: "v0.0.0-leave", Name: s.name, AccessPolicy: edgeproto.PolicyAccount})
	return a
}

// TestLeaveNeedsSignedMessages has the edge receive `cloudfield-server edge
// leave`'s Unenroll as a plain message. The edge keeps the claimed
// server and its owner, and the leave returns the edge's refusal and
// keeps the server's owner: first at the connection, the edge having
// recorded that the server signs, then, the record cleared as for a
// server claimed before it signed, at the Unenroll. Passed as sent, the
// same leave removes the server.
func TestLeaveNeedsSignedMessages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	es := h.edgeStore()
	eventually(t, "the edge records the claimed server signing", func() error {
		if signsSince(t, es, s.id).IsZero() {
			return errors.New("no record")
		}
		return nil
	})
	s.stop()
	hostKey, err := sshd.LoadOrCreateHostKey(filepath.Join(s.dir, "ssh", "host_ed25519_key"))
	if err != nil {
		t.Fatal(err)
	}
	leaver, err := edgeagent.New(edgeagent.Config{EdgeURL: h.relayURL, DataDir: s.dir, HostKey: hostKey, AccessPolicy: s.policy})
	if err != nil {
		t.Fatal(err)
	}
	h.proxy.setPlainToEdge(t, true)
	for _, want := range []string{"unsigned; signed since", "leave refused: control messages not signed (sign_frames)"} {
		_, err := leaver.Leave(context.Background(), waitTimeout)
		if !errors.Is(err, edgeagent.ErrLeaveRefused) || !strings.Contains(err.Error(), want) {
			t.Fatalf("plain leave = %v, want refused with %q", err, want)
		}
		t.Logf("plain leave: %v", err)
		if owner := h.edgeOwner(s.id); owner == nil || owner.Login != alice.Login {
			t.Fatalf("edge owner after a plain leave: %+v", owner)
		}
		if owner, err := s.state().Owner(); err != nil || owner == nil {
			t.Fatalf("server owner after a refused leave: %+v, %v", owner, err)
		}
		if err := es.AcceptUnsigned(context.Background(), s.id); err != nil && !errors.Is(err, edgestore.ErrNotFound) {
			t.Fatal(err)
		}
	}

	h.proxy.setPlainToEdge(t, false)
	if answered, err := leaver.Leave(context.Background(), waitTimeout); err != nil || !answered {
		t.Fatalf("signed leave = %v, %v", answered, err)
	}
	if _, err := es.Server(context.Background(), s.id); !errors.Is(err, edgestore.ErrNotFound) {
		t.Fatalf("edge record after a signed leave: %v, want none", err)
	}
	if owner, err := s.state().Owner(); err != nil || owner != nil {
		t.Fatalf("server owner after a signed leave: %+v, %v", owner, err)
	}
}

// TestLeaveDuringAReconnect has `cloudfield-server edge leave` ask to
// remove a claimed server after the server's running agent, which the
// leave displaced, reconnected with an unchanged hello and read the
// claim, and before that reconnect installed its registration. The
// reconnect is told the server is claimed, the leave's registration was
// replaced and removes nothing, and the server stays claimed.
func TestLeaveDuringAReconnect(t *testing.T) {
	h := newHarness(t)
	s := seedStorm(t, filepath.Join(h.edgeDir, "edge.db"), 1)[0]
	read := make(chan bool, 3)
	proceed := make(chan struct{}, 1)
	h.directory = func(d relay.Directory) relay.Directory { return claimRead{d, read, proceed} }
	h.stopEdge()
	h.startEdge()

	proceed <- struct{}{}
	leaver := h.helloAs(s)
	if ready, ok := leaver.read().(edgeproto.Ready); !ok || ready.State != edgeproto.StateClaimed {
		t.Fatalf("leave: edge sent %+v, want ready and claimed", ready)
	}
	<-read

	daemon := h.helloAs(s)
	select {
	case claimed := <-read:
		if !claimed {
			t.Fatal("the reconnect read the server unclaimed before the leave")
		}
	case <-time.After(waitTimeout):
		t.Fatal("the reconnect did not read the claim")
	}
	leaver.send(edgeproto.Unenroll{})
	close(proceed)
	if ready, ok := daemon.read().(edgeproto.Ready); !ok || ready.State != edgeproto.StateClaimed {
		t.Errorf("reconnect across the leave: edge sent %+v, want ready and claimed", ready)
	}
	for {
		_, _, err := leaver.c.Read(t.Context())
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) == -1 {
			t.Fatalf("leave: control channel ended with %v, want a close", err)
		}
		break
	}
	if _, err := h.edgeStore().Server(context.Background(), s.id); err != nil {
		t.Errorf("the server is no longer stored after a leave its reconnect replaced: %v", err)
	}
}
