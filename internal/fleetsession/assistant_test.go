package fleetsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

func TestAssistantAttemptHasOwnKindExpiresAndCannotBeReused(t *testing.T) {
	const name = "assistant-0123456789abcdef0123456789abcdef"
	h := newLot(t, true)
	dir, err := os.MkdirTemp("", "as")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	teams := hostvm.NewTeams(h.yard, &lists{}, &group{}, func() scheduler.MachineStatus { return h.room }, dir, h.s.Team, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = teams.Close() })
	h.teams, h.service = teams, h.s.Residents(teams)
	h.service.now = func() time.Time { return h.clock }
	listeners := h.service.Listeners(filepath.Join(dir, "teams"))
	teams.BindStreams(listeners)
	teams.BindDisks(pairDisks{})
	req := createCall("create", 2)
	req.RunId = name
	req.Spec.WorkingDir, req.Spec.Env = "/assistant", []string{"HOME=/home/cloudfield"}
	req.Spec.Command = []string{"/opt/cloudfield/cloudfield-server", "egress-forward", "--listen", "127.0.0.1:3128", "--socket", "/run/cloudfield-assistant/egress.sock"}
	for i, target := range []string{"/home/cloudfield", "/assistant", "/opt/cloudfield-assistant", "/etc/claude-code", "/etc/codex"} {
		req.Spec.Home = append(req.Spec.Home, &hostpb.HomeShare{Target: target, ReadOnly: i != 0})
	}
	for i, file := range []string{"assistant.sock", "egress.sock", "one-off.sock"} {
		req.Spec.Sockets = append(req.Spec.Sockets, &hostpb.GuestSocket{Port: uint32(1025 + i), Path: "/run/cloudfield-assistant/" + file})
	}
	if err = teams.BindWorkerSandboxes(req.Spec.Image, func(context.Context, hostvm.Binding) (string, error) { return "", errors.New("no draft") }); err != nil {
		t.Fatal(err)
	}
	ctx, l := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.Session, s.Kind = name, string(vmkind.Assistant) })
	if reply := h.create(ctx, statement, req); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", reply)
	}
	record, err := h.s.worker.VM(l, name)
	if err != nil || record.Kind != string(vmkind.Assistant) || hostvm.StreamRun(hostvm.StreamDir(name)) != name {
		t.Fatalf("Assistant record = %+v, %v", record, err)
	}
	if err = listeners.Reattach(ctx); err != nil {
		t.Fatal(err)
	}
	boot := bootCall("boot", 3)
	boot.RunId = name
	if reply := h.boot(ctx, boot); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("boot = %v", reply)
	}
	for _, op := range []string{"boot", "stop", "pause", "resume"} {
		reply, callErr := h.service.Call(ctx, &hostpb.CallRequest{RunId: name, OpId: op, Generation: 1, Seq: 4, Op: op})
		if callErr != nil || reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("%s = %v, %v", op, reply, callErr)
		}
	}
	h.clock = record.EndsAt
	h.swept()
	if made, recorded := h.has(teamA, name); made || recorded || len(listeners.open) != 0 {
		t.Fatal("expired Assistant or its streams remain")
	}
	if reply := h.create(ctx, statement, req); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("reused create = %v", reply)
	}
}
