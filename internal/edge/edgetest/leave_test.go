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

// enrollment is one call of the relay's Enroll as it returned.
type enrollment struct {
	claimed bool
	err     error
}

// leaveObserver is the relay's view of the edge's account service,
// telling unenrolling when a removal reaches the store, and enrolling and
// enrolled when an enrollment does and when it returns.
type leaveObserver struct {
	relay.Directory
	unenrolling chan<- struct{}
	enrolling   chan<- struct{}
	enrolled    chan<- enrollment
}

func (d leaveObserver) Unenroll(ctx context.Context, serverID string) error {
	d.unenrolling <- struct{}{}
	return d.Directory.Unenroll(ctx, serverID)
}

func (d leaveObserver) Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string) (bool, error) {
	d.enrolling <- struct{}{}
	claimed, err := d.Directory.Enroll(ctx, serverID, name, policy, origin, agentVersion)
	d.enrolled <- enrollment{claimed, err}
	return claimed, err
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

// TestReconnectWaitsForALeave has `cloudfield-server edge leave` remove a
// claimed server while the database's write lock is held from outside,
// so the removal's DELETE holds the edge's writer, and the server's
// running agent, which the leave displaced, reconnect with the same hello
// before the removal commits. The reconnect's enrollment waits on the
// writer behind the DELETE, does not return while the lock is held, then
// finds the server unclaimed and is told so; the server stays removed.
func TestReconnectWaitsForALeave(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.edgeDir, "edge.db")
	s := seedStorm(t, path, 1)[0]
	unenrolling := make(chan struct{}, 1)
	enrolling := make(chan struct{}, 2)
	enrolled := make(chan enrollment, 2)
	h.directory = func(d relay.Directory) relay.Directory {
		return leaveObserver{d, unenrolling, enrolling, enrolled}
	}
	h.stopEdge()
	h.startEdge()

	leaver := h.helloAs(s)
	if ready, ok := leaver.read().(edgeproto.Ready); !ok || ready.State != edgeproto.StateClaimed {
		t.Fatalf("leave: edge sent %+v, want ready and claimed", ready)
	}
	<-enrolling
	<-enrolled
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
	case <-unenrolling:
	case <-time.After(waitTimeout):
		t.Fatal("the edge did not start removing the server")
	}

	daemon := h.helloAs(s)
	select {
	case <-enrolling:
	case <-time.After(waitTimeout):
		t.Fatal("the reconnect did not reach the store")
	}
	select {
	case e := <-enrolled:
		t.Fatalf("the reconnect's enrollment returned claimed %v, %v while the removal held the writer", e.claimed, e.err)
	case <-time.After(time.Second):
	}
	release()
	select {
	case e := <-enrolled:
		if e.err != nil || e.claimed {
			t.Errorf("the reconnect's enrollment after the removal: claimed %v, %v; want unclaimed", e.claimed, e.err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the reconnect's enrollment did not return after the lock was released")
	}
	if ready, ok := daemon.read().(edgeproto.Ready); !ok || ready.State != edgeproto.StateUnclaimed {
		t.Errorf("reconnect during the removal: edge sent %+v, want ready and unclaimed", ready)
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
	if _, err := h.edgeStore().Server(context.Background(), s.id); err == nil {
		t.Error("the server is still claimed after it left")
	}
}
