package twoteam

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

func (b *bench) serveOrder(token string) error {
	_, err := b.w.ServeOrder(workercheck.SourceFleet, token, start)
	return err
}

// withdraw takes team's withdrawal numbered seq at epoch 7 and fails the
// test when it is refused.
func (b *bench) withdraw(team teamkey.Key, seq int64) {
	b.t.Helper()
	if err := b.serveOrder(b.order(team, workercheck.ActionWithdraw, 7, seq)); err != nil {
		b.t.Fatalf("control: withdrawal %d of %s: %v", seq, team, err)
	}
}

func (b *bench) remove(order string, now time.Time) ([]*workercheck.Link, error) {
	return b.w.RemoveTeam(context.Background(), workercheck.SourceFleet, order, now)
}

// removed lists the teams whose units and slice the machine was asked to
// remove since the last call.
func (b *bench) removed() []string {
	var teams []string
	for _, act := range b.e.done() {
		if team, ok := strings.CutPrefix(act, "removed "); ok {
			teams = append(teams, team)
		}
	}
	return teams
}

var removalCases = []ruleCase{
	{name: "withdrawal-keeps-what-runs", run: func(t *testing.T) {
		b := newBench(t)
		la := b.link(b.a)
		grant := b.grant(b.a, "s1", nil)
		if _, err := b.w.Create(la, grant, req("s1"), start); err != nil {
			t.Fatal(err)
		}
		b.withdraw(b.a.team, 2)
		after := func(what string) {
			t.Helper()
			_, err := b.w.Create(la, b.grant(b.a, "s2", nil), req("s2"), start)
			refused(t, what+": a create for the withdrawn team", err, workercheck.ErrWithdrawn)
			_, err = b.w.CreateUnderLease(la, b.lease(b.a, 9, func(p *workercheck.PlacementLease) { p.Residents = 4 }),
				b.statement(b.a, "s2", workercheck.UnderLease, 9, nil), req("s2"), start)
			refused(t, what+": a create under a lease for the withdrawn team", err, workercheck.ErrWithdrawn)
			if made, err := b.w.Create(la, grant, req("s1"), start); err != nil || !made.Repeat {
				t.Errorf("%s: the create from before sent again: repeat %v, %v", what, made.Repeat, err)
			}
			if _, err := b.w.VM(la, "s1"); err != nil {
				t.Errorf("%s: a call on the sandbox that runs: %v", what, err)
			}
			refused(t, what+": the assignment from before the withdrawal", b.serveOrder(b.serve(b.a.team, 7, 1)), workercheck.ErrStale)
		}
		after("withdrawn")
		if _, err := b.w.VM(b.link(b.a), "s1"); err != nil {
			t.Errorf("a new link of the withdrawn team's controller: %v", err)
		}
		b.create(b.link(b.b), b.b, "b1")
		if acts := b.e.done(); len(acts) != 0 || b.m.isFrozen(b.a.team) {
			t.Errorf("a withdrawal acted on the machine: %v", acts)
		}
		b.restart()
		la = b.link(b.a)
		after("after a restart")

		refused(t, "an assignment under the withdrawal's number", b.serveOrder(b.serve(b.a.team, 7, 2)), workercheck.ErrConflict)
		if err := b.serveOrder(b.order(b.a.team, workercheck.ActionWithdraw, 7, 2)); err != nil {
			t.Errorf("the same withdrawal again: %v", err)
		}
		refused(t, "an order at a lower epoch", b.serveOrder(b.serve(b.a.team, 6, 3)), workercheck.ErrStaleEpoch)
		edit := func(change func(*workercheck.ServeOrder)) string {
			o := workercheck.ServeOrder{
				Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, TeamID: b.a.team.String(), Epoch: 7,
				Action: workercheck.ActionAssign, Address: "ctl.test:22", Seq: 3, IssuedAt: signed.At(start),
			}
			change(&o)
			return checktest.Sign(b.identity, signed.ServeOrder, o)
		}
		for what, c := range map[string]struct {
			change func(*workercheck.ServeOrder)
			want   error
		}{
			"an assignment with no address": {func(o *workercheck.ServeOrder) { o.Address = "" }, workercheck.ErrDocument},
			"a withdrawal with an address":  {func(o *workercheck.ServeOrder) { o.Action = workercheck.ActionWithdraw }, workercheck.ErrDocument},
			"an action it does not know":    {func(o *workercheck.ServeOrder) { o.Action = "pause" }, workercheck.ErrDocument},
			"an order numbered 0":           {func(o *workercheck.ServeOrder) { o.Seq = 0 }, workercheck.ErrDocument},
			"an order for another machine":  {func(o *workercheck.ServeOrder) { o.WorkerID = "w2" }, workercheck.ErrScope},
			"an order of another cell":      {func(o *workercheck.ServeOrder) { o.CellID = "cell-b" }, workercheck.ErrScope},
			"an order of another operator":  {func(o *workercheck.ServeOrder) { o.Operator = "another" }, workercheck.ErrScope},
			"an order issued a minute on":   {func(o *workercheck.ServeOrder) { o.IssuedAt = signed.At(start.Add(time.Minute)) }, workercheck.ErrNotYetValid},
		} {
			refused(t, what, b.serveOrder(edit(c.change)), c.want)
		}
		if err := b.serveOrder(edit(func(*workercheck.ServeOrder) {})); err != nil {
			t.Fatalf("control: the next assignment: %v", err)
		}
		b.create(la, b.a, "s2")
	}},
	{name: "removal-waits-for-the-last-sandbox", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "s1")
		b.create(lb, b.b, "b1")
		_, err := b.remove(b.removal("rm-0", b.a.team, 7, 1), start)
		refused(t, "a removal of a team that is assigned", err, workercheck.ErrStale)
		b.withdraw(b.a.team, 2)
		_, err = b.remove(b.removal("rm-1", b.a.team, 7, 1), start)
		refused(t, "a removal for an older withdrawal", err, workercheck.ErrStale)
		_, err = b.remove(b.removal("rm-1", b.a.team, 6, 2), start)
		refused(t, "a removal at another epoch", err, workercheck.ErrStale)
		_, err = b.remove(b.removal("rm-1", "tcccccccccccc", 7, 2), start)
		refused(t, "a removal of a team never assigned here", err, workercheck.ErrStale)
		order := b.removal("rm-1", b.a.team, 7, 2)
		_, err = b.remove(order, start)
		refused(t, "a removal while a sandbox of the team is here", err, workercheck.ErrResident)
		_, err = b.remove(order, start.Add(10*time.Minute+31*time.Second))
		refused(t, "a removal first seen after its end", err, workercheck.ErrExpired)
		_, err = b.remove(order, start.Add(-31*time.Second))
		refused(t, "a removal seen before its start", err, workercheck.ErrNotYetValid)
		edit := func(change func(*workercheck.RemoveTeamOrder)) string {
			o := workercheck.RemoveTeamOrder{
				Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, OrderID: "rm-2", Action: workercheck.ActionRemoveTeam,
				TeamID: b.a.team.String(), Epoch: 7, WithdrawalSeq: 2, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(time.Minute)),
			}
			change(&o)
			return checktest.Sign(b.placement, signed.MachineOrder, o)
		}
		for what, c := range map[string]struct {
			change func(*workercheck.RemoveTeamOrder)
			want   error
		}{
			"another action":   {func(o *workercheck.RemoveTeamOrder) { o.Action = "drain" }, workercheck.ErrDocument},
			"no id":            {func(o *workercheck.RemoveTeamOrder) { o.OrderID = "" }, workercheck.ErrDocument},
			"no withdrawal":    {func(o *workercheck.RemoveTeamOrder) { o.WithdrawalSeq = 0 }, workercheck.ErrDocument},
			"no end":           {func(o *workercheck.RemoveTeamOrder) { o.NotAfter = o.IssuedAt }, workercheck.ErrDocument},
			"another machine":  {func(o *workercheck.RemoveTeamOrder) { o.WorkerID = "w2" }, workercheck.ErrScope},
			"another operator": {func(o *workercheck.RemoveTeamOrder) { o.Operator = "another" }, workercheck.ErrScope},
		} {
			_, err = b.remove(edit(c.change), start)
			refused(t, "a removal with "+what, err, c.want)
		}
		if teams := b.removed(); len(teams) != 0 || !b.w.Current(la) {
			t.Fatalf("a refused removal acted: removed %v, team A's link live %v", teams, b.w.Current(la))
		}

		if err = b.w.Destroy(la, "s1"); err != nil {
			t.Fatal(err)
		}
		// The machine cannot clean up: the removal is not done, and comes
		// again.
		b.e.fail = errors.New("a unit of the team still runs")
		if _, err = b.remove(order, start); err == nil || !b.w.Current(la) {
			t.Fatalf("a removal the machine did not finish was recorded: %v", err)
		}
		b.e.fail = nil
		cut, err := b.remove(order, start)
		if err != nil || len(cut) != 1 || cut[0] != la {
			t.Fatalf("control: the removal with nothing of the team left: cut %v, %v", cut, err)
		}
		if teams := b.removed(); !slices.Equal(teams, []string{b.a.team.String()}) {
			t.Errorf("the machine was asked to remove %v, want team A once", teams)
		}
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
		refused(t, "the removed team's next link", err, workercheck.ErrNotServed)
		if _, err = b.w.VM(lb, "b1"); err != nil {
			t.Errorf("team B's sandbox after team A's removal: %v", err)
		}
	}},
	{name: "removal-again-after-a-lost-reply", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		b.withdraw(b.a.team, 2)
		order := b.removal("rm-1", b.a.team, 7, 2)
		if _, err := b.remove(order, start); err != nil {
			t.Fatal(err)
		}
		b.removed()
		again := func(what string, now time.Time) {
			t.Helper()
			cut, err := b.remove(order, now)
			if err != nil || len(cut) != 0 || len(b.removed()) != 0 {
				t.Errorf("%s: the same removal again: cut %v, %v; want done, with nothing done again", what, cut, err)
			}
			_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
			refused(t, what+": the removed team's link", err, workercheck.ErrNotServed)
		}
		again("at once", start)
		b.restart()
		lb := b.link(b.b)
		again("after a restart", start)
		again("a day later", start.Add(24*time.Hour))

		// One id never means two orders, whatever the other one asks.
		b.withdraw(b.b.team, 2)
		_, err := b.remove(b.removal("rm-1", b.b.team, 7, 2), start)
		refused(t, "the used id on an order for team B", err, workercheck.ErrConflict)
		if !b.w.Current(lb) || len(b.removed()) != 0 {
			t.Error("an order under a used id acted on team B")
		}
		_, err = b.remove(b.removal("rm-9", b.a.team, 7, 2), start)
		refused(t, "a second order for the removal that is done", err, workercheck.ErrStale)

		// The team's limits arrive with the order sent again: they are
		// taken, reach no slice and open nothing.
		lower := func(d *operator.LimitsDocument) { d.Limits.VCPUs = 2 }
		for what, envelope := range map[string]string{"the limits held": b.limitsOf(b.a.team, 1, nil), "newer limits": b.limitsOf(b.a.team, 2, lower)} {
			if err := b.policy(signed.Limits, envelope); err != nil {
				t.Errorf("%s of the removed team: %v", what, err)
			}
		}
		if acts := b.e.done(); len(acts) != 0 {
			t.Errorf("limits of a removed team reached the machine: %v", acts)
		}
		refused(t, "limits older than the removed team's last", b.policy(signed.Limits, b.limitsOf(b.a.team, 1, nil)), workercheck.ErrStale)
		b.restart()
		if err := b.w.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if acts := b.e.done(); !slices.Equal(acts, []string{"limits " + b.b.team.String()}) {
			t.Errorf("after a restart the machine was given %v, want team B's limits only", acts)
		}
		again("after the limits", start)

		// Nothing from before the removal brings the team back.
		refused(t, "the first assignment sent again", b.serveOrder(b.serve(b.a.team, 7, 1)), workercheck.ErrStale)
		if err := b.serveOrder(b.order(b.a.team, workercheck.ActionWithdraw, 7, 2)); err != nil {
			t.Errorf("the withdrawal sent again: %v", err)
		}
		again("after the old orders", start)
	}},
	{name: "reassignment-outlives-a-late-removal", run: func(t *testing.T) {
		b := newBench(t)
		la := b.link(b.a)
		b.withdraw(b.a.team, 2)
		late := b.removal("rm-1", b.a.team, 7, 2)
		if err := b.serveOrder(b.serve(b.a.team, 7, 3)); err != nil {
			t.Fatal(err)
		}
		_, err := b.remove(late, start)
		refused(t, "the removal for a withdrawal that an assignment replaced", err, workercheck.ErrStale)
		if len(b.removed()) != 0 || !b.w.Current(la) {
			t.Fatal("a late removal acted on a team that is assigned again")
		}
		b.create(la, b.a, "s1")
		if err = b.w.Destroy(la, "s1"); err != nil {
			t.Fatal(err)
		}

		// Removed, then assigned anew: the removal's own retry is answered
		// and leaves the new assignment alone.
		b.withdraw(b.a.team, 4)
		done := b.removal("rm-2", b.a.team, 7, 4)
		if _, err = b.remove(done, start); err != nil {
			t.Fatal(err)
		}
		b.removed()
		refused(t, "the assignment from before the removal", b.serveOrder(b.serve(b.a.team, 7, 3)), workercheck.ErrStale)
		if err = b.serveOrder(b.serve(b.a.team, 7, 5)); err != nil {
			t.Fatalf("control: a newer assignment after the removal: %v", err)
		}
		la = b.link(b.a)
		cut, err := b.remove(done, start)
		if err != nil || len(cut) != 0 || len(b.removed()) != 0 || !b.w.Current(la) {
			t.Errorf("the done removal sent again after a new assignment: cut %v, %v, link live %v", cut, err, b.w.Current(la))
		}
		_, err = b.remove(late, start)
		refused(t, "the first late removal, again", err, workercheck.ErrStale)
		b.create(la, b.a, "s2")
		if err = b.policy(signed.Limits, b.limitsOf(b.a.team, 2, nil)); err != nil || !slices.Equal(b.e.done(), []string{"limits " + b.a.team.String()}) {
			t.Errorf("limits of the team assigned anew: %v; want them on the machine", err)
		}
	}},
}
