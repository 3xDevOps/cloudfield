package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// A VM starts only if this machine's self-test allowed it while the team
// was held to limits. A start that asked before the team had any is not
// let through by limits that came after the self-test turned, however
// long a connection the same call shuts takes.
func TestNoVMStartsUnlessTheSelfTestAndTheLimitsHeldAtOnce(t *testing.T) {
	b := newBench(t)
	store := &heldStore{}
	s := b.startOn(store)
	b.twoTeams(s)

	// A link the next call shuts: the deny list that names it is in force
	// only once the checks can store it.
	denied := testKey(11)
	shutting, shut := make(chan struct{}), make(chan struct{})
	t.Cleanup(sync.OnceFunc(func() { close(shut) }))
	w := &wire{during: func() {
		shutting <- struct{}{}
		<-shut
	}}
	if _, err := dialed(s, teamB, denied.Public().(ed25519.PublicKey), b.certificate(b.identity, teamB, 3, denied), b.now, w.shut); err != nil {
		t.Fatal(err)
	}
	store.fail(errors.New("disk full"))
	if err := b.deny(s, 1, denied); err == nil {
		t.Fatal("the checks took a deny list they could not store")
	}
	store.fail(nil)

	asked := make(chan error, 1)
	go func() { asked <- s.MayStart(teamA) }()
	select {
	case <-shutting:
	case <-time.After(10 * time.Second):
		t.Fatal("the start did not shut the connection the deny list names")
	}
	// The start is under way, for a team held to no limits. Now the
	// self-test turns, and only then does the team get its first limits.
	s.LocalReady(false)
	if err := b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	shut <- struct{}{}
	select {
	case err := <-asked:
		if err == nil || !strings.Contains(err.Error(), "holds team "+teamA+" to no limits") {
			t.Errorf("a VM for a team that got its first limits after the self-test turned: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the start did not return")
	}
	shuts(t, "the connection the deny list names", w, 1)

	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("a VM on a machine whose self-test refused it: %v", err)
	}
	s.LocalReady(true)
	if err := s.MayStart(teamA); err != nil {
		t.Errorf("a VM once the self-test allows it for a team held to its limits: %v", err)
	}
}

// limiting is a machine that, once team is set, says on began that a call
// for that team's limits began and returns what it is then sent on answer.
type limiting struct {
	*machine
	mu     sync.Mutex
	team   teamkey.Key
	began  chan struct{}
	answer chan error
}

func (m *limiting) hold(team teamkey.Key) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.team = team
}

func (m *limiting) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	m.mu.Lock()
	held := m.team == team
	m.mu.Unlock()
	if held {
		m.began <- struct{}{}
		if err := <-m.answer; err != nil {
			return err
		}
	}
	return m.machine.TeamLimits(ctx, team, l)
}

// While a team's limits are being replaced its slice is as nobody knows:
// no VM starts for it until the machine took the new ones, and none after
// it failed to. Every other team goes on.
func TestNoVMStartsForATeamWhileItsLimitsAreBeingReplaced(t *testing.T) {
	b := newBench(t)
	enforcer := &limiting{machine: b.machine, began: make(chan struct{}), answer: make(chan error)}
	s, err := Start(t.Context(), b.dir, b.joined, Parts{Identity: keys(b.identity), Placement: keys(b.placement), Enforcer: enforcer})
	if err != nil {
		t.Fatal(err)
	}
	s.LocalReady(true)
	s.DenyListPending(false)
	b.twoTeams(s)
	for _, team := range []string{teamA, teamB} {
		if err = b.limit(s, team, 1); err != nil {
			t.Fatal(err)
		}
		if err = s.MayStart(teamkey.Key(team)); err != nil {
			t.Fatalf("a VM for a team held to its limits: %v", err)
		}
	}

	// replace hands on team A's limits numbered 2, and returns what the
	// checks answered once the machine answered took.
	replace := func(took error) error {
		t.Helper()
		taken := make(chan error, 1)
		go func() { taken <- b.limit(s, teamA, 2) }()
		select {
		case <-enforcer.began:
		case <-time.After(10 * time.Second):
			t.Fatal("the machine was not asked for the team's new limits")
		}
		if startErr := s.MayStart(teamA); startErr == nil || !strings.Contains(startErr.Error(), "holds team "+teamA+" to no limits") {
			t.Errorf("a VM for a team whose limits are being replaced: %v", startErr)
		}
		if startErr := s.MayStart(teamB); startErr != nil {
			t.Errorf("a VM for another team while team A's limits are being replaced: %v", startErr)
		}
		select {
		case enforcer.answer <- took:
		case <-time.After(10 * time.Second):
			t.Fatal("the machine did not wait for its answer")
		}
		select {
		case answered := <-taken:
			return answered
		case <-time.After(10 * time.Second):
			t.Fatal("the checks did not answer for the team's new limits")
		}
		return nil
	}

	enforcer.hold(teamA)
	if err = replace(errors.New("the slice cannot be set")); err == nil {
		t.Fatal("limits the machine refused were taken")
	}
	if err = s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "holds team "+teamA+" to no limits") {
		t.Errorf("a VM for a team after limits the machine did not take: %v", err)
	}
	if err = s.MayStart(teamB); err != nil {
		t.Errorf("a VM for another team after team A's limits failed: %v", err)
	}

	if err = replace(nil); err != nil {
		t.Fatalf("the team's new limits, handed on again: %v", err)
	}
	if err = s.MayStart(teamA); err != nil {
		t.Errorf("a VM for a team once the machine took its new limits: %v", err)
	}
	if err = s.MayStart(teamB); err != nil {
		t.Errorf("a VM for another team: %v", err)
	}
}
