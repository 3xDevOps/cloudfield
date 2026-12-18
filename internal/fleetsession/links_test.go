package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// wire is the connection a controller's link came on. during, when set,
// runs inside each shut.
type wire struct {
	shuts  atomic.Int32
	during func()
}

func (w *wire) shut() {
	w.shuts.Add(1)
	if w.during != nil {
		w.during()
	}
}

// connect opens a link on a new connection for the controller of team that
// holds host, with a certificate at epoch.
func (b *bench) connect(s *Sessions, team string, epoch int64, host ed25519.PrivateKey) (*workercheck.Link, *wire, error) {
	w := &wire{}
	l, err := s.OpenLink(b.certificate(b.identity, team, epoch, host), host.Public().(ed25519.PublicKey), b.now, w.shut)
	return l, w, err
}

// deny hands the fleet link's hook the deny list numbered seq, which names
// the controllers that hold hosts.
func (b *bench) deny(s *Sessions, seq uint64, hosts ...ed25519.PrivateKey) error {
	controllers := []string{}
	for _, host := range hosts {
		controllers = append(controllers, encodeKey(host.Public().(ed25519.PublicKey)))
	}
	list := checktest.Sign(b.identity, signed.DenyList, workercheck.DenyList{
		Version: 1, Operator: testOperator, CellID: testCell, Seq: seq, IssuedAt: signed.At(b.now),
		Controllers: controllers, Workers: []string{}, Teams: []string{},
	})
	return s.Options(fleetlink.Options{}).ApplyDenyList(context.Background(), testOperator, testCell, string(signed.DenyList), list, keys(b.identity)(b.now), b.now)
}

// startOn is start with the checks' state kept in store.
func (b *bench) startOn(store workercheck.Store) *Sessions {
	b.t.Helper()
	s := &Sessions{limits: &applied{Enforcer: b.machine, teams: map[teamkey.Key]bool{}}, localReady: true, links: map[*workercheck.Link]*conn{}}
	var err error
	s.worker, err = workercheck.New(workercheck.Config{
		Operator: testOperator, Cell: testCell, Worker: testWorker, Store: store, Enforcer: s.limits,
		Identity: keys(b.identity), Placement: keys(b.placement), Closed: s.cutLink,
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

// twoTeams assigns teams A and B at epoch 3.
func (b *bench) twoTeams(s *Sessions) {
	b.t.Helper()
	for _, team := range []string{teamA, teamB} {
		if err := b.assign(s, team, 3, 1); err != nil {
			b.t.Fatalf("assign %s: %v", team, err)
		}
	}
}

// keeps fails the test unless the session path keeps the connections of
// just open links, and none that is still to shut.
func keeps(t *testing.T, s *Sessions, open int) {
	t.Helper()
	s.linksMu.Lock()
	defer s.linksMu.Unlock()
	if len(s.links) != open || len(s.cut) != 0 {
		t.Errorf("the session path keeps %d open connections and %d to shut, want %d and none", len(s.links), len(s.cut), open)
	}
}

func shuts(t *testing.T, what string, w *wire, want int32) {
	t.Helper()
	if got := w.shuts.Load(); got != want {
		t.Errorf("%s was shut %d times, want %d", what, got, want)
	}
}

// A deny list shuts the connection of each link it names, once, before the
// fleet link's hook returns, and no other.
func TestADenyListShutsTheConnectionsItNames(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	denied := testKey(11)
	_, named, err := b.connect(s, teamA, 3, denied)
	if err != nil {
		t.Fatal(err)
	}
	beside, same, err := b.connect(s, teamA, 3, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	other, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.deny(s, 1, denied); err != nil {
		t.Fatal(err)
	}
	shuts(t, "the denied controller's connection", named, 1)
	if err = b.deny(s, 1, denied); err != nil {
		t.Fatal(err)
	}
	shuts(t, "the denied controller's connection, its deny list handed on twice", named, 1)
	shuts(t, "the connection of its team's other controller", same, 0)
	shuts(t, "another team's connection", apart, 0)
	for _, l := range []*workercheck.Link{beside, other} {
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != l.Team {
			t.Errorf("a call on a link the deny list does not name acts for %q, %v", team, teamErr)
		}
	}
	// A link that was refused has no connection to shut.
	if _, refused, openErr := b.connect(s, teamA, 3, denied); !errors.Is(openErr, workercheck.ErrDenied) {
		t.Errorf("the denied controller's next link: %v", openErr)
	} else {
		s.Close()
		shuts(t, "the connection of a refused link", refused, 0)
	}
}

// A higher epoch of a team, from a serve order or from a certificate,
// shuts the connections of that team's earlier links. A withdrawal at the
// same epoch shuts none: the controller goes on with what it has here
// until the team is removed.
func TestAHigherEpochAndARemovalShutATeamsConnections(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	other, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	_, third, err := b.connect(s, teamA, 3, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.assign(s, teamA, 4, 2); err != nil {
		t.Fatal(err)
	}
	shuts(t, "a connection at epoch 3 after a serve order at 4", third, 1)

	_, fourth, err := b.connect(s, teamA, 4, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	fifthLink, fifth, err := b.connect(s, teamA, 5, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	shuts(t, "a connection at epoch 4 after a certificate at 5", fourth, 1)
	shuts(t, "the connection the certificate at 5 came on", fifth, 0)

	if err = b.order(s, teamA, workercheck.ActionWithdraw, 5, 3); err != nil {
		t.Fatal(err)
	}
	shuts(t, "a withdrawn team's connection at its epoch", fifth, 0)
	if team, teamErr := s.Team(WithLink(t.Context(), fifthLink)); teamErr != nil || team != teamA {
		t.Errorf("a call of a withdrawn team's controller acts for %q, %v", team, teamErr)
	}
	if err = b.remove(s, teamA, 5, 3); err != nil {
		t.Fatal(err)
	}
	shuts(t, "a removed team's connection", fifth, 1)
	if team, teamErr := s.Team(WithLink(t.Context(), fifthLink)); !errors.Is(teamErr, workercheck.ErrLinkClosed) {
		t.Errorf("a call of a removed team's controller acts for %q, %v", team, teamErr)
	}

	shuts(t, "a connection at epoch 3, later", third, 1)
	shuts(t, "a connection at epoch 4, later", fourth, 1)
	shuts(t, "another team's connection", apart, 0)
	if team, teamErr := s.Team(WithLink(t.Context(), other)); teamErr != nil || team != teamB {
		t.Errorf("a call of another team's controller acts for %q, %v", team, teamErr)
	}
}

// CloseLink shuts its link's connection and Close every one, each once,
// however often and in whatever order they and the checks end a link.
func TestClosingShutsEachConnectionOnce(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	denied := testKey(11)
	cutLink, cut, err := b.connect(s, teamA, 3, denied)
	if err != nil {
		t.Fatal(err)
	}
	closedLink, closed, err := b.connect(s, teamA, 3, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	last, open, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.deny(s, 1, denied); err != nil {
		t.Fatal(err)
	}
	s.CloseLink(cutLink)
	s.CloseLink(closedLink)
	s.CloseLink(closedLink)
	shuts(t, "a closed link's connection", closed, 1)
	shuts(t, "an open link's connection", open, 0)
	keeps(t, s, 1)
	if team, teamErr := s.Team(WithLink(t.Context(), closedLink)); !errors.Is(teamErr, workercheck.ErrLinkClosed) {
		t.Errorf("a call on a closed link acts for %q, %v", team, teamErr)
	}
	// The same deny list again, and another, find nothing left to shut.
	if err = b.deny(s, 2, denied, testKey(12)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s.Close()
	s.CloseLink(last)
	shuts(t, "a link's connection the checks cut and CloseLink then ended", cut, 1)
	shuts(t, "a closed link's connection after the shutdown", closed, 1)
	shuts(t, "an open link's connection after the shutdown", open, 1)
	keeps(t, s, 0)
	if team, teamErr := s.Team(WithLink(t.Context(), last)); teamErr == nil {
		t.Errorf("after the shutdown a call acts for %q", team)
	}
	if _, refused, openErr := b.connect(s, teamB, 3, testKey(14)); openErr == nil {
		t.Error("a link opened after the shutdown")
	} else {
		shuts(t, "the connection of a link refused after the shutdown", refused, 0)
	}
}

// A connection's shut may call back into the session path, and runs with
// no lock held, wherever the cut came from: the fleet link's hook, a call
// that handed the checks a deny list again, or the shutdown.
func TestAConnectionsShutMayCallTheSessionPath(t *testing.T) {
	b := newBench(t)
	store := &heldStore{}
	s := b.startOn(store)
	b.twoTeams(s)
	other, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	back := func(w *wire, l **workercheck.Link) {
		w.during = func() {
			s.CloseLink(*l)
			if team, teamErr := s.Team(WithLink(context.Background(), *l)); teamErr == nil {
				t.Errorf("a call on a link whose connection is being shut acts for %q", team)
			}
			_, _ = s.Team(WithLink(context.Background(), other))
			_ = s.MayStart(teamB)
		}
	}
	connect := func(host ed25519.PrivateKey) *wire {
		t.Helper()
		w := &wire{}
		var l *workercheck.Link
		back(w, &l)
		if l, err = s.OpenLink(b.certificate(b.identity, teamA, 3, host), host.Public().(ed25519.PublicKey), b.now, w.shut); err != nil {
			t.Fatal(err)
		}
		return w
	}

	firstHost, secondHost := testKey(11), testKey(12)
	first := connect(firstHost)
	within(t, "a deny list whose connection calls back", func() {
		if err = b.deny(s, 1, firstHost); err != nil {
			t.Errorf("the deny list: %v", err)
		}
	})
	shuts(t, "a connection the fleet link's hook cut", first, 1)

	// The checks cannot store the next list, so a call hands it to them
	// again with the session path's lock held.
	second := connect(secondHost)
	store.fail(errors.New("disk full"))
	if err = b.deny(s, 2, firstHost, secondHost); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	shuts(t, "a connection named by a deny list that is not in force", second, 0)
	store.fail(nil)
	within(t, "a call that puts the deny list in force", func() {
		if team, teamErr := s.Team(WithLink(t.Context(), other)); teamErr != nil || team != teamB {
			t.Errorf("a call of the team the deny list does not name acts for %q, %v", team, teamErr)
		}
	})
	shuts(t, "a connection a call's deny list cut", second, 1)

	// So does a start.
	startHost := testKey(15)
	viaStart := connect(startHost)
	store.fail(errors.New("disk full"))
	if err = b.deny(s, 3, firstHost, secondHost, startHost); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	store.fail(nil)
	within(t, "a start that puts the deny list in force", func() { _ = s.MayStart(teamB) })
	shuts(t, "a connection a start's deny list cut", viaStart, 1)
	keeps(t, s, 1)

	third := connect(testKey(14))
	within(t, "a shutdown whose connection calls back", s.Close)
	shuts(t, "a connection the shutdown ended", third, 1)
	shuts(t, "another team's connection at the shutdown", apart, 1)
	shuts(t, "the first connection, later", first, 1)
	shuts(t, "the second connection, later", second, 1)
	keeps(t, s, 0)
}

// The fleet link's hook returns for a deny list only once the connections
// it names are shut, also where a call began to shut one.
func TestADenyListIsNotTakenBeforeItsConnectionIsShut(t *testing.T) {
	b := newBench(t)
	store := &heldStore{}
	s := b.startOn(store)
	b.twoTeams(s)
	other, _, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	denied := testKey(11)
	_, named, err := b.connect(s, teamA, 3, denied)
	if err != nil {
		t.Fatal(err)
	}
	shutting, held := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	named.during = func() {
		close(shutting)
		<-held
	}
	store.fail(errors.New("disk full"))
	if err = b.deny(s, 1, denied); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	store.fail(nil)

	called := make(chan error, 1)
	go func() {
		_, teamErr := s.Team(WithLink(context.Background(), other))
		called <- teamErr
	}()
	within(t, "the call's shut of the denied connection", func() { <-shutting })
	taken, returned := make(chan error, 1), make(chan struct{})
	go func() {
		taken <- b.deny(s, 1, denied)
		close(returned)
	}()
	// The hook has begun: the checks hold nothing of the link now, so
	// only the connection keeps it from returning.
	within(t, "the deny list handed on again", func() {
		for taking := false; !taking; {
			s.mu.Lock()
			taking = s.denyTaking
			s.mu.Unlock()
			select {
			case <-returned:
				return
			default:
				runtime.Gosched()
			}
		}
	})
	time.Sleep(50 * time.Millisecond)
	select {
	case err = <-taken:
		t.Fatalf("the fleet link's hook returned %v while the connection was being shut", err)
	default:
	}
	release()
	within(t, "the hook and the call", func() {
		if err = <-taken; err != nil {
			t.Errorf("the deny list handed on again: %v", err)
		}
		if err = <-called; err != nil {
			t.Errorf("the call that put the deny list in force: %v", err)
		}
	})
	shuts(t, "the denied controller's connection", named, 1)
}

// Links of one team open, close and are cut by its rising epoch all at
// once: each connection that got a link is shut once, none that was
// refused is, and another team's link is untouched.
func TestLinksOpeningAndClosingAtOnce(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	other, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	for i := range int64(60) {
		epoch := 3 + i
		var (
			wg     sync.WaitGroup
			l      *workercheck.Link
			w      *wire
			opened error
			raised error
			team   teamkey.Key
			called error
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			if l, w, opened = b.connect(s, teamA, epoch, testKey(11)); opened == nil && i%2 == 1 {
				s.CloseLink(l)
			}
		}()
		go func() {
			defer wg.Done()
			raised = b.assign(s, teamA, epoch+1, i+2)
		}()
		go func() {
			defer wg.Done()
			team, called = s.Team(WithLink(context.Background(), other))
		}()
		within(t, "a link, a serve order and a call at once", wg.Wait)
		switch {
		case raised != nil:
			t.Fatalf("the serve order at epoch %d: %v", epoch+1, raised)
		case called != nil || team != teamB:
			t.Fatalf("a call of another team acts for %q, %v", team, called)
		case opened == nil && w.shuts.Load() != 1:
			t.Fatalf("a connection at epoch %d was shut %d times after a serve order at %d", epoch, w.shuts.Load(), epoch+1)
		case opened != nil && (!errors.Is(opened, workercheck.ErrStaleEpoch) || w.shuts.Load() != 0):
			t.Fatalf("a link at epoch %d after a serve order at %d: %v, its connection shut %d times", epoch, epoch+1, opened, w.shuts.Load())
		}
	}
	shuts(t, "another team's connection", apart, 0)
}

// A serve order that raises a team's epoch as a link of the team opens
// finds the link's connection, and shuts it.
func TestALinkCutAsItOpensShutsItsConnection(t *testing.T) {
	b := newBench(t)
	store := &heldStore{saving: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(sync.OnceFunc(func() { close(store.release) }))
	s := b.startOn(store)
	b.twoTeams(s)
	store.mu.Lock()
	store.held = true
	store.mu.Unlock()

	var (
		wg     sync.WaitGroup
		l      *workercheck.Link
		w      *wire
		opened error
		raised error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		l, w, opened = b.connect(s, teamA, 4, testKey(11))
	}()
	within(t, "the checks writing the link's epoch", func() { <-store.saving })
	store.mu.Lock()
	store.held = false
	store.mu.Unlock()
	go func() {
		defer wg.Done()
		raised = b.assign(s, teamA, 5, 2)
	}()
	// The serve order now waits for the checks, or will find the link open.
	time.Sleep(20 * time.Millisecond)
	store.release <- struct{}{}
	within(t, "the link and the serve order", wg.Wait)
	if opened != nil || raised != nil {
		t.Fatalf("the link: %v, the serve order: %v", opened, raised)
	}
	shuts(t, "the connection of a link cut as it opened", w, 1)
	if team, err := s.Team(WithLink(t.Context(), l)); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a call on a link cut as it opened acts for %q, %v", team, err)
	}
	keeps(t, s, 0)
}

// A link with nothing to shut its connection is refused before the checks
// hear of its certificate: it raises no epoch and closes no link.
func TestALinkWithNothingToShutItsConnectionIsRefused(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	l, w, err := b.connect(s, teamA, 3, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	host := testKey(12)
	if _, err = s.OpenLink(b.certificate(b.identity, teamA, 4, host), host.Public().(ed25519.PublicKey), b.now, nil); err == nil {
		t.Fatal("a link opened with nothing to shut its connection")
	}
	shuts(t, "the connection of the team's link at the epoch before", w, 0)
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("a call on the team's link at the epoch before acts for %q, %v", team, teamErr)
	}
	if _, _, err = b.connect(s, teamA, 3, testKey(13)); err != nil {
		t.Errorf("a link at the epoch before: %v", err)
	}
}

// The shutdown ends every link at the checks before it shuts the first
// connection.
func TestTheShutdownEndsEveryLinkBeforeItShutsAConnection(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	a, first, err := b.connect(s, teamA, 3, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	other, second, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	live := func() {
		for _, l := range []*workercheck.Link{a, other} {
			if s.worker.Current(l) {
				t.Errorf("the checks hold the link of %s open while the shutdown shuts a connection", l.Team)
			}
		}
	}
	first.during, second.during = live, live
	s.Close()
	shuts(t, "team A's connection", first, 1)
	shuts(t, "team B's connection", second, 1)
	live()
}

// The shutdown returns only once every connection is shut, also one that
// CloseLink is still shutting.
func TestTheShutdownWaitsForAConnectionBeingShut(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	l, w, err := b.connect(s, teamA, 3, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	shutting, held := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	w.during = func() {
		close(shutting)
		<-held
	}
	ended, down := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		s.CloseLink(l)
	}()
	within(t, "the shut of the closed link's connection", func() { <-shutting })
	go func() {
		defer close(down)
		s.Close()
	}()
	select {
	case <-down:
		t.Fatal("the shutdown returned while a connection was being shut")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	within(t, "the shutdown and the closed link", func() {
		<-down
		<-ended
	})
	shuts(t, "the closed link's connection", w, 1)
	keeps(t, s, 0)
}
