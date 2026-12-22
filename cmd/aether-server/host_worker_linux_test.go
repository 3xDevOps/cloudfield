package main

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink/teamend"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// A machine that joined a fleet takes no team's orders unless both
// switches are set to 1.
func TestWorkerSessionsAreOffUnlessSwitchedOn(t *testing.T) {
	for _, c := range []struct {
		preview, sessions string
		want              bool
	}{
		{"", "", false}, {"1", "", false}, {"", "1", false}, {"1", "0", false}, {"1", "true", false}, {"0", "1", false}, {"1", "1", true},
	} {
		t.Setenv(workerPreviewEnv, c.preview)
		t.Setenv(workerSessionsEnv, c.sessions)
		if got := workerSessions(); got != c.want {
			t.Errorf("with %s=%q and %s=%q the session path is on: %v, want %v", workerPreviewEnv, c.preview, workerSessionsEnv, c.sessions, got, c.want)
		}
	}
}

// Switched on with a part missing, the machine serves nothing and says
// which parts it lacks. It makes nothing under its data directory, and
// takes no order: the fleet link is never served.
func TestAWorkerThatLacksAPartServesNoSession(t *testing.T) {
	t.Parallel()
	dir := fleetWorker(t)
	before, err := os.ReadDir(filepath.Join(dir, "host"))
	if err != nil {
		t.Fatal(err)
	}
	served := false
	opts := fleetlink.Options{VMs: func(context.Context) (int, error) {
		served = true
		return 0, nil
	}}
	err = hostWorkerServe(t.Context(), dir, opts, nil, workerParts{})
	if err == nil {
		t.Fatal("a machine with none of its parts served sessions")
	}
	for _, want := range []string{
		workerSessionsEnv, "the operator's values for a team's slice and its part of this machine",
		"where the fleet service takes its inventory", "the directory a session's state disk holds",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if served {
		t.Error("the machine's fleet link was served")
	}
	after, err := os.ReadDir(filepath.Join(dir, "host"))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("the refusal left %d entries in the machine's host directory, and there were %d", len(after), len(before))
	}
	for _, made := range []string{"teams", "vm"} {
		if _, statErr := os.Stat(filepath.Join(dir, made)); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the refusal made %s under the data directory: %v", made, statErr)
		}
	}
}

// The VMs a worker counts are those its engine lists and those being
// made, each once.
func TestAWorkerCountsEachVMOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const listed, both, starting = "taaaaaaaaaaaa-run-1", "taaaaaaaaaaaa-run-2", "tbbbbbbbbbbbb-run-1"
	for _, key := range []string{both, starting} {
		leave, err := fleetlink.Admit(dir, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(leave)
	}
	list := func(context.Context) ([]vm.VM, error) { return []vm.VM{{Key: listed}, {Key: both}}, nil }
	if n, err := workerVMs(t.Context(), dir, list); err != nil || n != 3 {
		t.Errorf("the worker counts %d VMs, %v; want 3", n, err)
	}
	unread := errors.New("the engine cannot list its VMs")
	if _, err := workerVMs(t.Context(), dir, func(context.Context) ([]vm.VM, error) { return nil, unread }); !errors.Is(err, unread) {
		t.Errorf("a list the engine could not make was counted: %v", err)
	}
}

// A drain is not over on a machine where any team has made a VM call.
func TestAWorkerThatTookATeamsCallsHasNotShownItsReleases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := workerNeverHeld(dir); err != nil {
		t.Fatalf("a machine no team has called: %v", err)
	}
	journal := filepath.Join(dir, "teams", "taaaaaaaaaaaa", "host", "journal.jsonl")
	if err := os.MkdirAll(filepath.Dir(journal), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := workerNeverHeld(dir); err == nil || !strings.Contains(err.Error(), journal) {
		t.Errorf("a machine one team has called: %v", err)
	}
}

// A worker takes a settings document that says nothing of unloading a VM
// or of a controller's sleep, and refuses one that sets either to any
// value: nothing on a worker puts them in force.
func TestAWorkerRefusesSettingsItCannotPutInForce(t *testing.T) {
	t.Parallel()
	floor, zero, off := int64(500), int64(0), false
	if err := workerLifecycle(t.Context(), workercheck.Settings{CPUFloorMillicores: &floor, WakeAllowanceMilli: &floor}); err != nil {
		t.Errorf("settings that set neither: %v", err)
	}
	for name, c := range map[string]workercheck.Settings{
		"vm_unload_seconds": {VMUnloadSeconds: &floor},
		"a zero unload":     {VMUnloadSeconds: &zero},
		"controller_sleep":  {ControllerSleep: &off},
	} {
		if err := workerLifecycle(t.Context(), c); err == nil {
			t.Errorf("settings with %s were taken", name)
		}
	}
	both := workerLifecycle(t.Context(), workercheck.Settings{VMUnloadSeconds: &zero, ControllerSleep: &off})
	if both == nil || !strings.Contains(both.Error(), "vm_unload_seconds") || !strings.Contains(both.Error(), "controller_sleep") {
		t.Errorf("settings with both = %v, want both named", both)
	}
}

// A connection is made only under an enrolment the machine holds: one
// that joined nothing dials nobody.
func TestAWorkerDialsOnlyUnderItsEnrolment(t *testing.T) {
	t.Parallel()
	connect := workerConnect(t.TempDir(), nil, nil, teamend.Streams{})
	err := connect(t.Context(), workercheck.DialTarget{Address: noServer}, nil)
	if !errors.Is(err, fleetlink.ErrNotJoined) {
		t.Errorf("a machine that joined nothing dialed, or failed otherwise: %v", err)
	}
}

// held is an enforcer that writes down what it was asked to put in force.
type held struct {
	workercheck.Enforcer
	asked []string
}

func (h *held) TeamLimits(_ context.Context, team teamkey.Key, _ operator.Limits) error {
	h.asked = append(h.asked, "limits "+team.String())
	return nil
}

func (h *held) CellSettings(context.Context, workercheck.Settings) error {
	h.asked = append(h.asked, "settings")
	return nil
}

func (h *held) TeamRemoved(_ context.Context, team teamkey.Key) error {
	h.asked = append(h.asked, "removed "+team.String())
	return nil
}

// A team's limits are put in force only while the machine's part of the
// team is known, and the slice is set from the part read then. A part
// that is missing puts nothing in force, for the team's limits and for
// the cell's settings alike, and is never read as a team with nothing.
func TestATeamWithNoKnownPartIsHeldToNothing(t *testing.T) {
	t.Parallel()
	const teamA, teamB = teamkey.Key("taaaaaaaaaaaa"), teamkey.Key("tbbbbbbbbbbbb")
	parts := map[teamkey.Key]teamslice.Team{teamA: {Key: teamA, PartMilli: 2000, Awake: 1}}
	missing := errors.New("no allocation for the team")
	under := &held{}
	a := &allotted{Enforcer: under, teams: map[teamkey.Key]teamslice.Team{}, part: func(team teamkey.Key) (teamslice.Team, error) {
		part, ok := parts[team]
		if !ok {
			return teamslice.Team{}, missing
		}
		return part, nil
	}}
	if err := a.TeamLimits(t.Context(), teamA, operator.Limits{}); err != nil || a.team(teamA) != parts[teamA] {
		t.Fatalf("a team whose part is known = %v, with the part %+v", err, a.team(teamA))
	}
	if err := a.TeamLimits(t.Context(), teamB, operator.Limits{}); !errors.Is(err, missing) {
		t.Errorf("a team whose part is not known = %v", err)
	}
	if err := a.CellSettings(t.Context(), workercheck.Settings{}); err != nil {
		t.Errorf("the settings while every team's part is known = %v", err)
	}
	if want := []string{"limits " + teamA.String(), "settings"}; !slices.Equal(under.asked, want) {
		t.Fatalf("the enforcer was asked %v, want %v", under.asked, want)
	}

	parts[teamA] = teamslice.Team{Key: teamA, PartMilli: 1000}
	if err := a.CellSettings(t.Context(), workercheck.Settings{}); err != nil || a.team(teamA).PartMilli != 1000 {
		t.Errorf("the settings after the part changed = %v, with the part %+v", err, a.team(teamA))
	}
	parts[teamB] = teamslice.Team{Key: teamA, PartMilli: 3000}
	if err := a.TeamLimits(t.Context(), teamB, operator.Limits{}); err == nil || a.team(teamB) != (teamslice.Team{}) {
		t.Errorf("a part of another team was taken for this one: %v, kept %+v", err, a.team(teamB))
	}
	delete(parts, teamB)
	delete(parts, teamA)
	if err := a.CellSettings(t.Context(), workercheck.Settings{}); !errors.Is(err, missing) {
		t.Errorf("the settings once a team's part is gone = %v", err)
	}
	if err := a.TeamLimits(t.Context(), teamA, operator.Limits{}); !errors.Is(err, missing) {
		t.Errorf("limits once the team's part is gone = %v", err)
	}
	if got := len(under.asked); got != 3 {
		t.Errorf("the enforcer was asked %v after the part was gone", under.asked)
	}
	if err := a.TeamRemoved(t.Context(), teamA); err != nil || a.team(teamA) != (teamslice.Team{}) {
		t.Errorf("a removed team = %v, with the part %+v kept", err, a.team(teamA))
	}
}

// Before a controller is dialed the VMs are kept off its addresses, with
// the fleet service's and every other team's still in the set. A team's
// earlier addresses stay in the call that replaces them. An address that
// cannot be resolved or a set that is not taken dials nobody, and leaves
// what the team had.
func TestAControllerIsKeptFromTheVMsBeforeItIsDialed(t *testing.T) {
	t.Parallel()
	service := netip.MustParseAddr("192.0.2.1")
	hosts := map[string][]netip.Addr{
		"a.example":     {netip.MustParseAddr("192.0.2.10")},
		"b.example":     {netip.MustParseAddr("192.0.2.20"), netip.MustParseAddr("192.0.2.21")},
		"moved.example": {netip.MustParseAddr("192.0.2.30")},
	}
	var (
		sets   [][]netip.Addr
		refuse error
	)
	kept := &keptApart{
		set: func(_ context.Context, addrs []netip.Addr) error {
			if refuse != nil {
				return refuse
			}
			sets = append(sets, slices.Clone(addrs))
			return nil
		},
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if found, ok := hosts[host]; ok {
				return found, nil
			}
			return nil, errors.New("no such host")
		},
		service: []netip.Addr{service}, of: map[teamkey.Key][]netip.Addr{},
	}
	teamA, teamB := teamkey.Key("team-a"), teamkey.Key("team-b")
	dial := func(team teamkey.Key, address string) error {
		return kept.dialing(t.Context(), workercheck.DialTarget{Team: team, Address: address})
	}
	last := func() []netip.Addr {
		t.Helper()
		if len(sets) == 0 {
			t.Fatal("no set was given")
		}
		got := slices.Clone(sets[len(sets)-1])
		slices.SortFunc(got, func(x, y netip.Addr) int { return x.Compare(y) })
		return got
	}
	addrs := func(of ...string) []netip.Addr {
		var want []netip.Addr
		for _, a := range of {
			want = append(want, netip.MustParseAddr(a))
		}
		return want
	}

	if err := dial(teamA, "a.example:443"); err != nil || !slices.Equal(last(), addrs("192.0.2.1", "192.0.2.10")) {
		t.Fatalf("the first team's dial = %v, with %v kept", err, sets)
	}
	if err := dial(teamB, "b.example:443"); err != nil || !slices.Equal(last(), addrs("192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21")) {
		t.Fatalf("the second team's dial = %v, with %v kept", err, sets)
	}
	if err := dial(teamA, "a.example:443"); err != nil || len(sets) != 2 {
		t.Errorf("the same controller dialed again = %v, after %d sets", err, len(sets))
	}

	for _, address := range []string{"gone.example:443", "a.example"} {
		if err := dial(teamA, address); err == nil || len(sets) != 2 {
			t.Errorf("%q was dialed: %v, after %d sets", address, err, len(sets))
		}
	}
	refuse = errors.New("the firewall took nothing")
	if err := dial(teamA, "moved.example:443"); !errors.Is(err, refuse) {
		t.Errorf("a dial whose addresses were not kept = %v", err)
	}
	refuse = nil
	if err := dial(teamA, "moved.example:443"); err != nil || !slices.Equal(last(), addrs("192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21", "192.0.2.30")) {
		t.Fatalf("the moved controller's dial = %v, with %v kept", err, sets)
	}
	// The earlier address is given up at the next change, and one two
	// teams share is given once.
	if err := dial(teamB, "moved.example:443"); err != nil || !slices.Equal(last(), addrs("192.0.2.1", "192.0.2.20", "192.0.2.21", "192.0.2.30")) {
		t.Fatalf("the next change = %v, with %v kept", err, sets)
	}
}
