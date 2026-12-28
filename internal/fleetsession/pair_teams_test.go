package fleetsession

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

type pairTeamKey struct{}

// teamDisks answers each binding with two folders of its own team.
type teamDisks struct{ dir string }

func (d teamDisks) Bound(_ context.Context, b hostvm.Binding) (hostvm.Bound, error) {
	own := filepath.Join(d.dir, "teams", b.Team.String(), "disks")
	return hostvm.Bound{Checkout: filepath.Join(own, "checkout"), State: filepath.Join(own, "state"), StateTarget: "/var/lib/state"}, nil
}

// Two teams' sessions of the same name are each made, started, paused,
// resumed, stopped and removed through the machine's one service, each
// with its own VM and its own sockets: nothing one team's calls do
// changes the other team's VM or closes its sockets.
func TestTwoTeamsSessionsOfOneNameLiveApart(t *testing.T) {
	h := newLot(t, true)
	dir, err := os.MkdirTemp("", "pt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, team := range []string{teamA, teamB} {
		for _, d := range []string{"checkout", "state"} {
			if err = os.MkdirAll(filepath.Join(dir, "teams", team, "disks", d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	room := scheduler.MachineStatus{
		MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 12 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20, StartDiskBytes: 1 << 30,
		Filesystems: []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 1 << 30}},
	}
	machine := &yard{vms: map[string]*vm.VM{}}
	teams := hostvm.NewTeams(machine, &lists{}, &group{}, func() scheduler.MachineStatus { return room }, dir,
		func(ctx context.Context) (teamkey.Key, error) {
			team, ok := ctx.Value(pairTeamKey{}).(teamkey.Key)
			if !ok {
				return "", errors.New("the call is of no team")
			}
			return team, nil
		}, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	teams.BindDisks(teamDisks{dir})
	teams.BindStreams(h.service.Listeners(filepath.Join(dir, "teams")))

	const run = "run-pair000001"
	spec := &hostpb.HostSpec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "agent"}, Tty: true, User: "1000:1000",
		Env: []string{"CLOUDFIELD_RUN_ID=" + run}, MemoryLimitBytes: 2 << 30, StateDisk: true,
		Checkouts: []*hostpb.CheckoutStage{{
			PackDigest: "sha256:" + strings.Repeat("ab", 32), Commit: strings.Repeat("cd", 20), Branch: "trial/work",
			Target: "/workspace", Uid: 1000, Gid: 1000, BaseBranch: "main",
		}},
		Home:    []*hostpb.HomeShare{{Target: "/home/agent"}},
		Sockets: []*hostpb.GuestSocket{{Port: 1025, Path: "/run/cloudfield/coord3.sock"}},
	}
	seqs := map[string]int64{}
	call := func(team, op string, edit func(*hostpb.CallRequest)) *hostpb.CallReply {
		t.Helper()
		seqs[team]++
		req := &hostpb.CallRequest{OpId: op + "-" + team, RunId: run, Generation: 1, Seq: seqs[team], Op: op}
		ctx := context.WithValue(t.Context(), pairTeamKey{}, teamkey.Key(team))
		if op == "create" {
			ctx = hostvm.Stated(ctx, "create-1")
		}
		if edit != nil {
			edit(req)
		}
		reply, callErr := teams.Call(ctx, req)
		if callErr != nil {
			t.Fatalf("team %s's %s: %v", team, op, callErr)
		}
		if reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("team %s's %s = %v", team, op, reply)
		}
		return reply
	}
	socket := func(team string) string {
		return filepath.Join(dir, "teams", team, "streams", run, "1", "1025", "coord3.sock")
	}
	listens := func(team string) bool {
		conn, dialErr := net.Dial("unix", socket(team))
		if dialErr != nil {
			return false
		}
		_ = conn.Close()
		return true
	}
	of := func(team string) vm.VM {
		machine.mu.Lock()
		defer machine.mu.Unlock()
		if v := machine.vms[team+"-"+run]; v != nil {
			return *v
		}
		return vm.VM{}
	}

	if err = teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}
	for _, team := range []string{teamA, teamB} {
		admitted := call(team, "admit", nil)
		call(team, "create", func(req *hostpb.CallRequest) { req.Spec, req.Reservation = spec, admitted.GetReservation() })
		call(team, "boot", nil)
		if !listens(team) || !of(team).UnitActive {
			t.Fatalf("team %s's session is not up with its socket listening: %+v", team, of(team))
		}
	}

	before := of(teamB)
	untouched := func(after string) {
		t.Helper()
		if got := of(teamB); !reflect.DeepEqual(got, before) || !listens(teamB) {
			t.Fatalf("after team A's %s team B's VM is %+v, was %+v, and its socket listens: %v", after, got, before, listens(teamB))
		}
	}
	call(teamA, "pause", nil)
	if !of(teamA).Paused {
		t.Error("team A's VM is not paused")
	}
	untouched("pause")
	call(teamA, "resume", nil)
	if of(teamA).Paused {
		t.Error("team A's VM is still paused")
	}
	untouched("resume")
	call(teamA, "stop", nil)
	untouched("stop")
	if !listens(teamA) {
		t.Error("a stopped VM's socket no longer listens for its next boot")
	}
	call(teamA, "destroy", nil)
	untouched("destroy")
	if _, err = os.Stat(filepath.Dir(filepath.Dir(socket(teamA)))); !os.IsNotExist(err) {
		t.Errorf("the sockets of team A's destroyed VM are still there: %v", err)
	}
	if listens(teamA) {
		t.Error("a socket still listens for team A's destroyed VM")
	}
	call(teamB, "destroy", nil)
	if listens(teamB) {
		t.Error("a socket still listens for team B's destroyed VM")
	}
}
