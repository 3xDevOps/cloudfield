package vm

import (
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// scopedSpec is the spec of session run as the VM of team: keyed by the
// team and the run, with the run alone in the guest.
func scopedSpec(team, run string) runtime.Spec {
	spec := sessionSpec(run)
	spec.CreationKey = team + "-" + run
	return spec
}

// A host that keeps teams apart makes a team's session VM under the key of
// its team and its run, with the run's own ID in the guest, and makes a
// session of no team as before.
func TestHostCreatesATeamsSession(t *testing.T) {
	h := newTeamHarness(t, "teams")
	host := &Host{e: h.engine}
	dataDir := filepath.Dir(h.engine.root)
	for _, team := range []string{string(teamkey.Local), teamA, teamB} {
		key := team + "-run-a"
		if err := host.Create(t.Context(), scopedSpec(team, "run-a")); err != nil {
			t.Fatalf("create of team %s's session: %v", team, err)
		}
		rec := mustLoad(t, h.engine, key)
		if rec.Key != key || !rec.session() || runtime.EnvValue(rec.Env, coordtransport.RunIDEnv) != "run-a" {
			t.Errorf("team %s's record is %s, a session %t, with the run ID %q in its guest", team, rec.Key, rec.session(),
				runtime.EnvValue(rec.Env, coordtransport.RunIDEnv))
		}
		if !exists(t, filepath.Join(dataDir, "teams", team, "vm", "run-a", recordFile)) {
			t.Errorf("team %s's VM is not under its team", team)
		}
	}
	if err := host.Create(t.Context(), sessionSpec("run-a")); err != nil {
		t.Fatalf("create of a session of no team: %v", err)
	}
	if rec := mustLoad(t, h.engine, "run-a"); rec.Key != "run-a" || !rec.session() {
		t.Errorf("the record of a session of no team is %+v", rec)
	}
}

// A spec whose guest does not carry exactly the run its key names is no
// session, with a team in its key or none, and is refused before the host
// is asked whether it may take a VM.
func TestHostRefusesAKeyThatIsNotItsGuestsRun(t *testing.T) {
	keyed := func(key, guest string) runtime.Spec {
		spec := sessionSpec(guest)
		spec.CreationKey = key
		if guest == "" {
			delete(spec.Env, coordtransport.RunIDEnv)
		}
		return spec
	}
	for _, c := range []struct {
		name string
		spec runtime.Spec
	}{
		{"the whole key in the guest", keyed(teamA+"-run-a", teamA+"-run-a")},
		{"another run in the guest", keyed(teamA+"-run-a", "run-b")},
		{"another team's key in the guest", keyed(teamA+"-run-a", teamB+"-run-a")},
		{"no run in the guest", keyed(teamA+"-run-a", "")},
		{"a terminal under a team", keyed(teamA+"-terminal:m-1", "")},
		{"a team and no run", keyed(teamA+"-", "")},
		{"a team alone", keyed(teamA, "")},
		{"a key that is no team's before the run", keyed("TAAAAAAAAAAAA-run-a", "run-a")},
		{"a short team key", keyed("ta-run-a", "run-a")},
		{"no team before the run", keyed("-run-a", "run-a")},
		{"two teams before the run", keyed(teamA+"-"+teamB+"-run-a", "run-a")},
		{"no key", keyed("", "")},
		{"a terminal", keyed("terminal:m-1", "")},
		{"a session of no team under another's run", keyed("run-a", "run-b")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTeamHarness(t, "teams")
			asked := 0
			h.engine.cfg.HostCheck = func() error { asked++; return nil }
			if err := (&Host{e: h.engine}).Create(t.Context(), c.spec); err == nil {
				t.Errorf("the host made the VM of key %q with the run %q in its guest", c.spec.CreationKey, c.spec.Env[coordtransport.RunIDEnv])
			}
			if keys, err := h.engine.folders(); err != nil || len(keys) != 0 || asked != 0 {
				t.Errorf("the refused create left %v, %v, and asked the host %d times", keys, err, asked)
			}
		})
	}
}

// A host that keeps no teams apart takes a key as one run's, whatever
// starts it.
func TestHostWithoutATeamLayoutTakesAKeyWhole(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	if err := host.Create(t.Context(), scopedSpec(teamA, "run-a")); err == nil {
		t.Error("a host that keeps no teams apart made a VM keyed by a team with the run alone in its guest")
	}
	if err := host.Create(t.Context(), sessionSpec(teamA+"-run-a")); err != nil {
		t.Fatalf("create of a session whose run starts as a team key does: %v", err)
	}
	if rec := mustLoad(t, h.engine, teamA+"-run-a"); !rec.session() || !exists(t, filepath.Join(h.engine.root, teamA+"-run-a", recordFile)) {
		t.Errorf("the record is %+v", rec)
	}
}
