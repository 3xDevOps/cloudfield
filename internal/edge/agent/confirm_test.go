package edgeagent

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// confirmingAgent runs an agent over dir, enrolled with a new edge that
// confirms claims, and returns its first control connection.
func confirmingAgent(t *testing.T, dir string, sshd *fakeSSH, before func(edge *fakeEdge, a *Agent)) (*fakeEdge, *Agent, *edgeControl) {
	t.Helper()
	edge := newFakeEdge(t)
	edge.confirmsClaims = true
	a := newAgent(t, edge.srv.URL, dir, sshd)
	if before != nil {
		before(edge, a)
	}
	run(t, a)
	return edge, a, edge.nextControl(t)
}

// openClaim opens a claim connection for account and returns it as sshd
// got it, with its connection id.
func openClaim(t *testing.T, edge *fakeEdge, sshd *fakeSSH, a *Agent, ec *edgeControl, account edgeproto.Account) (fakeClaim, string) {
	t.Helper()
	connID := edgeproto.NewConnID()
	g := claimGrant(t, a, connID)
	g.Account = account
	edge.openKind(ec, edgeproto.KindClaim, connID, edge.grant(t, g))
	if r := expect[edgeproto.OpenResult](t, ec); r.ConnID != connID || r.Error != "" {
		t.Fatalf("claim open result %+v, want success", r)
	}
	data := edge.nextData(t)
	t.Cleanup(func() { _ = data.CloseNow() })
	return nextClaim(t, sshd), connID
}

// attemptAsync presents code on c and sends the outcome.
func attemptAsync(c fakeClaim, code string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.attempt(code, claimOK) }()
	return done
}

func outcome(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * waitFor):
		t.Fatal("the claim did not end")
		return nil
	}
}

// settled returns once the server has read every message the edge sent
// on ec before it.
func settled(t *testing.T, ec *edgeControl) {
	t.Helper()
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
}

func writePending(t *testing.T, s *State, key ed25519.PublicKey, p PendingClaim) {
	t.Helper()
	if err := s.write(keyDirFile(key, pendingClaimFile), p); err != nil {
		t.Fatal(err)
	}
}

// pendingAt is the claim waiting for the edge holding key.
func pendingAt(t *testing.T, s *State, key ed25519.PublicKey) *PendingClaim {
	t.Helper()
	var p PendingClaim
	ok, err := s.read(keyDirFile(key, pendingClaimFile), &p)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return nil
	}
	return &p
}

// ownerAt is the owner recorded for the edge holding key.
func ownerAt(t *testing.T, s *State, key ed25519.PublicKey) *edgeproto.Account {
	t.Helper()
	var o edgeproto.Account
	ok, err := s.read(keyDirFile(key, ownerFile), &o)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return nil
	}
	return &o
}

// `edge trust` pins another key while the control connection to the
// first edge is still live: a claim that came through it is refused
// before it spends an attempt, and nothing waits for either edge.
func TestClaimIsBoundToTheEdgeKeyItCameThrough(t *testing.T) {
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, t.TempDir(), sshd, nil)
	expect[edgeproto.Directory](t, ec)
	code := issueFor(t, a)
	c, _ := openClaim(t, edge, sshd, a, ec, testOwner)
	other := newEdgeKey(t).Public().(ed25519.PublicKey)
	if err := trustKey(a.state, other); err != nil {
		t.Fatal(err)
	}
	ran := false
	err := c.attempt(code, func(string) error { ran = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "the pinned edge key is now") || ran {
		t.Fatalf("claim through the edge whose key is no longer pinned: %v, admitted %v", err, ran)
	}
	for _, key := range []ed25519.PublicKey{edge.pub, other} {
		if p := pendingAt(t, a.state, key); p != nil {
			t.Fatalf("pending claim %+v", p)
		}
	}
	if cc, ok, _ := a.state.ClaimCode(); !ok || cc.AttemptsLeft != edgeproto.ClaimCodeAttempts {
		t.Fatalf("claim code after the refusal: %+v, %v", cc, ok)
	}
}

// `edge trust` pins another key while a claim waits for the first edge:
// that edge's answer records no owner, for either key, and the claimant
// is told why.
func TestAnswerAfterThePinMovedRecordsNoOwner(t *testing.T) {
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, t.TempDir(), sshd, nil)
	code := issueFor(t, a)
	c, connID := openClaim(t, edge, sshd, a, ec, testOwner)
	done := attemptAsync(c, code)
	report := expect[edgeproto.Claimed](t, ec)
	other := newEdgeKey(t).Public().(ed25519.PublicKey)
	if err := trustKey(a.state, other); err != nil {
		t.Fatal(err)
	}
	ec.send(edgeproto.ClaimResult{ConnID: connID, Owner: report.Owner})
	if err := outcome(t, done); err == nil || !strings.Contains(err.Error(), "the pinned edge key is now") {
		t.Fatalf("claim answered after the pin moved: %v", err)
	}
	for _, key := range []ed25519.PublicKey{edge.pub, other} {
		if o, p := ownerAt(t, a.state, key), pendingAt(t, a.state, key); o != nil || p != nil {
			t.Fatalf("owner %+v, pending claim %+v", o, p)
		}
	}
}

// A claim the edge refused leaves the code usable, but only for the
// account this server admitted with it: another account is refused
// without being admitted, and the first claims again with the same code.
func TestRefusedClaimCodeClaimsOnlyForItsAccount(t *testing.T) {
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, t.TempDir(), sshd, nil)
	code := issueFor(t, a)
	c, connID := openClaim(t, edge, sshd, a, ec, testOwner)
	done := attemptAsync(c, code)
	report := expect[edgeproto.Claimed](t, ec)
	ec.send(edgeproto.ClaimResult{ConnID: connID, Owner: report.Owner, Error: "ownership report refused: internal error"})
	if err := outcome(t, done); err == nil || !strings.Contains(err.Error(), "claim again with the same code") {
		t.Fatalf("refused claim: %v", err)
	}

	mallory := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002", Login: "mallory"}
	c, _ = openClaim(t, edge, sshd, a, ec, mallory)
	ran := false
	err := c.attempt(code, func(string) error { ran = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "already used by github account 1001") || ran {
		t.Fatalf("another account with the code: %v, admitted %v", err, ran)
	}

	c, connID = openClaim(t, edge, sshd, a, ec, testOwner)
	done = attemptAsync(c, code)
	if report = expect[edgeproto.Claimed](t, ec); report.ConnID != connID {
		t.Fatalf("report %+v, want the claim on %s", report, connID)
	}
	ec.send(edgeproto.ClaimResult{ConnID: connID, Owner: report.Owner})
	if err := outcome(t, done); err != nil {
		t.Fatalf("the first account claims again: %v", err)
	}
	if o := ownerAt(t, a.state, edge.pub); o == nil || *o != testOwner {
		t.Fatalf("owner %+v", o)
	}
}

// A crash after the owner of a confirmed claim was written, and before
// the claim stopped waiting, leaves both. The edge, whose owner removed
// the server meanwhile, refuses the claim reported again: the server
// forgets that owner along with the claim.
func TestRefusedClaimTakesTheOwnerACrashLeft(t *testing.T) {
	dir := t.TempDir()
	state := OpenState(dir)
	connID := edgeproto.NewConnID()
	// The claimant is a member, as the claim made it.
	sshd := newFakeSSH()
	sshd.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: testOwner.Provider, Subject: testOwner.Subject, Role: "super_admin"}}
	edge, _, ec := confirmingAgent(t, dir, sshd, func(edge *fakeEdge, _ *Agent) {
		setOwner(t, state, edge.pub, testOwner)
		writePending(t, state, edge.pub, PendingClaim{ConnID: connID, Owner: testOwner, Since: time.Now()})
	})
	report := expect[edgeproto.Claimed](t, ec)
	if report.ConnID != connID || !report.Confirm {
		t.Fatalf("report %+v, want the pending claim on %s", report, connID)
	}
	ec.send(edgeproto.ClaimResult{ConnID: connID, Owner: report.Owner,
		Error: "ownership report refused: no claim grant remains for connection " + connID + "; the owner was not recorded"})
	settled(t, ec)
	if o, p := ownerAt(t, state, edge.pub), pendingAt(t, state, edge.pub); o != nil || p != nil {
		t.Fatalf("after the refusal: owner %+v, pending claim %+v", o, p)
	}
}

// No claim code replaces the one a claim waiting for the edge will
// spend.
func TestNoClaimCodeIsIssuedWhileAClaimWaits(t *testing.T) {
	s := pinnedState(t)
	writePending(t, s, pinOf(t, s), PendingClaim{ConnID: edgeproto.NewConnID(), Owner: testOwner, Since: time.Now()})
	_, _, err := s.IssueClaimCode(edgeproto.ServerID(newHostKey(t).PublicKey()), "", time.Now())
	if err == nil || !strings.Contains(err.Error(), "waits for the edge to confirm it") {
		t.Fatalf("claim code while a claim waits: %v", err)
	}
}

// A pending claim is reported again every directoryRefresh on the same
// control connection, however often the directory changes meanwhile.
func TestPendingClaimIsReportedAgainWhileTheDirectoryChanges(t *testing.T) {
	dir := t.TempDir()
	state := OpenState(dir)
	sshd := newFakeSSH()
	_, _, ec := confirmingAgent(t, dir, sshd, func(edge *fakeEdge, a *Agent) {
		if err := trustKey(state, edge.pub); err != nil {
			t.Fatal(err)
		}
		writePending(t, state, edge.pub, PendingClaim{ConnID: edgeproto.NewConnID(), Owner: testOwner, Since: time.Now()})
		a.directoryRefresh = 200 * time.Millisecond
	})
	expect[edgeproto.Claimed](t, ec)
	// A change waits whenever the agent looks for one.
	stop := make(chan struct{})
	changing := make(chan struct{})
	go func() {
		defer close(changing)
		for {
			select {
			case sshd.changed <- struct{}{}:
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		close(stop)
		<-changing
	}()
	expect[edgeproto.Claimed](t, ec)
}
