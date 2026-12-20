package sshd

import (
	"context"
	"net"
	"testing"
)

// countedConn is a relayed connection that came with a count of its own,
// as the edge agent's do.
type countedConn struct {
	net.Conn
	counted func()
}

func (c *countedConn) EdgeConnCounted() { c.counted() }

// A connection the edge was told to send is open from then on, and is one
// connection, not two, once the server has it: served, or held while the
// server is closed to clients, which it then does not stay.
func TestAnOpeningEdgeConnIsCountedOnce(t *testing.T) {
	e := newTestEnv(t, nil)
	grant := grantFor(octo, e.signer, "laptop")
	serve := func(closed bool) {
		t.Helper()
		opened := e.srv.EdgeConnOpening()
		if open := openClients(e); open != 1 {
			t.Fatalf("closed %v: %d open with a connection on its way, want 1", closed, open)
		}
		if !closed && e.srv.CloseToClients() {
			t.Fatal("closed to clients with a connection on its way")
		}
		server, client := tcpPair(t)
		served := make(chan struct{})
		go func() {
			defer close(served)
			e.srv.ServeEdgeConn(context.Background(), &countedConn{relayedConn{server}, opened}, grant)
		}()
		eventually(t, "the connection counted once", func() bool {
			e.srv.mu.Lock()
			defer e.srv.mu.Unlock()
			return e.srv.opening.Load() == 0 && len(e.srv.conns)+e.srv.held == 1
		})
		if closed {
			if e.srv.KeepClosed() {
				t.Fatal("stayed closed although a connection came")
			}
			e.srv.OpenToClients()
		}
		_ = client.Close()
		<-served
		eventually(t, "nothing open", func() bool { return openClients(e) == 0 })
	}
	serve(false)
	if !e.srv.CloseToClients() {
		t.Fatal("an unused server did not close to clients")
	}
	serve(true)
}
