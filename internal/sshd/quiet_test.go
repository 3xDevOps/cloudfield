package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func openClients(e *testEnv) int {
	open, _ := e.srv.Use()
	return open
}

// A member's connection is open while it lasts and moves the time of the
// last use when it comes and goes; with one open the server does not
// close to clients.
func TestUseCountsMemberConnections(t *testing.T) {
	e := newTestEnv(t, nil)
	if open, last := e.srv.Use(); open != 0 || !last.IsZero() {
		t.Fatalf("a server nobody reached: %d open, last use %s", open, last)
	}
	client := e.dial(t)
	// A connection is open from its handshake on and use only once a
	// member is known for it.
	var came time.Time
	eventually(t, "the connection counted as a member's", func() bool {
		var open int
		open, came = e.srv.Use()
		return open == 1 && !came.IsZero()
	})
	if e.srv.CloseToClients() {
		t.Fatal("closed to clients with a connection open")
	}
	_ = client.Close()
	eventually(t, "the connection gone", func() bool { return openClients(e) == 0 })
	if _, went := e.srv.Use(); !went.After(came) {
		t.Fatalf("the last use stayed at %s after the connection ended at or after %s", went, came)
	}
}

// A worker host's link is not a client: it is not open, it is no use, and
// the server closes to clients under it.
func TestUseLeavesOutHostLinks(t *testing.T) {
	e := newTestEnv(t, nil)
	signer, _ := e.joinHost(t)
	eventually(t, "the join gone", func() bool { return openClients(e) == 0 })
	link := e.linkHost(t, signer)
	eventually(t, "the link served", func() bool {
		e.srv.mu.Lock()
		defer e.srv.mu.Unlock()
		return e.srv.hostLinks == 1
	})
	if open, last := e.srv.Use(); open != 0 || !last.IsZero() {
		t.Fatalf("with a host's link: %d open, last use %s", open, last)
	}
	if !e.srv.CloseToClients() {
		t.Fatal("not closed to clients with only a host's link")
	}
	_ = link.Close()
}

// Closed to clients, the server holds a new connection and refuses an
// in-process call; either keeps it from staying closed, and opening again
// serves the connection that waited.
func TestCloseToClientsHoldsNewUse(t *testing.T) {
	e := newTestEnv(t, nil)
	if !e.srv.CloseToClients() {
		t.Fatal("an unused server did not close to clients")
	}
	type dialed struct {
		client *ssh.Client
		err    error
	}
	waited := make(chan dialed, 1)
	go func() {
		client, err := e.dialWith(e.signer, nil)
		waited <- dialed{client, err}
	}()
	eventually(t, "the connection held", func() bool { return openClients(e) == 1 })
	select {
	case d := <-waited:
		t.Fatalf("a connection was answered while closed to clients: %v", d.err)
	case <-time.After(100 * time.Millisecond):
	}
	_, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunList, json.RawMessage(`{}`))
	if perr == nil || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "the server is stopping because nothing was using it; try again in a few seconds" {
		t.Fatalf("a call while closed to clients: %v", perr)
	}
	if e.srv.KeepClosed() {
		t.Fatal("stayed closed although a connection came")
	}

	e.srv.OpenToClients()
	d := <-waited
	if d.err != nil {
		t.Fatalf("the connection that waited: %v", d.err)
	}
	t.Cleanup(func() { _ = d.client.Close() })
	eventually(t, "the connection counted", func() bool { return openClients(e) == 1 })
	if _, perr = e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunList, json.RawMessage(`{}`)); perr != nil {
		t.Fatalf("a call after opening again: %v", perr)
	}
}

// A call alone that came while the server was closed to clients keeps it
// from staying closed.
func TestKeepClosedNeedsNoArrival(t *testing.T) {
	e := newTestEnv(t, nil)
	if e.srv.KeepClosed() {
		t.Fatal("stayed closed without closing to clients first")
	}
	if !e.srv.CloseToClients() {
		t.Fatal("an unused server did not close to clients")
	}
	if release, ok := e.srv.HoldRequest(); ok {
		release()
		t.Fatal("a request was taken while closed to clients")
	}
	if e.srv.KeepClosed() {
		t.Fatal("stayed closed although a request came")
	}
	e.srv.OpenToClients()
	release, ok := e.srv.HoldRequest()
	if !ok {
		t.Fatal("a request after opening again was refused")
	}
	if open, last := e.srv.Use(); open != 1 || !last.IsZero() {
		t.Fatalf("with a request open: %d open, last use %s; want 1 and none", open, last)
	}
	if e.srv.CloseToClients() {
		t.Fatal("closed to clients with a request open")
	}
	release()

	if !e.srv.CloseToClients() || !e.srv.KeepClosed() {
		t.Fatal("an unused server did not stay closed")
	}
	if client, err := e.dialWith(e.signer, nil); err == nil {
		_ = client.Close()
		t.Fatal("a connection was served by a server that stays closed")
	}
	e.srv.OpenToClients()
	if _, ok = e.srv.HoldRequest(); ok {
		t.Fatal("a server that stays closed opened again")
	}
}
