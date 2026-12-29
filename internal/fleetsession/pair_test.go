package fleetsession

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// pairDisks answers every binding with the same two folders of the team.
type pairDisks struct{ bound hostvm.Bound }

func (d pairDisks) Bound(context.Context, hostvm.Binding) (hostvm.Bound, error) { return d.bound, nil }

// The sockets hostvm names for a create are the ones the machine's
// listeners take, listening before the VM is made and gone with it.
func TestTheMachinesListenersTakeTheSocketsAHostNamesForACreate(t *testing.T) {
	h := newLot(t, true)
	dir, err := os.MkdirTemp("", "pr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	team := teamkey.Key(teamA)
	own := filepath.Join(dir, "teams", team.String())
	checkout, state := filepath.Join(own, "disks", "checkout"), filepath.Join(own, "disks", "state")
	for _, d := range []string{checkout, state} {
		if err = os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	room := scheduler.MachineStatus{
		MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 12 << 30, MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20, StartDiskBytes: 1 << 30,
		Filesystems: []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 1 << 30}},
	}
	teams := hostvm.NewTeams(&yard{vms: map[string]*vm.VM{}}, &lists{}, &group{}, func() scheduler.MachineStatus { return room }, dir,
		func(context.Context) (teamkey.Key, error) { return team, nil }, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	teams.BindDisks(pairDisks{hostvm.Bound{Checkout: checkout, State: state, StateTarget: "/var/lib/state"}})
	teams.BindStreams(h.service.Listeners(filepath.Join(dir, "teams")))
	const run = "run-pair000001"
	spec := &hostpb.HostSpec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "agent"}, Tty: true, User: "1000:1000",
		Env: []string{"CLOUDFIELD_RUN_ID=" + run}, MemoryLimitBytes: 2 << 30, StateDisk: true,
		Checkouts: []*hostpb.CheckoutStage{{
			PackDigest: "sha256:" + strings.Repeat("ab", 32), Commit: strings.Repeat("cd", 20), Branch: "trial/work",
			Target: "/workspace", Uid: 1000, Gid: 1000, BaseBranch: "main",
		}},
		Home: []*hostpb.HomeShare{{Target: "/home/agent"}, {Target: "/home/agent/.login.json", Pinned: true}},
		Sockets: []*hostpb.GuestSocket{
			{Port: 1025, Path: "/run/cloudfield/coord3.sock"},
			{Port: 47630, Path: "/run/cloudfield-omp/broker.sock", Loopback: true},
		},
	}
	seq := int64(0)
	call := func(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
		t.Helper()
		seq++
		req.OpId, req.RunId, req.Generation, req.Seq = fmt.Sprintf("op-%d", seq), run, 1, seq
		reply, callErr := teams.Call(ctx, req)
		if callErr != nil {
			t.Fatal(callErr)
		}
		return reply
	}
	if err = teams.Takes(run, 1, spec); err != nil {
		t.Fatalf("Takes = %v", err)
	}
	admitted := call(t.Context(), &hostpb.CallRequest{Op: "admit"})
	if admitted.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit = %v", admitted)
	}
	stated := hostvm.Stated(t.Context(), "create-1")
	if r := call(stated, &hostpb.CallRequest{Op: "create", Spec: spec, Reservation: admitted.GetReservation()}); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	root := filepath.Join(own, "streams", run, "1")
	for _, socket := range []string{"1025/coord3.sock", "47630/broker.sock", "1023/home.sock"} {
		path := filepath.Join(root, socket)
		conn, dialErr := net.Dial("unix", path)
		if dialErr != nil {
			t.Fatalf("no socket listens at %s: %v", path, dialErr)
		}
		_ = conn.Close()
		entries, _ := os.ReadDir(filepath.Dir(path))
		if info, _ := os.Stat(filepath.Dir(path)); len(entries) != 1 || info.Mode().Perm() != 0o700 {
			t.Errorf("the folder of %s holds %d entries with mode %v", socket, len(entries), info.Mode().Perm())
		}
	}
	if r := call(t.Context(), &hostpb.CallRequest{Op: "destroy"}); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("destroy = %v", r)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the sockets of a destroyed VM are still at %s: %v", root, err)
	}
}
