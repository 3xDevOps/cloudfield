//go:build linux

package server

import (
	"io"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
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

// named keeps a checkout for generation 1 of run-1 as its create named it.
func (e *evidenceSite) named(t *testing.T) *hostpb.CheckoutStage {
	t.Helper()
	answered, err := e.s.packs.stage("run-1", 1, "c1", "work", "main", func(w io.Writer) error {
		_, writeErr := w.Write([]byte("pack"))
		return writeErr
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
