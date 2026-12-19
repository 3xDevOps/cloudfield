package twoteam

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamlimit"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const teamC teamkey.Key = "tcccccccccccc"

// checked is a create of session for c with cpuMillis, at now, under a
// grant that says it was checked against the limits numbered seq.
func (b *bench) checked(c controller, session string, seq, cpuMillis int64, now time.Time) error {
	b.t.Helper()
	shape := workercheck.Shape{CPUMillis: cpuMillis, MemoryBytes: gib}
	ask := req(session)
	ask.Shape, ask.EndsAt = shape, now.Add(time.Hour)
	grant := b.grant(c, session, func(g *placementv1.Grant) {
		g.Shape, g.LimitsSeq = shape, seq
		g.IssuedAt, g.CreateBy, g.EndBy = signed.At(now), signed.At(now.Add(time.Minute)), signed.At(now.Add(2*time.Hour))
	})
	_, err := b.w.Create(b.link(c), grant, ask, now)
	return err
}

var spellingCases = []ruleCase{
	{name: "another-spelling-of-the-key", run: func(t *testing.T) {
		b := newBench(t)
		name := b.a.name
		for what, spelled := range map[string]string{
			"a line feed inside":       name[:10] + "\n" + name[10:],
			"a carriage return inside": name[:10] + "\r\n" + name[10:],
			"a line feed at the end":   name + "\n",
		} {
			// The decoder reads each as the same key, so only the check
			// on the spelling stands between it and a link.
			key, err := base64.RawURLEncoding.Strict().DecodeString(spelled)
			if err != nil || !slices.Equal(key, b.a.hostKey) {
				t.Fatalf("control: %s does not decode to the key: %v", what, err)
			}
			cert := b.cert(b.a, func(c *workercheck.TeamCertificate) { c.PublicKey = spelled })
			l, _, err := b.w.OpenLink(cert, b.a.hostKey, start)
			refused(t, "a certificate whose key has "+what, err, workercheck.ErrDocument)
			if l != nil {
				t.Errorf("a certificate whose key has %s opened a link as controller %q", what, l.Controller)
			}
		}
		if l := b.link(b.a); l.Controller != name {
			t.Errorf("control: the link's controller is %q, want the key as the encoder writes it", l.Controller)
		}
	}},
}

var orderCases = []ruleCase{
	{name: "orders-name-this-machine", run: func(t *testing.T) {
		b := newBench(t)
		c := newController(t, teamC, 1)
		sealed := func(key []byte, kind signed.Kind, payload string) string {
			t.Helper()
			doc, err := signed.Seal(key, kind, []byte(payload))
			if err != nil {
				t.Fatal(err)
			}
			return doc
		}
		untouched := func(what string, before workercheck.State) {
			t.Helper()
			if acts := b.e.done(); len(acts) != 0 || !reflect.DeepEqual(before, b.store.state) {
				t.Errorf("%s changed what the machine holds or does: %v", what, acts)
			}
		}

		before := b.store.state
		serve := func(machine string) string {
			return checktest.Sign(b.identity, signed.ServeOrder, workercheck.ServeOrder{
				Version: 1, Operator: operatorName, CellID: cell, WorkerID: machine, TeamID: teamC.String(), Epoch: 1,
				Action: workercheck.ActionAssign, Address: "ctl.test:22", Seq: 1, IssuedAt: signed.At(start),
			})
		}
		refused(t, "a serve order that names no machine", b.assign(serve("")), workercheck.ErrScope)
		refused(t, "a serve order for another machine", b.assign(serve("w2")), workercheck.ErrScope)
		refused(t, "a serve order with no machine member", b.assign(sealed(b.identity, signed.ServeOrder,
			`{"version":1,"operator":"example","cell_id":"cell-a","team_id":"tcccccccccccc","epoch":1,"action":"assign","address":"ctl.test:22","seq":1,"issued_at":"2026-12-18T12:00:00Z"}`)),
			workercheck.ErrDocument)
		_, _, err := b.w.OpenLink(b.cert(c, nil), c.hostKey, start)
		refused(t, "a link for the team none of them assigned", err, workercheck.ErrNotServed)
		untouched("a serve order that does not name this machine", before)
		if err = b.assign(serve(worker)); err != nil {
			t.Fatalf("control: the same order naming this machine: %v", err)
		}
		b.link(c)

		la := b.link(b.a)
		b.withdraw(b.a.team, 2)
		b.e.done()
		before = b.store.state
		removal := func(machine string) string {
			return checktest.Sign(b.placement, signed.MachineOrder, workercheck.RemoveTeamOrder{
				Version: 1, Operator: operatorName, CellID: cell, WorkerID: machine, OrderID: "rm-1", Action: workercheck.ActionRemoveTeam,
				TeamID: b.a.team.String(), Epoch: 7, WithdrawalSeq: 2, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(10 * time.Minute)),
			})
		}
		refused(t, "a removal that names no machine", b.remove(removal(""), start), workercheck.ErrScope)
		refused(t, "a removal for another machine", b.remove(removal("w2"), start), workercheck.ErrScope)
		refused(t, "a removal with no machine member", b.remove(sealed(b.placement, signed.MachineOrder,
			`{"version":1,"operator":"example","cell_id":"cell-a","order_id":"rm-1","action":"remove-team","team_id":"taaaaaaaaaaaa","epoch":7,"withdrawal_seq":2,"issued_at":"2026-12-18T12:00:00Z","not_after":"2026-12-18T12:10:00Z"}`), start),
			workercheck.ErrDocument)
		untouched("a removal that does not name this machine", before)
		if !b.w.Current(la) {
			t.Error("a removal that does not name this machine closed the team's link")
		}
		if err = b.remove(removal(worker), start); err != nil || !slices.Equal(b.removed(), []string{b.a.team.String()}) {
			t.Errorf("control: the same removal naming this machine: %v", err)
		}
	}},
	{name: "assignment-waits-for-the-removal", run: func(t *testing.T) {
		b := newBench(t)
		la := b.link(b.a)
		b.withdraw(b.a.team, 2)
		b.e.done()

		// While the team's units are being removed, an assignment for it
		// arrives and its controller asks for a create.
		landed := make(chan error, 1)
		b.e.during = func() {
			go func() { landed <- b.assign(b.serve(b.a.team, 7, 3)) }()
			select {
			case err := <-landed:
				t.Errorf("the assignment was taken while the team's units were being removed: %v", err)
				landed <- err
			case <-time.After(200 * time.Millisecond):
			}
			_, err := b.w.Create(la, b.grant(b.a, "s1", nil), req("s1"), start)
			refused(t, "a create while the team's units are being removed", err, workercheck.ErrWithdrawn)
		}
		order := b.removal("rm-1", b.a.team, 7, 2)
		if err := b.remove(order, start); err != nil {
			t.Fatalf("the removal: %v", err)
		}
		if err := <-landed; err != nil {
			t.Fatalf("control: the assignment, once the removal was done: %v", err)
		}
		b.e.during = nil
		// The removal ran whole and first; the team then got its slice
		// back before anything could start in it.
		want := []string{"removed " + b.a.team.String(), "limits " + b.a.team.String()}
		if acts := b.e.done(); !slices.Equal(acts, want) {
			t.Errorf("the machine was given %v, want %v", acts, want)
		}
		if b.w.Current(la) || !slices.Contains(b.closed, la) {
			t.Error("the removed team's link stayed open, or nothing was told to end its connection")
		}
		la = b.link(b.a)
		b.create(la, b.a, "s1")
		if err := b.remove(order, start); err != nil || len(b.e.done()) != 0 || !b.w.Current(la) {
			t.Errorf("the removal sent again reached the team's new sandboxes: %v", err)
		}
		if _, err := b.w.VM(la, "s1"); err != nil {
			t.Errorf("the new sandbox after the removal sent again: %v", err)
		}
	}},
}

var capCases = []ruleCase{
	{name: "memory-cap-is-checked-first", run: func(t *testing.T) {
		b := newBench(t)
		var fails error
		u, on := slicesOn(t, b, &fails)
		b.restart()
		unitA, unitB := u.unit(t, b.a.team), u.unit(t, b.b.team)
		first, calls := u.first, u.n
		checkedFirst := func(what string, from int, team teamkey.Key, unit string, capBytes int64) {
			t.Helper()
			check, start := first(from, fmt.Sprintf("check %s %d", team, capBytes)), first(from, "start "+unit)
			if check < 0 || start < 0 || check > start {
				t.Errorf("%s: the cap of %s was checked at call %d and its slice started at %d; want the check first", what, team, check, start)
			}
		}
		// A start puts what was stored in force again: each cap is checked
		// again, also far under it.
		checkedFirst("at a start", 0, b.a.team, unitA, 16*gib)
		checkedFirst("at a start", 0, b.b.team, unitB, 16*gib)

		lower := b.limitsOf(b.a.team, 2, func(d *limitsv1.Document) { d.Limits.MemoryBytes = 4 * gib })
		fails = errors.New("the team's memory is not ready for the cap")
		before := calls()
		refused(t, "limits whose cap the check refuses", b.policy(signed.Limits, lower), fails)
		if calls() != before {
			t.Errorf("a refused cap reached the slice: %v", u.calls[before:])
		}
		refused(t, "a create while the cap is refused", b.checked(b.a, "a1", 0, 1000, start), workercheck.ErrLimitsPending)
		if err := b.checked(b.b, "b1", 0, 1000, start); err != nil {
			t.Errorf("control: team B's create meanwhile: %v", err)
		}
		fails = nil
		if err := b.policy(signed.Limits, lower); err != nil {
			t.Fatalf("the same limits once the check passes: %v", err)
		}
		checkedFirst("the same limits again", before, b.a.team, unitA, 4*gib)
		if err := b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: a create once the cap is set: %v", err)
		}

		// The limits in force, sent again, are checked again: a refusal
		// now closes the team's creates until a check passes.
		fails = errors.New("the team's memory is not ready for the cap")
		before = calls()
		refused(t, "the limits in force, sent again, with the check refusing", b.policy(signed.Limits, lower), fails)
		refused(t, "a create after the check refused limits that were in force", b.checked(b.a, "a2", 0, 1000, start), workercheck.ErrLimitsPending)
		if calls() != before {
			t.Errorf("a refused cap reached the slice: %v", u.calls[before:])
		}

		// The agent restarts with the check still refusing.
		b.boot()
		if err := b.w.Reconcile(context.Background()); !errors.Is(err, fails) {
			t.Fatalf("a start with the check refusing: %v, want its refusal", err)
		}
		refused(t, "a create after such a start", b.checked(b.a, "a2", 0, 1000, start), workercheck.ErrLimitsPending)
		if calls() != before {
			t.Errorf("a refused cap reached the slice at a start: %v", u.calls[before:])
		}
		fails = nil
		if err := b.w.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		checkedFirst("at the next start", before, b.a.team, unitA, 4*gib)
		if err := b.checked(b.a, "a2", 0, 1000, start); err != nil {
			t.Errorf("control: a create once a check passed: %v", err)
		}

		// A machine that sets caps and has nothing to check them with
		// sets none.
		check := on.BeforeCap
		on.BeforeCap = nil
		before = calls()
		if err := b.policy(signed.Limits, lower); err == nil || calls() != before {
			t.Errorf("a cap was set with nothing to check it: %v", err)
		}
		refused(t, "a create with nothing to check the cap", b.checked(b.a, "a3", 0, 1000, start), workercheck.ErrLimitsPending)
		on.BeforeCap = check

		// No cap, no check: a limit of 0, and a machine with the cap
		// switched off.
		none := b.limitsOf(b.a.team, 3, func(d *limitsv1.Document) { d.Limits.MemoryBytes = 0 })
		fails = errors.New("not asked")
		if err := b.policy(signed.Limits, none); err != nil || !slices.Contains(u.last(unitA), "MemoryMax=infinity") {
			t.Errorf("limits with no memory limit: %v, slice set to %v", err, u.last(unitA))
		}
		on.Limit = teamlimit.Settings{}
		if err := b.policy(signed.Limits, b.limitsOf(b.a.team, 4, nil)); err != nil ||
			!slices.Contains(u.last(unitA), "MemoryMax=infinity") || !slices.Contains(u.last(unitA), "CPUQuota=") {
			t.Errorf("limits on a machine with the quota and the cap off: %v, slice set to %v", err, u.last(unitA))
		}
		if err := b.checked(b.a, "a3", 0, 8000, start); err != nil {
			t.Errorf("control: a create at the limits there: %v", err)
		}
		refused(t, "a create over the limits there", b.checked(b.a, "a4", 0, 9000, start), workercheck.ErrOverLimits)
	}},
}

var afterCapCases = []ruleCase{
	{name: "cap-is-reported-once-the-slice-has-it", run: func(t *testing.T) {
		b := newBench(t)
		var fails error
		u, on := slicesOn(t, b, &fails)
		b.restart()
		unitA := u.unit(t, b.a.team)
		// inOrder wants the check, the slice's setting and the report of
		// capBytes for team A, in that order, among the calls from from.
		inOrder := func(what string, from int, capBytes int64) {
			t.Helper()
			check := u.first(from, fmt.Sprintf("check %s %d", b.a.team, capBytes))
			set := u.first(from, "set "+unitA+" ")
			after := u.first(from, fmt.Sprintf("after %s %d", b.a.team, capBytes))
			if capBytes == 0 {
				check = 0
			}
			if check < 0 || set < check || after < set {
				t.Errorf("%s: check at %d, slice set at %d, cap of %d reported at %d; want that order", what, check, set, capBytes, after)
			}
		}
		limits := func(seq uint64, memory int64) string {
			return b.limitsOf(b.a.team, seq, func(d *limitsv1.Document) { d.Limits.MemoryBytes = memory })
		}
		inOrder("at a start", 0, 16*gib)

		from := u.n()
		if err := b.policy(signed.Limits, limits(2, 4*gib)); err != nil {
			t.Fatal(err)
		}
		inOrder("a lower cap", from, 4*gib)

		// The slice does not take the cap: nothing is reported.
		dir, err := teamslice.Path(u.root, b.a.team)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "memory.current"), "3221225472\n")
		from = u.n()
		refused(t, "a cap under what the slice holds", b.policy(signed.Limits, limits(3, 2*gib)), teamslice.ErrOverCap)
		if at := u.first(from, "after "); at >= 0 {
			t.Errorf("a cap the slice did not take was reported: %s", u.calls[at])
		}
		write(t, filepath.Join(dir, "memory.current"), "1073741824\n")
		from = u.n()
		if err = b.policy(signed.Limits, limits(3, 2*gib)); err != nil {
			t.Fatal(err)
		}
		inOrder("the same cap once the slice holds less", from, 2*gib)

		// The report fails: the limits are not acknowledged, the team
		// starts nothing, and the same limits again go the whole way.
		report := on.AfterCap
		failed := errors.New("the report was not taken")
		on.AfterCap = func(context.Context, teamkey.Key, int64) error { return failed }
		refused(t, "limits whose report fails", b.policy(signed.Limits, limits(4, 8*gib)), failed)
		refused(t, "a create after the failed report", b.checked(b.a, "a1", 0, 1000, start), workercheck.ErrLimitsPending)
		on.AfterCap = report
		from = u.n()
		if err = b.policy(signed.Limits, limits(4, 8*gib)); err != nil {
			t.Fatal(err)
		}
		inOrder("the same limits after the failed report", from, 8*gib)
		if err = b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: a create once the report was taken: %v", err)
		}

		// What is reported is the cap the slice has, not the limit: with
		// the cap switched off that is none.
		on.Limit.MemoryCap = false
		from = u.n()
		if err = b.policy(signed.Limits, limits(5, 4*gib)); err != nil {
			t.Fatal(err)
		}
		inOrder("a memory limit on a machine with the cap off", from, 0)
		if at := u.first(from, fmt.Sprintf("after %s %d", b.a.team, 4*gib)); at >= 0 {
			t.Errorf("a cap the slice does not have was reported: %s", u.calls[at])
		}
		on.Limit.MemoryCap = true

		// No cap any more is reported as 0, and so is the slice's removal,
		// after the slice stopped.
		from = u.n()
		if err = b.policy(signed.Limits, limits(6, 0)); err != nil {
			t.Fatal(err)
		}
		inOrder("limits with no memory limit", from, 0)
		if err = b.w.Destroy(b.link(b.a), "a1", 1); err != nil {
			t.Fatal(err)
		}
		b.withdraw(b.a.team, 2)
		from = u.n()
		if err = b.remove(b.removal("rm-1", b.a.team, 7, 2), start); err != nil {
			t.Fatal(err)
		}
		stop, after := u.first(from, "stop "+unitA), u.first(from, fmt.Sprintf("after %s 0", b.a.team))
		if stop < 0 || after < stop {
			t.Errorf("the removal: slice stopped at %d, reported at %d; want the report after the stop", stop, after)
		}
		if at := u.first(from, fmt.Sprintf("after %s", b.b.team)); at >= 0 {
			t.Errorf("team A's removal reported on team B: %s", u.calls[at])
		}
	}},
	{name: "settings-keep-a-cap-that-waits", run: func(t *testing.T) {
		b := newBench(t)
		var fails error
		u, _ := slicesOn(t, b, &fails)
		b.restart()
		unitA := u.unit(t, b.a.team)
		lower := b.limitsOf(b.a.team, 2, func(d *limitsv1.Document) { d.Limits.MemoryBytes = 4 * gib })
		settings := seal(t, b, signed.Settings, signedSettings)

		// Team A's lower cap waits for its check. Settings arrive, and
		// every slice is set again.
		fails = errors.New("the team's memory is not ready for the cap")
		refused(t, "limits whose cap the check refuses", b.policy(signed.Limits, lower), fails)
		from := u.n()
		refused(t, "settings while the check refuses the cap that waits", b.policy(signed.Settings, settings), fails)
		if u.n() != from {
			t.Errorf("settings reached a slice past the check: %v", u.calls[from:])
		}
		fails = nil
		if err := b.policy(signed.Settings, settings); err != nil {
			t.Fatalf("the same settings once the check passes: %v", err)
		}
		// The slice got the cap that waited, through its check, and never
		// the one from before.
		check, set := u.first(from, fmt.Sprintf("check %s %d", b.a.team, 4*gib)), u.first(from, "set "+unitA+" ")
		if check < 0 || set < check || !slices.Contains(u.last(unitA), "MemoryMax=4294967296") {
			t.Errorf("after the settings: check at %d, slice set at %d to %v; want the cap of 4 GiB, checked first", check, set, u.last(unitA))
		}
		for _, old := range []string{fmt.Sprintf("check %s %d", b.a.team, 16*gib), fmt.Sprintf("after %s %d", b.a.team, 16*gib)} {
			if at := u.first(from, old); at >= 0 {
				t.Errorf("the settings went back to team A's cap from before: %s", u.calls[at])
			}
		}
		// The limits themselves are still not acknowledged: the team
		// starts nothing until they are sent again and taken.
		refused(t, "a create before the limits are taken", b.checked(b.a, "a1", 0, 1000, start), workercheck.ErrLimitsPending)
		if err := b.policy(signed.Limits, lower); err != nil {
			t.Fatal(err)
		}
		if err := b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: a create once the limits are taken: %v", err)
		}
	}},
}

// guardedTeam is what the cap guard reads and acts on: one slice that
// holds used bytes, with one working VM in it.
type guardedTeam struct {
	u    *units
	used uint64
}

func (g *guardedTeam) State(teamkey.Key) (teamslice.State, error) {
	return teamslice.State{Exists: true}, nil
}

func (g *guardedTeam) Usage(teamkey.Key) (teamslice.Usage, error) {
	return teamslice.Usage{MemoryBytes: g.used}, nil
}

func (g *guardedTeam) List(_ context.Context, key teamkey.Key) ([]teamslice.VM, error) {
	return []teamslice.VM{{Team: key, ID: "v1", State: teamslice.AwakeWorking, MemoryBytes: g.used}}, nil
}

func (g *guardedTeam) Stop(_ context.Context, key teamkey.Key, vm teamslice.VM) error {
	g.u.record("stopped " + key.String() + " " + vm.ID)
	return nil
}

func (g *guardedTeam) Freeze(_ context.Context, key teamkey.Key, vm teamslice.VM) error {
	g.u.record("frozen " + key.String() + " " + vm.ID)
	return nil
}

func (g *guardedTeam) Thaw(_ context.Context, key teamkey.Key, id string) error {
	g.u.record("thawed " + key.String() + " " + id)
	return nil
}

var guardCases = []ruleCase{
	{name: "what-a-waiting-cap-froze-stays-frozen", run: func(t *testing.T) {
		b := newBench(t)
		var unused error
		u, on := slicesOn(t, b, &unused)
		team := &guardedTeam{u: u, used: uint64(5 * gib)}
		guard := &teamlimit.CapGuard{Settings: on.Limit, Slice: team, VMs: team}
		on.BeforeCap, on.AfterCap = guard.BeforeCap, guard.AfterCap
		b.restart()
		unitA := u.unit(t, b.a.team)
		frozen, thawed := "frozen "+b.a.team.String()+" v1", "thawed "+b.a.team.String()+" v1"
		lower := b.limitsOf(b.a.team, 2, func(d *limitsv1.Document) { d.Limits.MemoryBytes = 4 * gib })

		// The team holds more than the lower cap's guard line and grows:
		// the guard freezes its VM and the cap waits.
		from := u.n()
		refused(t, "a cap under what the team holds", b.policy(signed.Limits, lower), teamlimit.ErrPending)
		team.used += uint64(gib / 2)
		refused(t, "the same cap with the team grown", b.policy(signed.Limits, lower), teamlimit.ErrPending)
		if u.first(from, frozen) < 0 || u.first(from, "set "+unitA+" ") >= 0 {
			t.Fatalf("the guard did not freeze the team's VM, or the slice was set: %v", u.calls[from:])
		}

		// Settings arrive while it waits: the cap is tried again and
		// still waits, and nothing is thawed under the cap from before.
		settings := seal(t, b, signed.Settings, signedSettings)
		refused(t, "settings while the cap waits", b.policy(signed.Settings, settings), teamlimit.ErrPending)
		if u.first(from, thawed) >= 0 || u.first(from, "set "+unitA+" ") >= 0 {
			t.Fatalf("settings thawed the team or set its slice while its cap waits: %v", u.calls[from:])
		}
		refused(t, "a create while the cap waits", b.checked(b.a, "a1", 0, 1000, start), workercheck.ErrLimitsPending)
		if err := b.checked(b.b, "b1", 0, 1000, start); err != nil {
			t.Errorf("control: team B's create meanwhile: %v", err)
		}

		// The team holds less: the settings set the cap that waited, and
		// only then is its VM thawed.
		team.used = uint64(3 * gib)
		if err := b.policy(signed.Settings, settings); err != nil {
			t.Fatalf("the same settings once the team holds less: %v", err)
		}
		set, thaw := u.first(from, "set "+unitA+" "), u.first(from, thawed)
		if set < 0 || thaw < set || !slices.Contains(u.last(unitA), "MemoryMax=4294967296") {
			t.Errorf("slice set at %d to %v, VM thawed at %d; want the cap of 4 GiB set first", set, u.last(unitA), thaw)
		}
		if err := b.policy(signed.Limits, lower); err != nil {
			t.Fatal(err)
		}
		if err := b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: a create once the limits are taken: %v", err)
		}
		if at := u.first(0, "frozen "+b.b.team.String()); at >= 0 {
			t.Errorf("team A's cap froze a VM of team B: %s", u.calls[at])
		}
	}},
}

var limitsOrderCases = []ruleCase{
	{name: "limits-a-grant-was-checked-against", run: func(t *testing.T) {
		b := newBench(t)
		local := operator.Limits{VCPUs: 2}
		b.local = func(teamkey.Key) operator.Limits { return local }
		b.restart()
		c := newController(t, teamC, 1)
		if err := b.assign(b.serve(teamC, 1, 1)); err != nil {
			t.Fatal(err)
		}
		limits := func(seq uint64, vcpus int) string {
			return b.limitsOf(teamC, seq, func(d *limitsv1.Document) { d.Limits.VCPUs = vcpus })
		}

		// No document was issued: the local limits hold.
		refused(t, "a create over the local limits", b.checked(c, "s1", 0, 3000, start), workercheck.ErrOverLimits)
		if err := b.checked(c, "s1", 0, 2000, start); err != nil {
			t.Errorf("control: a create at the local limits: %v", err)
		}

		// A limit too large to count in is no limit to admit under, local
		// or signed, and a signed one is not kept.
		local.VCPUs = math.MaxInt64/1000 + 1
		refused(t, "a create under a local limit too large to count in", b.checked(c, "s2", 0, 1000, start), workercheck.ErrOverLimits)
		local.VCPUs = 2
		refused(t, "signed limits too large to count in", b.policy(signed.Limits, limits(1, math.MaxInt64/1000+1)), workercheck.ErrDocument)
		if _, kept := b.store.state.Limits[teamC.String()]; kept {
			t.Error("limits too large to count in were stored")
		}

		// The grant arrives before the limits it was checked against.
		refused(t, "a grant checked against limits this machine has not got", b.checked(c, "s2", 1, 2000, start), workercheck.ErrLimitsPending)
		if err := b.policy(signed.Limits, limits(1, 8)); err != nil {
			t.Fatal(err)
		}
		if err := b.checked(c, "s2", 1, 3000, start); err != nil {
			t.Errorf("control: the same create once the limits arrived: %v", err)
		}
		refused(t, "a grant checked against newer limits than this machine holds", b.checked(c, "s3", 3, 2000, start), workercheck.ErrLimitsPending)

		// The machine holds newer limits than the grant was checked
		// against: its own are the ones that hold.
		if err := b.policy(signed.Limits, limits(5, 4)); err != nil {
			t.Fatal(err)
		}
		refused(t, "a create over the machine's newer limits", b.checked(c, "s3", 3, 5000, start), workercheck.ErrOverLimits)
		if err := b.checked(c, "s3", 3, 4000, start); err != nil {
			t.Errorf("control: a create at the machine's newer limits: %v", err)
		}

		// The machine does not take the next limits: the team starts
		// nothing until the same document, sent again, is in force.
		b.e.fail = errors.New("the slice did not take the limit")
		if err := b.policy(signed.Limits, limits(6, 6)); err == nil {
			t.Fatal("limits the machine did not take were reported as in force")
		}
		refused(t, "a create under limits the machine did not take", b.checked(c, "s4", 6, 1000, start), workercheck.ErrLimitsPending)
		refused(t, "the same under a grant that names no limits", b.checked(c, "s4", 0, 1000, start), workercheck.ErrLimitsPending)
		if err := b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: team A's create meanwhile: %v", err)
		}
		b.e.fail = nil
		if err := b.policy(signed.Limits, limits(6, 6)); err != nil {
			t.Fatalf("the same limits sent again: %v", err)
		}
		if err := b.checked(c, "s4", 6, 6000, start); err != nil {
			t.Errorf("control: a create once the limits are in force: %v", err)
		}

		// Past their end the limits are reported and their numbers hold.
		if stale := b.w.StaleLimits(start); len(stale) != 0 {
			t.Errorf("limits inside their time are reported stale: %v", stale)
		}
		late := start.Add(25 * time.Hour)
		if stale, want := b.w.StaleLimits(late), []string{b.a.team.String(), b.b.team.String(), teamC.String()}; !slices.Equal(stale, want) {
			t.Errorf("limits past their end: reported %v, want %v", stale, want)
		}
		l, _, err := b.w.OpenLink(b.cert(c, func(tc *workercheck.TeamCertificate) {
			tc.IssuedAt, tc.NotAfter = signed.At(late), signed.At(late.Add(time.Hour))
		}), c.hostKey, late)
		if err != nil {
			t.Fatal(err)
		}
		over := b.grant(c, "s5", func(g *placementv1.Grant) {
			g.Shape = workercheck.Shape{CPUMillis: 7000, MemoryBytes: gib}
			g.IssuedAt, g.CreateBy, g.EndBy = signed.At(late), signed.At(late.Add(time.Minute)), signed.At(late.Add(2*time.Hour))
		})
		ask := req("s5")
		ask.Shape, ask.EndsAt = workercheck.Shape{CPUMillis: 7000, MemoryBytes: gib}, late.Add(time.Hour)
		_, err = b.w.Create(l, over, ask, late)
		refused(t, "a create over limits that are past their end", err, workercheck.ErrOverLimits)
	}},
	{name: "limits-on-the-teams-slice", run: func(t *testing.T) {
		b := newBench(t)
		u := newUnits(t)
		data := t.TempDir()
		var lifecycle []workercheck.Settings
		var lifecycleFails error
		b.slices = &workercheck.SliceEnforcer{
			Manager:   teamslice.NewAt(u, u.root),
			DataDir:   data,
			Base:      teamslice.Settings{SlotFloorMilliCores: 250, WakeAllowance: 500},
			Limit:     teamlimit.Settings{CPUQuota: true, MemoryCap: true, GuardPercent: 90},
			BeforeCap: func(context.Context, teamkey.Key, int64) error { return nil },
			// Two sessions awake and two asleep of a part of four.
			Team: func(key teamkey.Key) teamslice.Team {
				return teamslice.Team{Key: key, PartMilli: 4000, Awake: 2, Paused: 2}
			},
			Receipt: func(_ teamkey.Key, entry string) bool { return entry == "kept-elsewhere" },
			Lifecycle: func(_ context.Context, s workercheck.Settings) error {
				if lifecycleFails == nil {
					lifecycle = append(lifecycle, s)
				}
				return lifecycleFails
			},
		}
		b.restart()
		unitA, unitB := u.unit(t, b.a.team), u.unit(t, b.b.team)
		has := func(what, unit string, want ...string) {
			t.Helper()
			for _, p := range want {
				if !slices.Contains(u.last(unit), p) {
					t.Errorf("%s: %s is set to %v, want %s", what, unit, u.last(unit), p)
				}
			}
		}
		// 250 a session for 2 awake and half of 2 asleep is 750: weight 75.
		for _, unit := range []string{unitA, unitB} {
			has("after a start", unit, "CPUWeight=75", "CPUQuota=800%", "MemoryMax=17179869184", "MemorySwapMax=0")
		}

		setsB := u.sets(unitB)
		lower := func(d *limitsv1.Document) { d.Limits.VCPUs, d.Limits.MemoryBytes = 2, 4*gib }
		if err := b.policy(signed.Limits, b.limitsOf(b.a.team, 2, lower)); err != nil {
			t.Fatal(err)
		}
		has("team A's lower limits", unitA, "CPUQuota=200%", "MemoryMax=4294967296")
		if limit, asked := u.sliceFile(t, unitA, "memory.max"), u.sliceFile(t, unitA, "cgroup.freeze"); limit != "4294967296" || asked != "0" {
			t.Errorf("team A's slice after its lower cap: memory.max %s, cgroup.freeze %s; want the cap in force and the freeze lifted", limit, asked)
		}
		if u.sets(unitB) != setsB {
			t.Error("team A's limits set team B's slice")
		}
		has("team B after team A's limits", unitB, "CPUQuota=800%", "MemoryMax=17179869184")

		// A floor of 500 with the allowance left as it was: weight 150 for
		// both. The explicit zero and false reach the lifecycle as given.
		if err := b.policy(signed.Settings, seal(t, b, signed.Settings, signedSettings)); err != nil {
			t.Fatal(err)
		}
		has("a session floor of 500", unitA, "CPUWeight=150", "CPUQuota=200%")
		has("a session floor of 500", unitB, "CPUWeight=150", "CPUQuota=800%")
		if n := len(lifecycle); n != 1 || lifecycle[0].VMUnloadSeconds == nil || *lifecycle[0].VMUnloadSeconds != 0 ||
			lifecycle[0].ControllerSleep == nil || *lifecycle[0].ControllerSleep || lifecycle[0].WakeAllowanceMilli != nil {
			t.Errorf("the settings that reached the lifecycle: %+v, want an unload of 0, no controller sleep and no allowance", lifecycle)
		}
		// An allowance of 0 and no floor: 250 a session for 2 awake.
		if err := b.policy(signed.Settings, settingsOf(t, b, "2", "1", `"wake_allowance_milli":0`)); err != nil {
			t.Fatal(err)
		}
		has("a wake allowance of 0", unitA, "CPUWeight=50")
		has("a wake allowance of 0", unitB, "CPUWeight=50")
		lifecycleFails = errors.New("the timer was not set")
		setsA := u.sets(unitA)
		if err := b.policy(signed.Settings, settingsOf(t, b, "3", "1", `"cpu_floor_millicores":900`)); err == nil || u.sets(unitA) != setsA {
			t.Errorf("settings the machine did not take were reported as in force (%v) or reached a slice", err)
		}
		lifecycleFails = nil

		// A cap under what the slice holds is not set: the team starts
		// nothing until it is.
		dirA, err := teamslice.Path(u.root, b.a.team)
		if err != nil {
			t.Fatal(err)
		}
		held := filepath.Join(dirA, "memory.current")
		write(t, held, "3221225472\n")
		tighter := b.limitsOf(b.a.team, 3, func(d *limitsv1.Document) { d.Limits.VCPUs, d.Limits.MemoryBytes = 2, 2*gib })
		refused(t, "a memory cap under what the slice holds", b.policy(signed.Limits, tighter), teamslice.ErrOverCap)
		has("after the cap that was not set", unitA, "MemoryMax=4294967296")
		if limit, asked := u.sliceFile(t, unitA, "memory.max"), u.sliceFile(t, unitA, "cgroup.freeze"); limit != "4294967296" || asked != "0" {
			t.Errorf("team A's slice after the cap that was not set: memory.max %s, cgroup.freeze %s; want the cap from before and the freeze lifted", limit, asked)
		}
		refused(t, "a create while the cap is not set", b.checked(b.a, "a1", 0, 1000, start), workercheck.ErrLimitsPending)
		if err = b.checked(b.b, "b1", 0, 1000, start); err != nil {
			t.Errorf("control: team B's create meanwhile: %v", err)
		}
		write(t, held, "1073741824\n")
		if err = b.policy(signed.Limits, tighter); err != nil {
			t.Fatalf("the same limits once the slice holds less: %v", err)
		}
		has("the cap once the slice holds less", unitA, "MemoryMax=2147483648")
		if limit, asked := u.sliceFile(t, unitA, "memory.max"), u.sliceFile(t, unitA, "cgroup.freeze"); limit != "2147483648" || asked != "0" {
			t.Errorf("team A's slice once it holds less: memory.max %s, cgroup.freeze %s; want the cap in force and the freeze lifted", limit, asked)
		}
		if err = b.checked(b.a, "a1", 0, 1000, start); err != nil {
			t.Errorf("control: team A's create once the cap is set: %v", err)
		}

		// Removal: refused while a unit is in the slice, then the slice
		// stops and the folder is cleared, and nothing of team B moves.
		la := b.link(b.a)
		if err = b.w.Destroy(la, "a1", 1); err != nil {
			t.Fatal(err)
		}
		b.withdraw(b.a.team, 2)
		folderA, _ := teamslice.Dir(data, b.a.team)
		folderB, _ := teamslice.Dir(data, b.b.team)
		for _, file := range []string{filepath.Join(folderA, "kept-elsewhere"), filepath.Join(folderA, "only-here"), filepath.Join(folderB, "only-here")} {
			write(t, file, "bytes")
		}
		running := filepath.Join(dirA, "vm-1.service")
		if err = os.Mkdir(running, 0o755); err != nil {
			t.Fatal(err)
		}
		order := b.removal("rm-1", b.a.team, 7, 2)
		if err = b.remove(order, start); err == nil || slices.Contains(u.calls, "stop "+unitA) || !b.w.Current(la) {
			t.Fatalf("a removal with a unit still in the slice: %v; want it refused with the slice and the link left", err)
		}
		if _, err = os.Stat(filepath.Join(folderA, "kept-elsewhere")); err != nil {
			t.Errorf("the refused removal touched the team's folder: %v", err)
		}
		if err = os.Remove(running); err != nil {
			t.Fatal(err)
		}
		if err = b.remove(order, start); err != nil || !slices.Contains(u.calls, "stop "+unitA) || b.w.Current(la) {
			t.Fatalf("the removal with the slice empty: %v", err)
		}
		if _, err = os.Stat(filepath.Join(folderA, "kept-elsewhere")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("what the team's server holds elsewhere was not deleted: %v", err)
		}
		kept, err := teamslice.Quarantined(data, b.a.team)
		if err != nil {
			t.Errorf("what is held only here: %v", err)
		}
		retained(t, data, b.a.team, kept, map[string]string{"only-here": "bytes"})
		if _, err = os.Stat(filepath.Join(folderB, "only-here")); err != nil || slices.Contains(u.calls, "stop "+unitB) {
			t.Errorf("team A's removal reached team B's folder or slice: %v", err)
		}
		has("team B after team A's removal", unitB, "CPUQuota=800%")
	}},
}

// units stands in for systemd and the kernel on a control group tree of
// the test's own. A started slice is a directory with the files a slice
// has, a slice's memory cap is in its memory.max once set, a slice reads
// frozen while its freeze is asked for, and each call is recorded.
type units struct {
	root  string
	mu    sync.Mutex
	calls []string
}

func newUnits(t *testing.T) *units {
	t.Helper()
	u := &units{root: t.TempDir()}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				u.freeze()
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-stopped
	})
	return u
}

// freeze does the kernel's part of a freeze: each slice whose
// cgroup.freeze changed reads frozen, or not, in its cgroup.events. A
// reader sees the old events or the new, never half of them.
func (u *units) freeze() {
	asked, _ := filepath.Glob(filepath.Join(u.root, "aether.slice", teamslice.Parent, "*", "cgroup.freeze"))
	for _, file := range asked {
		dir := filepath.Dir(file)
		value, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		events := "populated 0\nfrozen 0\n"
		if strings.TrimSpace(string(value)) == "1" {
			events = "populated 0\nfrozen 1\n"
		}
		if now, _ := os.ReadFile(filepath.Join(dir, "cgroup.events")); string(now) == events {
			continue
		}
		next := filepath.Join(u.root, "cgroup.events.next")
		if os.WriteFile(next, []byte(events), 0o644) == nil {
			_ = os.Rename(next, filepath.Join(dir, "cgroup.events"))
		}
	}
}

// sliceFile is what one file of unit's slice says, without its newline.
func (u *units) sliceFile(t *testing.T, unit, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(u.root, "aether.slice", teamslice.Parent, unit, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// slicesOn puts b's worker on team slices in a control group tree of the
// test's own, with the quota and the cap switched on. Each check before a
// cap is recorded among the unit calls, and fails with *fails when set.
func slicesOn(t *testing.T, b *bench, fails *error) (*units, *workercheck.SliceEnforcer) {
	t.Helper()
	u := newUnits(t)
	on := &workercheck.SliceEnforcer{
		Manager:   teamslice.NewAt(u, u.root),
		DataDir:   t.TempDir(),
		Base:      teamslice.Settings{SlotFloorMilliCores: 250},
		Limit:     teamlimit.Settings{CPUQuota: true, MemoryCap: true, GuardPercent: 90},
		Team:      func(key teamkey.Key) teamslice.Team { return teamslice.Team{Key: key, PartMilli: 1000, Awake: 1} },
		Receipt:   func(teamkey.Key, string) bool { return false },
		Lifecycle: func(context.Context, workercheck.Settings) error { return nil },
		BeforeCap: func(_ context.Context, team teamkey.Key, capBytes int64) error {
			if *fails != nil {
				return *fails
			}
			u.record(fmt.Sprintf("check %s %d", team, capBytes))
			return nil
		},
		AfterCap: func(_ context.Context, team teamkey.Key, capBytes int64) error {
			u.record(fmt.Sprintf("after %s %d", team, capBytes))
			return nil
		},
	}
	b.slices = on
	return u, on
}

func (u *units) record(call string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, call)
}

func (u *units) Start(_ context.Context, unit string) error {
	u.record("start " + unit)
	dir := filepath.Join(u.root, "aether.slice", teamslice.Parent, unit)
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range map[string]string{
		"cgroup.freeze": "0\n", "cgroup.events": "populated 0\nfrozen 0\n", "memory.max": "max\n", "memory.current": "0\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (u *units) Stop(_ context.Context, unit string) error {
	u.record("stop " + unit)
	return nil
}

func (u *units) SetProperties(_ context.Context, unit string, properties ...string) error {
	u.record("set " + unit + " " + strings.Join(properties, " "))
	for _, p := range properties {
		if limit, ok := strings.CutPrefix(p, "MemoryMax="); ok {
			if limit == "infinity" {
				limit = "max"
			}
			return os.WriteFile(filepath.Join(u.root, "aether.slice", teamslice.Parent, unit, "memory.max"), []byte(limit+"\n"), 0o644)
		}
	}
	return nil
}

func (u *units) unit(t *testing.T, key teamkey.Key) string {
	t.Helper()
	name, err := teamslice.Name(key)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// first is where a call that starts with prefix first shows at or after
// from, or -1.
func (u *units) first(from int, prefix string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	for i := from; i < len(u.calls); i++ {
		if strings.HasPrefix(u.calls[i], prefix) {
			return i
		}
	}
	return -1
}

// n counts the calls so far.
func (u *units) n() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.calls)
}

// last is the properties unit was last set to.
func (u *units) last(unit string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, call := range slices.Backward(u.calls) {
		if rest, ok := strings.CutPrefix(call, "set "+unit+" "); ok {
			return strings.Fields(rest)
		}
	}
	return nil
}

// sets counts how often unit was set.
func (u *units) sets(unit string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, call := range u.calls {
		if strings.HasPrefix(call, "set "+unit+" ") {
			n++
		}
	}
	return n
}
