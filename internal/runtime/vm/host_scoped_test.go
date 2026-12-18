package vm

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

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

// teamSlices is the slices that hold a team's unit, from the one of every
// VM on the machine down to the team's own.
func teamSlices(team string) [][]string {
	return [][]string{
		{runtime.SessionSlice},
		{runtime.SessionSlice, "aether-t.slice"},
		{runtime.SessionSlice, "aether-t.slice", teamSlice(teamkey.Key(team))},
	}
}

func freezeSlice(t *testing.T, u *fakeUnits, value string, slice []string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(u.cgroups, filepath.Join(slice...), "cgroup.freeze"), []byte(value+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// frozenSlices is each slice a freeze of which holds team A's VM, and the
// VMs it holds of a session of no team, team A's and team B's.
var frozenSlices = map[string]struct {
	slice []string
	holds []string
}{
	"the slice of every VM":      {teamSlices(teamA)[0], []string{"run-a", teamA + "-run-a", teamB + "-run-a"}},
	"the slice of every team":    {teamSlices(teamA)[1], []string{teamA + "-run-a", teamB + "-run-a"}},
	"the slice of the VM's team": {teamSlices(teamA)[2], []string{teamA + "-run-a"}},
}

// threeVMs starts a session of no team and one of each of two teams.
func threeVMs(t *testing.T) (*harness, *Host, []string) {
	t.Helper()
	h := newTeamHarness(t, "teams")
	keys := []string{"run-a", teamA + "-run-a", teamB + "-run-a"}
	for _, key := range keys {
		h.createStarted(key, sessionSpec(key))
	}
	return h, &Host{e: h.engine}, keys
}

// A stop needs the guest to run, and a guest in a frozen slice does not:
// the stop is refused for each VM a frozen slice holds, whichever slice
// above its unit that is, and for no other. A VM frozen by itself is not
// in a frozen group.
func TestHostStopIsRefusedInEachFrozenSliceThatHoldsTheVM(t *testing.T) {
	for name, c := range frozenSlices {
		h, host, keys := threeVMs(t)
		freezeSlice(t, h.units, "1", c.slice)
		for _, key := range keys {
			err := host.Stop(t.Context(), key, time.Second)
			if held := slices.Contains(c.holds, key); held != errors.Is(err, ErrGroupFrozen) || !held && err != nil {
				t.Errorf("%s is frozen: stop of %s = %v", name, key, err)
			}
			if up, _ := h.engine.running(t.Context(), key); up != slices.Contains(c.holds, key) {
				t.Errorf("%s is frozen: %s runs after its stop: %t", name, key, up)
			}
		}
		freezeSlice(t, h.units, "0", c.slice)
		for _, key := range c.holds {
			if err := host.Stop(t.Context(), key, time.Second); err != nil {
				t.Errorf("%s is thawed: stop of %s = %v", name, key, err)
			}
		}
	}

	_, host, keys := threeVMs(t)
	if frozen, err := host.Freeze(teamA + "-run-a"); err != nil || !frozen {
		t.Fatalf("freeze = %t, %v", frozen, err)
	}
	if vm, err := host.State(t.Context(), teamA+"-run-a"); err != nil || !vm.Frozen {
		t.Errorf("state of a VM frozen by itself = %+v, %v", vm, err)
	}
	for _, key := range []string{keys[0], keys[2]} {
		if err := host.Stop(t.Context(), key, time.Second); err != nil {
			t.Errorf("a VM is frozen by itself: stop of %s = %v", key, err)
		}
	}
}

// A monitor in a frozen slice takes a connection and never answers: the
// state and the list ask nothing of it, and a VM in a frozen slice is not
// read as frozen by itself.
func TestHostStateInEachFrozenSliceAsksNothingOfTheMonitor(t *testing.T) {
	for name, c := range frozenSlices {
		h, host, _ := threeVMs(t)
		for _, key := range c.holds {
			h.units.vmm(key).close()
			l, err := net.Listen("unix", h.engine.path(key, apiSocket))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l.Close() })
			go func() {
				for {
					conn, acceptErr := l.Accept()
					if acceptErr != nil {
						return
					}
					t.Cleanup(func() { _ = conn.Close() })
				}
			}()
		}
		freezeSlice(t, h.units, "1", c.slice)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		for _, key := range c.holds {
			if vm, err := host.State(ctx, key); err != nil || vm.Frozen || vm.Paused {
				t.Errorf("%s is frozen: state of %s = %+v, %v", name, key, vm, err)
			}
		}
		if vms, err := host.List(ctx); err != nil || len(vms) != 3 {
			t.Errorf("%s is frozen: list = %d VMs, %v", name, len(vms), err)
		}
		if ctx.Err() != nil {
			t.Errorf("%s is frozen: the state or the list waited for a frozen monitor", name)
		}
		cancel()
	}
}

// A unit in a frozen slice does not stop when asked: a destroy there
// kills it first, and a VM no frozen slice holds runs on.
func TestHostDestroyInEachFrozenSliceKillsFirst(t *testing.T) {
	key := teamA + "-run-a"
	for name, c := range frozenSlices {
		h, host, keys := threeVMs(t)
		freezeSlice(t, h.units, "1", c.slice)
		h.engine.units = stopsOnlyEnded{h.units, t}
		kill := filepath.Join(h.units.cgroup(unitName(key)), "cgroup.kill")
		if err := os.WriteFile(kill, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		go func() {
			for range 1000 {
				if data, _ := os.ReadFile(kill); string(data) == "1" {
					_ = h.units.Stop(context.Background(), unitName(key))
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		if err := host.Destroy(t.Context(), key); err != nil {
			t.Fatalf("%s is frozen: destroy = %v", name, err)
		}
		if exists(t, h.engine.dir(key)) {
			t.Errorf("%s is frozen: the destroyed VM left its folder", name)
		}
		for _, other := range keys {
			if up, _ := h.engine.running(t.Context(), other); up != (other != key) {
				t.Errorf("%s is frozen: %s runs after the destroy of %s: %t", name, other, key, up)
			}
		}
	}
}
