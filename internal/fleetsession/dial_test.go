package fleetsession

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// target is the order s may dial team's controller under now.
func target(t *testing.T, s *Sessions, team string) workercheck.DialTarget {
	t.Helper()
	for _, held := range s.Targets() {
		if held.Team.String() == team {
			return held
		}
	}
	t.Fatalf("this machine may not dial team %s", team)
	return workercheck.DialTarget{}
}

// epochs is the epoch the checks hold for each team, as they stored it.
func (b *bench) epochs() map[string]int64 {
	b.t.Helper()
	state, err := workercheck.FileStore{Path: b.dir + "/host/checks.json"}.Load()
	if err != nil {
		b.t.Fatal(err)
	}
	return state.Epochs
}

// A dialed connection opens a link only under the order held for its team
// when the link opens, for a certificate of that team at that epoch that
// names the key the connection proved. A refusal changes nothing: no
// team's epoch, and no open link.
func TestADialedLinkOpensOnlyUnderTheOrderHeld(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	open3, live, err := b.connect(s, teamA, 3, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	other, apart, err := b.connect(s, teamB, 3, testKey(13))
	if err != nil {
		t.Fatal(err)
	}
	held := target(t, s, teamA)
	if held.Address == "" || held.Epoch != 3 || held.Seq != 1 || held.Ref == "" || held.Withdrawn {
		t.Fatalf("the order held for team A: %+v", held)
	}
	host := testKey(12)
	public := host.Public().(ed25519.PublicKey)
	forged := held
	forged.Address = "elsewhere.test:2222"

	for _, c := range []struct {
		name        string
		target      workercheck.DialTarget
		proved      ed25519.PublicKey
		certificate string
		want        error
	}{
		{"another team's certificate", held, public, b.certificate(b.identity, teamB, 3, host), workercheck.ErrTarget},
		{"another team's certificate at a higher epoch", held, public, b.certificate(b.identity, teamB, 9, host), workercheck.ErrTarget},
		{"a certificate at a higher epoch", held, public, b.certificate(b.identity, teamA, 4, host), workercheck.ErrStaleEpoch},
		{"a certificate at a lower epoch", held, public, b.certificate(b.identity, teamA, 2, host), workercheck.ErrStaleEpoch},
		{"a certificate that names another key", held, public, b.certificate(b.identity, teamA, 3, testKey(14)), workercheck.ErrHostKey},
		{"a key the certificate does not name", held, testKey(14).Public().(ed25519.PublicKey), b.certificate(b.identity, teamA, 3, host), workercheck.ErrHostKey},
		{"a certificate another key signed", held, public, b.certificate(testKey(9), teamA, 3, host), nil},
		{"a target with another address", forged, public, b.certificate(b.identity, teamA, 3, host), workercheck.ErrTarget},
		{"a target of a team with no order", workercheck.DialTarget{Team: "tcccccccccccc"}, public, b.certificate(b.identity, teamA, 3, host), workercheck.ErrTarget},
	} {
		w := &wire{}
		l, openErr := open(s.Dial(c.target), c.proved, c.certificate, b.now, w.shut)
		if openErr == nil || c.want != nil && !errors.Is(openErr, c.want) {
			t.Errorf("a link for %s: %v, %v", c.name, l, openErr)
		}
		shuts(t, "the connection of a link refused for "+c.name, w, 0)
	}

	// A connection that proved no key, a key of another kind, or two keys.
	unproved := &wire{}
	if _, err = s.Dial(held).Open(b.certificate(b.identity, teamA, 3, host), b.now, unproved.shut); err == nil {
		t.Error("a link on a connection that proved no host key")
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other256, err := ssh.NewPublicKey(&curve.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	d := s.Dial(held)
	if err = d.HostKey("", nil, other256); err == nil {
		t.Error("a connection's host key of another kind was taken")
	}
	if _, err = d.Open(b.certificate(b.identity, teamA, 3, host), b.now, unproved.shut); err == nil {
		t.Error("a link on a connection whose host key was of another kind")
	}
	proved, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	d = s.Dial(held)
	if err = d.HostKey("", nil, proved); err != nil {
		t.Fatal(err)
	}
	if err = d.HostKey("", nil, proved); err != nil {
		t.Errorf("a connection showed the same host key again: %v", err)
	}
	second, err := ssh.NewPublicKey(testKey(14).Public())
	if err != nil {
		t.Fatal(err)
	}
	if err = d.HostKey("", nil, second); err == nil {
		t.Error("a connection showed a second host key")
	}
	if _, err = d.Open(b.certificate(b.identity, teamA, 3, host), b.now, unproved.shut); err == nil {
		t.Error("a link on a connection that showed two host keys")
	}

	// A dial that outlasts its order: the team is assigned again at the
	// same epoch while the connection is made.
	stale := s.Dial(held)
	if err = b.assign(s, teamA, 3, 2); err != nil {
		t.Fatal(err)
	}
	staleWire := &wire{}
	if l, openErr := open(stale, public, b.certificate(b.identity, teamA, 3, host), b.now, staleWire.shut); !errors.Is(openErr, workercheck.ErrTarget) {
		t.Errorf("a link dialed under an order that was replaced: %v, %v", l, openErr)
	}

	shuts(t, "the connection of the team's open link", live, 0)
	shuts(t, "another team's connection", apart, 0)
	shuts(t, "a connection that proved no key", unproved, 0)
	shuts(t, "a connection dialed under a replaced order", staleWire, 0)
	keeps(t, s, 2)
	if got := b.epochs(); got[teamA] != 3 || got[teamB] != 3 {
		t.Errorf("the refused links left the teams at epochs %v", got)
	}
	for _, l := range []*workercheck.Link{open3, other} {
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != l.Team {
			t.Errorf("after the refused links a call on an open link acts for %q, %v", team, teamErr)
		}
	}
	if _, _, err = b.connect(s, teamA, 3, host); err != nil {
		t.Errorf("a link under the order held now: %v", err)
	}
}

// A withdrawn team's controller is dialed again where it was assigned, for
// the VMs it has here and nothing new. Its link ends, before the fleet
// link's hook returns, when the team is assigned again; a link opened
// while the team was assigned goes on.
func TestAWithdrawnTeamIsDialedForItsResidents(t *testing.T) {
	h := newHouse(t)
	assigned := target(t, h.s, teamA)
	before, ordinary, err := h.connect(h.s, teamA, 3, firstOfA)
	if err != nil {
		t.Fatal(err)
	}
	_, apart, err := h.connect(h.s, teamB, 3, onlyOfB)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	withdrawn := target(t, h.s, teamA)
	if !withdrawn.Withdrawn || withdrawn.Address != assigned.Address || withdrawn.Seq != 2 || withdrawn.Epoch != 3 || withdrawn.Ref == assigned.Ref {
		t.Fatalf("the order held for a withdrawn team with VMs here: %+v, assigned under %+v", withdrawn, assigned)
	}
	public := firstOfA.Public().(ed25519.PublicKey)
	if l, openErr := open(h.s.Dial(assigned), public, h.certificate(h.identity, teamA, 3, firstOfA), h.now, func() {}); !errors.Is(openErr, workercheck.ErrTarget) {
		t.Errorf("a link dialed under the assignment the withdrawal ended: %v, %v", l, openErr)
	}

	var acknowledged atomic.Bool
	again := &wire{}
	again.during = func() {
		if acknowledged.Load() {
			t.Error("the fleet link's hook returned before the connection dialed under the withdrawal was shut")
		}
	}
	l, err := open(h.s.Dial(withdrawn), public, h.certificate(h.identity, teamA, 3, firstOfA), h.now, again.shut)
	if err != nil {
		t.Fatalf("a link dialed under the withdrawal: %v", err)
	}
	ctx := WithLink(t.Context(), l)
	if reply, listErr := h.service.List(ctx, &hostpb.ListRequest{}); listErr != nil || !slices.Equal(listed(reply), []string{"run-1@2"}) {
		t.Errorf("the withdrawn team's controller lists %v, %v", listed(reply), listErr)
	}
	if _, err = h.service.Egress(ctx, &hostpb.EgressRequest{RunId: "run-1", Generation: 2}); err != nil {
		t.Errorf("an egress list for a withdrawn team's VM: %v", err)
	}

	// The team is assigned again at the same epoch.
	err = h.assign(h.s, teamA, 3, 3)
	acknowledged.Store(true)
	if err != nil {
		t.Fatal(err)
	}
	shuts(t, "the connection dialed under the withdrawal", again, 1)
	shuts(t, "the connection of the link opened while the team was assigned", ordinary, 0)
	shuts(t, "another team's connection", apart, 0)
	if team, teamErr := h.s.Team(ctx); !errors.Is(teamErr, workercheck.ErrLinkClosed) {
		t.Errorf("a call on the link dialed under the withdrawal acts for %q, %v", team, teamErr)
	}
	if team, teamErr := h.s.Team(WithLink(t.Context(), before)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link opened while the team was assigned acts for %q, %v", team, teamErr)
	}
	if l, openErr := open(h.s.Dial(withdrawn), public, h.certificate(h.identity, teamA, 3, firstOfA), h.now, func() {}); !errors.Is(openErr, workercheck.ErrTarget) {
		t.Errorf("a link dialed under a withdrawal the assignment ended: %v, %v", l, openErr)
	}
	if err = h.assign(h.s, teamA, 3, 3); err != nil {
		t.Fatal(err)
	}
	shuts(t, "the connection dialed under the withdrawal, its assignment handed on twice", again, 1)
	keeps(t, h.s, 2)

	// A withdrawn team with no VM here is not dialed.
	if err = h.order(h.s, "tcccccccccccc", workercheck.ActionAssign, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err = h.order(h.s, "tcccccccccccc", workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	if teams := dialable(h.s); !slices.Equal(teams, []string{teamA, teamB}) {
		t.Errorf("this machine may dial %v", teams)
	}
}

// dialable is each team s may dial now.
func dialable(s *Sessions) []string {
	var teams []string
	for _, held := range s.Targets() {
		teams = append(teams, held.Team.String())
	}
	return teams
}

// A connection dialed under a withdrawal opens its link as the team is
// assigned again: it is refused, or it is opened and its connection shut
// once before the assignment's hook returned. A link opened while the
// team was assigned, and another team's, go on through every round.
func TestAReassignmentRacesADialUnderAWithdrawal(t *testing.T) {
	h := newHouse(t)
	before, ordinary, err := h.connect(h.s, teamA, 3, firstOfA)
	if err != nil {
		t.Fatal(err)
	}
	other, apart, err := h.connect(h.s, teamB, 3, onlyOfB)
	if err != nil {
		t.Fatal(err)
	}
	public := firstOfA.Public().(ed25519.PublicKey)
	certificate := h.certificate(h.identity, teamA, 3, firstOfA)
	for round := range int64(40) {
		if err = h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2*round+2); err != nil {
			t.Fatal(err)
		}
		d := h.s.Dial(target(t, h.s, teamA))
		var (
			wg       sync.WaitGroup
			l        *workercheck.Link
			opened   error
			assigned error
			team     teamkey.Key
			called   error
		)
		w := &wire{}
		wg.Add(3)
		go func() {
			defer wg.Done()
			l, opened = open(d, public, certificate, h.now, w.shut)
		}()
		go func() {
			defer wg.Done()
			assigned = h.assign(h.s, teamA, 3, 2*round+3)
		}()
		go func() {
			defer wg.Done()
			team, called = h.s.Team(WithLink(context.Background(), other))
		}()
		within(t, "a dial under a withdrawal, an assignment and a call at once", wg.Wait)
		switch {
		case assigned != nil:
			t.Fatalf("the assignment: %v", assigned)
		case called != nil || team != teamB:
			t.Fatalf("a call of another team acts for %q, %v", team, called)
		case opened == nil && w.shuts.Load() != 1:
			t.Fatalf("round %d: the connection dialed under the withdrawal was shut %d times after the assignment", round, w.shuts.Load())
		case opened == nil && h.s.worker.Current(l):
			t.Fatalf("round %d: the link dialed under the withdrawal is open after the assignment", round)
		case opened != nil && (!errors.Is(opened, workercheck.ErrTarget) || w.shuts.Load() != 0):
			t.Fatalf("round %d: a link dialed under a withdrawal the assignment ended: %v, its connection shut %d times", round, opened, w.shuts.Load())
		}
	}
	shuts(t, "the connection of the link opened while the team was assigned", ordinary, 0)
	shuts(t, "another team's connection", apart, 0)
	if team, teamErr := h.s.Team(WithLink(t.Context(), before)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link opened while the team was assigned acts for %q, %v", team, teamErr)
	}
	keeps(t, h.s, 2)
}

// Until the fleet link said its deny list is in force, a dialed
// connection opens no link, whatever it proved.
func TestADialedLinkWaitsForTheDenyList(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	s.DenyListPending(true)
	if _, _, err := b.connect(s, teamA, 3, testKey(11)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("a dialed link while a deny list is pending: %v", err)
	}
	s.DenyListPending(false)
	if _, _, err := b.connect(s, teamA, 3, testKey(11)); err != nil {
		t.Errorf("a dialed link once no deny list is pending: %v", err)
	}
}

// A dialed connection opens one link, at its first try and never again:
// not beside it, not after the link closed, not after a refusal, and not
// with a key it proved before it showed a second. Two connections to one
// controller at one epoch each open theirs.
func TestADialedConnectionOpensOneLink(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	held := target(t, s, teamA)
	host := testKey(11)
	public := host.Public().(ed25519.PublicKey)
	proved, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	certificate := b.certificate(b.identity, teamA, 3, host)

	d := s.Dial(held)
	if err = d.HostKey("", nil, proved); err != nil {
		t.Fatal(err)
	}
	var (
		wg     sync.WaitGroup
		opened atomic.Int32
		link   atomic.Pointer[workercheck.Link]
		w      wire
	)
	for range 8 {
		wg.Go(func() {
			if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
				opened.Add(1)
				link.Store(l)
			}
		})
	}
	within(t, "eight links on one connection", wg.Wait)
	if opened.Load() != 1 {
		t.Fatalf("one connection opened %d links", opened.Load())
	}
	keeps(t, s, 1)
	s.CloseLink(link.Load())
	shuts(t, "the connection", &w, 1)
	if err = d.HostKey("", nil, proved); err != nil {
		t.Errorf("a connection that opened its link showed the same host key again: %v", err)
	}
	if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
		t.Errorf("a connection whose link closed opened another: %v", l)
	}

	// So does a try before any key was proved.
	d = s.Dial(held)
	if _, err = d.Open(certificate, b.now, w.shut); err == nil {
		t.Fatal("a link on a connection that proved no host key")
	}
	if err = d.HostKey("", nil, proved); err == nil {
		t.Error("a connection that tried for its link showed a host key after")
	}
	if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
		t.Errorf("a connection that tried for its link before it proved a key opened one: %v", l)
	}

	// A refusal spends the connection too.
	d = s.Dial(held)
	if err = d.HostKey("", nil, proved); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Open(b.certificate(b.identity, teamB, 3, host), b.now, w.shut); err == nil {
		t.Fatal("a link for another team's certificate")
	}
	if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
		t.Errorf("a connection whose link was refused opened another: %v", l)
	}

	// A connection that showed a second key proved none, whichever of the
	// two it shows after.
	other, err := ssh.NewPublicKey(testKey(12).Public())
	if err != nil {
		t.Fatal(err)
	}
	d = s.Dial(held)
	if err = d.HostKey("", nil, proved); err != nil {
		t.Fatal(err)
	}
	if err = d.HostKey("", nil, other); err == nil {
		t.Fatal("a connection showed a second host key")
	}
	for _, key := range []ssh.PublicKey{proved, other} {
		if err = d.HostKey("", nil, key); err == nil {
			t.Error("a connection that showed two host keys showed one again")
		}
	}
	if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
		t.Errorf("a connection that showed two host keys opened a link: %v", l)
	}
	keeps(t, s, 0)

	// The same key again, as each later key exchange shows it, proves what
	// the first did: the connection opens its one link.
	d = s.Dial(held)
	for range 2 {
		if err = d.HostKey("", nil, proved); err != nil {
			t.Fatal(err)
		}
	}
	again, err := d.Open(certificate, b.now, w.shut)
	if err != nil {
		t.Fatalf("a link on a connection that showed the same host key twice: %v", err)
	}
	if l, openErr := d.Open(certificate, b.now, w.shut); openErr == nil {
		t.Errorf("a connection that showed the same host key twice opened a second link: %v", l)
	}
	s.CloseLink(again)
	keeps(t, s, 0)

	for range 2 {
		if _, _, err = b.connect(s, teamA, 3, host); err != nil {
			t.Errorf("a link on a connection of its own: %v", err)
		}
	}
	keeps(t, s, 2)
}

// This machine has nobody to dial while no link would open: until the
// fleet link said its deny list is in force, under a deny list the checks
// could not take, and after the shutdown. Asking hands the checks that
// list again. Its self-test bears on new VMs, not on whom it dials.
func TestNobodyIsDialedWhileNoLinkWouldOpen(t *testing.T) {
	b := newBench(t)
	store := &heldStore{}
	s := b.startOn(store)
	b.twoTeams(s)
	both := []string{teamA, teamB}
	if got := dialable(s); !slices.Equal(got, both) {
		t.Fatalf("this machine may dial %v", got)
	}
	if held := target(t, s, teamB); held.Address == "" || held.Epoch != 3 {
		t.Errorf("the order held for team B: %+v", held)
	}
	s.LocalReady(false)
	if got := dialable(s); !slices.Equal(got, both) {
		t.Errorf("a machine its self-test refuses may dial %v", got)
	}
	s.DenyListPending(true)
	if got := dialable(s); len(got) != 0 {
		t.Errorf("while a deny list is pending this machine may dial %v", got)
	}
	s.DenyListPending(false)

	denied := testKey(11)
	_, named, err := b.connect(s, teamA, 3, denied)
	if err != nil {
		t.Fatal(err)
	}
	store.fail(errors.New("disk full"))
	if err = b.deny(s, 1, denied); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	if got := dialable(s); len(got) != 0 {
		t.Errorf("under a deny list the checks could not take this machine may dial %v", got)
	}
	shuts(t, "the connection a deny list not in force names", named, 0)
	store.fail(nil)
	if got := dialable(s); !slices.Equal(got, both) {
		t.Errorf("once the checks can take the deny list this machine may dial %v", got)
	}
	shuts(t, "the connection the deny list names", named, 1)

	s.Close()
	if got := dialable(s); len(got) != 0 {
		t.Errorf("after the shutdown this machine may dial %v", got)
	}
}

// A link's connection is kept from before the checks know the link, so
// nothing that closes the link finds it without its connection.
func TestALinksConnectionIsKeptAsTheChecksOpenIt(t *testing.T) {
	b := newBench(t)
	var (
		s      *Sessions
		asked  atomic.Int32
		apart  atomic.Int32
		inOpen atomic.Bool
	)
	s = &Sessions{limits: &applied{Enforcer: b.machine, teams: map[teamkey.Key]bool{}}, localReady: true, links: map[*workercheck.Link]*conn{}}
	var err error
	s.worker, err = workercheck.New(workercheck.Config{
		Operator: testOperator, Cell: testCell, Worker: testWorker, Store: &heldStore{}, Enforcer: s.limits, Placement: keys(b.placement), Closed: s.cutLink,
		Identity: func(now time.Time) []ed25519.PublicKey {
			if inOpen.Load() {
				asked.Add(1)
				if s.linksMu.TryLock() {
					s.linksMu.Unlock()
					apart.Add(1)
				}
			}
			return keys(b.identity)(now)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	b.twoTeams(s)
	inOpen.Store(true)
	if _, _, err = b.connect(s, teamA, 3, testKey(11)); err != nil {
		t.Fatal(err)
	}
	if asked.Load() == 0 {
		t.Fatal("the checks did not ask for the identity keys as they opened the link")
	}
	if apart.Load() != 0 {
		t.Error("the checks opened the link while nothing kept its connection from whatever closes it")
	}
}
