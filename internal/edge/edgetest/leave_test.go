package edgetest

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
)

// unenrollStarted is the relay's view of the edge's account service,
// telling started when a removal reaches the store.
type unenrollStarted struct {
	relay.Directory
	started chan<- struct{}
}

func (d unenrollStarted) Unenroll(ctx context.Context, serverID string) error {
	d.started <- struct{}{}
	return d.Directory.Unenroll(ctx, serverID)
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

// TestLeaveOutlastsAReconnect has `cloudfield-server edge leave` remove a
// claimed server while the database's write lock is held from outside,
// and the server's running agent, which the leave displaced, reconnect
// before the removal commits: the reconnect waits for the removal and
// finds the server unclaimed, and the server stays removed.
func TestLeaveOutlastsAReconnect(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.edgeDir, "edge.db")
	s := seedStorm(t, path, 1)[0]
	started := make(chan struct{}, 1)
	h.directory = func(d relay.Directory) relay.Directory { return unenrollStarted{d, started} }
	h.stopEdge()
	h.startEdge()

	leaver := h.helloAs(s)
	if ready, ok := leaver.read().(edgeproto.Ready); !ok || ready.State != edgeproto.StateClaimed {
		t.Fatalf("leave: edge sent %+v, want ready and claimed", ready)
	}
	lockDB, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer lockDB.Close() //nolint:errcheck // test handle
	lock, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // test handle
	if _, err := lock.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	held := true
	release := func() {
		if held {
			held = false
			if _, err := lock.ExecContext(context.Background(), `ROLLBACK`); err != nil {
				t.Error(err)
			}
		}
	}
	defer release()

	leaver.send(edgeproto.Unenroll{})
	select {
	case <-started:
	case <-time.After(waitTimeout):
		t.Fatal("the edge did not start removing the server")
	}

	daemon := h.helloAs(s)
	answer := make(chan edgeproto.Message, 1)
	go func() {
		_, data, err := daemon.c.Read(t.Context())
		if err != nil {
			answer <- nil
			return
		}
		m, _ := edgeproto.DecodeControl(data)
		answer <- m
	}()
	var m edgeproto.Message
	select {
	case m = <-answer:
	case <-time.After(time.Second):
		release()
		m = <-answer
	}
	if ready, ok := m.(edgeproto.Ready); !ok || ready.State != edgeproto.StateUnclaimed {
		t.Errorf("reconnect during the removal: edge sent %+v, want ready and unclaimed", m)
	}
	release()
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
	if _, err := h.edgeStore().Server(context.Background(), s.id); err == nil {
		t.Error("the server is still claimed after it left")
	}
}
