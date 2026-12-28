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

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerstart"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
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

func TestWorkerResourcesRequireAllThreeSwitches(t *testing.T) {
	dir := t.TempDir()
	for _, preview := range []string{"", "1"} {
		for _, sessions := range []string{"", "1"} {
			for _, resources := range []string{"", "0", "true", "1"} {
				t.Setenv(workerPreviewEnv, preview)
				t.Setenv(workerSessionsEnv, sessions)
				t.Setenv(workerResourcesEnv, resources)
				observer, err := workerObserver("worker-1", dir, &fleetsession.Sessions{}, &fleetsession.Residents{}, &vm.Host{}, nil)
				want := preview == "1" && sessions == "1" && resources == "1"
				if err != nil || (observer != nil) != want {
					t.Fatalf("preview %q sessions %q resources %q: observer %T, error %v, want subscription %v", preview, sessions, resources, observer, err, want)
				}
			}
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

// noInventory is an exchange no test here expects a call on.
type noInventory struct{}

func (noInventory) HeldSnapshot(context.Context, fleetlink.HeldWorker, func(context.Context) ([]fleetlink.HeldRecord, error)) error {
	return errors.New("no held snapshot is expected in this test")
}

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
	kept, err := workerstart.OpenApart(filepath.Join(t.TempDir(), "host", "kept-apart.json"),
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
	held := []workerstart.Controller{{Team: "team-a", Address: "a.example:443"}}
	if err = kept.Starting(t.Context(), parts.Addresses, syntheticAddresses[:1], held); err != nil || len(sets) != 1 || !slices.Equal(sets[0], syntheticAddresses) {
		t.Fatalf("the start's set = %v, with %v, want %v", err, sets, syntheticAddresses)
	}
}

func TestWorkerStopsServingAfterOneFailedWatchdogFeed(t *testing.T) {
	t.Parallel()
	failed := errors.New("watchdog unavailable")
	ticked := make(chan struct{})
	keep := func(ctx context.Context, moved func()) {
		moved()
		moved()
		close(ticked)
		<-ctx.Done()
	}
	feeds := 0
	feed := func() error {
		feeds++
		if feeds == 1 {
			return failed
		}
		return nil
	}
	err := serveWithWorkerFence(t.Context(), keep, feed, func(ctx context.Context) error {
		<-ticked
		if ctx.Err() == nil {
			t.Error("worker still serving after the watchdog failed")
		}
		return nil
	})
	if !errors.Is(err, failed) || feeds != 1 {
		t.Fatalf("serve returned %v after %d feeds, want the first failure and no more feeds", err, feeds)
	}
}

func TestWorkerAttemptsHeldRecoveryOnceBeforeLinksOpen(t *testing.T) {
	var calls []string
	notify := beforeWorkerLinks(func(pending bool) {
		if pending {
			calls = append(calls, "closed")
		} else {
			calls = append(calls, "open")
		}
	}, func() error {
		calls = append(calls, "finish")
		return errors.New("one team remains held")
	})
	notify(true)
	notify(false)
	notify(true)
	notify(false)
	notify(true)
	want := []string{"closed", "finish", "open", "closed", "open", "closed"}
	if !slices.Equal(calls, want) {
		t.Errorf("worker startup and deny list changes: got %v, want %v", calls, want)
	}
}

// An agent that finished by itself keeps its session's floor until the main
// server ends it, and nothing else is refused until then.
func TestASessionWhoseAgentFinishedKeepsItsRoom(t *testing.T) {
	admission, weight, err := countSessionsOnce(teamslice.Team{Awake: 2, Stopped: 1}, wakepool.TeamUse{Awake: 3, InFlight: 1})
	if err != nil || admission.Awake != 4 || weight.Awake != 2 || weight.Stopped != 0 {
		t.Errorf("counted %+v for a placement and %+v for the weight, %v", admission, weight, err)
	}
	if _, _, err = countSessionsOnce(teamslice.Team{Awake: 2}, wakepool.TeamUse{Awake: 1}); err == nil {
		t.Error("a session awake that holds no floor was counted")
	}
}
