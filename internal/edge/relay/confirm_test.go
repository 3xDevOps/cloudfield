package relay

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

func (e *env) registration(serverID string) *registration {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	return e.r.servers[serverID]
}

func (e *env) holdsClaim(connID string) bool {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	_, ok := e.r.claims[connID]
	return ok
}

func (e *env) claimsRecorded() int {
	e.dir.mu.Lock()
	defer e.dir.mu.Unlock()
	return e.dir.claimsRecorded
}

func confirmed(conn string, acct edgeproto.Account) edgeproto.Claimed {
	return edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct), Confirm: true}
}

// wantClaimResult waits for a's answer to the report of conn for acct and
// fails unless its error contains refusal, empty for a success.
func wantClaimResult(t *testing.T, a *agent, conn string, acct edgeproto.Account, refusal string) {
	t.Helper()
	got := next[edgeproto.ClaimResult](t, a)
	if got.ConnID != conn || got.Owner != edgeproto.AccountPrincipal(acct) ||
		(refusal == "") != (got.Error == "") || !strings.Contains(got.Error, refusal) {
		t.Fatalf("claim answered %+v, want conn %s, owner %s and error %q", got, conn, acct.Subject, refusal)
	}
}

// wantOpen shows a's control channel still reads.
func wantOpen(t *testing.T, a *agent) {
	t.Helper()
	send(t, a.ws, edgeproto.Ping{})
	next[edgeproto.Pong](t, a)
}

// endsWithout waits for a's control channel to close and fails if the edge
// sent a ClaimResult on it first.
func endsWithout(t *testing.T, a *agent) error {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-a.msgs:
			if !ok {
				return a.err
			}
			if _, answered := m.(edgeproto.ClaimResult); answered {
				t.Fatalf("the edge answered %+v on a closing control channel", m)
			}
		case <-timeout:
			t.Fatal("control channel still open after 5s")
		}
	}
}

func TestConfirmedClaimIsRecordedOnceAndAnswered(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	if !a.ready.ConfirmsClaims {
		t.Fatal("ready does not offer to confirm claims")
	}
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)

	send(t, a.ws, edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryMember, Provider: acct.Provider, Subject: acct.Subject, Role: "admin"},
	}})
	send(t, a.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, a, open.ConnID, acct, "")
	if owner, ok := e.dir.owner(a.id); !ok || owner != edgeproto.AccountPrincipal(acct) || !e.r.Online(a.id) {
		t.Fatalf("after the answer: owner %+v, online %v", owner, e.r.Online(a.id))
	}
	eventually(t, "directory stored", func() bool {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		return len(e.dir.dirs[a.id]) == 1
	})

	// The answer was lost: the server reports again, on the same channel
	// and after it reconnects.
	send(t, a.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, a, open.ConnID, acct, "")
	again := enroll(t, e, signer)
	go again.run()
	if again.ready.State != edgeproto.StateClaimed {
		t.Fatalf("reconnect told %q", again.ready.State)
	}
	send(t, again.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, again, open.ConnID, acct, "")
	if n := e.claimsRecorded(); n != 1 {
		t.Fatalf("claim recorded %d times, want once", n)
	}
}

// TestConfirmedClaimFromAReplacedRegistration has a server report its
// claim while its reconnect holds the turn, having read it unclaimed. The
// old registration records and answers nothing; the grant waits for the
// report on the new one.
func TestConfirmedClaimFromAReplacedRegistration(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)
	old := e.registration(a.id)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyApprovedDevices)

	ws := dialControl(t, e)
	hello := helloFor(t, signer, e.origin, challenge(t, ws).Nonce)
	hello.AccessPolicy = edgeproto.PolicyApprovedDevices
	send(t, ws, hello)
	if wantRead(t, read) {
		t.Fatal("the reconnect read the server claimed")
	}
	send(t, a.ws, confirmed(open.ConnID, acct))
	wantClosed(t, waiting, "the report waiting for the reconnect")
	close(proceed)
	b := readyAgent(t, e, ws, edgeproto.Version)
	go b.run()
	if err := endsWithout(t, a); !strings.Contains(err.Error(), errReplaced.Error()) {
		t.Fatalf("old control channel closed with %v", err)
	}
	eventually(t, "the old report ended", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		return !old.confirming
	})
	if _, owned := e.dir.owner(a.id); owned || e.claimsRecorded() != 0 || !e.holdsClaim(open.ConnID) {
		t.Fatalf("after the replaced report: owned %v, recorded %d, grant kept %v", owned, e.claimsRecorded(), e.holdsClaim(open.ConnID))
	}

	send(t, b.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, b, open.ConnID, acct, "")
	if owner, _ := e.dir.owner(a.id); owner != edgeproto.AccountPrincipal(acct) || e.claimsRecorded() != 1 {
		t.Fatalf("owner %+v, recorded %d times", owner, e.claimsRecorded())
	}
}

func TestConfirmedClaimNotRecorded(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)

	// A store failure closes the channel and keeps the grant for the
	// report the server repeats on its next one.
	e.dir.mu.Lock()
	e.dir.recordErr = errors.New("disk I/O error at /var/lib/aether-edge/edge.db")
	e.dir.mu.Unlock()
	send(t, a.ws, confirmed(open.ConnID, acct))
	if err := endsWithout(t, a); !strings.Contains(err.Error(), "ownership report refused: internal error") {
		t.Fatalf("closed with %v", err)
	}
	if !e.holdsClaim(open.ConnID) {
		t.Fatal("a failed record dropped the grant")
	}

	// A refusal is answered and the channel stays open.
	e.dir.mu.Lock()
	e.dir.recordErr = edgeproto.RefusalAccountBlocked
	e.dir.mu.Unlock()
	b := enroll(t, e, signer)
	go b.run()
	send(t, b.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, b, open.ConnID, acct, "ownership report refused: "+string(edgeproto.RefusalAccountBlocked))
	wantOpen(t, b)
	if _, owned := e.dir.owner(a.id); owned || e.holdsClaim(open.ConnID) {
		t.Fatalf("after a refused record: owned %v, grant kept %v", owned, e.holdsClaim(open.ConnID))
	}
}

func TestConfirmedClaimAfterTheServerLeft(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)

	send(t, a.ws, edgeproto.Unenroll{})
	if err := a.closedWith(t); !strings.Contains(err.Error(), errUnenrolled.Error()) {
		t.Fatalf("leave closed with %v", err)
	}
	b := enroll(t, e, signer)
	go b.run()
	send(t, b.ws, confirmed(open.ConnID, acct))
	wantClaimResult(t, b, open.ConnID, acct, "is not a claim connection this edge opened")
	if _, owned := e.dir.owner(a.id); owned || e.claimsRecorded() != 0 {
		t.Fatalf("a claim reported after the leave was recorded: owned %v", owned)
	}
}

// TestConfirmedClaimAfterTheOwnerRemovedTheServer reports the second of
// two claim connections after the first was recorded and the owner
// removed the server: the report recreates nothing.
func TestConfirmedClaimAfterTheOwnerRemovedTheServer(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	first := claimOpen(t, e, a, acct)
	second := claimOpen(t, e, a, acct)
	send(t, a.ws, confirmed(first.ConnID, acct))
	wantClaimResult(t, a, first.ConnID, acct, "")

	if err := e.r.Remove(t.Context(), a.id, acct); err != nil {
		t.Fatal(err)
	}
	next[edgeproto.Unenroll](t, a)
	b := enroll(t, e, signer)
	go b.run()
	send(t, b.ws, confirmed(second.ConnID, acct))
	wantClaimResult(t, b, second.ConnID, acct, "is not a claim connection this edge opened")
	if _, owned := e.dir.owner(a.id); owned || e.claimsRecorded() != 1 {
		t.Fatalf("after the removal: owned %v, recorded %d times", owned, e.claimsRecorded())
	}
}

// TestConfirmedClaimWaitsBesideTheReader holds the server's turn while it
// reports a claim: its control channel is still read and answered.
func TestConfirmedClaimWaitsBesideTheReader(t *testing.T) {
	e := newEnv(t)
	a := enroll(t, e, newSigner(t))
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)
	waiting := waitTurn(e)
	release, err := e.r.turn(t.Context(), a.id)
	if err != nil {
		t.Fatal(err)
	}

	send(t, a.ws, confirmed(open.ConnID, acct))
	wantClosed(t, waiting, "the report waiting for the turn")
	wantOpen(t, a)
	release()
	wantClaimResult(t, a, open.ConnID, acct, "")
}

// TestNoClaimConnectionDuringALeave opens a claim connection while the
// leave of a claimed server holds its turn, after it dropped the server's
// grants: the open is refused, and a report of it after the server
// enrolls again recreates no owner.
func TestNoClaimConnectionDuringALeave(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	first := claimOpen(t, e, a, acct)
	send(t, a.ws, confirmed(first.ConnID, acct))
	wantClaimResult(t, a, first.ConnID, acct, "")
	removing, commit := holdRemoval(e)

	send(t, a.ws, edgeproto.Unenroll{})
	wantClosed(t, removing, "the leave's removal")
	dev, _ := e.addDevice(t, acct, "dev-late")
	c, _, err := e.r.register(edgeproto.KindClaim, a.id, acct, dev, netip.AddrPort{}, false)
	if err == nil {
		c.cancel(errors.New("test done"))
		e.r.drop(c)
	}
	close(commit)
	if left := a.closedWith(t); !strings.Contains(left.Error(), errUnenrolled.Error()) {
		t.Fatalf("leave closed with %v", left)
	}
	if !errors.Is(err, edgeproto.RefusalNotConnected) {
		t.Errorf("claim connection opened during the leave: %v", err)
	}
	if err == nil {
		b := enroll(t, e, signer)
		go b.run()
		send(t, b.ws, confirmed(c.id, acct))
		wantClaimResult(t, b, c.id, acct, "is not a claim connection this edge opened")
		if _, owned := e.dir.owner(a.id); owned {
			t.Fatal("a claim opened during the leave recreated the owner")
		}
	}
}
