package edgeagent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// confirming is an agent enrolled with an edge that confirms claims,
// which its claims wait up to wait for, with a claim code issued and a
// claim connection open.
func confirming(t *testing.T, wait time.Duration) (*fakeEdge, *Agent, *edgeControl, fakeClaim, string) {
	t.Helper()
	edge := newFakeEdge(t)
	edge.confirms = true
	sshd := newFakeSSH()
	a := newAgentWith(t, Config{EdgeURL: edge.srv.URL, DataDir: t.TempDir(), SSH: sshd})
	a.claimWait = wait
	run(t, a)
	ec := edge.nextControl(t)
	expect[edgeproto.Directory](t, ec)
	code := issueFor(t, a)
	connID := edgeproto.NewConnID()
	edge.openKind(ec, edgeproto.KindClaim, connID, edge.grant(t, claimGrant(t, a, connID)))
	expect[edgeproto.OpenResult](t, ec)
	data := edge.nextData(t)
	t.Cleanup(func() { _ = data.CloseNow() })
	return edge, a, ec, nextClaim(t, sshd), code
}

// attemptAsync presents code on c and sends the attempt's error when it
// returns. admitted is set once the claimant was admitted.
func attemptAsync(c fakeClaim, code string, admitted *atomic.Bool) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- c.attempt(code, claimOK, func(string) error { admitted.Store(true); return nil })
	}()
	return done
}

func outcome(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(waitFor):
		t.Fatal("the claim did not end")
		return nil
	}
}

// The claimant is admitted, the owner recorded and the code destroyed
// only once the edge answered that it recorded the claim.
func TestClaimWaitsForTheEdgeToConfirm(t *testing.T) {
	_, a, ec, c, code := confirming(t, time.Hour)
	var admitted atomic.Bool
	done := attemptAsync(c, code, &admitted)
	report := expect[edgeproto.Claimed](t, ec)
	if !report.Confirm || report.ConnID != c.grant.ConnID || report.Owner != edgeproto.AccountPrincipal(testOwner) {
		t.Fatalf("report %+v", report)
	}
	if o, _ := a.state.Owner(); o != nil || admitted.Load() {
		t.Fatalf("before the edge answered: owner %+v, admitted %v", o, admitted.Load())
	}
	ec.send(edgeproto.ClaimResult{ConnID: report.ConnID, Owner: report.Owner})
	if err := outcome(t, done); err != nil {
		t.Fatalf("confirmed claim: %v", err)
	}
	if o, _ := a.state.Owner(); o == nil || *o != testOwner || !admitted.Load() {
		t.Fatalf("after the edge confirmed: owner %+v, admitted %v", o, admitted.Load())
	}
	if _, ok, _ := a.state.ClaimCode(); ok {
		t.Fatal("the claim code is left after the claim")
	}
}

// An edge that refuses the claim leaves nobody admitted and the code
// with its attempt spent; the control connection stays.
func TestClaimTheEdgeRefusedAdmitsNobody(t *testing.T) {
	_, a, ec, c, code := confirming(t, time.Hour)
	var admitted atomic.Bool
	done := attemptAsync(c, code, &admitted)
	report := expect[edgeproto.Claimed](t, ec)
	ec.send(edgeproto.ClaimResult{ConnID: report.ConnID, Owner: report.Owner, Error: "ownership report refused: no claim grant remains"})
	err := outcome(t, done)
	if err == nil || err.Error() != "the edge did not record the claim: ownership report refused: no claim grant remains" || admitted.Load() {
		t.Fatalf("refused claim: %v, admitted %v", err, admitted.Load())
	}
	if c, ok, _ := a.state.ClaimCode(); !ok || c.AttemptsLeft != edgeproto.ClaimCodeAttempts-1 {
		t.Fatalf("claim code after the refusal: %+v, %v", c, ok)
	}
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
}

// An edge that does not answer within the claim's wait: nobody is
// admitted, the claimant gets the timeout and the same command to run
// again, and the server ends the control connection, so the next one
// reconciles the owner.
func TestUnansweredClaimEndsTheControlConnection(t *testing.T) {
	edge, a, _, c, code := confirming(t, 50*time.Millisecond)
	var admitted atomic.Bool
	err := outcome(t, attemptAsync(c, code, &admitted))
	if err == nil || !strings.HasPrefix(err.Error(), "the edge did not answer the claim within 50ms. ") || !strings.HasSuffix(err.Error(), claimRerun) ||
		admitted.Load() {
		t.Fatalf("unanswered claim: %v, admitted %v", err, admitted.Load())
	}
	if c, ok, _ := a.state.ClaimCode(); !ok || c.AttemptsLeft != edgeproto.ClaimCodeAttempts-1 {
		t.Fatalf("claim code after the timeout: %+v, %v", c, ok)
	}
	expect[edgeproto.Directory](t, edge.nextControl(t))
}

// A claim waiting for the edge holds the state lock, and the enrollments
// that follow do not wait for it: `edge leave` sends its Unenroll while
// the claim still waits, and the server's next control connection
// enrolls as soon as the one the claim waited on ends, which ends the
// claim. Neither can run into the edge's 10 s limit for its first
// message.
func TestEnrollmentsDoNotWaitBehindAClaim(t *testing.T) {
	edge, a, ec, c, code := confirming(t, time.Hour)
	var admitted atomic.Bool
	done := attemptAsync(c, code, &admitted)
	expect[edgeproto.Claimed](t, ec)

	leaver, err := New(Config{EdgeURL: edge.srv.URL, DataDir: a.cfg.DataDir, HostKey: a.cfg.HostKey})
	if err != nil {
		t.Fatal(err)
	}
	left := make(chan error, 1)
	go func() { left <- leaver.Leave(context.Background()) }()
	expect[edgeproto.Unenroll](t, edge.nextControl(t))
	select {
	case err := <-done:
		t.Fatalf("the claim ended before the leave's Unenroll: %v", err)
	default:
	}

	_ = ec.c.CloseNow()
	// The leave destroys the code once the claim lets go of the state
	// lock, before or after the claim reads it for its advice.
	if err := outcome(t, done); err == nil || !strings.HasSuffix(err.Error(), claimRerun) && !strings.HasSuffix(err.Error(), claimNewCode) ||
		admitted.Load() {
		t.Fatalf("claim whose control connection ended: %v, admitted %v", err, admitted.Load())
	}
	expect[edgeproto.Directory](t, edge.nextControl(t))
	if err := outcome(t, left); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if _, ok, _ := a.state.ClaimCode(); ok {
		t.Fatal("the claim code is left after the leave")
	}
}

// A claim still admitting the claimant when its control connection ends
// finishes before the server dials the next one, so that enrollment's
// owner check, after the edge's ready, does not wait for it.
func TestNextConnectionFollowsAnAdmittingClaim(t *testing.T) {
	edge, _, ec, c, code := confirming(t, time.Hour)
	admitting, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- c.attempt(code, claimOK, func(string) error {
			close(admitting)
			<-release
			return nil
		})
	}()
	report := expect[edgeproto.Claimed](t, ec)
	ec.send(edgeproto.ClaimResult{ConnID: report.ConnID, Owner: report.Owner})
	select {
	case <-admitting:
	case <-time.After(waitFor):
		t.Fatal("the confirmed claim did not admit the claimant")
	}
	_ = ec.c.CloseNow()
	select {
	case <-edge.controls:
		t.Fatal("the server enrolled again while a claim was admitting the claimant")
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	if err := outcome(t, done); err != nil {
		t.Fatalf("claim confirmed before its connection ended: %v", err)
	}
	expect[edgeproto.Directory](t, edge.nextControl(t))
}

// A second claim while one waits for the edge is refused before it
// spends an attempt.
func TestSecondClaimWhileOneWaits(t *testing.T) {
	_, a, ec, c, code := confirming(t, time.Hour)
	var admitted atomic.Bool
	done := attemptAsync(c, code, &admitted)
	report := expect[edgeproto.Claimed](t, ec)
	before, _, _ := a.state.ClaimCode()
	if err := c.attempt(code, claimOK, claimOK); err != errClaimWaits {
		t.Fatalf("second claim: %v, want %v", err, errClaimWaits)
	}
	if after, _, _ := a.state.ClaimCode(); after != before {
		t.Fatalf("claim code %+v after the refused second claim, %+v before", after, before)
	}
	ec.send(edgeproto.ClaimResult{ConnID: report.ConnID, Owner: report.Owner})
	if err := outcome(t, done); err != nil {
		t.Fatalf("first claim: %v", err)
	}
}

// A claim whose code was replaced since says to get a new code, even
// though the replacement can claim: the claimant holds the old one.
func TestLostClaimOfAReplacedCodeSaysNewCode(t *testing.T) {
	_, a, _, _, _ := confirming(t, time.Hour)
	old, _, _ := a.state.ClaimCode()
	issueFor(t, a)
	lost := errors.New("the connection dropped")
	if err := a.unrecorded(lost, old.Hash); !strings.HasSuffix(err.Error(), claimNewCode) {
		t.Fatalf("lost claim of a replaced code: %v, want it to end with %q", err, claimNewCode)
	}
	now, _, _ := a.state.ClaimCode()
	if err := a.unrecorded(lost, now.Hash); !strings.HasSuffix(err.Error(), claimRerun) {
		t.Fatalf("lost claim of the current code: %v, want it to end with %q", err, claimRerun)
	}
}
