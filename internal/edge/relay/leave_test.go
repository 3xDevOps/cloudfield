package relay

import (
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"golang.org/x/crypto/ssh"
)

// reconnect dials the control endpoint as the server signer holds the key
// of and sends its hello; the edge's answer arrives on the returned
// channel.
func reconnect(t *testing.T, e *env, signer ssh.Signer) <-chan edgeproto.Message {
	t.Helper()
	ws := dialControl(t, e)
	c := challenge(t, ws)
	send(t, ws, helloFor(t, signer, e.origin, c.Nonce))
	answer := make(chan edgeproto.Message, 1)
	go func() {
		m, _ := recv(t.Context(), ws)
		answer <- m
	}()
	return answer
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

func wantUnclaimed(t *testing.T, answer <-chan edgeproto.Message) {
	t.Helper()
	select {
	case m := <-answer:
		if ready, ok := m.(edgeproto.Ready); !ok || ready.State != edgeproto.StateUnclaimed {
			t.Fatalf("reconnect: edge sent %+v, want ready and unclaimed", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect: no answer within 5s")
	}
}

// TestLeaveBetweenAReconnectsReadAndItsSwap has a server's leave start,
// remove the server and end after the server's reconnect read the claim
// and before it installed its registration. The reconnect reads again
// and is told the server is unclaimed.
func TestLeaveBetweenAReconnectsReadAndItsSwap(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	leaver := claimedAgentWith(t, e, signer)
	read := make(chan bool, 2)
	proceed := make(chan struct{})
	e.dir.mu.Lock()
	e.dir.enrollHook = func(claimed bool) {
		read <- claimed
		<-proceed
	}
	e.dir.mu.Unlock()

	answer := reconnect(t, e, signer)
	select {
	case claimed := <-read:
		if !claimed {
			t.Fatal("the reconnect read the server unclaimed before the leave")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnect did not read the claim")
	}
	send(t, leaver.ws, edgeproto.Unenroll{})
	wantLeft(t, e, leaver)
	close(proceed)
	wantUnclaimed(t, answer)
}

// TestReconnectWaitsForARunningLeave has a server reconnect while its
// leave's removal waits for the database: the reconnect neither installs
// its registration nor cancels the removal, and once the removal commits
// it is told the server is unclaimed.
func TestReconnectWaitsForARunningLeave(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	leaver := claimedAgentWith(t, e, signer)
	removing := make(chan struct{})
	commit := make(chan struct{})
	e.dir.mu.Lock()
	e.dir.unenrollHook = func() {
		close(removing)
		<-commit
	}
	e.dir.mu.Unlock()
	waiting := make(chan struct{}, 1)
	e.r.leaveWait = func(string) { waiting <- struct{}{} }

	send(t, leaver.ws, edgeproto.Unenroll{})
	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		t.Fatal("the leave did not start its removal")
	}
	answer := reconnect(t, e, signer)
	select {
	case <-waiting:
	case m := <-answer:
		t.Fatalf("reconnect during the removal: edge sent %+v before the removal committed", m)
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnect neither waited nor was answered")
	}
	close(commit)
	wantUnclaimed(t, answer)
	wantLeft(t, e, leaver)
}
