package relay

import (
	"context"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"golang.org/x/crypto/ssh"
)

// reconnect dials the control endpoint as the server signer holds the key
// of and sends its hello with policy; what the edge sends arrives on the
// returned channel, which is closed when the control channel ends.
func reconnect(t *testing.T, e *env, signer ssh.Signer, policy edgeproto.AccessPolicy) <-chan edgeproto.Message {
	t.Helper()
	ws := dialControl(t, e)
	c := challenge(t, ws)
	hello := helloFor(t, signer, e.origin, c.Nonce)
	hello.AccessPolicy = policy
	send(t, ws, hello)
	msgs := make(chan edgeproto.Message, 16)
	go func() {
		defer close(msgs)
		for {
			m, err := recv(t.Context(), ws)
			if err != nil {
				return
			}
			msgs <- m
		}
	}()
	return msgs
}

// answer returns the first message msgs yields, nil when it closed first.
func answer(t *testing.T, msgs <-chan edgeproto.Message) edgeproto.Message {
	t.Helper()
	select {
	case m := <-msgs:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect: no answer within 5s")
		return nil
	}
}

// waitTurn sets the relay to tell the returned channel each time an
// enrollment, leave or removal waits for its server's turn.
func waitTurn(e *env) <-chan struct{} {
	waiting := make(chan struct{}, 4)
	e.r.turnWait = func(string) { waiting <- struct{}{} }
	return waiting
}

// holdEnrollment sets the fake directory to tell read the claim each
// enrollment with policy read, and to hold it there until proceed closes.
func holdEnrollment(e *env, policy edgeproto.AccessPolicy) (read <-chan bool, proceed chan struct{}) {
	reads := make(chan bool, 2)
	proceed = make(chan struct{})
	e.dir.mu.Lock()
	e.dir.enrollHook = func(p edgeproto.AccessPolicy, claimed bool) {
		if p == policy {
			reads <- claimed
			<-proceed
		}
	}
	e.dir.mu.Unlock()
	return reads, proceed
}

// holdRemoval sets the fake directory to close removing when a removal
// starts and to hold it, before it removes anything, until commit closes.
func holdRemoval(e *env) (removing, commit chan struct{}) {
	removing, commit = make(chan struct{}), make(chan struct{})
	e.dir.mu.Lock()
	e.dir.unenrollHook = func() {
		close(removing)
		<-commit
	}
	e.dir.mu.Unlock()
	return removing, commit
}

func wantRead(t *testing.T, read <-chan bool) bool {
	t.Helper()
	select {
	case claimed := <-read:
		return claimed
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnect did not read the claim")
		return false
	}
}

func wantClosed(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen within 5s", what)
	}
}

func wantLeft(t *testing.T, e *env, a *agent) {
	t.Helper()
	_ = a.closedWith(t) // a reconnect may replace the registration once the removal committed
	e.dir.mu.Lock()
	defer e.dir.mu.Unlock()
	if len(e.dir.unenrolled) != 1 || e.dir.owners[a.id] {
		t.Fatalf("removals %v, claimed %v: want the server removed once", e.dir.unenrolled, e.dir.owners[a.id])
	}
}

func wantReady(t *testing.T, m edgeproto.Message, state string) {
	t.Helper()
	if ready, ok := m.(edgeproto.Ready); !ok || ready.State != state {
		t.Fatalf("reconnect: edge sent %+v, want ready and %s", m, state)
	}
}

// TestLeaveWaitsForAReconnectThatReadTheClaim has a server's leave arrive
// after the server's reconnect read the claim and before it installed its
// registration. The leave waits for the reconnect, which is told the
// server is claimed, and then removes nothing: its registration was
// replaced.
func TestLeaveWaitsForAReconnectThatReadTheClaim(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	leaver := claimedAgentWith(t, e, signer)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyAccount)

	msgs := reconnect(t, e, signer, edgeproto.PolicyAccount)
	if !wantRead(t, read) {
		t.Fatal("the reconnect read the server unclaimed before the leave")
	}
	send(t, leaver.ws, edgeproto.Unenroll{})
	wantClosed(t, waiting, "the leave waiting for the reconnect")
	close(proceed)
	wantReady(t, answer(t, msgs), edgeproto.StateClaimed)
	_ = leaver.closedWith(t)
	e.dir.mu.Lock()
	defer e.dir.mu.Unlock()
	if len(e.dir.unenrolled) != 0 || !e.dir.owners[leaver.id] {
		t.Fatalf("removals %v, claimed %v: want the replaced leave to remove nothing", e.dir.unenrolled, e.dir.owners[leaver.id])
	}
}

// TestReconnectWaitsForARunningLeave has a server reconnect while its
// leave's removal waits for the database: the reconnect neither installs
// its registration nor cancels the removal, and once the removal commits
// it is told the server is unclaimed.
func TestReconnectWaitsForARunningLeave(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	leaver := claimedAgentWith(t, e, signer)
	removing, commit := holdRemoval(e)
	waiting := waitTurn(e)

	send(t, leaver.ws, edgeproto.Unenroll{})
	wantClosed(t, removing, "the leave's removal")
	msgs := reconnect(t, e, signer, edgeproto.PolicyAccount)
	select {
	case <-waiting:
	case m := <-msgs:
		t.Fatalf("reconnect during the removal: edge sent %+v before the removal committed", m)
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnect neither waited nor was answered")
	}
	close(commit)
	wantReady(t, answer(t, msgs), edgeproto.StateUnclaimed)
	wantLeft(t, e, leaver)
}

// TestReconnectAfterALeaveStarted has a server reconnect after its leave
// started its removal, which then commits before the reconnect installs
// its registration. The reconnect is told the server is unclaimed.
func TestReconnectAfterALeaveStarted(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	leaver := claimedAgentWith(t, e, signer)
	removing, commit := holdRemoval(e)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyAccount)

	send(t, leaver.ws, edgeproto.Unenroll{})
	wantClosed(t, removing, "the leave's removal")
	msgs := reconnect(t, e, signer, edgeproto.PolicyAccount)
	select {
	case <-waiting:
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnect neither waited nor read the claim")
	}
	close(commit)
	wantLeft(t, e, leaver)
	close(proceed)
	wantReady(t, answer(t, msgs), edgeproto.StateUnclaimed)
}

// removeWaiting starts the owner's removal of serverID, as the sign-in
// service's Remove does, and waits until it waits for the server's turn.
func removeWaiting(t *testing.T, e *env, waiting <-chan struct{}, serverID string, owner edgeproto.Account) <-chan error {
	t.Helper()
	removed := make(chan error, 1)
	go func() { removed <- e.r.Remove(context.Background(), serverID, owner) }()
	select {
	case <-waiting:
	case err := <-removed:
		t.Fatalf("the removal ended without waiting for the reconnect: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the removal did not wait for the reconnect within 5s")
	}
	return removed
}

func removalResult(t *testing.T, removed <-chan error) error {
	t.Helper()
	select {
	case err := <-removed:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the removal did not end within 5s")
		return nil
	}
}

// TestRemoveDuringAReconnect has the server's owner remove it after the
// server's reconnect read the claim and before it installed its
// registration. The removal waits; the reconnect is told claimed, and
// then the server is removed and told so.
func TestRemoveDuringAReconnect(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyAccount)

	msgs := reconnect(t, e, signer, edgeproto.PolicyAccount)
	if !wantRead(t, read) {
		t.Fatal("the reconnect read the server unclaimed before the removal")
	}
	removed := removeWaiting(t, e, waiting, a.id, account("owner"))
	close(proceed)
	if err := removalResult(t, removed); err != nil {
		t.Fatalf("remove: %v", err)
	}
	e.dir.mu.Lock()
	removals, claimed := len(e.dir.unenrolled), e.dir.owners[a.id]
	e.dir.mu.Unlock()
	if removals != 1 || claimed {
		t.Fatalf("removals %d, claimed %v: want the server removed once", removals, claimed)
	}
	wantReady(t, answer(t, msgs), edgeproto.StateClaimed)
	if _, ok := answer(t, msgs).(edgeproto.Carried); !ok {
		t.Fatal("reconnect: no carried after ready")
	}
	if m := answer(t, msgs); m == nil {
		t.Fatal("reconnect told claimed: the control channel closed without unenroll")
	} else if _, ok := m.(edgeproto.Unenroll); !ok {
		t.Fatalf("reconnect told claimed: edge sent %+v, want unenroll", m)
	}
}

// TestRemoveAfterATransfer has the server's owner remove it while the
// server's reconnect holds its turn, and the server's transfer to another
// account commit while the removal waits. The removal forgets nothing and
// tells the server nothing.
func TestRemoveAfterATransfer(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyAccount)

	msgs := reconnect(t, e, signer, edgeproto.PolicyAccount)
	if !wantRead(t, read) {
		t.Fatal("the reconnect read the server unclaimed before the removal")
	}
	removed := removeWaiting(t, e, waiting, a.id, account("owner"))
	if err := e.dir.TransferOwner(context.Background(), a.id, edgeproto.AccountPrincipal(account("next"))); err != nil {
		t.Fatal(err)
	}
	close(proceed)
	if err := removalResult(t, removed); err == nil {
		t.Fatal("the previous owner removed a transferred server")
	}
	wantReady(t, answer(t, msgs), edgeproto.StateClaimed)
	e.dir.mu.Lock()
	removals, claimed := len(e.dir.unenrolled), e.dir.owners[a.id]
	e.dir.mu.Unlock()
	e.r.mu.Lock()
	reg := e.r.servers[a.id]
	unenrolled := reg == nil || reg.unenrolled || reg.ctx.Err() != nil
	e.r.mu.Unlock()
	if removals != 0 || !claimed || unenrolled {
		t.Fatalf("removals %d, claimed %v, registration unenrolled %v: want the transferred server kept and not told", removals, claimed, unenrolled)
	}
}

// TestClaimDuringALeaveConnectionsEnrollment has an unclaimed server's
// running control channel report its first claim after a newer control
// channel of the server, such as `cloudfield-server edge leave` opens,
// read the server unclaimed and before it installed its registration.
// The report waits for that enrollment, then the claim is recorded and
// the newer channel, told unclaimed, is closed so that it reconnects. The
// server reconnects claimed and its leave removes the claim.
func TestClaimDuringALeaveConnectionsEnrollment(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)
	waiting := waitTurn(e)
	claiming := make(chan struct{}, 1)
	e.dir.mu.Lock()
	e.dir.claimHook = func() { claiming <- struct{}{} }
	e.dir.mu.Unlock()
	read, proceed := holdEnrollment(e, edgeproto.PolicyAccount)

	newer := dialControl(t, e)
	hello := helloFor(t, signer, e.origin, challenge(t, newer).Nonce)
	hello.AccessPolicy = edgeproto.PolicyAccount
	send(t, newer, hello)
	if wantRead(t, read) {
		t.Fatal("the newer channel read the server claimed before the claim")
	}
	send(t, a.ws, edgeproto.Claimed{ConnID: open.ConnID, Owner: edgeproto.AccountPrincipal(acct)})
	select {
	case <-waiting:
	case <-claiming:
		t.Fatal("the claim was recorded while the newer channel's enrollment held the turn")
	case <-time.After(5 * time.Second):
		t.Fatal("the claim report did not wait for the newer channel's enrollment")
	}
	close(proceed)
	m, err := recv(t.Context(), newer)
	if err != nil {
		t.Fatal(err)
	}
	wantReady(t, m, edgeproto.StateUnclaimed)
	for err == nil {
		_, err = recv(t.Context(), newer)
	}
	if !strings.Contains(err.Error(), errClaimRecorded.Error()) {
		t.Fatalf("newer channel told unclaimed closed with %v, want %v", err, errClaimRecorded)
	}
	if err := a.closedWith(t); !strings.Contains(err.Error(), errReplaced.Error()) {
		t.Fatalf("the reporting channel closed with %v, want %v", err, errReplaced)
	}
	if _, stored := e.dir.owner(a.id); !stored {
		t.Fatal("the claim the server reported is not stored")
	}

	leaver := enroll(t, e, signer)
	if leaver.ready.State != edgeproto.StateClaimed {
		t.Fatalf("reconnect after the claim: ready %s, want claimed", leaver.ready.State)
	}
	e.r.mu.Lock()
	reg := e.r.servers[a.id]
	live := reg != nil && reg.ctx.Err() == nil && reg.claimed
	e.r.mu.Unlock()
	if !live {
		t.Fatal("no live claimed registration after the reconnect")
	}
	go leaver.run()
	send(t, leaver.ws, edgeproto.Unenroll{})
	wantLeft(t, e, leaver)
}

// TestEnrollmentsOfOneServerInSequence has a server enroll twice at once
// with different policies, the second after the first read its claim and
// before the first installed its registration. The policy stored and the
// policy of the registration installed last agree.
func TestEnrollmentsOfOneServerInSequence(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	waiting := waitTurn(e)
	read, proceed := holdEnrollment(e, edgeproto.PolicyApprovedDevices)

	first := reconnect(t, e, signer, edgeproto.PolicyApprovedDevices)
	if !wantRead(t, read) {
		t.Fatal("the first reconnect read the server unclaimed")
	}
	second := reconnect(t, e, signer, edgeproto.PolicyAccount)
	var secondAnswer edgeproto.Message
	select {
	case <-waiting:
	case secondAnswer = <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("the second reconnect neither waited nor was answered")
	}
	close(proceed)
	if secondAnswer == nil {
		secondAnswer = answer(t, second)
	}
	wantReady(t, secondAnswer, edgeproto.StateClaimed)
	_ = answer(t, first) // ready, or closed when the second replaced it first
	e.r.mu.Lock()
	live := e.r.servers[a.id].policy
	e.r.mu.Unlock()
	e.dir.mu.Lock()
	stored := e.dir.policies[a.id]
	e.dir.mu.Unlock()
	if live != stored {
		t.Fatalf("live registration has policy %s, the edge stores %s", live, stored)
	}
}
