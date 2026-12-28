//go:build linux

package server

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

// mixedBuilds is each way the builds of a deployment stop being one while
// it is upgraded, as a change to e and what undoes it.
func mixedBuilds(e *evidenceSite) map[string]func() (undo func()) {
	other := strings.Repeat("0", 64)
	good, fleet, artifact := e.shown["w1"], e.fleet, e.s.build.Artifact
	return map[string]func() func(){
		"the fleet names the next build": func() func() {
			e.fleet = other
			return func() { e.fleet = fleet }
		},
		"the worker runs the next build": func() func() {
			e.shown["w1"] = WorkerEvidence{Build: other, StateDir: good.StateDir, StateTarget: good.StateTarget}
			return func() { e.shown["w1"] = good }
		},
		"nothing is shown of the worker": func() func() {
			delete(e.shown, "w1")
			return func() { e.shown["w1"] = good }
		},
		"the recorded artifact is the next build": func() func() {
			e.s.build.Artifact = other
			return func() { e.s.build.Artifact = artifact }
		},
		"the worker left the set at a restart": func() func() {
			e.s.build.Eligible = []string{"w2"}
			return func() { e.s.build.Eligible = []string{"w1"} }
		},
	}
}

// reservations is the store of the controller's own placer.
func (e *evidenceSite) reservations() workerplacement.Dir {
	return workerplacement.Dir(filepath.Join(e.dir, "workers", "reservations"))
}

// named keeps a checkout for generation 1 of run-1 as its create named it.
func (e *evidenceSite) named(t *testing.T) *hostpb.CheckoutStage {
	t.Helper()
	answered, err := e.s.packs.stage("run-1", 1, "c1", "work", "main", func(w io.Writer) (string, error) {
		_, writeErr := w.Write([]byte("pack"))
		return "", writeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	answered.Target = "/work"
	if err = e.s.packs.name("run-1", 1, answered); err != nil {
		t.Fatal(err)
	}
	return answered
}

// While the builds are not one, what was staged for a create that was
// never made is still discarded: the discard is bound to the selected
// worker under the order and the stored reservation, with no pack, and
// makes nothing. A stage stays refused, and so does a discard that is not
// of this controller's stored selection.
func TestADiscardIsBoundWhileTheBuildsDiffer(t *testing.T) {
	e, r := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	e.named(t)
	discard := func(name string) {
		t.Helper()
		f, err := s.first(ctx, "run-1", r, true)
		if err != nil {
			t.Fatalf("with %s the discard was not bound: %v", name, err)
		}
		if f.Order.Worker != "w1" || f.Create != r.Request.CreateID || f.Generation != 1 || f.Pack != nil || f.Checkout.GetTarget() != "/work" {
			t.Fatalf("with %s the discard is bound as %+v", name, f)
		}
		if err = f.Check(ctx); err != nil {
			t.Fatalf("with %s the discard's check of the stored reservation failed: %v", name, err)
		}
	}
	discard("one build")
	for name, change := range mixedBuilds(e) {
		undo := change()
		if _, err := s.first(ctx, "run-1", r, false); err == nil {
			t.Fatalf("with %s a stage was bound", name)
		}
		discard(name)
		undo()
	}
	build := s.build
	s.build = nil
	if _, err := s.first(ctx, "run-1", r, false); err == nil {
		t.Fatal("with no evidence a stage was bound")
	}
	discard("no evidence")
	s.build = build

	e.fleet = strings.Repeat("0", 64)
	if _, err := s.first(ctx, "run-2", r, true); err == nil {
		t.Fatal("a discard was bound for another session than the reservation's")
	}
	another := r
	another.Seq++
	if _, err := s.first(ctx, "run-1", another, true); err == nil {
		t.Fatal("a discard was bound under another order than the worker is assigned")
	}
	moved := r
	moved.Request.CreateID = "create-other"
	f, err := s.first(ctx, "run-1", moved, true)
	if err == nil {
		err = f.Check(ctx)
	}
	if err == nil {
		t.Fatal("a discard of another create than the stored one passed its check")
	}
	if f, err = s.first(ctx, "run-1", r, true); err != nil {
		t.Fatal(err)
	}
	made := r
	made.Revision++
	made.Create.State = hostcall.StatusDone
	if err = e.reservations().Save(made); err != nil {
		t.Fatal(err)
	}
	if err = f.Check(ctx); err == nil {
		t.Fatal("a discard still stood once the create was stored as made")
	}
}

// While the builds are not one, a session that has a sandbox is not
// booted and loses nothing, and a new session is not staged. Once the
// builds are one again both go on from where they stopped.
func TestBootsAndStagesWaitForOneBuild(t *testing.T) {
	e, r := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	hosts := s.hosts().(workerHosts)
	answered := e.named(t)
	// checked is a call that passed every check of the builds.
	checked := func(err error, stopsAt string) bool {
		return err != nil && strings.Contains(err.Error(), stopsAt)
	}
	boot := func() error { return s.routed(ctx, "run-1", "w1", 1) }
	stage := func() error {
		_, err := s.first(ctx, "run-1", r, false)
		return err
	}
	for name, change := range mixedBuilds(e) {
		undo := change()
		if err := hosts.SameBuild(ctx); err == nil {
			t.Fatalf("with %s a new session's spec passed as of one build", name)
		}
		if err := stage(); err == nil {
			t.Fatalf("with %s a new session was staged", name)
		}
		if err := boot(); err == nil || checked(err, "nothing is served") {
			t.Fatalf("with %s a boot reached the streams: %v", name, err)
		}
		if _, _, err := s.packs.open("run-1", 1, answered.GetPackDigest()); err != nil {
			t.Fatalf("with %s a refused boot removed the pack: %v", name, err)
		}
		if got, ok, err := s.placer.Reservation("run-1", 1); err != nil || !ok || got.Closed || got.Worker != "w1" {
			t.Fatalf("with %s the reservation is %+v, %v, %v; want it as it was", name, got, ok, err)
		}
		undo()
		if err := hosts.SameBuild(ctx); err != nil {
			t.Fatalf("after %s the builds are one and a new session's spec is refused: %v", name, err)
		}
		if err := stage(); err != nil {
			t.Fatalf("after %s the builds are one and the stage is not bound: %v", name, err)
		}
		if err := boot(); !checked(err, "nothing is served") {
			t.Fatalf("after %s the builds are one and the boot stopped at %v; want only the streams' refusal", name, err)
		}
	}
}

// Over real links, through an upgrade: a create that was staged and never
// started is discarded on its worker when that worker's link opens again,
// while the builds still differ, and the session is unplaced with its
// pack gone. The session's next create is staged and made only once the
// builds are one, and its sandbox is started only then too.
func TestAnUpgradeCleansUpAndThenStartsSessions(t *testing.T) {
	b := newLinkBed(t)
	e, s := b.e, b.e.s
	ctx := t.Context()
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := w.Write([]byte("pack of " + base))
		return err
	}
	before := b.link(t, "w1")

	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	row := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	run, id := row.ID, string(row.ID)
	if _, err := s.Session(ctx, row); err != nil {
		t.Fatal(err)
	}
	hosts := s.hosts().(workerHosts)
	specAt := func(generation int64) *hostpb.HostSpec {
		t.Helper()
		checkout, err := hosts.Checkout(ctx, id, generation)
		if err != nil {
			t.Fatal(err)
		}
		checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
		return &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, StateDisk: true,
			Checkouts: []*hostpb.CheckoutStage{checkout}}
	}
	call := func(op string, generation int64, spec *hostpb.HostSpec) error {
		t.Helper()
		reply, err := hosts.Call(ctx, "", &hostpb.CallRequest{OpId: op + "-" + id, Op: op, RunId: id, Generation: generation, Spec: spec})
		if err == nil && reply.GetStatus() != hostcall.StatusDone {
			err = errors.New(reply.GetStatus() + ": " + reply.GetError())
		}
		return err
	}

	// Generation 1 is reserved, selected on w1 and staged there while the
	// builds are one, as the lifecycle does before a create leaves. Its
	// create never leaves, and its time to start passes.
	first := specAt(1)
	if _, err := s.db.ReserveWorkerGeneration(ctx, run, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.packs.name(id, 1, first.GetCheckouts()[0]); err != nil {
		t.Fatal(err)
	}
	r, err := s.placer.Select(ctx, workerplacement.Want{Session: id, Generation: 1, Class: s.class, EndBy: time.Now().Add(s.lifetime)}, first)
	if err != nil || r.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v; want w1", r, err)
	}
	if err = s.stage(ctx, run, r); err != nil {
		t.Fatalf("the stage while the builds are one: %v", err)
	}
	if calls, stages := before.took(); calls != "" || len(stages) != 1 || stages[0].Op != linkwire.OpFresh || stages[0].Create != r.Request.CreateID {
		t.Fatalf("w1 took the calls %q and the stages %+v; want one fresh checkout", calls, stages)
	}
	late, kept, err := s.placer.Reservation(id, 1)
	if err != nil || !kept {
		t.Fatalf("the staged reservation: %v, %v", kept, err)
	}
	late.Revision++
	late.Closed = true
	if err = e.reservations().Save(late); err != nil {
		t.Fatal(err)
	}

	// The upgrade begins: the fleet names the next build, and w1 comes back
	// on a new link. The reconciliation its link starts has the staged
	// checkout discarded there.
	running := e.fleet
	e.fleet = strings.Repeat("0", 64)
	_ = before.client.Close()
	during := b.link(t, "w1")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		p, readErr := s.db.WorkerPlacement(ctx, run)
		if readErr == nil && p.State == store.WorkerUnplaced {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("while the builds differ the session stayed %+v, %v after its worker's link opened again", p, readErr)
		}
	}
	calls, stages := during.took()
	if calls != "" || len(stages) != 1 || stages[0].Op != linkwire.OpDiscard || stages[0].Run != id || stages[0].Generation != 1 || stages[0].Create != r.Request.CreateID {
		t.Fatalf("w1 took the calls %q and the stages %+v; want only the discard of the create that never left", calls, stages)
	}
	if _, _, err = s.packs.open(id, 1, first.GetCheckouts()[0].GetPackDigest()); err == nil {
		t.Fatal("the pack of a discarded create is still kept")
	}

	// The session's next create is not staged while the builds differ.
	next := specAt(2)
	if err = call("create", 2, next); err == nil {
		t.Fatal("a create was made while the builds differ")
	}
	if calls, stages = during.took(); calls != "" || len(stages) != 1 {
		t.Fatalf("while the builds differ w1 took the calls %q and %d stages; want nothing more", calls, len(stages))
	}

	// The builds are one again: the same create is staged and made.
	e.fleet = running
	if err = call("create", 2, next); err != nil {
		t.Fatalf("the create once the builds are one: %v", err)
	}
	echoSocket(t, filepath.Join(e.dir, "coord.sock"), "coord")
	if err = hosts.Serve(ctx, id, 2, next, nil, map[uint32]string{1025: filepath.Join(e.dir, "coord.sock")}); err != nil {
		t.Fatal(err)
	}

	// A second window: the sandbox that is made is not started in it, and
	// is started once it ends.
	e.fleet = strings.Repeat("0", 64)
	if err = call("boot", 2, nil); err == nil {
		t.Fatal("a sandbox was started while the builds differ")
	}
	if calls, stages = during.took(); calls != "create" || len(stages) != 2 || stages[1].Op != linkwire.OpFresh || stages[1].Generation != 2 {
		t.Fatalf("before the builds are one again w1 took the calls %q and the stages %+v; want the create and its fresh checkout", calls, stages)
	}
	if p, readErr := s.db.WorkerPlacement(ctx, run); readErr != nil || p.State != store.WorkerPlaced || p.Worker != "w1" || p.Generation != 2 {
		t.Fatalf("after a refused boot the session is %+v, %v; want it placed on w1 at generation 2", p, readErr)
	}
	e.fleet = running
	if err = call("boot", 2, nil); err != nil {
		t.Fatalf("the boot once the builds are one: %v", err)
	}
	if calls, _ = during.took(); calls != "create boot" {
		t.Fatalf("w1 took the calls %q; want the create and the boot", calls)
	}
}
