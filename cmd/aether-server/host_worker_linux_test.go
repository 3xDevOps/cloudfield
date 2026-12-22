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
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostlink/teamend"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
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
		"the addresses its VMs must not reach", "where the fleet service takes its inventory", "the directory a session's state disk holds",
		"Unset it to test and report this machine only",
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
// the fleet service's and every address covered before still in the set:
// none is given up, whichever team it was of. The address dialed is one
// of those covered. A set already taken is not given again, unless a call
// failed since. An address that cannot be resolved or a set that is not
// taken dials nobody.
func TestAControllerIsKeptFromTheVMsBeforeItIsDialed(t *testing.T) {
	t.Parallel()
	hosts := map[string][]netip.Addr{
		"a.example":     {netip.MustParseAddr("192.0.2.10")},
		"b.example":     {netip.MustParseAddr("192.0.2.21"), netip.MustParseAddr("192.0.2.20")},
		"moved.example": {netip.MustParseAddr("192.0.2.30")},
	}
	var (
		sets   [][]netip.Addr
		refuse error
	)
	kept, openErr := openKeptApart(filepath.Join(t.TempDir(), "host", "kept-apart.json"),
		func(_ context.Context, addrs []netip.Addr) error {
			sets = append(sets, slices.Clone(addrs))
			return refuse
		},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if found, ok := hosts[host]; ok {
				return found, nil
			}
			return nil, errors.New("no such host")
		})
	if openErr != nil {
		t.Fatal(openErr)
	}
	teamA, teamB := teamkey.Key("team-a"), teamkey.Key("team-b")
	addrs := func(of ...string) []netip.Addr {
		var want []netip.Addr
		for _, a := range of {
			want = append(want, netip.MustParseAddr(a))
		}
		return want
	}
	// dial checks one dial: the address it is to use, and the set given
	// for it, nil where none is.
	dial := func(what string, team teamkey.Key, address, to string, set ...string) {
		t.Helper()
		before := len(sets)
		got, err := kept.dialing(t.Context(), workercheck.DialTarget{Team: team, Address: address, Epoch: 4})
		if err != nil || got.Address != to || got.Team != team || got.Epoch != 4 {
			t.Fatalf("%s: dials %+v, %v, want %s", what, got, err, to)
		}
		switch {
		case len(set) == 0 && len(sets) != before:
			t.Fatalf("%s: gave the set %v again", what, sets[len(sets)-1])
		case len(set) != 0 && (len(sets) != before+1 || !slices.Equal(sets[before], addrs(set...))):
			t.Fatalf("%s: gave %v, want %v", what, sets[before:], set)
		}
	}

	if err := kept.cover(t.Context(), addrs("192.0.2.1")); err != nil || len(sets) != 1 || !slices.Equal(sets[0], addrs("192.0.2.1")) {
		t.Fatalf("the fleet service's addresses: %v, %v", err, sets)
	}
	dial("the first team", teamA, "a.example:443", "192.0.2.10:443", "192.0.2.1", "192.0.2.10")
	dial("the second team", teamB, "b.example:8443", "192.0.2.21:8443", "192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21")
	dial("the same controller again", teamA, "a.example:443", "192.0.2.10:443")

	given := len(sets)
	for _, address := range []string{"gone.example:443", "a.example"} {
		if got, err := kept.dialing(t.Context(), workercheck.DialTarget{Team: teamA, Address: address}); err == nil || len(sets) != given {
			t.Errorf("%q was dialed as %+v after %d sets", address, got, len(sets)-given)
		}
	}
	refuse = errors.New("the firewall took nothing")
	if _, err := kept.dialing(t.Context(), workercheck.DialTarget{Team: teamA, Address: "moved.example:443"}); !errors.Is(err, refuse) {
		t.Errorf("a dial whose addresses were not kept = %v", err)
	}
	// After a failure the set is given again, with the address that was
	// not taken still in it.
	if _, err := kept.dialing(t.Context(), workercheck.DialTarget{Team: teamB, Address: "b.example:8443"}); !errors.Is(err, refuse) {
		t.Errorf("a set owed after a failure was not given again: %v", err)
	}
	refuse = nil
	all := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21", "192.0.2.30"}
	dial("the set owed", teamB, "b.example:8443", "192.0.2.21:8443", all...)
	dial("the moved controller", teamA, "moved.example:443", "192.0.2.30:443")
	dial("the team's earlier controller", teamA, "a.example:443", "192.0.2.10:443")
}

// A start keeps the VMs off the fleet service and every controller it
// holds an order for in one call. A controller that cannot be resolved
// sets nothing, and a set that is not taken fails the start, which is
// then made again in full.
func TestAStartKeepsEveryControllerFromTheVMsAtOnce(t *testing.T) {
	t.Parallel()
	var (
		sets   [][]netip.Addr
		refuse error
	)
	path := filepath.Join(t.TempDir(), "host", "kept-apart.json")
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "a.example":
			return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
		case "b.example":
			return []netip.Addr{netip.MustParseAddr("192.0.2.20")}, nil
		}
		return nil, errors.New("no such host")
	}
	open := func() *keptApart {
		t.Helper()
		opened, err := openKeptApart(path, func(_ context.Context, addrs []netip.Addr) error {
			sets = append(sets, slices.Clone(addrs))
			return refuse
		}, resolve)
		if err != nil {
			t.Fatal(err)
		}
		return opened
	}
	kept := open()
	service := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	// What the fleet verified names a machine of the cell and a
	// controller being retired, which no order this machine holds does.
	verified := []netip.Addr{netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.9")}
	whole := func() ([]netip.Addr, error) { return verified, nil }
	held := []workercheck.DialTarget{
		{Team: "team-a", Address: "a.example:443"}, {Team: "team-b", Address: "b.example:443", Withdrawn: true},
	}
	unknown := append(slices.Clone(held), workercheck.DialTarget{Team: "team-c", Address: "gone.example:443"})
	if err := kept.starting(t.Context(), whole, service, unknown); err == nil || len(sets) != 0 {
		t.Fatalf("a start with a controller it cannot resolve = %v, after %d sets", err, len(sets))
	}
	refuse = errors.New("the firewall took nothing")
	if err := kept.starting(t.Context(), whole, service, held); !errors.Is(err, refuse) {
		t.Fatalf("a start whose set was not taken = %v", err)
	}
	refuse = nil
	want := []netip.Addr{
		netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.20"),
		netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.9"),
	}
	if err := kept.starting(t.Context(), whole, service, held); err != nil || len(sets) != 2 || !slices.Equal(sets[1], want) {
		t.Fatalf("the start made again = %v, with %v", err, sets)
	}
	// Nothing is left for the first dial to set.
	if got, err := kept.dialing(t.Context(), held[0]); err != nil || got.Address != "192.0.2.10:443" || len(sets) != 2 {
		t.Errorf("the first dial after the start = %+v, %v, after %d sets", got, err, len(sets))
	}

	// The next start holds an order for team A alone: team B's address,
	// which no order names now, is kept, and set is given it again by
	// this process whatever the last one set.
	// The verified set names one address fewer too: nothing here
	// retires it.
	kept = open()
	fewer := func() ([]netip.Addr, error) { return verified[:1], nil }
	if err := kept.starting(t.Context(), fewer, service, held[:1]); err != nil || len(sets) != 3 || !slices.Equal(sets[2], want) {
		t.Fatalf("a start after a restart = %v, with %v", err, sets)
	}
	// A start with no verified set, or an empty or invalid one, sets
	// nothing.
	for name, none := range map[string]struct {
		addrs []netip.Addr
		err   error
	}{
		"unread":  {nil, errors.New("the set cannot be read")},
		"empty":   {nil, nil},
		"invalid": {[]netip.Addr{verified[0], {}}, nil},
	} {
		kept = open()
		read := func() ([]netip.Addr, error) { return none.addrs, none.err }
		if err := kept.starting(t.Context(), read, service, held); err == nil || len(sets) != 3 {
			t.Fatalf("a start with an %s verified set = %v, after %d sets", name, err, len(sets))
		}
	}
	// A name that resolves no longer gives nothing up either.
	kept = open()
	if err := kept.starting(t.Context(), whole, service, unknown); err == nil || len(sets) != 3 {
		t.Fatalf("a start after a restart with a controller it cannot resolve = %v, after %d sets", err, len(sets))
	}
	kept = open()
	if err := kept.starting(t.Context(), fewer, nil, nil); err != nil || len(sets) != 4 || !slices.Equal(sets[3], want) {
		t.Fatalf("a start that holds no order = %v, with %v", err, sets)
	}

	// What was written down and cannot be read fails the start, and so
	// does a set that cannot be written down, before anything is set.
	if err := os.WriteFile(path, []byte(`["192.0.2.1", "not an address"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if opened, err := openKeptApart(path, nil, resolve); err == nil {
		t.Fatalf("addresses that cannot be read were opened as %+v", opened.known)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unwritten, err := openKeptApart(path, func(context.Context, []netip.Addr) error {
		t.Error("a set that was not written down was given")
		return nil
	}, resolve)
	if err == nil {
		err = unwritten.starting(t.Context(), whole, service, held)
	}
	if err == nil {
		t.Error("a start that could not write its addresses down went on")
	}
}

// A start lets the VMs run only after each step before it: a step that
// fails stops the start there, with the group still frozen.
func TestAStartThatFailsLeavesTheVMsFrozen(t *testing.T) {
	t.Parallel()
	names := []string{"hold", "cover", "prepare", "lift"}
	for failing := range len(names) + 1 {
		var ran []string
		step := func(i int) func(context.Context) error {
			return func(context.Context) error {
				ran = append(ran, names[i])
				if i == failing {
					return errors.New(names[i] + " failed")
				}
				return nil
			}
		}
		err := workerThaw(t.Context(), step(0), step(1), step(2), step(3))
		if failing == len(names) {
			if err != nil || !slices.Equal(ran, names) {
				t.Errorf("a start with no failure ran %v: %v", ran, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), names[failing]+" failed") || !slices.Equal(ran, names[:failing+1]) {
			t.Errorf("a start whose %s fails ran %v: %v", names[failing], ran, err)
		}
	}
}

// noInventory is an exchange no test here expects a call on.
type noInventory struct{}

func (noInventory) Request(context.Context, inventoryv1.RequestBody) (inventoryv1.Reply, error) {
	return inventoryv1.Reply{}, errors.New("no inventory request is expected in this test")
}

func (noInventory) Part(context.Context, inventoryv1.PartBody) (inventoryv1.Settlement, error) {
	return inventoryv1.Settlement{}, errors.New("no inventory part is expected in this test")
}

// syntheticAddresses is a whole set for a trial: the fleet service, two
// teams' controllers, a machine of the cell and a controller being
// retired. No order a test here holds names the last two.
var syntheticAddresses = []netip.Addr{
	netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.20"),
	netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.9"),
}

// syntheticParts is every part of a machine that makes session VMs, with
// round figures and no fleet behind them: two teams with a part each of a
// machine of two cores.
func syntheticParts() workerParts {
	settings := teamslice.Settings{
		SlotFloorMilliCores: 500, FloorOversell: 1000, SlotMemBytes: 4 << 30,
		PausedMemAllowance: 750, SandboxProtectedBytes: 1 << 30, DiskPlaceStop: 900,
	}
	basis := fleetsession.Basis{
		Revision: "r1", Machine: teamslice.Machine{PhysicalCores: 2, MemoryBytes: 64 << 30, DiskBytes: 1 << 40}, Settings: settings,
	}
	return workerParts{
		Slices: &settings,
		Basis:  func() (fleetsession.Basis, error) { return basis, nil },
		Share: func(team teamkey.Key) (fleetsession.Share, bool, error) {
			if team != "team-a" && team != "team-b" {
				return fleetsession.Share{}, false, nil
			}
			return fleetsession.Share{PartMilli: 1000, Revision: basis.Revision}, true, nil
		},
		Project: func(team teamslice.Team, use wakepool.TeamUse) (admission, weight teamslice.Team, err error) {
			if team.Awake != use.Awake {
				return admission, weight, errors.New("the machine and the floors count other sessions awake")
			}
			admission, weight = team, team
			admission.Awake += use.InFlight
			weight.Paused, weight.Stopped = 0, 0
			return admission, weight, nil
		},
		Addresses: func() ([]netip.Addr, error) { return syntheticAddresses, nil },
		Inventory: noInventory{},
		StateName: "var/lib/state", StateTarget: "/var/lib/state",
	}
}

// A machine with every part lacks none, and still makes no session VM
// outside its unit and watchdog: the parts open nothing by themselves. Its
// whole set of addresses is what a start covers, those no order names
// among them.
func TestAWorkerWithEveryPartStillNeedsItsUnit(t *testing.T) {
	t.Parallel()
	parts := syntheticParts()
	if err := parts.check(); err != nil {
		t.Fatalf("a machine with every part lacks one: %v", err)
	}
	lacking := parts
	lacking.Addresses = nil
	if err := lacking.check(); err == nil || !strings.Contains(err.Error(), "the addresses its VMs must not reach") {
		t.Errorf("a machine with no set of addresses = %v", err)
	}

	dir := fleetWorker(t)
	served := false
	opts := fleetlink.Options{VMs: func(context.Context) (int, error) {
		served = true
		return 0, nil
	}}
	err := hostWorkerServe(t.Context(), dir, opts, nil, parts)
	if err == nil || !strings.Contains(err.Error(), "watchdog") || served {
		t.Fatalf("a machine outside its unit = %v, with its fleet link served: %v", err, served)
	}

	var sets [][]netip.Addr
	kept, err := openKeptApart(filepath.Join(t.TempDir(), "host", "kept-apart.json"),
		func(_ context.Context, addrs []netip.Addr) error {
			sets = append(sets, slices.Clone(addrs))
			return nil
		},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "a.example" {
				return nil, errors.New("no such host")
			}
			return syntheticAddresses[1:2], nil
		})
	if err != nil {
		t.Fatal(err)
	}
	held := []workercheck.DialTarget{{Team: "team-a", Address: "a.example:443"}}
	if err = kept.starting(t.Context(), parts.Addresses, syntheticAddresses[:1], held); err != nil || len(sets) != 1 || !slices.Equal(sets[0], syntheticAddresses) {
		t.Fatalf("the start's set = %v, with %v, want %v", err, sets, syntheticAddresses)
	}
}
