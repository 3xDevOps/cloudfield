//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// replacementBuilder is the scheduler as a prepared replacement needs it,
// and replacementTranslator the VM runtime.
type (
	replacementBuilder interface {
		PrepareWorkerReplacement(ctx context.Context, run domain.RunID, source, generation int64, hand func(ctx context.Context, spec runtime.Spec, layout string) error) error
	}
	replacementTranslator interface {
		PrepareReplacement(ctx context.Context, spec runtime.Spec, generation int64, layout string) (vm.Prepared, error)
	}
)

var (
	_ replacementBuilder    = (*scheduler.Scheduler)(nil)
	_ replacementTranslator = (*vm.Runtime)(nil)
)

// preparedBy is WorkerReplace.Prepared over a scheduler and a VM runtime,
// as a server that replaces sessions would compose it: one call builds,
// translates and returns, and nothing is kept between calls.
func preparedBy(build replacementBuilder, translate replacementTranslator) func(ctx context.Context, run string, source, generation int64) (vm.Prepared, string, error) {
	return func(ctx context.Context, run string, source, generation int64) (vm.Prepared, string, error) {
		var (
			prepared vm.Prepared
			kept     string
		)
		err := build.PrepareWorkerReplacement(ctx, domain.RunID(run), source, generation, func(ctx context.Context, spec runtime.Spec, layout string) error {
			p, err := translate.PrepareReplacement(ctx, spec, generation, layout)
			if err != nil {
				return err
			}
			prepared, kept = p, layout
			return nil
		})
		if err != nil {
			return vm.Prepared{}, "", err
		}
		return prepared, kept, nil
	}
}

// builderStandIn builds as the scheduler does where its fixtures cannot be
// used here: it reads where the session is through the controller's own
// read-only answer, refuses what the scheduler refuses, and hands over a
// spec with the layout the session's record keeps.
type builderStandIn struct {
	placements scheduler.WorkerPlacements
	layout     string
	built      int
}

func (b *builderStandIn) PrepareWorkerReplacement(ctx context.Context, run domain.RunID, source, generation int64, hand func(ctx context.Context, spec runtime.Spec, layout string) error) error {
	worker, placed, err := b.placements.Placed(ctx, run)
	switch {
	case err != nil:
		return err
	case worker == "":
		return errors.New("no worker holds one now")
	case placed != source || generation <= source:
		return fmt.Errorf("generation %d does not replace %d, which is at %d", generation, source, placed)
	case b.layout == "":
		return errors.New("its record keeps no layout")
	}
	b.built++
	return hand(ctx, runtime.Spec{CreationKey: string(run), Image: builtImage}, b.layout)
}

// builtImage is the image of the spec builderStandIn hands over.
const builtImage = "cloudfield/standard:1"

// translatorStandIn answers as the VM runtime does for the spec the
// controller's fixture can stage: a value of the caller's own at every
// call, and an error for a layout that is missing or another.
type translatorStandIn struct {
	spec  *hostpb.HostSpec
	ports map[uint32]string
	// run and generation are the session and the generation it is to be
	// asked for: it refuses a spec of another session or image, and
	// another generation, as a bridge that dropped one would hand it.
	run        string
	generation int64
	calls      int
}

func (r *translatorStandIn) PrepareReplacement(_ context.Context, spec runtime.Spec, generation int64, layout string) (vm.Prepared, error) {
	r.calls++
	if spec.CreationKey != r.run || spec.Image != builtImage || generation != r.generation {
		return vm.Prepared{}, fmt.Errorf("asked to translate session %q with image %q at generation %d; want %q, %q and %d",
			spec.CreationKey, spec.Image, generation, r.run, builtImage, r.generation)
	}
	sum, err := vm.Layout(r.spec)
	switch {
	case err != nil:
		return vm.Prepared{}, err
	case layout == "" || layout != sum:
		return vm.Prepared{}, errors.New("would not be laid out as that one was")
	}
	return vm.Prepared{Spec: proto.CloneOf(r.spec), Ports: maps.Clone(r.ports), Layout: sum}, nil
}

// A replacement the controller assembles takes what one call of the
// scheduler and the VM runtime prepared, and nothing from an earlier call.
// A preparation that is refused hands the controller nothing, selects
// nothing and leaves the session's record as it was.
func TestAReplacementTakesWhatOneCallPrepared(t *testing.T) {
	e, _ := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := w.Write([]byte("pack of " + base))
		return err
	}
	s.git = func() *gitengine.Engine { return &gitengine.Engine{} }
	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	// An Enhanced Codex session of one repository, the only kind the
	// scheduler prepares a replacement for.
	row := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	run, id := row.ID, string(row.ID)
	if _, err := s.Session(ctx, row); err != nil {
		t.Fatal(err)
	}
	hosts := s.hosts().(workerHosts)
	specAt := func(generation int64, env string) *hostpb.HostSpec {
		t.Helper()
		checkout, err := hosts.Checkout(ctx, id, generation)
		if err != nil {
			t.Fatal(err)
		}
		checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
		return &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Env: []string{env}, Checkouts: []*hostpb.CheckoutStage{checkout}}
	}
	record := func() string {
		t.Helper()
		p, err := s.db.WorkerPlacement(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		now, err := s.db.GetRun(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%+v machine %q generation %d", p, now.Machine, now.VMGeneration)
	}
	ports := map[uint32]string{1025: filepath.Join(e.dir, "coord.sock")}
	build := &builderStandIn{placements: s}
	translate := &translatorStandIn{spec: specAt(2, "A=2"), ports: ports, run: id, generation: 2}
	prepared := preparedBy(build, translate)

	// Not yet on a worker: the preparation is refused, and no row is
	// made the workers' or moved by asking.
	before := record()
	build.layout = "any"
	if _, _, err := prepared(ctx, id, 0, 1); err == nil || build.built != 0 || translate.calls != 0 {
		t.Fatalf("a session no worker holds was prepared: %v, built %d, translated %d", err, build.built, translate.calls)
	}
	if after := record(); after != before {
		t.Fatalf("a refused preparation changed the session's record:\n%s\n%s", before, after)
	}

	// The sandbox that is lost: made on w0 at generation 1 and served.
	e.open(t, "w0")
	w0 := "w0"
	e.site.selects.Store(&w0)
	old := specAt(1, "A=1")
	made, err := s.placer.Select(ctx, workerplacement.Want{Session: id, Generation: 1, Class: "std", EndBy: time.Now().Add(time.Hour)}, old)
	if err != nil || made.Worker != "w0" {
		t.Fatalf("the source's selection is %+v, %v", made, err)
	}
	made.Revision++
	made.Create.State = hostcall.StatusDone
	if err = workerplacement.Dir(filepath.Join(e.dir, "workers", "reservations")).Save(made); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ReserveWorkerGeneration(ctx, run, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.db.PlaceRunOnWorker(ctx, run, 1, "w0", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = hosts.Serve(ctx, id, 1, old, nil, ports); err != nil {
		t.Fatal(err)
	}
	layout, err := vm.Layout(old)
	if err != nil {
		t.Fatal(err)
	}
	e.site.selects.Store(nil)
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: run, Generation: 1}
	proof := &replacementProof{lostAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), allow: 9}
	s.replace = proof.replace(id)
	s.replace.Prepared = prepared
	lostAt, err := s.lost(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	before = record()
	selected := e.site.selected.Load()
	refused := func(name, want string) {
		t.Helper()
		if _, _, refusal := s.replacement(ctx, src, lostAt); refusal == nil || !strings.Contains(refusal.Error(), want) {
			t.Fatalf("%s: replacement = %v; want a refusal that says %q", name, refusal, want)
		}
		if e.site.selected.Load() != selected || len(proof.confirms) != 0 {
			t.Fatalf("%s: a worker was selected or the pair was put to its authority", name)
		}
		if after := record(); after != before {
			t.Fatalf("%s: the session's record changed:\n%s\n%s", name, before, after)
		}
	}
	build.layout = ""
	refused("no layout kept", "keeps no layout")
	build.layout = "sum of another layout"
	refused("another layout kept", "would not be laid out")
	if _, _, err = prepared(ctx, id, 2, 3); err == nil || !strings.Contains(err.Error(), "does not replace") {
		t.Fatalf("a replacement from a generation the session does not have was prepared: %v", err)
	}
	if after := record(); after != before {
		t.Fatalf("a stale generation changed the session's record:\n%s\n%s", before, after)
	}

	// With the layout the lost sandbox had, the controller assembles the
	// replacement from this call's value.
	build.layout = layout
	built, translated := build.built, translate.calls
	target, _, err := s.replacement(ctx, src, lostAt)
	if err != nil {
		t.Fatal(err)
	}
	dst, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || target.Worker != dst.Worker || target.Generation != 2 {
		t.Fatalf("the replacement is for %+v, reserved as %+v, %v, %v", target, dst, ok, err)
	}
	sum, err := workerplacement.SpecSum(translate.spec)
	if err != nil {
		t.Fatal(err)
	}
	if dst.Spec != sum {
		t.Fatalf("the destination is reserved for another spec than the one this call prepared")
	}
	if build.built != built+1 || translate.calls != translated+1 {
		t.Fatalf("one replacement built %d times and translated %d times; want once each", build.built-built, translate.calls-translated)
	}
	// Two calls share nothing: each has a spec of its own.
	first, _, err := prepared(ctx, id, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := prepared(ctx, id, 1, 2)
	if err != nil || first.Spec == second.Spec || !proto.Equal(first.Spec, second.Spec) {
		t.Fatalf("two calls gave %v; equal but separate specs wanted", err)
	}
	// A call that is refused after a good one leaves nothing to take.
	build.layout = "sum of another layout"
	if p, kept, refusal := prepared(ctx, id, 1, 2); refusal == nil || p.Spec != nil || p.Ports != nil || kept != "" {
		t.Fatalf("a refused call returned %+v, %q, %v", p, kept, refusal)
	}
}
