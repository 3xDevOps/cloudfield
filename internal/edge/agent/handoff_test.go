package edgeagent

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// handoffSSH counts the connections the agent says are opening, and holds
// each one it is handed until the test lets it go.
type handoffSSH struct {
	*fakeSSH
	opening atomic.Int32
	handed  chan net.Conn
	leave   chan struct{}
}

func (h *handoffSSH) EdgeConnOpening() func() {
	h.opening.Add(1)
	return sync.OnceFunc(func() { h.opening.Add(-1) })
}

func (h *handoffSSH) ServeEdgeConn(_ context.Context, nc net.Conn, _ edgeproto.Grant) {
	h.handed <- nc
	<-h.leave
}

// TestAnOpeningConnectionCountsUntilItIsTaken hands a relayed connection
// to a server that is slow to take it. The connection counts as opening
// until the server says it counts it, or returns without taking it, and
// never twice.
func TestAnOpeningConnectionCountsUntilItIsTaken(t *testing.T) {
	edge := newFakeEdge(t)
	sshd := &handoffSSH{fakeSSH: newFakeSSH(), handed: make(chan net.Conn), leave: make(chan struct{})}
	a := newAgentWith(t, Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: sshd})
	run(t, a)
	t.Cleanup(func() { close(sshd.leave) })
	ec := edge.nextControl(t)
	expect[edgeproto.Directory](t, ec)

	for _, taken := range []bool{true, false} {
		connID := edgeproto.NewConnID()
		edge.open(ec, connID, edge.grant(t, sshGrant(t, a, connID)))
		if r := expect[edgeproto.OpenResult](t, ec); r.Error != "" {
			t.Fatalf("taken %v: open result %+v, want success", taken, r)
		}
		data := edge.nextData(t)
		var nc net.Conn
		select {
		case nc = <-sshd.handed:
		case <-time.After(waitFor):
			t.Fatalf("taken %v: the connection was never handed on", taken)
		}
		if n := sshd.opening.Load(); n != 1 {
			t.Fatalf("taken %v: %d opening as the connection is handed on, want 1", taken, n)
		}
		if taken {
			counted, ok := nc.(interface{ EdgeConnCounted() })
			if !ok {
				t.Fatal("the connection handed on cannot be told it is counted")
			}
			counted.EdgeConnCounted()
			if n := sshd.opening.Load(); n != 0 {
				t.Fatalf("%d opening once the server counted the connection, want 0", n)
			}
		}
		sshd.leave <- struct{}{}
		// The agent closes the data socket after the server returns.
		if _, _, err := data.Read(t.Context()); err == nil {
			t.Fatalf("taken %v: the data socket stayed open after the server returned", taken)
		}
		if n := sshd.opening.Load(); n != 0 {
			t.Fatalf("taken %v: %d opening after the server returned, want 0", taken, n)
		}
	}
}
