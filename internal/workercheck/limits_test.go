package workercheck

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// gatedMachine is an Enforcer whose TeamLimits, while waiting is set, says
// it was called and returns only once release is closed, and whose
// TeamRemoved answers removed.
type gatedMachine struct {
	noMachine
	waiting, release chan struct{}
	removed          error
}

func (m *gatedMachine) TeamLimits(context.Context, teamkey.Key, operator.Limits) error {
	if m.waiting != nil {
		m.waiting <- struct{}{}
		<-m.release
	}
	return nil
}

func (m *gatedMachine) TeamRemoved(context.Context, teamkey.Key) error { return m.removed }

// limits hands over team's limits document numbered seq.
func (d *dialer) limits(team string, seq uint64) error {
	key := seeded(12)
	doc := checktest.Sign(key, signed.Limits, limitsv1.Document{
		Version: 1, MinReader: 1, Operator: "o", TeamID: team, Seq: seq, IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		Limits: operator.Limits{VCPUs: 2},
	})
	return d.w.ApplyPolicy(context.Background(), "o", "c", string(signed.Limits), doc, public(key), t0)
}

// A team that is assigned again creates nothing until the machine took its
// limits again, also where the document's number is the one that was in
// force before the team's removal began, in the same process.
func TestReassignedTeamCreatesOnlyOnceItsLimitsAreTakenAgain(t *testing.T) {
	stopped := errors.New("the slice has a unit in it")
	for what, removal := range map[string]error{"the removal completed": nil, "the removal stopped at the machine": stopped} {
		t.Run(what, func(t *testing.T) {
			d := newDialer(t, &failingStore{})
			m := &gatedMachine{}
			d.w.cfg.Enforcer = m
			const address = "a.example.test:443"
			first := d.assign(dialA, address, 1, 1)
			if err := d.limits(dialA, 5); err != nil {
				t.Fatal(err)
			}
			l := d.open(first)
			if err := d.create(l, "s"); err != nil {
				t.Fatalf("control: a create under the limits in force: %v", err)
			}
			if err := d.w.Destroy(l, "s", 1); err != nil {
				t.Fatal(err)
			}
			d.withdraw(dialA, 1, 2)
			m.removed = removal
			if err := d.removal(dialA, 1, 2); !errors.Is(err, removal) {
				t.Fatalf("the removal: %v, want %v", err, removal)
			}

			// The assignment waits in the machine's taking of the limits.
			m.waiting, m.release = make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(m.release) })
			defer release()
			envelope := d.order(dialA, ActionAssign, address, 1, 3)
			taken := make(chan error, 1)
			go func() { taken <- d.take(envelope) }()
			select {
			case <-m.waiting:
			case err := <-taken:
				t.Fatalf("the assignment returned before the machine was asked to take the team's limits: %v", err)
			}
			fresh := d.open(DialTarget{Team: dialA, Address: address, Epoch: 1, Seq: 3, Ref: Reference(envelope)})
			if err := d.create(fresh, "s2"); !errors.Is(err, ErrLimitsPending) {
				t.Errorf("a create while the machine is taking the limits again: %v, want %v", err, ErrLimitsPending)
			}
			release()
			if err := <-taken; err != nil {
				t.Fatalf("the assignment: %v", err)
			}
			m.waiting = nil
			if err := d.create(fresh, "s2"); err != nil {
				t.Errorf("a create once the machine took the limits again: %v", err)
			}

			// The order again removes nothing now, and leaves what is in force.
			var want error
			if removal != nil {
				want = ErrStale
			}
			if err := d.removal(dialA, 1, 2); !errors.Is(err, want) {
				t.Errorf("the removal order again once the team is assigned: %v, want %v", err, want)
			}
			if err := d.create(fresh, "s33"); err != nil {
				t.Errorf("a create after the removal order came again: %v", err)
			}
		})
	}
}
