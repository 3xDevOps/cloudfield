//go:build linux

package server

import (
	"context"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerlifecycle"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

// replacementCase is a session whose sandbox of generation 2 on worker-a
// is replaced by one of generation 3 on worker-b, prepared from the same
// layout, home and sockets with a new pack and environment.
type replacementCase struct {
	scope    workerplacement.Scope
	src      replacedSandbox
	dst      workerplacement.Reservation
	prepared vm.Prepared
}

func newReplacementCase(t *testing.T) replacementCase {
	t.Helper()
	scope := workerplacement.Scope{Operator: "example-operator", Cell: "cell-1", Team: "team-a", Controller: "controller-a", Epoch: 3}
	spec := func(pack, env string) *hostpb.HostSpec {
		return &hostpb.HostSpec{
			Image: "aether/standard:1", User: "1000:1000", Env: []string{env}, StateDisk: true, Cache: true,
			Checkouts: []*hostpb.CheckoutStage{{PackDigest: pack, Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/work", Uid: 1000, Gid: 1000}},
			Home:      []*hostpb.HomeShare{{Target: "/home/dev"}},
		}
	}
	sum := func(s *hostpb.HostSpec) string {
		t.Helper()
		got, err := workerplacement.SpecSum(s)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	layout := func(s *hostpb.HostSpec) string {
		t.Helper()
		got, err := vm.Layout(s)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	reservation := func(worker string, generation int64, create, state string, s *hostpb.HostSpec) workerplacement.Reservation {
		return workerplacement.Reservation{
			Operator: scope.Operator, Worker: worker, Seq: 4, OrderRef: "ref", Spec: sum(s),
			Request: workerplacement.Request{Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Session: packsRun, Generation: generation, CreateID: create},
			Create:  workerplacement.Call{ID: "c", Seq: 2, State: state},
		}
	}
	files := func() *home.Config {
		return &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/data/homes/ada"}}}
	}
	old, next := spec("sha256:aa", "A=1"), spec("sha256:bb", "A=2")
	return replacementCase{
		scope: scope,
		src: replacedSandbox{
			Worker: "worker-a", Generation: 2, Reservation: reservation("worker-a", 2, "create-2", hostcall.StatusDone, old), Stored: true,
			Layout: layout(old), Files: files(), Ports: map[uint32]string{1025: "/data/coord.sock"},
		},
		dst:      reservation("worker-b", 3, "create-3", "", next),
		prepared: vm.Prepared{Spec: next, Files: files(), Ports: map[uint32]string{1025: "/data/coord.sock"}, Layout: layout(next)},
	}
}

// A prepared replacement is taken only for the exact source and
// destination records, with the source's layout, home and sockets. A new
// pack and environment change nothing of that; anything else does.
func TestAPreparedReplacementMatchesWhatItReplaces(t *testing.T) {
	t.Parallel()
	whole := newReplacementCase(t)
	if err := checkReplacement(whole.scope, packsRun, whole.src, whole.dst, whole.prepared, false); err != nil {
		t.Fatal(err)
	}
	respec := func(c *replacementCase, change func(*hostpb.HostSpec)) {
		next := proto.CloneOf(c.prepared.Spec)
		change(next)
		c.prepared.Spec = next
		c.prepared.Layout, _ = vm.Layout(next)
		c.dst.Spec, _ = workerplacement.SpecSum(next)
	}
	for name, change := range map[string]func(*replacementCase){
		"a source that is not stored":       func(c *replacementCase) { c.src.Stored = false },
		"a source never made":               func(c *replacementCase) { c.src.Reservation.Create.State = workerplacement.Sent },
		"a source on another worker":        func(c *replacementCase) { c.src.Worker = "worker-c" },
		"a source of another generation":    func(c *replacementCase) { c.src.Generation = 1 },
		"a source of another session":       func(c *replacementCase) { c.src.Reservation.Request.Session = "run-0000000002" },
		"a source of another controller":    func(c *replacementCase) { c.src.Reservation.Request.Controller = "controller-b" },
		"a source of another team":          func(c *replacementCase) { c.src.Reservation.Request.Team = "team-b" },
		"no source layout":                  func(c *replacementCase) { c.src.Layout = "" },
		"no destination worker":             func(c *replacementCase) { c.dst.Worker = "" },
		"the source's own worker":           func(c *replacementCase) { c.dst.Worker = "worker-a" },
		"a closed destination":              func(c *replacementCase) { c.dst.Closed = true },
		"a destination already sent":        func(c *replacementCase) { c.dst.Create.State = workerplacement.Sent },
		"a destination already made":        func(c *replacementCase) { c.dst.Create.State = hostcall.StatusDone },
		"the source's own generation":       func(c *replacementCase) { c.dst.Request.Generation = 2 },
		"an earlier generation":             func(c *replacementCase) { c.dst.Request.Generation = 1 },
		"the source's own create":           func(c *replacementCase) { c.dst.Request.CreateID = "create-2" },
		"no destination create":             func(c *replacementCase) { c.dst.Request.CreateID = "" },
		"a destination of another session":  func(c *replacementCase) { c.dst.Request.Session = "run-0000000002" },
		"a destination of another team":     func(c *replacementCase) { c.dst.Request.Team = "team-b" },
		"a destination of another cell":     func(c *replacementCase) { c.dst.Request.Cell = "cell-2" },
		"a destination of another operator": func(c *replacementCase) { c.dst.Operator = "other" },
		"a destination of another key":      func(c *replacementCase) { c.dst.Request.Controller = "controller-b" },
		"a destination for another spec":    func(c *replacementCase) { c.dst.Spec = "other" },
		"nothing prepared":                  func(c *replacementCase) { c.prepared.Spec = nil },
		"a layout the spec does not have":   func(c *replacementCase) { c.prepared.Layout = c.prepared.Layout[1:] + "0" },
		"another image":                     func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Image = "aether/other:1" }) },
		"another user":                      func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.User = "0:0" }) },
		"no state disk":                     func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.StateDisk = false }) },
		"no cache":                          func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Cache = false }) },
		"sudo":                              func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Sudo = true }) },
		"another checkout target":           func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Target = "/other" }) },
		"another checkout owner":            func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Uid = 0 }) },
		"another base commit":               func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Commit = "c2" }) },
		"another branch":                    func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Branch = "other" }) },
		"another home entry":                func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Home[0].Target = "/home/other" }) },
		"a home entry more": func(c *replacementCase) {
			respec(c, func(s *hostpb.HostSpec) { s.Home = append(s.Home, &hostpb.HomeShare{Target: "/x"}) })
		},
		"no home files":       func(c *replacementCase) { c.prepared.Files = nil },
		"another home source": func(c *replacementCase) { c.prepared.Files.Shares[0].Source = "/data/homes/eve" },
		"another home owner":  func(c *replacementCase) { c.prepared.Files.UID = 0 },
		"a home share more": func(c *replacementCase) {
			c.prepared.Files.Shares = append(c.prepared.Files.Shares, home.Share{Source: "/x"})
		},
		"another socket": func(c *replacementCase) { c.prepared.Ports[1025] = "/data/other.sock" },
		"another port":   func(c *replacementCase) { c.prepared.Ports = map[uint32]string{1026: "/data/coord.sock"} },
		"a socket more":  func(c *replacementCase) { c.prepared.Ports[1026] = "/data/more.sock" },
		"no sockets":     func(c *replacementCase) { c.prepared.Ports = nil },
	} {
		c := newReplacementCase(t)
		change(&c)
		if err := checkReplacement(c.scope, packsRun, c.src, c.dst, c.prepared, false); err == nil {
			t.Errorf("a replacement with %s was taken", name)
		}
	}
	// A create that already left is the same replacement only where the
	// caller says it began it.
	sent := newReplacementCase(t)
	sent.dst.Create.State = workerplacement.Sent
	if err := checkReplacement(sent.scope, packsRun, sent.src, sent.dst, sent.prepared, true); err != nil {
		t.Fatalf("a replacement whose create left: %v", err)
	}
	sent.dst.Closed = true
	if err := checkReplacement(sent.scope, packsRun, sent.src, sent.dst, sent.prepared, true); err == nil {
		t.Fatal("a closed replacement was taken once its create left")
	}
	// A later epoch of the same controller key still replaces its own.
	later := newReplacementCase(t)
	later.scope.Epoch = 9
	if err := checkReplacement(later.scope, packsRun, later.src, later.dst, later.prepared, false); err != nil {
		t.Fatalf("at a later epoch: %v", err)
	}
}

// replacementProof stands in for the authority of a loss and for what
// prepares a replacement.
type replacementProof struct {
	lostAt   time.Time
	losses   []WorkerCreate
	confirms []WorkerCreate
	// allow is how many confirmations are still given.
	allow    int
	prepared vm.Prepared
	layout   string
	armed    bool
}

func (p *replacementProof) replace(run string) *WorkerReplace {
	return &WorkerReplace{
		Loss: func(_ context.Context, src WorkerCreate) (time.Time, error) {
			p.losses = append(p.losses, src)
			return p.lostAt, nil
		},
		Confirm: func(_ context.Context, _, dst WorkerCreate, lostAt time.Time) error {
			p.confirms = append(p.confirms, dst)
			if p.allow <= 0 || !lostAt.Equal(p.lostAt) {
				return errors.New("the pair is not confirmed")
			}
			p.allow--
			return nil
		},
		Prepared: func(_ context.Context, asked string, generation int64) (vm.Prepared, string, error) {
			if !p.armed || asked != run || generation != 2 {
				return vm.Prepared{}, "", errors.New("nothing is prepared")
			}
			p.armed = false
			return p.prepared, p.layout, nil
		},
	}
}

// A replacement is assembled only on proof: the exact stored create of
// the lost sandbox, a loss its authority confirms, a destination selected
// for exactly what was prepared and shown to run this server's build, and
// the pair confirmed before anything is sent and again afterwards, also
// once the destination's create left. Without proof nothing is selected,
// and a replacement that cannot restore leaves the session where it was.
func TestAReplacementIsAssembledOnlyOnProof(t *testing.T) {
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
	specAt := func(generation int64, env string) *hostpb.HostSpec {
		t.Helper()
		checkout, err := hosts.Checkout(ctx, id, generation)
		if err != nil {
			t.Fatal(err)
		}
		checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
		return &hostpb.HostSpec{Image: "aether/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Env: []string{env}, Checkouts: []*hostpb.CheckoutStage{checkout}}
	}
	reservations := workerplacement.Dir(filepath.Join(e.dir, "workers", "reservations"))
	store1 := func(r workerplacement.Reservation, state string) {
		t.Helper()
		r.Revision++
		r.Create.State = state
		if err := reservations.Save(r); err != nil {
			t.Fatal(err)
		}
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
	store1(made, hostcall.StatusDone)
	if _, err = s.db.ReserveWorkerGeneration(ctx, run, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.db.PlaceRunOnWorker(ctx, run, 1, "w0", time.Now()); err != nil {
		t.Fatal(err)
	}
	ports := map[uint32]string{1025: filepath.Join(e.dir, "coord.sock")}
	if err = hosts.Serve(ctx, id, 1, old, nil, ports); err != nil {
		t.Fatal(err)
	}
	layout, err := vm.Layout(old)
	if err != nil {
		t.Fatal(err)
	}
	e.site.selects.Store(nil)
	next := specAt(2, "A=2")
	nextLayout, err := vm.Layout(next)
	if err != nil {
		t.Fatal(err)
	}
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: run, Generation: 1}
	want := workerrecovery.Target{Source: src, Worker: "w1", Generation: 2}

	// With no proof configured nothing is asked or selected.
	selected := e.site.selected.Load()
	if _, err = s.lost(ctx, src); !errors.Is(err, errNoReplacement) {
		t.Fatalf("lost with no proof = %v", err)
	}
	if _, _, err = s.replacement(ctx, src, time.Now()); !errors.Is(err, errNoReplacement) {
		t.Fatalf("replacement with no proof = %v", err)
	}
	proof := &replacementProof{lostAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), prepared: vm.Prepared{Spec: next, Ports: maps.Clone(ports), Layout: nextLayout}, layout: layout}
	s.replace = proof.replace(id)

	// The loss is asked of the exact stored create, and of no other.
	lostAt, err := s.lost(ctx, src)
	if err != nil || !lostAt.Equal(proof.lostAt) || len(proof.losses) != 1 ||
		proof.losses[0] != (WorkerCreate{Worker: "w0", OrderRef: workersRef, Session: id, Generation: 1, CreateID: made.Request.CreateID}) {
		t.Fatalf("lost = %v, %v, asked of %+v", lostAt, err, proof.losses)
	}
	for name, other := range map[string]workerrecovery.Session{
		"another worker":     {Team: workersTeam, Worker: "w1", Run: run, Generation: 1},
		"another generation": {Team: workersTeam, Worker: "w0", Run: run, Generation: 2},
		"another team":       {Team: "other", Worker: "w0", Run: run, Generation: 1},
		"another session":    {Team: workersTeam, Worker: "w0", Run: "run-none", Generation: 1},
	} {
		if _, err = s.lost(ctx, other); err == nil || len(proof.losses) != 1 {
			t.Fatalf("the loss of %s was asked: %v, %d asks", name, err, len(proof.losses))
		}
		if _, _, err = s.replacement(ctx, other, lostAt); err == nil {
			t.Fatalf("a replacement of %s was assembled", name)
		}
	}
	// Nothing prepared: nothing is selected.
	if _, _, err = s.replacement(ctx, src, lostAt); err == nil || e.site.selected.Load() != selected {
		t.Fatalf("a replacement with nothing prepared = %v, after %d selections", err, e.site.selected.Load()-selected)
	}
	// Another layout than the lost sandbox had, then a pair its authority
	// does not confirm.
	proof.armed, proof.layout, proof.allow = true, "other", 9
	if _, _, err = s.replacement(ctx, src, lostAt); err == nil || len(proof.confirms) != 0 {
		t.Fatalf("a replacement of another layout = %v, after %d confirmations", err, len(proof.confirms))
	}
	proof.armed, proof.layout, proof.allow = true, layout, 0
	if _, _, err = s.replacement(ctx, src, lostAt); err == nil || len(proof.confirms) != 1 {
		t.Fatalf("an unconfirmed replacement = %v, after %d confirmations", err, len(proof.confirms))
	}

	// With everything shown the replacement is assembled for w1.
	proof.armed, proof.allow = true, 9
	target, replacement, err := s.replacement(ctx, src, lostAt)
	if err != nil {
		t.Fatal(err)
	}
	dst, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || dst.Worker != "w1" || dst.Create.State != "" {
		t.Fatalf("the destination's reservation is %+v, %v, %v", dst, ok, err)
	}
	if target != want || replacement.Worker == nil || replacement.Reserved == nil || replacement.Recovery == nil ||
		proof.confirms[len(proof.confirms)-1] != (WorkerCreate{Worker: "w1", OrderRef: workersRef, Session: id, Generation: 2, CreateID: dst.Request.CreateID}) {
		t.Fatalf("the replacement is for %+v, confirmed for %+v", target, proof.confirms[len(proof.confirms)-1])
	}
	if err = replacement.Reserved(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err = replacement.Reserved(ctx, workerrecovery.Target{Source: src, Worker: "w0", Generation: 2}); err == nil {
		t.Fatal("the replacement answered for another destination")
	}
	// Its create left: the same pair is still confirmed.
	store1(dst, workerplacement.Sent)
	if err = replacement.Reserved(ctx, target); err != nil {
		t.Fatalf("with the destination's create sent: %v", err)
	}
	// The destination left the set of workers, then the authority stops
	// confirming: each refuses.
	e.shown["w0"] = e.shown["w1"]
	s.build.Eligible = []string{"w0"}
	if err = replacement.Reserved(ctx, target); err == nil {
		t.Fatal("a destination outside the set stayed confirmed")
	}
	s.build.Eligible = []string{"w1"}
	proof.allow = 0
	if err = replacement.Reserved(ctx, target); err == nil {
		t.Fatal("a pair its authority no longer confirms stayed confirmed")
	}

	// Through the lifecycle: the loss, the replacement and the evidence
	// are confirmed, the restore finds nothing stored of the session, and
	// the discard is refused before anything is sent because the pair is
	// no longer confirmed. The session stays where it was.
	// The destination was made and is held in place of the lost sandbox,
	// as it is just before its first boot.
	sentNow, _, err := s.placer.Reservation(id, 2)
	if err != nil {
		t.Fatal(err)
	}
	store1(sentNow, hostcall.StatusDone)
	if err = s.streams.Hold(ctx, run, 1, "w1", 2, sentNow.Spec); err != nil {
		t.Fatal(err)
	}
	asked := len(proof.confirms)
	proof.armed, proof.allow = true, 2
	if _, err = s.lifecycle.Replace(ctx, run); err == nil || errors.Is(err, workerlifecycle.ErrNotLost) || errors.Is(err, errNoReplacement) {
		t.Fatalf("Replace = %v; want the failed restore", err)
	}
	if len(proof.confirms) != asked+3 {
		t.Fatalf("Replace asked for %d confirmations; want the assembly, the evidence and the discard", len(proof.confirms)-asked)
	}
	if p, placedErr := s.db.WorkerPlacement(ctx, run); placedErr != nil || p.Worker != "w0" || p.Generation != 1 {
		t.Fatalf("after the failed replacement the session is %+v, %v; want it on w0 at generation 1", p, placedErr)
	}
	if _, err = s.db.RunHandover(ctx, run, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a handover was recorded: %v", err)
	}
	// Giving the replacement up also gave up what was held for it: the
	// lost sandbox's route is kept, stopped, for the next attempt.
	s.routes.mu.Lock()
	left := s.routes.routes[id]
	s.routes.mu.Unlock()
	if left.Worker != "w0" || left.Generation != 1 || left.Held != nil || !left.Stopped || !maps.Equal(left.Sockets, ports) {
		t.Fatalf("after the failed replacement the route is %+v with %+v; want w0's, stopped, nothing held", left, left.Held)
	}
}
