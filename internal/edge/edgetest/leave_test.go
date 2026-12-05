package edgetest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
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
