package fleetsession

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// restart opens the machine's checks and sessions again over what they
// stored, and makes the hook again.
func (r *retiring) restart() {
	r.t.Helper()
	r.s.Close()
	if err := r.teams.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.open()
	r.bind()
	r.use(r.audit)
}

// delivered hands the hook, at now, the order to retire team A's run-1
// that was issued at issued.
func (r *retiring) delivered(issued, now time.Time) error {
	was := r.now
	r.now = now
	defer func() { r.now = was }()
	return r.retire(func(o *workercheck.RetireHeldVMOrder) {
		o.IssuedAt, o.NotAfter = signed.At(issued), signed.At(issued.Add(time.Hour))
	})
}

// A retirement whose VM moved and whose disks did not, on a machine that
// then stopped, is finished by the machine itself after a start, also
// long after the order's end: only once the VM's move is proven and the
// team is held frozen, with nothing begun again, every attempt written
// down, and the record and the count kept until the end. The order
// itself is refused from its end on, before and after.
func TestARetirementCutShortIsFinishedByTheMachineAfterItsOrderEnded(t *testing.T) {
	r := newRetiring(t)
	issued, late := r.now, r.now.Add(48*time.Hour)
	r.diskErr = errors.New("the machine stopped")
	if err := r.retire(nil); !errors.Is(err, workercheck.ErrNotRetired) {
		t.Fatalf("an order whose disks did not move: %v", err)
	}
	r.diskErr = nil
	held := func(when string) {
		t.Helper()
		if len(r.moved) != 1 || !r.records(teamA, 2) || !r.known(teamA) {
			t.Fatalf("%s: put aside %v, recorded %v, counted %v", when, r.moved, r.records(teamA, 2), r.known(teamA))
		}
		if _, bound := r.checks().Retiring[teamA]; !bound {
			t.Fatalf("%s: the order is no longer bound to its team", when)
		}
	}

	// The move is not proven: the team stays held, across two restarts.
	r.provenErr = errors.New("no VM is proven moved into the quarantine")
	for _, when := range []string{"after the first restart", "after the second restart"} {
		r.restart()
		if err := r.s.FinishHeldVMs(t.Context(), r.parts, late); !errors.Is(err, workercheck.ErrNotRetired) || !errors.Is(err, r.provenErr) {
			t.Fatalf("%s, a finish with no move proven: %v", when, err)
		}
		held(when)
		if err := r.delivered(issued, late); !errors.Is(err, workercheck.ErrExpired) {
			t.Fatalf("%s, the order delivered after its end: %v", when, err)
		}
		held(when + ", after a late delivery")
	}
	r.provenErr = nil
	r.restart()
	r.frozen = false
	if err := r.s.FinishHeldVMs(t.Context(), r.parts, late); !errors.Is(err, workercheck.ErrNotRetired) {
		t.Fatalf("a finish for a team that is not held frozen: %v", err)
	}
	held("after a finish for a team that is not held frozen")
	r.frozen = true

	if err := r.s.FinishHeldVMs(t.Context(), r.parts, late); err != nil {
		t.Fatalf("the finish: %v", err)
	}
	if len(r.moved) != 4 || r.moved[0][:3] != "vm " || r.moved[1][:7] != "proven " || r.moved[2][:6] != "disks " || r.moved[3][:7] != "finish " ||
		r.moved[0][3:] != r.moved[1][7:] || r.moved[0][3:] != r.moved[2][6:] || r.moved[0][3:] != r.moved[3][7:] {
		t.Fatalf("put aside: %v", r.moved)
	}
	if r.records(teamA, 2) || r.known(teamA) {
		t.Errorf("team A's run-1 is still recorded (%v) or counted (%v)", r.records(teamA, 2), r.known(teamA))
	}
	if !r.records(teamB, 2) || !r.known(teamB) || !r.holds(teamB) {
		t.Error("team B's session of the same name lost its record, its count or its VM")
	}
	if state := r.checks(); len(state.Retiring) != 0 || len(state.Orders) != 1 {
		t.Errorf("after the finish: bound %v, %d orders written down", state.Retiring, len(state.Orders))
	}
	want := []string{
		"intent ", "outcome refused",
		"local-intent ", "local-outcome held", "outcome refused", "local-intent ", "local-outcome held", "outcome refused",
		"local-intent ", "local-outcome held", "local-intent ", "local-outcome retired",
	}
	if got := r.audited(); !slices.Equal(got, want) {
		t.Errorf("the audit file holds %q, want %q", got, want)
	}

	// There is nothing left to finish, and the order does nothing more.
	for _, when := range []string{"again", "after a restart"} {
		if err := r.s.FinishHeldVMs(t.Context(), r.parts, late); err != nil {
			t.Errorf("the finish %s: %v", when, err)
		}
		r.restart()
	}
	if err := r.delivered(issued, late); !errors.Is(err, workercheck.ErrExpired) {
		t.Errorf("the order delivered after its end, once finished: %v", err)
	}
	if err := r.delivered(issued, issued); err != nil {
		t.Errorf("the order delivered again before its end, once finished: %v", err)
	}
	if len(r.moved) != 4 || r.known(teamA) {
		t.Errorf("after the finish: put aside %v, counted %v", r.moved, r.known(teamA))
	}
	if got := r.audited(); !slices.Equal(got, append(want, "outcome refused", "outcome retired")) {
		t.Errorf("the audit file then holds %q", got)
	}
}

// A machine on which nothing began finishes nothing and writes nothing
// down, and one with an order bound whose VM never moved begins no move.
func TestTheMachineBeginsNoRetirementByItself(t *testing.T) {
	r := newRetiring(t)
	if err := r.s.FinishHeldVMs(t.Context(), r.parts, r.now); err != nil {
		t.Fatalf("a finish with nothing begun: %v", err)
	}
	r.stands("a finish with nothing begun")
	if got := r.audited(); len(got) != 0 {
		t.Errorf("the audit file holds %q", got)
	}

	r.vmErr = errors.New("the machine stopped")
	if err := r.retire(nil); !errors.Is(err, workercheck.ErrNotRetired) {
		t.Fatalf("an order whose VM did not move: %v", err)
	}
	r.vmErr = nil
	r.restart()
	r.provenErr = errors.New("no VM is proven moved into the quarantine")
	if err := r.s.FinishHeldVMs(t.Context(), r.parts, r.now.Add(2*time.Hour)); !errors.Is(err, r.provenErr) {
		t.Fatalf("a finish of an order whose VM never moved: %v", err)
	}
	r.stands("a finish of an order whose VM never moved")
	if _, bound := r.checks().Retiring[teamA]; !bound {
		t.Error("the order is no longer bound to its team")
	}
}

// A machine with a part missing finishes nothing. It needs neither what
// begins a VM's move nor what tells a VM left untouched.
func TestFinishingAHeldVMsRetirementNeedsEveryPartThatBeginsNothing(t *testing.T) {
	r := newRetiring(t)
	whole := HeldParts{Accounts: r.a, AuditPath: r.audit}
	whole.Frozen = func(teamkey.Key) bool { return true }
	whole.QuarantineMoved = func(context.Context, teamkey.Key, string, int64, string) error { return nil }
	whole.QuarantineDisks = func(context.Context, teamkey.Key, string, int64, string, string) error { return nil }
	whole.FinishQuarantine = func(context.Context, teamkey.Key, string, int64, string) error { return nil }
	if err := r.s.FinishHeldVMs(t.Context(), whole, r.now); err != nil {
		t.Fatalf("a finish with every part it needs: %v", err)
	}
	for _, c := range []struct {
		name  string
		strip func(*HeldParts)
	}{
		{"the fence", func(p *HeldParts) { p.Frozen = nil }},
		{"the proof of the VM's move", func(p *HeldParts) { p.QuarantineMoved = nil }},
		{"the disks' aside", func(p *HeldParts) { p.QuarantineDisks = nil }},
		{"the finish of the aside", func(p *HeldParts) { p.FinishQuarantine = nil }},
		{"the accounts", func(p *HeldParts) { p.Accounts = nil }},
		{"the audit file", func(p *HeldParts) { p.AuditPath = "" }},
		{"a relative audit file", func(p *HeldParts) { p.AuditPath = "retired-held.jsonl" }},
	} {
		parts := whole
		c.strip(&parts)
		if err := r.s.FinishHeldVMs(t.Context(), parts, r.now); err == nil {
			t.Errorf("without %s the machine finishes a retirement", c.name)
		}
	}
}

// A stop after the checks ended the generation but before the accounts
// forgot it leaves the old attempts file beside the new checks file.
func TestRetirementBeforeTheAccountsWriteDoesNotRestoreTheOldCharge(t *testing.T) {
	r := newRetiring(t)
	parts := r.a.parts
	listed := []vm.VM{{Key: teamA + "-" + releaseRun}, {Key: teamB + "-" + releaseRun}}
	parts.Census = CensusOf(func() []workercheck.Resident { return r.s.worker.Residents() }, func(context.Context) ([]vm.VM, error) {
		return listed, nil
	}, nil)
	var err error
	r.a, err = OpenAccounts(parts)
	if err != nil {
		t.Fatal(err)
	}
	r.use(r.audit)
	// The checks include four more sessions with no VM in the list.
	wantUse(t, r.a, 0, 0, 0, 6)
	before, err := os.ReadFile(parts.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.retire(nil); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(parts.Path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	listed = listed[1:]
	for range 2 {
		r.restart()
		r.a, err = OpenAccounts(parts)
		if err != nil {
			t.Fatal(err)
		}
		wantUse(t, r.a, 0, 0, 0, 5)
		if r.records(teamA, 2) || !r.records(teamB, 2) || len(r.s.worker.HeldRetirements()) != 0 {
			t.Fatal("the restart restored the retired session or lost the other team's session")
		}
	}
	next, err := r.a.Begin(Ask{ID: r.ids[teamA], Generation: 3, Kind: wakepool.Start, Key: "next", Sandboxes: 1, Now: r.now})
	if err != nil || !next.Admitted || next.Again {
		t.Fatalf("start after retirement: %+v, %v", next, err)
	}
	wantUse(t, r.a, 0, 1, 0, 5)
}
