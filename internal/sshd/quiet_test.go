package sshd

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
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
	eventually(t, "the connection counted", func() bool { return openClients(e) == 1 })
	_, came := e.srv.Use()
	if came.IsZero() {
		t.Fatal("a member's connection is no use")
	}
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

// Closed to clients, the server takes no connection and no in-process
// call until it opens again.
func TestCloseToClientsRefusesNewUse(t *testing.T) {
	e := newTestEnv(t, nil)
	if !e.srv.CloseToClients() {
		t.Fatal("an unused server did not close to clients")
	}
	if client, err := e.dialWith(e.signer, nil); err == nil {
		_ = client.Close()
		t.Fatal("a connection was served while closed to clients")
	}
	_, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunList, json.RawMessage(`{}`))
	if perr == nil || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "the server is stopping because nothing was using it; try again in a few seconds" {
		t.Fatalf("a call while closed to clients: %v", perr)
	}
	if open, last := e.srv.Use(); open != 0 || !last.IsZero() {
		t.Fatalf("refused use counted: %d open, last use %s", open, last)
	}

	e.srv.OpenToClients()
	if _, perr = e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunList, json.RawMessage(`{}`)); perr != nil {
		t.Fatalf("a call after opening again: %v", perr)
	}
	if _, last := e.srv.Use(); last.IsZero() {
		t.Fatal("a member's call is no use")
	}
	e.dial(t)
	eventually(t, "the connection counted", func() bool { return openClients(e) == 1 })
}
