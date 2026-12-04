package relay

import (
	"context"
	"errors"
	"strings"
	"sync"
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
	e.dir.replaceHook = func([]edgeproto.DirectoryEntry) error {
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

// directoryClock drives the directory store: each wait it arms ends only
// when the test fires it, and its waits and store attempts are logged in
// the order it makes them.
type directoryClock struct {
	t      *testing.T
	e      *env
	timers chan armedWait

	mu  sync.Mutex
	log []storeEvent
}

// storeEvent is a store attempt of the directory naming login, or a wait.
type storeEvent struct {
	login string
	wait  time.Duration
}

// armedWait is a wait the store armed, after stores store attempts.
// The store goes on once the test calls release.
type armedWait struct {
	d      time.Duration
	stores int
	at     int
	fire   chan time.Time
	armed  chan struct{}
}

// release lets the store wait, with the wait already over if fire is set.
func (a armedWait) release(fire bool) {
	if fire {
		a.fire <- time.Time{}
	}
	close(a.armed)
}

// newDirectoryClock fails the store attempts of the login whose nth
// attempt fail selects.
func newDirectoryClock(t *testing.T, e *env, fail func(login string, n int) bool) *directoryClock {
	c := &directoryClock{t: t, e: e, timers: make(chan armedWait)}
	tries := map[string]int{}
	e.dir.mu.Lock()
	e.dir.replaceHook = func(entries []edgeproto.DirectoryEntry) error {
		login := entries[0].Login
		c.mu.Lock()
		c.log = append(c.log, storeEvent{login: login})
		tries[login]++
		n := tries[login]
		c.mu.Unlock()
		if fail(login, n) {
			return errors.New("database is locked")
		}
		return nil
	}
	e.dir.mu.Unlock()
	e.r.directoryAfter = func(d time.Duration) <-chan time.Time {
		c.mu.Lock()
		a := armedWait{d: d, at: len(c.log), fire: make(chan time.Time, 1), armed: make(chan struct{})}
		for _, ev := range c.log {
			if ev.login != "" {
				a.stores++
			}
		}
		c.log = append(c.log, storeEvent{wait: d})
		c.mu.Unlock()
		select {
		case c.timers <- a:
			select {
			case <-a.armed:
			case <-e.r.ctx.Done():
			}
		case <-e.r.ctx.Done():
		}
		return a.fire
	}
	return c
}

func (c *directoryClock) next() armedWait {
	c.t.Helper()
	select {
	case a := <-c.timers:
		return a
	case <-time.After(time.Minute):
		c.t.Fatalf("the directory store armed no wait; it did %v", c.events())
		return armedWait{}
	}
}

func (c *directoryClock) events() []storeEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]storeEvent(nil), c.log...)
}

// backoff fires the waits after each of the first failures-1 failed
// stores of a single push, checking that they double from
// directoryInterval, and returns the wait that completes the delay after
// the last failure, unreleased.
func (c *directoryClock) backoff(failures int) armedWait {
	c.t.Helper()
	for k := 1; ; k++ {
		want := min(c.e.r.directoryInterval<<(k-1), maxDirectoryRetry)
		var waited time.Duration
		for waited < want {
			a := c.next()
			if a.stores != k {
				c.t.Fatalf("a wait armed after %d stores while failure %d waits; log %v", a.stores, k, c.events())
			}
			waited += a.d
			if waited >= want && k == failures {
				if waited != want {
					c.t.Fatalf("failure %d waited %s, want %s", k, waited, want)
				}
				return a
			}
			a.release(true)
		}
		if waited != want {
			c.t.Fatalf("failure %d waited %s, want %s", k, waited, want)
		}
	}
}

// fireUntil fires every wait the store arms until cond holds.
func (c *directoryClock) fireUntil(what string, cond func() bool) {
	c.t.Helper()
	deadline := time.After(time.Minute)
	for !cond() {
		select {
		case a := <-c.timers:
			a.release(true)
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			c.t.Fatalf("%s: not true within a minute; the store did %v", what, c.events())
		}
	}
}

// waitsBefore sums the waits logged from index from up to the next store
// of login, and reports whether there is one.
func waitsBefore(log []storeEvent, from int, login string) (time.Duration, bool) {
	var sum time.Duration
	for _, ev := range log[from:] {
		if ev.login == login {
			return sum, true
		}
		sum += ev.wait
	}
	return sum, false
}

func countStores(log []storeEvent, login string) int {
	n := 0
	for _, ev := range log {
		if ev.login == login {
			n++
		}
	}
	return n
}

func currentRegistration(e *env, id string) *registration {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	return e.r.servers[id]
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
		return w != nil && w.pending != nil && w.pending.entries[0].Login == "newer"
	})
	close(resume)
	eventually(t, "the newer push stored at the fourth attempt", storedDirectory(e, id, "newer"))
	if n := attempts(); n != 4 {
		t.Fatalf("stored after %d attempts, want 4", n)
	}
	pushDirectory(t, a.ws, "after")
	eventually(t, "a push on the same control channel stored", storedDirectory(e, id, "after"))

	e.dir.mu.Lock()
	e.dir.replaceHook = func([]edgeproto.DirectoryEntry) error { return edgeproto.Refusal("directory refused for this test") }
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
	old := currentRegistration(e, id)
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
	a, signer, id := claimedServer(t, e)
	c := newDirectoryClock(t, e, func(login string, _ int) bool { return login == "before" })

	pushDirectory(t, a.ws, "before")
	held := c.backoff(4)
	held.release(false)
	_ = a.ws.CloseNow()
	b := enroll(t, e, signer)
	pushDirectory(t, b.ws, "back")
	c.fireUntil("the reconnected server's push stored, with the closed channel's wait never over",
		storedDirectory(e, id, "back"))

	log := c.events()
	if n := countStores(log, "before"); n != 4 {
		t.Fatalf("the closed channel's push was tried %d times, want 4; log %v", n, log)
	}
	if waited, _ := waitsBefore(log, held.at+1, "back"); waited != 0 {
		t.Fatalf("the reconnected server's push waited %s more after the closed channel's wait; log %v", waited, log)
	}
}

// The closed channel's retry wait is over by the time the store sees the
// channel ended.
func TestRetryOfAClosedChannelEndsWithoutAStore(t *testing.T) {
	e := newEnv(t)
	a, signer, id := claimedServer(t, e)
	c := newDirectoryClock(t, e, func(login string, _ int) bool { return login == "before" })

	pushDirectory(t, a.ws, "before")
	held := c.backoff(2)
	old := currentRegistration(e, id)
	_ = a.ws.CloseNow()
	within(t, time.Minute, "the closed control channel ended", func() bool { return old.ctx.Err() != nil })
	held.release(true)
	b := enroll(t, e, signer)
	pushDirectory(t, b.ws, "back")
	c.fireUntil("the reconnected server's push stored", storedDirectory(e, id, "back"))

	log := c.events()
	if n := countStores(log, "before"); n != 2 {
		t.Fatalf("the closed channel's push was tried %d times, want 2; log %v", n, log)
	}
	if waited, _ := waitsBefore(log, held.at+1, "back"); waited != 0 {
		t.Fatalf("the reconnected server's push waited %s after the closed channel's retry; log %v", waited, log)
	}
}

// The server reconnects just as a long retry wait of its old channel
// ends, and the database fails the new channel's first store too.
func TestReconnectedServerStartsAtTheUsualRetry(t *testing.T) {
	e := newEnv(t)
	a, signer, id := claimedServer(t, e)
	c := newDirectoryClock(t, e, func(login string, n int) bool { return login == "before" || n == 1 })

	pushDirectory(t, a.ws, "before")
	held := c.backoff(3)
	held.release(true)
	b := enroll(t, e, signer)
	pushDirectory(t, b.ws, "back")
	c.fireUntil("the reconnected server's push stored", storedDirectory(e, id, "back"))

	log := c.events()
	first := 0
	for log[first].login != "back" {
		first++
	}
	waited, ok := waitsBefore(log, first+1, "back")
	if !ok || waited != e.r.directoryInterval {
		t.Fatalf("the reconnected server's failed push waited %s before its next store, want %s; log %v",
			waited, e.r.directoryInterval, log)
	}
}

// pushMembers pushes a directory labelled login that names members.
func pushMembers(t *testing.T, ws *websocket.Conn, login string, members ...edgeproto.Account) {
	t.Helper()
	d := directoryOf(login)
	for _, m := range members {
		d.Entries = append(d.Entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: m.Provider, Subject: m.Subject, Role: "collaborator"})
	}
	send(t, ws, d)
}

func noDirectoryWorker(e *env, id string) func() bool {
	return func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		return e.r.directories[id] == nil
	}
}

// An operator deletes a member's account while a push that still names
// the member waits to be stored again. The server learns of the deletion
// only when it next enrolls, so it pushes nothing meanwhile.
func TestRetryAfterAnAccountDeletionStoresNothing(t *testing.T) {
	e := newEnv(t)
	a, _, id := claimedServer(t, e)
	gone, stays := account("gone"), account("stays")
	e.dir.addMember(id, gone)
	c := newDirectoryClock(t, e, func(login string, n int) bool { return login == "change" && n == 1 })

	pushMembers(t, a.ws, "change", gone, stays)
	held := c.backoff(1)
	e.dir.deleteAccount(id, gone, time.Now())
	held.release(true)
	c.fireUntil("the directory store ended", noDirectoryWorker(e, id))

	if log := c.events(); countStores(log, "change") != 1 {
		t.Fatalf("the push from before the deletion was stored again; log %v", log)
	}
	_, token := e.addDevice(t, gone, "signed-in-again")
	if status, text := e.get(t, id, bearerHeader(token)); text != string(edgeproto.RefusalNotMember) {
		t.Fatalf("the deleted account, signed in again: %d %q, want %q", status, text, edgeproto.RefusalNotMember)
	}
}

func TestRetryAfterAnEarlierAccountDeletionStores(t *testing.T) {
	e := newEnv(t)
	a, _, id := claimedServer(t, e)
	gone, stays := account("gone"), account("stays")
	e.dir.addMember(id, gone)
	c := newDirectoryClock(t, e, func(login string, n int) bool { return login == "change" && n == 1 })

	e.dir.deleteAccount(id, gone, time.Now())
	pushMembers(t, a.ws, "change", stays)
	c.backoff(1).release(true)
	c.fireUntil("the retry stored", func() bool {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		d := e.dir.dirs[id]
		return len(d) == 2 && d[1].Subject == stays.Subject
	})
	if log := c.events(); countStores(log, "change") != 2 {
		t.Fatalf("the push was tried %d times, want 2; log %v", countStores(log, "change"), log)
	}
}

// The push waiting to be stored again removes a member, and the account
// deletion that overtakes it is of another member. The server pushes
// nothing more on its own: its directory did not change since.
func TestDroppedRetryClosesTheControlChannel(t *testing.T) {
	e := newEnv(t)
	a, signer, id := claimedServer(t, e)
	gone, removed, stays := account("gone"), account("removed"), account("stays")
	e.dir.addMember(id, gone)
	e.dir.addMember(id, removed)
	c := newDirectoryClock(t, e, func(login string, n int) bool { return login == "change" && n == 1 })

	pushMembers(t, a.ws, "change", gone, stays)
	held := c.backoff(1)
	reg := currentRegistration(e, id)
	e.dir.deleteAccount(id, gone, time.Now())
	held.release(true)
	within(t, time.Minute, "the control channel ended", func() bool { return reg.ctx.Err() != nil })
	if cause := context.Cause(reg.ctx); !errors.Is(cause, ErrDeletionOwed) {
		t.Fatalf("the control channel ended with %v, want %v", cause, ErrDeletionOwed)
	}
	if err := waitClosed(t, a.ws); !strings.Contains(err.Error(), ErrDeletionOwed.Error()) {
		t.Fatalf("the server was told %v, want %v", err, ErrDeletionOwed)
	}

	b := enroll(t, e, signer)
	go b.run()
	if got := next[edgeproto.AccountDeleted](t, b); got != (edgeproto.AccountDeleted{Provider: gone.Provider, Subject: gone.Subject}) {
		t.Fatalf("the reconnected server was sent %+v, want the deletion of %s", got, gone.Subject)
	}
	pushMembers(t, b.ws, "whole", stays)
	c.fireUntil("the reconnected server's push stored", storedMembers(e, id, "whole", stays))
	_, token := e.addDevice(t, removed, "removed-laptop")
	if status, text := e.get(t, id, bearerHeader(token)); text != string(edgeproto.RefusalNotMember) {
		t.Fatalf("the member the dropped push removed: %d %q, want %q", status, text, edgeproto.RefusalNotMember)
	}
}

// storedMembers reports whether id stores the directory pushMembers
// pushed as login with members.
func storedMembers(e *env, id, login string, members ...edgeproto.Account) func() bool {
	return func() bool {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		d := e.dir.dirs[id]
		if len(d) != 1+len(members) || d[0].Login != login {
			return false
		}
		for i, m := range members {
			if d[1+i].Subject != m.Subject {
				return false
			}
		}
		return true
	}
}
