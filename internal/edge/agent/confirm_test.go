package edgeagent

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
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

// writePending records p, admitted, as the claim waiting for the edge
// holding key in the claim record.
func writePending(t *testing.T, s *State, key ed25519.PublicKey, p PendingClaim) {
	t.Helper()
	c, _, err := s.ClaimCode()
	if err != nil {
		t.Fatal(err)
	}
	p.EdgeKey, p.Admitted = key, true
	c.Pending = &p
	if err := s.write(claimFile, c); err != nil {
		t.Fatal(err)
	}
}

// pendingAt is the claim the claim record holds for the edge holding
// key, admitted or not.
func pendingAt(t *testing.T, s *State, key ed25519.PublicKey) *PendingClaim {
	t.Helper()
	c, _, err := s.ClaimCode()
	if err != nil {
		t.Fatal(err)
	}
	if c.Pending == nil || !c.Pending.EdgeKey.Equal(key) {
		return nil
	}
	return c.Pending
}

// eventually fails t unless check passes within waitFor.
func eventually(t *testing.T, what string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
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
// first edge is still live: it cancels the claim code, a claim that came
// through that edge is refused before anything is admitted, and nothing
// waits for either edge.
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
	if cc, ok, _ := a.state.ClaimCode(); ok {
		t.Fatalf("claim code %+v kept after edge trust pinned another key", cc)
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
	eventually(t, "the refusal applied", func() error {
		if o, p := ownerAt(t, state, edge.pub), pendingAt(t, state, edge.pub); o != nil || p != nil {
			return fmt.Errorf("owner %+v, pending claim %+v", o, p)
		}
		return nil
	})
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

var mallory = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002", Login: "mallory"}

// The claim record names the claimant, with the pending claim, before
// anything admits them: a crash during admission leaves a code that
// claims only for that account, and a claim nothing reports to the edge.
func TestClaimIsReservedBeforeTheClaimantIsAdmitted(t *testing.T) {
	dir := t.TempDir()
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, dir, sshd, nil)
	code := issueFor(t, a)
	c, connID := openClaim(t, edge, sshd, a, ec, testOwner)
	crashed := t.TempDir()
	stopped := errors.New("the server stopped")
	err := c.attempt(code, func(string) error {
		// What a crash during admission leaves.
		if err := os.CopyFS(crashed, os.DirFS(dir)); err != nil {
			t.Error(err)
		}
		return stopped
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("claim stopped during admission: %v", err)
	}

	s := OpenState(crashed)
	rec, ok, err := s.ClaimCode()
	principal := edgeproto.AccountPrincipal(testOwner)
	if err != nil || !ok || rec.Claimant == nil || *rec.Claimant != principal || rec.Pending == nil || rec.Pending.ConnID != connID || rec.Pending.Admitted {
		t.Fatalf("claim record a crash during admission leaves: %+v, %v, %v", rec, ok, err)
	}
	p, err := s.PendingClaim()
	if err != nil || p != nil {
		t.Fatalf("claim to report after the crash: %+v, %v", p, err)
	}
	ran := false
	err = s.attemptClaim(code, mallory, edge.pub, time.Now(), edgeproto.NewConnID(), func(string) error { ran = true; return nil })
	if err == nil || ran || !strings.Contains(err.Error(), "already used by github account 1001") {
		t.Fatalf("another account after the crash: %v, admitted %v", err, ran)
	}
	again := edgeproto.NewConnID()
	if err = s.attemptClaim(code, testOwner, edge.pub, time.Now(), again, claimOK); err != nil {
		t.Fatalf("the claimant again after the crash: %v", err)
	}
	if p, err = s.PendingClaim(); err != nil || p == nil || p.ConnID != again {
		t.Fatalf("claim waiting after the retry: %+v, %v", p, err)
	}
}

// A claim record that cannot be written admits nobody and spends nothing.
func TestAFailedClaimRecordWriteAdmitsNobody(t *testing.T) {
	errDisk := errors.New("no space left on device")
	for _, confirmConn := range []string{"", edgeproto.NewConnID()} {
		s := pinnedState(t)
		now := time.Now()
		code := issue(t, s, now)
		s.failWrite = func(name string) error {
			if name == claimFile {
				return errDisk
			}
			return nil
		}
		ran := false
		err := s.attemptClaim(code, testOwner, pinOf(t, s), now, confirmConn, func(string) error { ran = true; return nil })
		if !errors.Is(err, errDisk) || ran {
			t.Fatalf("claim (confirm %q) with the record unwritable: %v, admitted %v", confirmConn, err, ran)
		}
		s.failWrite = nil
		if o, err := s.Owner(); err != nil || o != nil {
			t.Fatalf("owner %+v, %v", o, err)
		}
		if rec, ok, err := s.ClaimCode(); err != nil || !ok || rec.Claimant != nil || rec.Pending != nil || rec.AttemptsLeft != edgeproto.ClaimCodeAttempts {
			t.Fatalf("claim record %+v, %v, %v", rec, ok, err)
		}
	}
}

// A transfer holds the state lock while it waits for the edge's answer.
// A claim answer the edge sent first, for a claim a crash left pending
// beside its owner, does not hold up that answer, and once applied it
// keeps the newer owner the transfer recorded.
func TestATransferIsAnsweredBehindAClaimAnswer(t *testing.T) {
	dir := t.TempDir()
	state := OpenState(dir)
	connID := edgeproto.NewConnID()
	grace := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "grace"}
	sshd := newFakeSSH()
	for _, m := range []edgeproto.Account{testOwner, grace} {
		sshd.entries = append(sshd.entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: m.Provider, Subject: m.Subject, Role: "super_admin"})
	}
	edge, a, ec := confirmingAgent(t, dir, sshd, func(edge *fakeEdge, _ *Agent) {
		setOwner(t, state, edge.pub, testOwner)
		writePending(t, state, edge.pub, PendingClaim{ConnID: connID, Owner: testOwner, Since: time.Now()})
	})
	expect[edgeproto.Claimed](t, ec)
	// The pending claim is reported before the connection goes live.
	eventually(t, "the connection live", func() error {
		if !a.Connected() {
			return errors.New("not connected")
		}
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- a.TransferOwner(grace) }()
	tr := expect[edgeproto.OwnerTransferred](t, ec)
	ec.send(edgeproto.ClaimResult{ConnID: connID, Owner: edgeproto.AccountPrincipal(testOwner)})
	ec.send(edgeproto.OwnerTransferResult{ID: tr.ID, Owner: tr.Owner})
	if err := outcome(t, done); err != nil {
		t.Fatalf("transfer answered behind a claim answer: %v", err)
	}
	eventually(t, "the claim answer applied", func() error {
		if o, p := ownerAt(t, state, edge.pub), pendingAt(t, state, edge.pub); p != nil || o == nil || *o != grace {
			return fmt.Errorf("owner %+v, pending claim %+v", o, p)
		}
		return nil
	})
}

// `edge trust` pinning another key cancels the claim record, with the
// claim waiting for the edge it replaces: that edge's answer then records
// nothing and touches no code issued since, and a record left for a key
// no longer pinned is reported to no edge.
func TestEdgeTrustCancelsTheClaimRecord(t *testing.T) {
	s := pinnedState(t)
	keyA := pinOf(t, s)
	now := time.Now()
	code := issue(t, s, now)
	connID := edgeproto.NewConnID()
	if err := s.attemptClaim(code, testOwner, keyA, now, connID, claimOK); err != nil {
		t.Fatal(err)
	}
	keyB := newEdgeKey(t).Public().(ed25519.PublicKey)
	if err := trustKey(s, keyB); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := s.ClaimCode(); err != nil || ok {
		t.Fatalf("claim record after edge trust pinned another key: %+v, %v, %v", rec, ok, err)
	}
	code = issue(t, s, now)
	if applied, _, err := s.resolvePending(keyA, edgeproto.ClaimResult{ConnID: connID, Owner: edgeproto.AccountPrincipal(testOwner)}); err != nil || applied {
		t.Fatalf("the replaced edge's answer: applied %v, %v", applied, err)
	}
	if o := ownerAt(t, s, keyA); o != nil {
		t.Fatalf("owner %+v recorded for the replaced edge", o)
	}
	if err := s.attemptClaim(code, testOwner, keyB, now, "", claimOK); err != nil {
		t.Fatalf("the code issued after edge trust: %v", err)
	}

	// As an older build's edge trust leaves it.
	s = pinnedState(t)
	keyA = pinOf(t, s)
	issue(t, s, now)
	writePending(t, s, keyA, PendingClaim{ConnID: connID, Owner: testOwner, Since: now})
	if err := s.write(pinFile, pin{Key: keyB}); err != nil {
		t.Fatal(err)
	}
	if p, err := s.waitingFor(keyA); err != nil || p != nil {
		t.Fatalf("claim to report to the edge holding the replaced key: %+v, %v", p, err)
	}
}

// The owner removing the server at the edge while a claim waits ends
// the wait at once and cancels the claim code with the claim.
func TestRemovalAtTheEdgeCancelsTheWaitingClaim(t *testing.T) {
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, t.TempDir(), sshd, nil)
	code := issueFor(t, a)
	c, _ := openClaim(t, edge, sshd, a, ec, testOwner)
	done := attemptAsync(c, code)
	expect[edgeproto.Claimed](t, ec)
	ec.send(edgeproto.Unenroll{})
	if err := outcome(t, done); !errors.Is(err, errClaimDropped) {
		t.Fatalf("claim waiting as the edge removed the server: %v, want %v", err, errClaimDropped)
	}
	if rec, ok, err := a.state.ClaimCode(); err != nil || ok {
		t.Fatalf("claim record after the removal: %+v, %v, %v", rec, ok, err)
	}
}

// An edge rolled back while a claim waits for it drops the claim as the
// server reconnects, and the claimant is told so at once.
func TestARolledBackEdgeEndsTheWaitingClaim(t *testing.T) {
	sshd := newFakeSSH()
	edge, a, ec := confirmingAgent(t, t.TempDir(), sshd, nil)
	code := issueFor(t, a)
	c, _ := openClaim(t, edge, sshd, a, ec, testOwner)
	done := attemptAsync(c, code)
	expect[edgeproto.Claimed](t, ec)
	edge.mu.Lock()
	edge.confirmsClaims = false
	edge.mu.Unlock()
	_ = ec.c.CloseNow()
	if err := outcome(t, done); !errors.Is(err, errNoConfirm) {
		t.Fatalf("claim waiting for the rolled-back edge: %v, want %v", err, errNoConfirm)
	}
	if rec, ok, err := a.state.ClaimCode(); err != nil || !ok || rec.Pending != nil || rec.AttemptsLeft != edgeproto.ClaimCodeAttempts-1 {
		t.Fatalf("claim record after the drop: %+v, %v, %v", rec, ok, err)
	}
}

// No claim code is issued to a server with an owner, whatever its
// callers checked before.
func TestNoClaimCodeIsIssuedToAnOwnedServer(t *testing.T) {
	s := pinnedState(t)
	if err := s.writeOwner(testOwner); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IssueClaimCode(edgeproto.ServerID(newHostKey(t).PublicKey()), "", time.Now()); err == nil ||
		!strings.Contains(err.Error(), "already owned at the edge by github account octo") {
		t.Fatalf("claim code for an owned server: %v", err)
	}
}
