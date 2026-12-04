package relay

import (
	"errors"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

func directoryOf(login string) edgeproto.Directory {
	return edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: login, Role: "viewer",
			ExpiresAt: time.Now().Add(time.Hour)},
	}}
}

func pushDirectory(t *testing.T, ws *websocket.Conn, login string) {
	t.Helper()
	send(t, ws, directoryOf(login))
}

func storedDirectory(e *env, id, login string) func() bool {
	return func() bool {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		d := e.dir.dirs[id]
		return len(d) == 1 && d[0].Login == login
	}
}

// claimedServer enrolls a claimed server and returns it with its id.
func claimedServer(t *testing.T, e *env) (*agent, ssh.Signer, string) {
	t.Helper()
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.owners[id] = true
	e.dir.mu.Unlock()
	return enroll(t, e, signer), signer, id
}

// failStores fails ReplaceDirectory with a plain error at the attempts
// fail selects, and returns the number of attempts made so far.
func failStores(e *env, fail func(n int) bool) func() int {
	attempts := 0
	e.dir.mu.Lock()
	e.dir.replaceHook = func() error {
		e.dir.mu.Lock()
		attempts++
		n := attempts
		e.dir.mu.Unlock()
		if fail(n) {
			return errors.New("database is locked")
		}
		return nil
	}
	e.dir.mu.Unlock()
	return func() int {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		return attempts
	}
}

func TestDirectoryStoreFailureKeepsTheControlChannel(t *testing.T) {
	e := newEnv(t)
	e.r.directoryInterval = 20 * time.Millisecond
	a, _, id := claimedServer(t, e)

	failing, resume := make(chan struct{}), make(chan struct{})
	attempts := failStores(e, func(n int) bool {
		if n == 1 {
			close(failing)
			<-resume
		}
		return n <= 3
	})

	pushDirectory(t, a.ws, "older")
	<-failing
	pushDirectory(t, a.ws, "newer")
	eventually(t, "the newer push waiting", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		w := e.r.directories[id]
		return w != nil && w.pending && w.entries[0].Login == "newer"
	})
	close(resume)
	eventually(t, "the newer push stored at the fourth attempt", storedDirectory(e, id, "newer"))
	if n := attempts(); n != 4 {
		t.Fatalf("stored after %d attempts, want 4", n)
	}
	pushDirectory(t, a.ws, "after")
	eventually(t, "a push on the same control channel stored", storedDirectory(e, id, "after"))

	e.dir.mu.Lock()
	e.dir.replaceHook = func() error { return edgeproto.Refusal("directory refused for this test") }
	e.dir.mu.Unlock()
	pushDirectory(t, a.ws, "refused")
	if err := waitClosed(t, a.ws); !strings.Contains(err.Error(), "directory refused for this test") {
		t.Fatalf("a refused directory closed the control channel with %v", err)
	}
}

// A directory frame the old control channel read before the server
// enrolled again arrives while the new channel's push is being stored.
func TestFailedStoreOutlivesAPushFromAReplacedChannel(t *testing.T) {
	e := newEnv(t)
	e.r.directoryInterval = 20 * time.Millisecond
	_, signer, id := claimedServer(t, e)
	e.r.mu.Lock()
	old := e.r.servers[id]
	e.r.mu.Unlock()
	b := enroll(t, e, signer)

	failing, resume := make(chan struct{}), make(chan struct{})
	failStores(e, func(n int) bool {
		if n == 1 {
			close(failing)
			<-resume
		}
		return n == 1
	})
	pushDirectory(t, b.ws, "current")
	<-failing
	e.r.replaceDirectory(old, directoryOf("replaced"))
	close(resume)
	eventually(t, "the current channel's push stored", storedDirectory(e, id, "current"))
}

// The server goes away while a failed store waits its doubled delay and
// comes back once the database recovers.
func TestReconnectDoesNotWaitOutADeadChannelsRetry(t *testing.T) {
	e := newEnv(t)
	e.r.directoryInterval = 500 * time.Millisecond
	a, signer, id := claimedServer(t, e)

	// The fourth failure waits 500ms doubled three times: 4s.
	const failures = 4
	attempts := failStores(e, func(n int) bool { return n <= failures })
	pushDirectory(t, a.ws, "before")
	within(t, 20*time.Second, "the push waiting its longest retry", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		w := e.r.directories[id]
		return attempts() == failures && w != nil && w.pending
	})

	_ = a.ws.CloseNow()
	b := enroll(t, e, signer)
	pushDirectory(t, b.ws, "back")
	within(t, 2500*time.Millisecond, "the reconnected server's push stored, not after the closed channel's retry",
		storedDirectory(e, id, "back"))
	if n := attempts(); n != failures+1 {
		t.Fatalf("%d store attempts, want %d: the closed channel's push was tried again", n, failures+1)
	}
}
