package fleetsession

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// dialing is one connection the keeper asked for, which lasts until its
// context ends or the test ends it with an error.
type dialing struct {
	target workercheck.DialTarget
	d      *Dialed
	ctx    context.Context
	end    chan error
}

// dialer is a Connect that hands each connection to the test.
type dialer struct{ made chan *dialing }

func (r *dialer) connect(ctx context.Context, target workercheck.DialTarget, d *Dialed) error {
	c := &dialing{target: target, d: d, ctx: ctx, end: make(chan error, 1)}
	r.made <- c
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-c.end:
		return err
	}
}

// next is the next connection the keeper makes.
func (r *dialer) next(t *testing.T, what string) *dialing {
	t.Helper()
	select {
	case c := <-r.made:
		return c
	case <-time.After(10 * time.Second):
		t.Fatalf("no connection was made for %s", what)
		return nil
	}
}

// none fails the test if the keeper makes a connection soon.
func (r *dialer) none(t *testing.T, what string) {
	t.Helper()
	select {
	case c := <-r.made:
		t.Fatalf("a connection was made to team %s under order %d %s", c.target.Team, c.target.Seq, what)
	case <-time.After(150 * time.Millisecond):
	}
}

// endedByKeeper waits for the keeper to end c.
func endedByKeeper(t *testing.T, what string, c *dialing) {
	t.Helper()
	select {
	case <-c.ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("%s was not ended", what)
	}
}

var quickKeep = keepTimes{poll: 5 * time.Millisecond, min: 2 * time.Millisecond, max: 10 * time.Millisecond, refused: time.Hour}

// keeping runs the keeper of s over a dialer until the test ends, and
// returns the two connections it makes first, by team.
func keeping(t *testing.T, s *Sessions) (r *dialer, first map[string]*dialing, stop func()) {
	t.Helper()
	r = &dialer{made: make(chan *dialing, 16)}
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		s.keepLinks(ctx, r.connect, quickKeep)
	}()
	stop = func() {
		cancel()
		select {
		case <-returned:
		case <-time.After(10 * time.Second):
			t.Error("the keeper did not return once its context ended")
		}
	}
	t.Cleanup(stop)
	first = map[string]*dialing{}
	for range 2 {
		c := r.next(t, "an assigned team")
		first[c.target.Team.String()] = c
	}
	if first[teamA] == nil || first[teamB] == nil {
		t.Fatalf("the first connections are not one for each assigned team: %v", first)
	}
	return r, first, stop
}

// One connection is kept for each team, under the order held for it. A
// new order ends the connection made under the one it replaced and no
// other team's, and the next is made under the new one.
func TestAConnectionIsKeptUnderTheOrderHeld(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	r, first, _ := keeping(t, s)
	for team, c := range first {
		if c.target != target(t, s, team) {
			t.Errorf("team %s is dialed under %+v, and the order held is %+v", team, c.target, target(t, s, team))
		}
	}
	r.none(t, "while each team's connection is up")

	if err := b.assign(s, teamA, 3, 2); err != nil {
		t.Fatal(err)
	}
	endedByKeeper(t, "the connection made under the order that was replaced", first[teamA])
	again := r.next(t, "the team's new order")
	if again.target != target(t, s, teamA) || again.target.Seq != 2 {
		t.Errorf("after a new order the team is dialed under %+v", again.target)
	}
	if again.d == first[teamA].d {
		t.Error("the connection under the new order is the one that opened a link before")
	}
	if first[teamB].ctx.Err() != nil {
		t.Error("another team's new order ended this team's connection")
	}

	// A withdrawal of a team with no sandbox here leaves nothing to dial.
	if err := b.order(s, teamA, workercheck.ActionWithdraw, 3, 3); err != nil {
		t.Fatal(err)
	}
	endedByKeeper(t, "the connection of a team whose order is gone", again)
	r.none(t, "after its order was withdrawn with nothing of the team here")
	if first[teamB].ctx.Err() != nil {
		t.Error("another team's withdrawal ended this team's connection")
	}
}

// A connection that ended is made again, on a connection that has opened
// no link. One the controller refused is not made again until the team's
// order changes.
func TestAConnectionThatEndedIsMadeAgain(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	r, first, _ := keeping(t, s)

	first[teamA].end <- errors.New("the connection closed")
	again := r.next(t, "a team whose connection ended")
	if again.target != first[teamA].target || again.d == first[teamA].d {
		t.Errorf("the connection made again is under %+v, on the same dial: %v", again.target, again.d == first[teamA].d)
	}

	again.end <- &Refused{Reason: "the controller does not take this machine"}
	r.none(t, "soon after its controller refused it")
	if err := b.assign(s, teamA, 3, 2); err != nil {
		t.Fatal(err)
	}
	if under := r.next(t, "a refused team's new order"); under.target.Seq != 2 {
		t.Errorf("after a refusal and a new order the team is dialed under %+v", under.target)
	}
	if first[teamB].ctx.Err() != nil {
		t.Error("another team's refusal ended this team's connection")
	}
}

// While no link would open, the keeper ends no connection and begins none:
// what it cannot read of the orders held is not taken as their end.
func TestNoConnectionEndsWhileNoLinkWouldOpen(t *testing.T) {
	b := newBench(t)
	s := b.start()
	b.twoTeams(s)
	r, first, stop := keeping(t, s)

	s.DenyListPending(true)
	if got := s.Targets(); len(got) != 0 {
		t.Fatalf("with a deny list pending the machine may dial %+v", got)
	}
	r.none(t, "while a deny list is pending")
	for team, c := range first {
		if c.ctx.Err() != nil {
			t.Errorf("team %s's connection was ended while a deny list was pending", team)
		}
	}
	s.DenyListPending(false)
	r.none(t, "for a team whose connection is still up")

	stop()
	for team, c := range first {
		if c.ctx.Err() == nil {
			t.Errorf("team %s's connection outlived the keeper", team)
		}
	}
}
