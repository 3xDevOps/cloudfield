package fleetsession

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// retiring is a releasing house whose team A was assigned at epoch 4 to a
// controller with another key, which linked once, and then withdrawn by
// the order numbered 3, with no link open. Team A's run-1, made at epoch
// 3 under the first key, sleeps in the machine's accounts, as team B's
// does.
type retiring struct {
	*releasing
	current ed25519.PrivateKey
	check   fleetlink.Check
	audit   string
	a       *Accounts
	ids     map[string]wakepool.ID

	frozen                    bool
	vmErr, diskErr, finishErr error
	// parts is what use made the hook with, and provenErr what the proof
	// of the VM's move answers.
	parts     HeldParts
	provenErr error
	// moved is each call that put something aside.
	moved []string
}

func newRetiring(t *testing.T) *retiring {
	t.Helper()
	r := &retiring{releasing: newReleasing(t), current: testKey(14), frozen: true, ids: map[string]wakepool.ID{}}
	_, l := r.raised(r.current)
	r.s.CloseLink(l)
	if err := r.order(r.s, teamA, workercheck.ActionWithdraw, 4, 3); err != nil {
		t.Fatal(err)
	}
	// The fixture's checks keep no journal, so the link they checked is
	// written down here as a worker that keeps one writes it.
	r.s.Close()
	if err := r.teams.Close(); err != nil {
		t.Fatal(err)
	}
	store := workercheck.FileStore{Path: filepath.Join(r.dir, "host", "checks.json")}
	state := r.checks()
	state.Inventory = &workercheck.InventoryJournal{Linked: map[string]workercheck.LinkSeen{
		teamA: {Controller: encodeKey(r.current.Public().(ed25519.PublicKey)), Epoch: 4},
	}}
	if err := store.Save(state); err != nil {
		t.Fatal(err)
	}
	r.open()
	r.bind()

	b := newAccountBench(t, 2, 0)
	b.basis.Settings.SlotFloorMilliCores = 1000
	for _, team := range []string{teamA, teamB} {
		b.shares[teamkey.Key(team)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
		r.ids[team] = wakepool.ID{Team: teamkey.Key(team), Session: releaseRun}
		b.census.Sessions = append(b.census.Sessions, VM{ID: r.ids[team], Generation: 2, State: VMStopped})
	}
	r.a = b.open()
	for _, id := range r.ids {
		settle, _, err := r.a.Admit(Ask{ID: id, Generation: 2, Kind: wakepool.Wake, Key: "the wake it slept after", Now: r.now})
		if err != nil {
			t.Fatal(err)
		}
		if err = errors.Join(settle(OutcomeUp), r.a.Ended(id, 2, true)); err != nil {
			t.Fatal(err)
		}
	}

	r.audit = filepath.Join(r.dir, "host", "retired-held.jsonl")
	r.use(r.audit)
	return r
}

var errUnitUp = errors.New("the VM's unit is up")

// use makes the hook, with its audit file at path.
func (r *retiring) use(path string) {
	r.t.Helper()
	parts := HeldParts{Accounts: r.a, AuditPath: path}
	parts.Frozen = func(team teamkey.Key) bool { return r.frozen && team == teamA }
	parts.QuarantineVM = func(_ context.Context, team teamkey.Key, session string, generation int64, id string) error {
		if r.vmErr != nil {
			return r.vmErr
		}
		r.moved = append(r.moved, "vm "+team.String()+" "+session+" "+id)
		if generation != 2 {
			r.t.Errorf("the VM of generation %d was put aside", generation)
		}
		return nil
	}
	parts.QuarantineDisks = func(_ context.Context, team teamkey.Key, session string, generation int64, create, id string) error {
		if r.diskErr != nil {
			return r.diskErr
		}
		r.moved = append(r.moved, "disks "+team.String()+" "+session+" "+id)
		if generation != 2 || create != "create0000000001" {
			r.t.Errorf("the disks of generation %d and create %q were put aside", generation, create)
		}
		return nil
	}
	parts.QuarantineMoved = func(_ context.Context, team teamkey.Key, session string, generation int64, id string) error {
		if r.provenErr != nil {
			return r.provenErr
		}
		r.moved = append(r.moved, "proven "+team.String()+" "+session+" "+id)
		if generation != 2 {
			r.t.Errorf("the move of the VM of generation %d was asked for", generation)
		}
		return nil
	}
	parts.Untouched = func(err error) bool { return errors.Is(err, errUnitUp) }
	parts.FinishQuarantine = func(_ context.Context, team teamkey.Key, session string, _ int64, id string) error {
		if r.finishErr != nil {
			return r.finishErr
		}
		r.moved = append(r.moved, "finish "+team.String()+" "+session+" "+id)
		return nil
	}
	check, err := r.s.RetireHeldVM(parts)
	if err != nil {
		r.t.Fatal(err)
	}
	r.check, r.parts = check, parts
}

// retire hands the hook the order to retire team A's run-1, once change
// has had its say.
func (r *retiring) retire(change func(*workercheck.RetireHeldVMOrder)) error {
	o := workercheck.RetireHeldVMOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "retire-1", Action: workercheck.ActionRetireHeldVM,
		TeamID: teamA, Epoch: 4, WithdrawalSeq: 3, Session: releaseRun, Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 3,
		CurrentController: encodeKey(r.current.Public().(ed25519.PublicKey)), Actor: "operator-7",
		IssuedAt: signed.At(r.now), NotAfter: signed.At(r.now.Add(time.Hour)),
	}
	if change != nil {
		change(&o)
	}
	envelope := checktest.Sign(r.placement, signed.MachineOrder, o)
	return r.check(r.t.Context(), testOperator, testCell, string(signed.MachineOrder), envelope, keys(r.placement)(r.now), r.now)
}

// audited is the audit file's lines, each as its step and its outcome.
func (r *retiring) audited() []string {
	r.t.Helper()
	f, err := os.Open(r.audit)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var lines []string
	for scan := bufio.NewScanner(f); scan.Scan(); {
		var line heldAudit
		if err = json.Unmarshal(scan.Bytes(), &line); err != nil {
			r.t.Fatal(err)
		}
		if line.Worker != testWorker || line.At.IsZero() {
			r.t.Errorf("an audit line names worker %q at %v", line.Worker, line.At)
		}
		if line.Actor != "" && (line.Actor != "operator-7" || line.Order != "retire-1" || line.Session != releaseRun) {
			r.t.Errorf("an audit line names %+v", line)
		}
		lines = append(lines, line.Step+" "+line.Outcome)
	}
	return lines
}

func (r *retiring) known(team string) bool {
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	return r.a.attempts[r.ids[team]] != nil
}

// stands fails the test unless team A's run-1 is as it was: recorded,
// counted and with nothing of it put aside.
func (r *retiring) stands(what string) {
	r.t.Helper()
	if !r.records(teamA, 2) || !r.known(teamA) || len(r.moved) != 0 {
		r.t.Errorf("%s: team A's record stands: %v, its count: %v, put aside: %v", what, r.records(teamA, 2), r.known(teamA), r.moved)
	}
}

// An order to retire a held VM writes its intent down, puts the VM and
// then its disks aside under one name, ends the record and only then
// has the accounts forget the session. Team B's session of the same
// name, and team A's others, are as they were. The order again moves
// nothing more and is written down again.
func TestAHeldVMIsPutAsideThenEndedThenForgotten(t *testing.T) {
	r := newRetiring(t)
	if err := r.retire(nil); err != nil {
		t.Fatal(err)
	}
	if len(r.moved) != 3 || r.moved[0][:3] != "vm " || r.moved[1][:6] != "disks " || r.moved[2][:7] != "finish " ||
		r.moved[0][3:] != r.moved[1][6:] || r.moved[0][3:] != r.moved[2][7:] {
		t.Fatalf("put aside: %v", r.moved)
	}
	if r.records(teamA, 2) || r.known(teamA) {
		t.Errorf("team A's run-1 is still recorded (%v) or counted (%v)", r.records(teamA, 2), r.known(teamA))
	}
	if !r.records(teamB, 2) || !r.known(teamB) || !r.holds(teamB) {
		t.Error("team B's session of the same name lost its record, its count or its VM")
	}
	state := r.checks()
	others := 0
	for _, v := range state.VMs {
		if v.Team == teamA {
			others++
		}
	}
	if others != 3 {
		t.Errorf("team A has %d records left, want its three other sessions'", others)
	}
	if got := r.audited(); !slices.Equal(got, []string{"intent ", "outcome retired"}) {
		t.Errorf("the audit file holds %q", got)
	}

	if err := r.retire(nil); err != nil {
		t.Fatalf("the order again: %v", err)
	}
	if len(r.moved) != 3 {
		t.Errorf("the order again put aside: %v", r.moved)
	}
	if got := r.audited(); !slices.Equal(got, []string{"intent ", "outcome retired", "outcome retired"}) {
		t.Errorf("after the order again the audit file holds %q", got)
	}
}

// Whatever keeps the VM from being put aside leaves its record and its
// count, and is written down as a refusal. The same order, once the
// cause is gone, is carried out.
func TestAHeldVMThatIsNotPutAsideKeepsItsRecordAndCount(t *testing.T) {
	for _, c := range []struct {
		name       string
		set, clear func(*retiring)
		// moved is how much was put aside before the refusal, intent
		// whether the order got as far as its intent, and bound whether
		// it is left bound to its team.
		moved         int
		intent, bound bool
	}{
		{name: "the team is not held frozen", set: func(r *retiring) { r.frozen = false }, clear: func(r *retiring) { r.frozen = true }, intent: true},
		{name: "the VM's unit is up", set: func(r *retiring) { r.vmErr = errUnitUp }, clear: func(r *retiring) { r.vmErr = nil }, intent: true},
		{name: "the VM does not move", set: func(r *retiring) { r.vmErr = errors.New("no room beside the VM") }, clear: func(r *retiring) { r.vmErr = nil }, intent: true, bound: true},
		{name: "the disks do not move", set: func(r *retiring) { r.diskErr = errors.New("no room beside the disks") }, clear: func(r *retiring) { r.diskErr = nil }, moved: 1, intent: true, bound: true},
		{name: "what is kept beside the VM is not forgotten", set: func(r *retiring) { r.finishErr = errors.New("the machine's record of the VM is not written") }, clear: func(r *retiring) { r.finishErr = nil }, moved: 2, intent: true, bound: true},
		{name: "a link of the team is open", set: func(r *retiring) {
			if _, _, err := r.connect(r.s, teamA, 4, r.current); err != nil {
				r.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRetiring(t)
			c.set(r)
			if err := r.retire(nil); err == nil {
				t.Fatal("the order was carried out")
			}
			if len(r.moved) != c.moved || !r.records(teamA, 2) || !r.known(teamA) {
				t.Errorf("after the refusal: put aside %v, recorded %v, counted %v", r.moved, r.records(teamA, 2), r.known(teamA))
			}
			want := []string{"outcome refused"}
			if c.intent {
				want = []string{"intent ", "outcome refused"}
			}
			if got := r.audited(); !slices.Equal(got, want) {
				t.Errorf("the audit file holds %q, want %q", got, want)
			}
			if _, bound := r.checks().Retiring[teamA]; bound != c.bound {
				t.Errorf("the order is left bound to its team: %v, want %v", bound, c.bound)
			}
			l, _, err := r.connect(r.s, teamA, 4, r.current)
			if c.bound != errors.Is(err, workercheck.ErrRetiring) {
				t.Errorf("a link of the team after the refusal: %v, with the order bound: %v", err, c.bound)
			}
			if err == nil {
				r.s.CloseLink(l)
			}
			if c.clear == nil {
				return
			}
			c.clear(r)
			if err := r.retire(nil); err != nil {
				t.Fatalf("the order again: %v", err)
			}
			if r.records(teamA, 2) || r.known(teamA) {
				t.Errorf("after the order again team A's run-1 is recorded (%v) or counted (%v)", r.records(teamA, 2), r.known(teamA))
			}
		})
	}
}

// The order is refused, with nothing put aside, for a VM of the team's
// current controller, for another worker, team or generation, and where
// its intent cannot be written down.
func TestNoVMIsPutAsideForAnOrderTheChecksRefuse(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*workercheck.RetireHeldVMOrder)
		want   error
	}{
		{"another worker", func(o *workercheck.RetireHeldVMOrder) { o.WorkerID = "worker-9" }, workercheck.ErrScope},
		{"another team", func(o *workercheck.RetireHeldVMOrder) { o.TeamID = teamB }, workercheck.ErrStale},
		{"another generation", func(o *workercheck.RetireHeldVMOrder) { o.Generation = 3 }, workercheck.ErrGeneration},
		{"not the withdrawal", func(o *workercheck.RetireHeldVMOrder) { o.WithdrawalSeq = 2 }, workercheck.ErrStale},
		{"the first key named as current", func(o *workercheck.RetireHeldVMOrder) {
			o.CurrentController = encodeKey(firstOfA.Public().(ed25519.PublicKey))
		}, workercheck.ErrUncertain},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRetiring(t)
			if err := r.retire(c.change); !errors.Is(err, c.want) {
				t.Errorf("the order: %v, want %v", err, c.want)
			}
			r.stands(c.name)
			if got := r.audited(); !slices.Equal(got, []string{"outcome refused"}) {
				t.Errorf("the audit file holds %q", got)
			}
		})
	}

	r := newRetiring(t)
	r.use(filepath.Join(r.dir, "host", "no-such-directory", "retired-held.jsonl"))
	if err := r.retire(nil); !errors.Is(err, workercheck.ErrNotRetired) {
		t.Errorf("an order whose intent cannot be written down: %v", err)
	}
	r.stands("no audit file")
}

// A machine with a part missing takes no such order.
func TestRetiringAHeldVMNeedsEveryPart(t *testing.T) {
	r := newRetiring(t)
	whole := HeldParts{Accounts: r.a, AuditPath: r.audit}
	whole.Frozen = func(teamkey.Key) bool { return true }
	whole.QuarantineVM = func(context.Context, teamkey.Key, string, int64, string) error { return nil }
	whole.QuarantineDisks = func(context.Context, teamkey.Key, string, int64, string, string) error { return nil }
	whole.Untouched = func(error) bool { return false }
	whole.FinishQuarantine = func(context.Context, teamkey.Key, string, int64, string) error { return nil }
	for _, c := range []struct {
		name  string
		strip func(*HeldParts)
	}{
		{"the fence", func(p *HeldParts) { p.Frozen = nil }},
		{"the VM's aside", func(p *HeldParts) { p.QuarantineVM = nil }},
		{"the disks' aside", func(p *HeldParts) { p.QuarantineDisks = nil }},
		{"what tells a VM left untouched", func(p *HeldParts) { p.Untouched = nil }},
		{"the finish of the aside", func(p *HeldParts) { p.FinishQuarantine = nil }},
		{"the accounts", func(p *HeldParts) { p.Accounts = nil }},
		{"the audit file", func(p *HeldParts) { p.AuditPath = "" }},
		{"a relative audit file", func(p *HeldParts) { p.AuditPath = "retired-held.jsonl" }},
	} {
		parts := whole
		c.strip(&parts)
		if check, err := r.s.RetireHeldVM(parts); err == nil || check != nil {
			t.Errorf("without %s the machine takes the order", c.name)
		}
	}
}
