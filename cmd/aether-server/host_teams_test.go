package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostbare/testprimary"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// A join keeps teams apart only when asked to, and a later join that does
// not ask keeps what an earlier one chose.
func TestHostJoinTeamSessions(t *testing.T) {
	t.Parallel()
	first, dir := testprimary.Start(t, "127.0.0.1:0"), t.TempDir()
	var out bytes.Buffer
	if err := hostJoin(t.Context(), &out, strings.NewReader(first.Code), dir, first.Addr(), true, true, false, nil); err != nil {
		t.Fatal(err)
	}
	if link, err := hostlink.ReadLink(dir); err != nil || link.TeamSessions || strings.Contains(out.String(), "team-sessions") || strings.Contains(out.String(), "apart") {
		t.Fatalf("a join that did not ask: link %+v, %v, printed %q", link, err, out.String())
	}
	yes, no := true, false
	again := func(ask *bool, on bool) string {
		t.Helper()
		same := first.Rekeyed(t)
		same.Key = first.Key
		var out bytes.Buffer
		if err := hostJoin(t.Context(), &out, strings.NewReader(same.Code), dir, same.Addr(), true, true, false, ask); err != nil {
			t.Fatal(err)
		}
		link, err := hostlink.ReadLink(dir)
		if err != nil || link.TeamSessions != on || !link.Pinned() {
			t.Fatalf("link = %+v, %v", link, err)
		}
		return out.String()
	}
	want := "this machine keeps the session VMs of team tlocal apart from any other team's: their files are in " +
		filepath.Join(dir, "teams", "tlocal") + " and their units in the slice aether-t-tlocal.slice\n"
	for _, ask := range []*bool{&yes, nil} {
		if got := again(ask, true); !strings.Contains(got, want) {
			t.Errorf("a join after one that asked printed %q", got)
		}
	}

	// It is turned off by a join that says so, and only once the machine
	// holds none of the team's VMs; turned on, only once it holds no other.
	held := filepath.Join(dir, "teams", "tlocal", "vm", "run-a")
	if err := os.MkdirAll(held, 0o700); err != nil {
		t.Fatal(err)
	}
	same := first.Rekeyed(t)
	same.Key = first.Key
	err := hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(same.Code), dir, same.Addr(), true, true, false, &no)
	if err == nil || !strings.Contains(err.Error(), "still holds session VMs of its teams (tlocal-run-a)") || same.Joined() {
		t.Fatalf("turned off with a team's VM on the machine: %v, code spent %v", err, same.Joined())
	}
	if err = refuseTeamSessionsLeft(dir); err == nil || !strings.Contains(err.Error(), "tlocal-run-a") {
		t.Errorf("serving a team's VM with teams not kept apart: %v", err)
	}
	if err = os.RemoveAll(held); err != nil {
		t.Fatal(err)
	}
	if err = refuseTeamSessionsLeft(dir); err != nil {
		t.Errorf("no team's VM left: %v", err)
	}
	off := "--team-sessions=false: this machine no longer keeps teams apart; what it kept of their calls stays in " + filepath.Join(dir, "teams") + "\n"
	if got := again(&no, false); !strings.Contains(got, off) {
		t.Errorf("the join that turned it off printed %q", got)
	}
	if got := again(nil, false); strings.Contains(got, "team") && strings.Contains(got, "apart") {
		t.Errorf("a join after it was turned off printed %q", got)
	}
	if err = os.MkdirAll(filepath.Join(dir, "vm", "run-b"), 0o700); err != nil {
		t.Fatal(err)
	}
	same = first.Rekeyed(t)
	same.Key = first.Key
	err = hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(same.Code), dir, same.Addr(), true, true, false, &yes)
	if err == nil || !strings.Contains(err.Error(), "still holds session VMs of no team (run-b)") || same.Joined() {
		t.Fatalf("turned on with a VM of no team on the machine: %v, code spent %v", err, same.Joined())
	}
}

// A machine that asked and whose server pinned nothing keeps the choice
// and serves no session VMs, rather than serving them unkept.
func TestHostJoinTeamSessionsUnpinned(t *testing.T) {
	t.Parallel()
	p := testprimary.Start(t, "127.0.0.1:0")
	p.Key = nil
	dir := t.TempDir()
	var out bytes.Buffer
	on := true
	if err := hostJoin(t.Context(), &out, strings.NewReader(p.Code), dir, p.Addr(), true, true, false, &on); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--team-sessions: the server showed no team and placement key, so this machine runs no session VMs for it") {
		t.Errorf("the join printed %q", out.String())
	}
	link, err := hostlink.ReadLink(dir)
	if err != nil || !link.TeamSessions || link.Pinned() {
		t.Fatalf("link = %+v, %v", link, err)
	}
	if _, _, err = pinnedIdentity(dir, link); err == nil || !strings.Contains(err.Error(), "pinned no team and placement key") {
		t.Errorf("identity of an unpinned link = %v", err)
	}
	link.Team, link.PlacementKey = "team-1", []byte{1}
	if _, _, err = pinnedIdentity(dir, link); err == nil {
		t.Error("identity of a link whose team is no team key")
	}
}

type upGuard struct{}

func (upGuard) Up() error           { return nil }
func (upGuard) Answered() error     { return nil }
func (upGuard) Down()               {}
func (upGuard) Unconfirmed() string { return "" }
func (upGuard) Link() uint64        { return 7 }

type listedVMs struct {
	hostvm.Engine
	vms []vm.VM
}

func (l listedVMs) List(context.Context) ([]vm.VM, error) { return l.vms, nil }

// The server's calls on a link of a machine that keeps teams apart act
// for the team its join pinned: the journal is that team's, and the gate
// is asked under the team's name for the VM.
func TestTeamCallsActForThePinnedTeam(t *testing.T) {
	t.Parallel()
	p, dir := testprimary.Start(t, "127.0.0.1:0"), t.TempDir()
	on := true
	if err := hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(p.Code), dir, p.Addr(), true, true, false, &on); err != nil {
		t.Fatal(err)
	}
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		t.Fatal(err)
	}
	identity, team, err := pinnedIdentity(dir, link)
	if err != nil || team != teamkey.Local {
		t.Fatalf("identity = %v, team %q", err, team)
	}
	if got, err := identity(t.Context()); err == nil {
		t.Errorf("a call that came on no link acts for %q", got)
	}
	measure := func() scheduler.MachineStatus {
		return scheduler.MachineStatus{
			MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 8 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20, StartDiskBytes: 1 << 30,
			Filesystems: []scheduler.MachineFilesystem{{Name: "data", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
		}
	}
	calls := hostvm.NewTeams(listedVMs{}, nil, nil, measure, dir, identity, func(key string) (func(), error) { return fleetlink.Admit(dir, key) })
	t.Cleanup(func() { _ = calls.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Guard: upGuard{}, Calls: calls}) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	host := hostpb.NewHostClient(p.Conn(t, 10*time.Second))
	admit := &hostpb.CallRequest{OpId: "op-1", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1}
	if r, err := host.Call(t.Context(), admit); err != nil || r.GetStatus() != hostcall.StatusDone || r.GetReservation() == nil {
		t.Fatalf("admit = %v, %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "teams", "tlocal", "host", "journal.jsonl")); err != nil {
		t.Errorf("the team's journal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "host", "journal.jsonl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the machine's own journal: %v", err)
	}
	// A draining machine refuses the team's start as it does any other.
	if err := hostDrain(&bytes.Buffer{}, dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	admit.OpId, admit.RunId, admit.Seq = "op-2", "run-2", 2
	if r, err := host.Call(t.Context(), admit); err != nil || r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "draining") {
		t.Errorf("admit on a draining machine = %v, %v", r, err)
	}
	if _, err := host.List(t.Context(), &hostpb.ListRequest{}); err != nil {
		t.Errorf("list = %v", err)
	}
}

func TestTeamLayoutIsWhereTeamSlicesAre(t *testing.T) {
	t.Parallel()
	layout := teamLayout("/data")
	for _, team := range []teamkey.Key{teamkey.Local, "taaaaaaaaaaaa"} {
		name, err := teamslice.Name(team)
		if err != nil || layout.Slice(team) != name || name == "" {
			t.Errorf("slice of %s = %q, want %q, %v", team, layout.Slice(team), name, err)
		}
		path, err := teamslice.Path("/sys/fs/cgroup", team)
		if err != nil || layout.Cgroup("/sys/fs/cgroup", team) != path {
			t.Errorf("cgroup of %s = %q, want %q, %v", team, layout.Cgroup("/sys/fs/cgroup", team), path, err)
		}
		dir, err := teamslice.Dir("/data", team)
		if err != nil || filepath.Join(layout.Root, team.String()) != dir {
			t.Errorf("folder of %s = %q, want %q, %v", team, filepath.Join(layout.Root, team.String()), dir, err)
		}
	}
}

func TestAMachineThatKeepsTeamsApartServesNoSessionOfNoTeam(t *testing.T) {
	t.Parallel()
	own := []vm.VM{{Key: "tlocal-run-a"}, {Key: "tlocal-run-b"}}
	if err := refuseSessionsOfNoTeam(t.Context(), listedVMs{vms: own}, teamkey.Local); err != nil {
		t.Errorf("only the team's VMs: %v", err)
	}
	stray := append(own, vm.VM{Key: "run-c"}, vm.VM{Key: "taaaaaaaaaaaa-run-d"})
	err := refuseSessionsOfNoTeam(t.Context(), listedVMs{vms: stray}, teamkey.Local)
	if err == nil || !strings.Contains(err.Error(), "(run-c, taaaaaaaaaaaa-run-d)") {
		t.Errorf("VMs of no team: %v", err)
	}
}

func TestTeamLayoutTellsFilesystemsApart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if same, err := teamLayout(dir).SameFilesystem(dir, dir); err != nil || !same {
		t.Errorf("a folder and itself: %v, %v", same, err)
	}
	if same, err := teamLayout(dir).SameFilesystem(dir, "/proc"); err != nil || same {
		t.Errorf("a folder and /proc: %v, %v", same, err)
	}
	if _, err := teamLayout(dir).SameFilesystem(dir, filepath.Join(dir, "none")); err == nil {
		t.Error("a folder that is not there has a filesystem")
	}
}

// A drain and the status count a team's VMs with the machine's own, each
// once, and say so when they cannot read them.
func TestADrainCountsEveryTeamsVMs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	const a, b = "taaaaaaaaaaaa", "tbbbbbbbbbbbb"
	for _, vm := range []string{
		filepath.Join("vm", "run-a"),
		filepath.Join("teams", a, "vm", "run-a"), filepath.Join("teams", b, "vm", "run-a"),
		// Neither a team's VM nor a team.
		filepath.Join("teams", a, "vm", ".records"), filepath.Join("teams", a, "host"), filepath.Join("teams", "quarantine", "vm", "run-q"),
	} {
		if err := os.MkdirAll(filepath.Join(dir, vm), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Being made, with its folder already there: one VM, not two.
	made, err := fleetlink.Admit(dir, a+"-run-a")
	if err != nil {
		t.Fatal(err)
	}
	// Being made, with no folder yet.
	making, err := fleetlink.Admit(dir, b+"-run-b")
	if err != nil {
		t.Fatal(err)
	}
	count := func(want int, when string) {
		t.Helper()
		if n, countErr := residentVMs(dir); countErr != nil || n != want {
			t.Fatalf("%s: %d VMs, %v; want %d", when, n, countErr, want)
		}
	}
	count(4, "three folders and one start with none")
	var out bytes.Buffer
	if err = hostDrain(&out, dir, time.Now()); err != nil || !strings.Contains(out.String(), "4 session VMs are still on it") {
		t.Fatalf("drain = %v\n%s", err, out.String())
	}
	out.Reset()
	if err = hostStatus(&out, dir, time.Now()); !strings.Contains(out.String(), "4 session VMs left") {
		t.Fatalf("status = %v\n%s", err, out.String())
	}
	made()
	making()
	count(3, "both starts ended")
	if err = os.RemoveAll(filepath.Join(dir, "teams", a, "vm", "run-a")); err != nil {
		t.Fatal(err)
	}
	count(2, "one team's VM left")

	if os.Geteuid() == 0 {
		return
	}
	for _, unreadable := range []string{filepath.Join(dir, "teams", b, "vm"), filepath.Join(dir, "teams")} {
		if err = os.Chmod(unreadable, 0); err != nil {
			t.Fatal(err)
		}
		if n, countErr := residentVMs(dir); countErr == nil {
			t.Errorf("%d VMs counted with %s unreadable", n, unreadable)
		}
		if releaseErr := neverHeldVMs(dir); unreadable == filepath.Join(dir, "teams") && releaseErr == nil {
			t.Error("released with the teams' folder unreadable")
		}
		if err = os.Chmod(unreadable, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// A team's call journal holds the machine as its own does, after the VM
// has left as before.
func TestAMachineThatTookATeamsCallsIsNotReleased(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := neverHeldVMs(dir); err != nil {
		t.Fatalf("a machine that took no call: %v", err)
	}
	vm := filepath.Join(dir, "teams", "taaaaaaaaaaaa", "vm", "run-a")
	journal := filepath.Join(dir, "teams", "taaaaaaaaaaaa", "host", "journal.jsonl")
	for _, folder := range []string{vm, filepath.Dir(journal)} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := neverHeldVMs(dir); err != nil {
		t.Fatalf("a team's folder with no journal: %v", err)
	}
	if err := os.WriteFile(journal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(vm); err != nil {
		t.Fatal(err)
	}
	if n, err := residentVMs(dir); err != nil || n != 0 {
		t.Fatalf("%d VMs, %v", n, err)
	}
	if err := neverHeldVMs(dir); err == nil || !strings.Contains(err.Error(), "has taken VM calls ("+journal+")") {
		t.Fatalf("release after a team's VM left = %v", err)
	}
}
