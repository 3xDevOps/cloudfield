package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// settingsDoc is a settings document for the cell numbered seq.
func (b *bench) settingsDoc(seq uint64) string {
	floor := int64(500)
	return checktest.Sign(limitsKey, signed.Settings, workercheck.SettingsDocument{
		Version: 1, MinReader: 1, Operator: testOperator, CellID: testCell, Seq: seq,
		IssuedAt: signed.At(b.now.Add(-time.Minute)), NotAfter: signed.At(b.now.Add(time.Hour)), Settings: workercheck.Settings{CPUFloorMillicores: &floor},
	})
}

// policy hands g the settings document numbered seq as the fleet link
// does.
func (b *bench) policy(g *Settling, seq uint64) error {
	return g.Options(fleetlink.Options{}).ApplyPolicy(b.t.Context(), testOperator, testCell, string(signed.Settings), b.settingsDoc(seq), keys(limitsKey)(b.now), b.now)
}

func settled(g *Settling) bool {
	select {
	case <-g.Settled():
		return true
	default:
		return false
	}
}

// stored leaves b's machine with limits for teams A and B and settings it
// stored and could not put in force, and returns that failure.
func (b *bench) stored() error {
	b.t.Helper()
	s := b.start()
	b.twoTeams(s)
	for _, team := range []string{teamA, teamB} {
		if err := b.limit(s, team, 1); err != nil {
			b.t.Fatal(err)
		}
	}
	unsupported := errors.New("the settings set what nothing here puts in force")
	b.machine.refuseSettings(unsupported)
	if err := b.settings(s, 2); !errors.Is(err, unsupported) {
		b.t.Fatalf("settings the machine cannot put in force were answered %v", err)
	}
	s.Close()
	return unsupported
}

// A machine that stored settings it cannot put in force has no session
// path, and settles only by a document the fleet link hands it: a
// superseding one that still fails is not acknowledged and settles
// nothing, and one that applies lets the next start through. Meanwhile
// nobody is told the machine is ready, and no order is taken.
func TestAMachineSettlesOnlyByASupersedingDocument(t *testing.T) {
	b := newBench(t)
	unsupported := b.stored()
	if s, err := Start(t.Context(), b.dir, b.joined, b.parts()); !errors.Is(err, ErrNotInForce) || !errors.Is(err, unsupported) || s != nil {
		t.Fatalf("a start with settings that cannot be put in force = %v, %v", s, err)
	}

	g, err := startSettling(t.Context(), b.dir, b.joined, b.parts(), nil)
	if err != nil {
		t.Fatal(err)
	}
	told := false
	var order fleetlink.Check = func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
		return nil
	}
	opts := g.Options(fleetlink.Options{
		ApplyAssignment: order, RemoveTeam: order, RetireHeldVM: order,
		ReportHeld: func(context.Context, fleetlink.HeldWorker) error { told = true; return nil },
		LocalReady: func(bool) { told = true }, DenyListPending: func(bool) { told = true },
	})
	if opts.ApplyAssignment != nil || opts.RemoveTeam != nil || opts.RetireHeldVM != nil || opts.ReportHeld != nil || opts.LocalReady != nil || opts.DenyListPending != nil || told {
		t.Error("a machine that is settling takes orders, or says it is ready or may open a link")
	}
	if opts.ApplyPolicy == nil || opts.ApplyDenyList == nil || settled(g) {
		t.Fatalf("a machine that is settling takes no policy, or is settled already: %v", settled(g))
	}

	if err = b.policy(g, 3); !errors.Is(err, unsupported) || settled(g) {
		t.Fatalf("superseding settings the machine still cannot put in force = %v, settled: %v", err, settled(g))
	}
	if s, startErr := Start(t.Context(), b.dir, b.joined, b.parts()); !errors.Is(startErr, ErrNotInForce) || s != nil {
		t.Fatalf("a restart after superseding settings that failed = %v, %v", s, startErr)
	}

	b.machine.refuseSettings(nil)
	if err = b.policy(g, 4); err != nil || !settled(g) {
		t.Fatalf("superseding settings the machine can put in force = %v, settled: %v", err, settled(g))
	}
	s, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatalf("the start after the machine settled: %v", err)
	}
	s.LocalReady(true)
	for _, team := range []string{teamA, teamB} {
		if err = s.MayStart(teamkey.Key(team)); err != nil {
			t.Errorf("after settling, a VM of team %s: %v", team, err)
		}
	}
}

// A machine settles only once every team's limits are in force too: one
// team's that fail leave the document unacknowledged and nothing settled,
// and the same document again settles it once they can be set.
func TestAMachineDoesNotSettleWhileOneTeamsLimitsFail(t *testing.T) {
	b := newBench(t)
	_ = b.stored()
	b.machine.refuseSettings(nil)
	b.machine.mu.Lock()
	b.machine.failOn = "limits " + teamB
	b.machine.mu.Unlock()
	if s, err := Start(t.Context(), b.dir, b.joined, b.parts()); !errors.Is(err, ErrNotInForce) || s != nil {
		t.Fatalf("a start with one team's limits that cannot be set = %v, %v", s, err)
	}
	g, err := startSettling(t.Context(), b.dir, b.joined, b.parts(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.policy(g, 3); err == nil || settled(g) {
		t.Fatalf("settings were acknowledged while one team's limits fail: %v, settled: %v", err, settled(g))
	}
	b.machine.mu.Lock()
	b.machine.failOn = ""
	b.machine.mu.Unlock()
	if err = b.policy(g, 3); err != nil || !settled(g) {
		t.Fatalf("the same settings once every team's limits can be set = %v, settled: %v", err, settled(g))
	}
}

// A machine whose stored state cannot be read does not start and settles
// nothing: only what loaded and could not be put in force is settled.
func TestAMachineThatCannotReadItsChecksSettlesNothing(t *testing.T) {
	b := newBench(t)
	if err := os.WriteFile(filepath.Join(b.dir, "host", "checks.json"), []byte("not the checks' state"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Start(t.Context(), b.dir, b.joined, b.parts()); err == nil || errors.Is(err, ErrNotInForce) || s != nil {
		t.Errorf("a start on state that cannot be read = %v, %v", s, err)
	}
	if g, err := startSettling(t.Context(), b.dir, b.joined, b.parts(), nil); err == nil || g != nil {
		t.Errorf("a machine whose state cannot be read is settling: %v, %v", g, err)
	}
}

const teamC = "tcccccccccccc"

type start struct {
	s   *Sessions
	err error
}

// settlingOn starts f's machine, which stored what it cannot put in
// force, with StartSettled, and waits until its fleet was told that the
// machine is not ready.
func settlingOn(t *testing.T, f *service) (done chan start, cancel context.CancelFunc) {
	t.Helper()
	_ = f.stored()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done = make(chan start, 1)
	go func() {
		s, err := StartSettled(ctx, f.dir, f.machine, func() time.Time { return f.now }, nil, f.machined(fleetlink.Options{}, nil), nil)
		done <- start{s, err}
	}()
	f.status("that the machine is refused while it settles", func(status fleetlink.Status) bool {
		return status.State == fleet.StateRefused && status.Reason == fleet.ReasonKVM && status.Accepted
	})
	return done, cancel
}

func TestSharedStartWaitsForSignedSettings(t *testing.T) {
	f := newService(t)
	now := f.now
	expected := Basis{SettingsSeq: 2}
	expected.Settings.SlotFloorMilliCores = 500
	f.queue(documents(string(signed.Settings), f.settingsDoc(2)))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s, err := StartSettled(ctx, f.dir, f.machine, func() time.Time { return now }, nil, f.machined(fleetlink.Options{}, nil), &expected)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.CheckSettings(expected); err != nil {
		t.Fatal(err)
	}
	other := expected
	other.Settings.SlotFloorMilliCores++
	if err = s.CheckSettings(other); !errors.Is(err, errSettings) {
		t.Fatalf("other CPU floor before thaw: %v", err)
	}
	now = now.Add(time.Hour)
	if err = s.CheckSettings(expected); !errors.Is(err, errSettings) {
		t.Fatalf("expired settings before thaw: %v", err)
	}
}

func TestSharedStartRequiresCurrentAllocation(t *testing.T) {
	f := newService(t)
	expected := Basis{SettingsSeq: 2}
	expected.Settings.SlotFloorMilliCores = 500
	f.queue(documents(string(signed.Settings), f.settingsDoc(3)))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := func() {
		t.Helper()
		s, err := StartSettled(ctx, f.dir, f.machine, func() time.Time { return f.now }, nil, f.machined(fleetlink.Options{}, nil), &expected)
		if s != nil || !errors.Is(err, errSettings) {
			t.Fatalf("unusable allocation: expected settings error, got %v", err)
		}
	}
	start()
	// A restart must refuse the same old allocation from disk too.
	start()
	expected.SettingsSeq = 3
	expected.Settings.SlotFloorMilliCores++
	start()
}

func TestSharedSettlingTakesLimitsBeforeSettings(t *testing.T) {
	b := newBench(t)
	s := b.start()
	if err := b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	s.Close()
	expected := Basis{SettingsSeq: 2}
	expected.Settings.SlotFloorMilliCores = 500
	parts := b.parts()
	parts.InventoryClock = func() time.Time { return b.now }
	g, err := startSettling(t.Context(), b.dir, b.joined, parts, &expected)
	if err != nil {
		t.Fatal(err)
	}
	opts := g.Options(fleetlink.Options{})
	if err = opts.ApplyPolicy(t.Context(), testOperator, testCell, string(signed.Limits), b.limits(teamA, 1), keys(limitsKey)(b.now), b.now); err != nil || settled(g) {
		t.Fatalf("first limits: %v, settled: %v", err, settled(g))
	}
	if err = b.policy(g, 1); err != nil || settled(g) {
		t.Fatalf("earlier settings: %v, settled: %v", err, settled(g))
	}
	if err = b.policy(g, 2); err != nil || !settled(g) {
		t.Fatalf("matching settings: %v, settled: %v", err, settled(g))
	}
}

func TestSharedSettlingReturnsForChangedShares(t *testing.T) {
	b := newBench(t)
	_ = b.stored()
	b.machine.refuseSettings(ErrShareRevision)
	g, err := startSettling(t.Context(), b.dir, b.joined, b.parts(), &Basis{SettingsSeq: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err = g.serve(t.Context(), b.dir, fleetlink.Options{}); !errors.Is(err, errSettings) || settled(g) {
		t.Fatalf("changed allocation: %v, settled: %v", err, settled(g))
	}
}

// A machine that is settling tells its fleet that it is not ready, takes
// no order, and starts strictly once a superseding document settles it:
// the session path it then has was told nothing of a self-test, and holds
// no order from the time it was settling.
func TestASettlingMachineHandsBackToAStrictStart(t *testing.T) {
	f := newService(t)
	// With the first report: an order for a third team, and superseding
	// settings the machine still cannot put in force.
	f.queue(documents(string(signed.ServeOrder), f.serveOrder(teamC, workercheck.ActionAssign, 3, 1), string(signed.Settings), f.settingsDoc(3)))
	done, _ := settlingOn(t, f)
	served := func() map[string]workercheck.ServeOrder {
		t.Helper()
		state, err := workercheck.FileStore{Path: filepath.Join(f.dir, "host", "checks.json")}.Load()
		if err != nil {
			t.Fatal(err)
		}
		return state.Serve
	}
	select {
	case got := <-done:
		t.Fatalf("a machine that is not settled started: %v, %v", got.s, got.err)
	case <-time.After(200 * time.Millisecond):
	}
	if _, taken := served()[teamC]; taken {
		t.Fatal("a machine that is settling took an order")
	}

	f.machine.refuseSettings(nil)
	f.queue(documents(string(signed.Settings), f.settingsDoc(4)))
	select {
	case got := <-done:
		if got.err != nil || got.s == nil {
			t.Fatalf("the start after the machine settled = %v, %v", got.s, got.err)
		}
		if err := got.s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
			t.Errorf("a VM right after the hand-back, before any self-test of the new start: %v", err)
		}
		if targets := got.s.Targets(); len(targets) != 0 {
			t.Errorf("right after the hand-back the machine may dial %+v", targets)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the machine did not start after superseding settings it can put in force")
	}
	if _, taken := served()[teamC]; taken {
		t.Error("the order sent while the machine was settling was taken")
	}
}

// A machine that is settling stops when it is told to, with no session
// path.
func TestASettlingMachineStopsWithNoSessionPath(t *testing.T) {
	f := newService(t)
	done, cancel := settlingOn(t, f)
	cancel()
	select {
	case got := <-done:
		if got.err == nil || got.s != nil {
			t.Errorf("a machine stopped while settling = %v, %v", got.s, got.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a machine that is settling did not stop")
	}
}
