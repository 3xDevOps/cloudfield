package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	"github.com/3xDevOps/cloudfield/wire/signed"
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

	g, err := startSettling(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatal(err)
	}
	told := false
	var order fleetlink.Check = func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
		return nil
	}
	opts := g.Options(fleetlink.Options{
		ApplyAssignment: order, RemoveTeam: order,
		LocalReady: func(bool) { told = true }, DenyListPending: func(bool) { told = true },
	})
	if opts.ApplyAssignment != nil || opts.RemoveTeam != nil || opts.LocalReady != nil || opts.DenyListPending != nil || told {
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
	g, err := startSettling(t.Context(), b.dir, b.joined, b.parts())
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
	if g, err := startSettling(t.Context(), b.dir, b.joined, b.parts()); err == nil || g != nil {
		t.Errorf("a machine whose state cannot be read is settling: %v, %v", g, err)
	}
}
