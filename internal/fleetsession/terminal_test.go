package fleetsession

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/draftinstall"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

type terminalYard struct {
	*yard
	disk  string
	drops int
}

func (*terminalYard) Bound(context.Context, hostvm.Binding) (hostvm.Bound, error) {
	return hostvm.Bound{}, errors.New("no checkout")
}

func (*terminalYard) Mark(context.Context, teamkey.Key, string, int64, string) error { return nil }

func (y *terminalYard) Drop(context.Context, teamkey.Key, string, int64, string) error {
	y.drops++
	return nil
}

func (y *terminalYard) Start(ctx context.Context, key string) error {
	if err := y.yard.Start(ctx, key); err != nil {
		return err
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	y.vms[key].WakeCount++
	return nil
}

func (y *terminalYard) Stop(_ context.Context, key string, _ time.Duration) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.vms[key].Exited, y.vms[key].UnitActive = true, false
	return nil
}

func (y *terminalYard) Release(_ context.Context, key string, decide func(vm.Held) (string, error), marked, gone func() error) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	disk, err := os.Open(y.disk)
	if err != nil {
		return err
	}
	defer func() { _ = disk.Close() }()
	v := y.vms[key]
	if _, err = decide(vm.Held{Instance: key, Booted: v.Booted, Stopped: v.Exited, Wake: v.WakeCount, State: disk}); err != nil {
		return err
	}
	if err = marked(); err != nil {
		return err
	}
	delete(y.vms, key)
	return gone()
}

func (*terminalYard) FinishRelease(context.Context, string, string, func() error, func() error) error {
	return errors.New("no unfinished removal")
}

func TestTerminalDestroyRequiresTheSameStoppedExport(t *testing.T) {
	h := newLot(t, true)
	const name = "terminal-0123456789abcdef0123456789abcdef"
	const data = "captured state"
	makeCall := func(id, op string, seq int64) *hostpb.CallRequest {
		return &hostpb.CallRequest{OpId: id, RunId: name, Generation: 2, Op: op, Seq: seq}
	}
	req := makeCall("created", "create", 2)
	req.Spec = createCall("", 2).Spec
	req.Spec.Env, req.Spec.StateDisk, req.Spec.WorkingDir = nil, true, "/draft"
	command, err := draftinstall.Command("example", "1", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	req.Spec.Command, req.Spec.User = command, draftinstall.User
	statement := func(kind vmkind.Kind) string {
		return h.stated(teamA, firstOfA, func(s *placementv1.Statement) {
			s.Session, s.Kind, s.Generation = name, string(kind), 2
		})
	}
	ctx, l := h.on(teamA, firstOfA)
	if reply := h.create(ctx, statement(vmkind.Terminal), req); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("disabled worker = %v", reply)
	}
	y := &terminalYard{yard: h.yard, disk: filepath.Join(h.dir, "teams", teamA, "draft", "disk")}
	if err = os.MkdirAll(filepath.Dir(y.disk), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(y.disk, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	open := func() {
		teams := hostvm.NewTeams(y, &lists{}, &group{}, func() scheduler.MachineStatus { return h.room }, h.dir, h.s.Team, func(string) (func(), error) { return func() {}, nil })
		t.Cleanup(func() { _ = teams.Close() })
		teams.BindDisks(y)
		if bindErr := teams.BindWorkerSandboxes(req.Spec.Image, func(_ context.Context, b hostvm.Binding) (string, error) {
			if b.Run != name || b.Generation != 2 || b.Create != orderCreate || b.Team.String() != teamA {
				t.Fatalf("draft binding = %+v", b)
			}
			return filepath.Dir(y.disk), nil
		}); bindErr != nil {
			t.Fatal(bindErr)
		}
		h.teams, h.service = teams, h.s.Residents(teams)
		h.service.now = func() time.Time { return h.clock }
	}
	open()
	binding := hostvm.Binding{Team: l.Team, Run: name, Generation: 2, Create: orderCreate}
	h.service.BindStages(t.TempDir(), func(context.Context, hostvm.Binding) error { return nil })
	var stages int
	stage := func(step string) error {
		return h.service.Staged(StageRequest(ctx, strings.Repeat("a", 64)), l, binding, step, func() error { stages++; return nil })
	}
	if !errors.Is(stage(StageStep), ErrStageRefused) || stage(DraftStep) != nil || stage(DraftStep) != nil || stages != 2 {
		t.Fatal("expected only the draft and its verified retry")
	}
	for _, wrong := range []vmkind.Kind{vmkind.SignIn, vmkind.Session, vmkind.Assistant} {
		if reply := h.create(ctx, statement(wrong), req); reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("terminal as %s = %v", wrong, reply)
		}
	}
	if reply := h.create(ctx, statement(vmkind.Terminal), req); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", reply)
	}
	record, err := h.s.worker.VM(l, name)
	if err != nil || record.Kind != string(vmkind.Terminal) {
		t.Fatalf("terminal record = %+v, %v", record, err)
	}
	if reply := h.boot(ctx, makeCall("booted", "boot", 3)); reply.GetStatus() != hostcall.StatusDone || reply.GetState().GetWake() != 1 {
		t.Fatalf("boot = %v", reply)
	}
	if _, err = h.service.own(ctx, name, 2); err == nil {
		t.Fatal("a terminal allowed a guest stream")
	}
	if reply, callErr := h.teams.Call(ctx, makeCall("direct", "destroy", 4)); callErr != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("direct destroy = %v, %v", reply, callErr)
	}
	check := func(req *hostpb.CallRequest, want string) *hostpb.CallReply {
		t.Helper()
		reply, callErr := h.service.Call(ctx, req)
		if callErr != nil || reply.GetStatus() != want {
			t.Fatalf("%s (seq %d) = %v, %v, want %s", req.Op, req.Seq, reply, callErr, want)
		}
		return reply
	}
	destroy := func(seq int64, wake uint64, data string) *hostpb.CallRequest {
		t.Helper()
		call, destroyErr := TerminalDestroy(testWorker, teamA, l.Controller, name, 2, record.Admission, wake, sha256.Sum256([]byte(data)), seq)
		if destroyErr != nil {
			t.Fatal(destroyErr)
		}
		return call
	}
	check(makeCall("again", "boot", 4), hostcall.StatusRefused)
	check(destroy(4, 1, data), hostcall.StatusRefused)
	check(makeCall("stopped", "stop", 4), hostcall.StatusDone)
	check(destroy(4, 1, data), hostcall.StatusRefused)
	check(destroy(5, 2, data), hostcall.StatusRefused)
	check(destroy(5, 1, "another draft"), hostcall.StatusRefused)
	exact := destroy(5, 1, data)
	check(exact, hostcall.StatusDone)
	if err = h.teams.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	changed := proto.CloneOf(exact)
	changed.Seq++
	check(changed, hostcall.StatusRefused)
	check(destroy(5, 1, "another draft"), hostcall.StatusRefused)
	if !check(exact, hostcall.StatusDone).GetRepeat() || y.drops != 1 || !h.s.worker.Retired(l, name, 2) {
		t.Fatal("the worker did not replay exactly one removal")
	}
	if err = h.s.worker.Settle(l, name, 2); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(stage(DraftStep), ErrStageRefused) || stages != 2 {
		t.Fatal("staged a retired terminal generation")
	}
	if !check(exact, hostcall.StatusDone).GetRepeat() || y.drops != 1 {
		t.Fatal("settlement lost the removal receipt")
	}
}
