package fleetsession

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// newCreateHouse is newHouse on a machine that takes a create under a
// statement and holds both teams to limits.
func newCreateHouse(t *testing.T) *house {
	t.Helper()
	h := newHouse(t)
	h.statements = true
	h.reopen()
	return h
}

// reopen stops the machine's agent and starts it again, ready for starts.
func (h *house) reopen() {
	h.t.Helper()
	h.reopenOver(func(*workercheck.VMRecord) {})
}

// reopenOver is reopen over the checks' records as edit leaves them.
func (h *house) reopenOver(edit func(record *workercheck.VMRecord)) {
	h.t.Helper()
	h.restart(edit)
	if err := h.settings(h.s, 2); err != nil {
		h.t.Fatal(err)
	}
	for _, team := range []string{teamA, teamB} {
		if err := h.limit(h.s, team, 1); err != nil {
			h.t.Fatal(err)
		}
	}
}

// stated is the statement of the controller that holds host for the create
// n of session run of team at generation, changed by edit when not nil.
func (h *house) stated(host ed25519.PrivateKey, team, run string, generation int64, n int, edit func(*placementv1.Statement)) string {
	h.t.Helper()
	s := placementv1.Statement{
		Version: 1, Cell: testCell, Worker: testWorker, Team: team, Epoch: 3, Under: workercheck.UnderOrder, Seq: 1,
		Session: run, Kind: kindSession, Class: "standard", Generation: generation,
		Shape: placementv1.Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndBy: signed.At(h.now.Add(time.Hour)),
		CreateID: fmt.Sprintf("create%010d", n), IssuedAt: signed.At(h.now.Add(-10 * time.Second)), CreateBy: signed.At(h.now.Add(50 * time.Second)),
	}
	if edit != nil {
		edit(&s)
	}
	doc, err := placementv1.SignStatement(host, s)
	if err != nil {
		h.t.Fatal(err)
	}
	return doc
}

// asks is the call that asks for run's VM at generation, of the shape
// stated makes its statements for.
func asks(run string, generation int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: "op-create", RunId: run, Generation: generation, Seq: 2, Op: "create", Spec: &hostpb.HostSpec{
		Image: "image", Command: []string{"run"}, Env: []string{"AETHER_RUN_ID=" + run, "TOKEN=carried-secret"}, SecretEnv: []string{"TOKEN"},
		CpuLimit: 2, MemoryLimitBytes: 1 << 30,
	}}
}

func (h *house) create(ctx context.Context, statement string, req *hostpb.CallRequest) *hostpb.CallReply {
	h.t.Helper()
	reply, err := h.service.Create(ctx, statement, req)
	if err != nil {
		h.t.Fatalf("the create of %s: %v", req.GetRunId(), err)
	}
	if reply.GetOpId() != req.GetOpId() || reply.GetReservation() != nil || strings.Contains(fmt.Sprint(reply), "carried-secret") {
		h.t.Errorf("the create of %s was answered %v", req.GetRunId(), reply)
	}
	return reply
}

// record is the checks' record of the session of the link's controller,
// and whether they have one.
func (h *house) record(l *workercheck.Link, run string) (workercheck.VMRecord, bool) {
	record, err := h.s.worker.VM(l, run)
	return record, err == nil
}

// A controller makes the VM of its team's session under its own statement,
// at the statement's generation, and then calls and lists it. Two teams
// do so under one session ID, generation and create ID. A machine that
// was not told to take statements makes none, and the calls of the Host
// service make none either.
func TestAStatementCreatesItsSessionsVM(t *testing.T) {
	off := newHouse(t)
	ctx, l := off.on(teamA, firstOfA)
	if reply := off.create(ctx, off.stated(firstOfA, teamA, "run-8", 1, 1, nil), asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create on a machine that takes no statements: %v", reply)
	}
	if _, ok := off.record(l, "run-8"); ok || len(off.did()) != 0 {
		t.Errorf("a create on a machine that takes no statements reached it: %v", off.did())
	}

	h := newCreateHouse(t)
	var want []string
	for _, c := range []struct {
		team string
		host ed25519.PrivateKey
	}{{teamA, firstOfA}, {teamB, onlyOfB}} {
		ctx, l = h.on(c.team, c.host)
		for _, op := range []string{"admit", "create"} {
			req := asks("run-8", 1)
			req.Op = op
			if reply, err := h.service.Call(ctx, req); err != nil || reply.GetStatus() != hostcall.StatusRefused {
				t.Errorf("the call %s of the Host service: %v, %v", op, reply, err)
			}
		}
		before := time.Now().Add(-2 * time.Second)
		reply := h.create(ctx, h.stated(c.host, c.team, "run-8", 1, 1, nil), asks("run-8", 1))
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetState().GetRunId() != "run-8" || reply.GetState().GetGeneration() != 1 {
			t.Fatalf("team %s's create: %v", c.team, reply)
		}
		want = append(want, "create "+c.team+"-run-8")
		record, ok := h.record(l, "run-8")
		if !ok || record.Generation != 1 || record.Kind != kindSession || record.Class != "standard" || record.Admission.CreatedAt.Before(before) {
			t.Errorf("the checks record team %s's VM as %+v, %t", c.team, record, ok)
		}
		listed, err := h.service.List(ctx, &hostpb.ListRequest{})
		if err != nil || !slices.ContainsFunc(listed.GetVms(), func(v *hostpb.VMState) bool { return v.GetRunId() == "run-8" && v.GetGeneration() == 1 }) {
			t.Errorf("team %s's controller lists %v, %v", c.team, listed, err)
		}
		if reply = h.call(ctx, "op-pause", "run-8", 1, 3, "pause"); reply.GetStatus() != hostcall.StatusDone {
			t.Errorf("a call on the VM team %s's controller made: %v", c.team, reply)
		}
		want = append(want, "pause "+c.team+"-run-8")
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}
	for _, team := range []string{teamA, teamB} {
		journal, err := os.ReadFile(filepath.Join(h.dir, "teams", team, "host", "journal.jsonl"))
		if err != nil || strings.Contains(string(journal), "carried-secret") {
			t.Errorf("team %s's record of calls holds a secret, or cannot be read: %v", team, err)
		}
	}
}

// A create that is not exactly what its controller stated, or that this
// machine would not make, is refused before the checks or the machine
// take anything: the statement is still good for its own create.
func TestACreateThatIsNotItsStatementsTakesNothing(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	good := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
	other := func(edit func(*placementv1.Statement)) string { return h.stated(firstOfA, teamA, "run-8", 1, 1, edit) }
	ask := func(edit func(*hostpb.CallRequest)) *hostpb.CallRequest {
		req := asks("run-8", 1)
		edit(req)
		return req
	}

	for _, c := range []struct {
		name      string
		statement string
		req       *hostpb.CallRequest
	}{
		{"no statement", "", asks("run-8", 1)},
		{"the team's other controller's statement", h.stated(secondOfA, teamA, "run-8", 1, 1, nil), asks("run-8", 1)},
		{"another team's controller's statement", h.stated(onlyOfB, teamB, "run-8", 1, 1, nil), asks("run-8", 1)},
		{"a statement for another team", other(func(s *placementv1.Statement) { s.Team = teamB }), asks("run-8", 1)},
		{"a statement for another session", good, asks("run-6", 1)},
		{"a statement for another generation", good, asks("run-8", 2)},
		{"a statement for a bare VM", other(func(s *placementv1.Statement) { s.Kind = placementv1.KindBare }), asks("run-8", 1)},
		{"a statement for another machine", other(func(s *placementv1.Statement) { s.Worker = "another" }), asks("run-8", 1)},
		{"a statement under another serve order", other(func(s *placementv1.Statement) { s.Seq = 2 }), asks("run-8", 1)},
		{"fewer CPUs than stated", good, ask(func(r *hostpb.CallRequest) { r.Spec.CpuLimit = 1 })},
		{"more CPUs than stated", good, ask(func(r *hostpb.CallRequest) { r.Spec.CpuLimit = 4 })},
		{"a part of a thousandth of a CPU", good, ask(func(r *hostpb.CallRequest) { r.Spec.CpuLimit = 2.0004 })},
		{"no CPU limit", good, ask(func(r *hostpb.CallRequest) { r.Spec.CpuLimit = 0 })},
		{"a CPU limit that is no number", good, ask(func(r *hostpb.CallRequest) { r.Spec.CpuLimit = math.NaN() })},
		{"less memory than stated", good, ask(func(r *hostpb.CallRequest) { r.Spec.MemoryLimitBytes = 1 << 29 })},
		{"more memory than stated", good, ask(func(r *hostpb.CallRequest) { r.Spec.MemoryLimitBytes = 1 << 31 })},
		{"no memory limit", good, ask(func(r *hostpb.CallRequest) { r.Spec.MemoryLimitBytes = 0 })},
		{"no spec", good, ask(func(r *hostpb.CallRequest) { r.Spec = nil })},
		{"a VM this machine does not take", good, ask(func(r *hostpb.CallRequest) { r.Spec.Cache = true })},
		{"another session's environment", good, ask(func(r *hostpb.CallRequest) { r.Spec.Env = []string{"AETHER_RUN_ID=run-1"} })},
		{"another generation's egress list", good, ask(func(r *hostpb.CallRequest) {
			r.Spec.EgressList = &hostpb.EgressRequest{RunId: "run-8", Generation: 2}
		})},
		{"a statement whose end has come", other(func(s *placementv1.Statement) {
			s.IssuedAt, s.EndBy, s.CreateBy = signed.At(h.now.Add(-50*time.Second)), signed.At(h.now.Add(-40*time.Second)), signed.At(h.now.Add(5*time.Second))
		}), asks("run-8", 1)},
		{"another call's name", good, ask(func(r *hostpb.CallRequest) { r.Op = "stop" })},
		{"no call's name", good, ask(func(r *hostpb.CallRequest) { r.Op = "" })},
		{"no call ID", good, ask(func(r *hostpb.CallRequest) { r.OpId = "" })},
		{"the generation's first sequence", good, ask(func(r *hostpb.CallRequest) { r.Seq = 1 })},
	} {
		reply, err := h.service.Create(first, c.statement, c.req)
		if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("a create with %s: %v, %v", c.name, reply, err)
		}
	}

	// The machine may start no VM for the team, or takes no call.
	h.s.LocalReady(false)
	if reply := h.create(first, good, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create on a machine that may start no VM: %v", reply)
	}
	h.s.LocalReady(true)

	h.s.mu.Lock()
	h.s.denyOwed, h.s.denyTaking = true, true
	h.s.mu.Unlock()
	if reply, err := h.service.Create(first, good, asks("run-8", 1)); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a create while the checks are handed a deny list: %v, %v", reply, err)
	}
	h.s.mu.Lock()
	h.s.denyOwed, h.s.denyTaking = false, false
	h.s.mu.Unlock()

	// A VM the machine holds and has no generation for is no session's
	// to make again.
	h.engine.mu.Lock()
	h.engine.vms = append(h.engine.vms, vm.VM{Key: teamA + "-run-30"})
	h.engine.mu.Unlock()
	if reply, err := h.service.Create(first, h.stated(firstOfA, teamA, "run-30", 1, 3, nil), asks("run-30", 1)); err == nil {
		t.Errorf("a create of a session whose VM the machine holds with no generation: %v", reply)
	}
	if _, ok := h.record(l, "run-30"); ok {
		t.Error("a create of a session whose VM the machine holds left a record in the checks")
	}

	// A session with a VM here gets no other: the controller's own at a
	// later generation, and the team's other controller's.
	for _, c := range []struct {
		session    string
		generation int64
	}{{"run-1", 3}, {"run-2", 6}, {"run-4", 4}} {
		reply := h.create(first, h.stated(firstOfA, teamA, c.session, c.generation, 2, nil), asks(c.session, c.generation))
		if reply.GetStatus() != hostcall.StatusRefused {
			t.Errorf("a create of %s, which has a VM here: %v", c.session, reply)
		}
	}
	if record, ok := h.record(l, "run-1"); !ok || record.Generation != 2 {
		t.Errorf("the checks record the controller's standing VM as %+v, %t", record, ok)
	}
	second, secondLink := h.on(teamA, secondOfA)
	if record, ok := h.record(secondLink, "run-2"); !ok || record.Generation != 5 {
		t.Errorf("the checks record the other controller's VM as %+v, %t", record, ok)
	}
	if reply := h.call(second, "op-1", "run-2", 5, 1, "pause"); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the other controller's call on its VM after a create of its session was refused: %v", reply)
	}

	if _, ok := h.record(l, "run-8"); ok {
		t.Error("a refused create left a record in the checks")
	}
	if got := h.did(); !slices.Equal(got, []string{"pause " + teamA + "-run-2"}) {
		t.Fatalf("the refused creates reached the machine's VMs: %v", got)
	}
	if reply := h.create(first, good, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the statement's own create after the refused ones: %v", reply)
	}
}

// A create asked again is answered from the records and makes nothing
// again, before and after the machine's agent restarts, and the checks
// keep when they first took it. The VM it made is replaced by no other
// create.
func TestACreateAskedAgainMakesNothingAgain(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	statement := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
	if reply := h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create: %v", reply)
	}
	made, _ := h.record(l, "run-8")
	want := []string{"create " + teamA + "-run-8"}

	again := func(name string, ctx context.Context) {
		t.Helper()
		later := asks("run-8", 1)
		later.OpId, later.Seq = "op-later", 9
		for _, req := range []*hostpb.CallRequest{asks("run-8", 1), later} {
			if reply := h.create(ctx, statement, req); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
				t.Errorf("the create asked again %s: %v", name, reply)
			}
		}
		// Another create of the session, and the same one from another.
		for n, generation := range map[int]int64{2: 1, 3: 2} {
			reply := h.create(ctx, h.stated(firstOfA, teamA, "run-8", generation, n, nil), asks("run-8", generation))
			if reply.GetStatus() != hostcall.StatusRefused {
				t.Errorf("another create of a session with a VM, %s: %v", name, reply)
			}
		}
		if got := h.did(); !slices.Equal(got, want) {
			t.Fatalf("the machine's VMs were asked %v %s, want %v", got, name, want)
		}
	}
	again("at once", first)
	second, _ := h.on(teamA, secondOfA)
	if reply := h.create(second, h.stated(secondOfA, teamA, "run-8", 2, 4, nil), asks("run-8", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("the team's other controller's create of a session with a VM: %v", reply)
	}

	h.statements = true
	h.reopen()
	first, l = h.on(teamA, firstOfA)
	again("after a restart", first)
	if record, ok := h.record(l, "run-8"); !ok || record.Generation != 1 || record.Admission != made.Admission {
		t.Errorf("the checks record the VM as %+v, first as %+v", record, made)
	}
	// Starts are held and the team is withdrawn, and the answer is still
	// the record's.
	h.s.LocalReady(false)
	if err := h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	changed := asks("run-8", 1)
	changed.Spec.Image, changed.Spec.Env = "another", []string{"AETHER_RUN_ID=run-8"}
	for _, req := range []*hostpb.CallRequest{asks("run-8", 1), changed} {
		if reply := h.create(first, statement, req); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("the create asked again of a withdrawn team while the machine starts no VM: %v", reply)
		}
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}
}

// A create the machine has no room for, or is not taking, makes nothing,
// and stays refused when asked again once it would fit. Its controller
// states another, at the next generation, and that one makes the VM.
func TestACreateTheMachineRefusesMakesNothing(t *testing.T) {
	for _, c := range []struct {
		name  string
		class string
		shut  func(*house, bool)
	}{
		{"with no memory", "memory", func(h *house, on bool) { h.full.Store(on) }},
		{"with no disk", "disk", func(h *house, on bool) { h.fullDisk.Store(on) }},
		{"that is draining", "", func(h *house, on bool) { h.draining.Store(on) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCreateHouse(t)
			first, _ := h.on(teamA, firstOfA)
			statement := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
			c.shut(h, true)
			if reply := h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil || reply.GetRefusedClass() != c.class {
				t.Fatalf("the create, want the class %q: %v", c.class, reply)
			}
			c.shut(h, false)
			if reply := h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused || !reply.GetRepeat() || reply.GetRefusedClass() != c.class {
				t.Errorf("the refused create asked again, want the class %q: %v", c.class, reply)
			}
			h.reopen()
			first, l := h.on(teamA, firstOfA)
			if reply := h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused || !reply.GetRepeat() || reply.GetRefusedClass() != c.class {
				t.Errorf("the refused create asked again after a restart, want the class %q: %v", c.class, reply)
			}
			if got := h.did(); len(got) != 0 {
				t.Fatalf("a refused create reached the machine's VMs: %v", got)
			}
			if reply := h.create(first, h.stated(firstOfA, teamA, "run-8", 2, 2, nil), asks("run-8", 2)); reply.GetStatus() != hostcall.StatusDone || reply.GetState().GetGeneration() != 2 {
				t.Errorf("the next create: %v", reply)
			}
			if record, ok := h.record(l, "run-8"); !ok || record.Generation != 2 {
				t.Errorf("the checks record the VM as %+v, %t", record, ok)
			}
			if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
				t.Errorf("the machine's VMs were asked %v", got)
			}
		})
	}
}

// A create over the team's own limits is refused with the class team, and
// a refusal that is for no want of room names no class.
func TestACreateOverItsTeamsLimitsNamesTheTeam(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	big := func(s *placementv1.Statement) { s.Shape.MemoryBytes = 32 << 30 }
	req := asks("run-8", 1)
	req.Spec.MemoryLimitBytes = 32 << 30
	for range 2 {
		if reply := h.create(first, h.stated(firstOfA, teamA, "run-8", 1, 1, big), req); reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != "team" {
			t.Errorf("a create over the team's limits: %v", reply)
		}
	}
	if _, ok := h.record(l, "run-8"); ok || len(h.did()) != 0 {
		t.Errorf("a create over the team's limits left a record, %t, or reached the machine: %v", ok, h.did())
	}
	if reply := h.create(first, h.stated(firstOfA, teamA, "run-9", 1, 9, nil), asks("run-9", 1)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("a create within the team's limits: %v", reply)
	}
	for name, reply := range map[string]*hostpb.CallReply{
		"a create under a used create ID":    h.create(first, h.stated(firstOfA, teamA, "run-6", 1, 9, nil), asks("run-6", 1)),
		"a create under another serve order": h.create(first, h.stated(firstOfA, teamA, "run-8", 1, 2, func(s *placementv1.Statement) { s.Seq = 2 }), asks("run-8", 1)),
		"a create of a session with a VM":    h.create(first, h.stated(firstOfA, teamA, "run-1", 3, 3, nil), asks("run-1", 3)),
	} {
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != "" {
			t.Errorf("%s: %v", name, reply)
		}
	}
}

// A create the machine began and could not finish is not begun again, by
// itself or by another create of its session, and its words stay the
// machine's.
func TestACreateThatFailedIsNotMadeAgain(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	statement := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
	h.engine.mu.Lock()
	h.engine.failing = fmt.Errorf("write %s/machines/%s-run-8: no space left on device", h.dir, teamA)
	h.engine.mu.Unlock()
	reply := h.create(first, statement, asks("run-8", 1))
	if reply.GetStatus() != hostcall.StatusFailed || strings.Contains(fmt.Sprint(reply), h.dir) || strings.Contains(fmt.Sprint(reply), "space") {
		t.Fatalf("a create the machine could not finish: %v", reply)
	}
	h.engine.mu.Lock()
	h.engine.failing = nil
	h.engine.mu.Unlock()

	if reply = h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusFailed || !reply.GetRepeat() {
		t.Errorf("the failed create asked again: %v", reply)
	}
	if reply = h.create(first, h.stated(firstOfA, teamA, "run-8", 2, 2, nil), asks("run-8", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("another create of a session whose VM was begun: %v", reply)
	}
	if record, ok := h.record(l, "run-8"); !ok || record.Generation != 1 {
		t.Errorf("the checks record the session as %+v, %t", record, ok)
	}
	if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
		t.Errorf("the machine's VMs were asked %v", got)
	}
}

// A create the checks recorded and the machine never answered, cut short
// by a restart, is not begun when asked again: with or without the
// machine's admission of it, and with the team withdrawn since or not.
// Its controller states another.
func TestACreateCutShortIsStatedAgain(t *testing.T) {
	for _, c := range []struct {
		name               string
		admitted, withdraw bool
	}{
		{"before the machine took it", false, false},
		{"before the machine took it, the team withdrawn since", false, true},
		{"after the machine admitted it", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCreateHouse(t)
			first, l := h.on(teamA, firstOfA)
			statement := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
			if _, err := h.s.worker.CreateUnderOrder(l, statement, workercheck.Request{
				Session: "run-8", Kind: kindSession, Class: "standard", Shape: placementv1.Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndsAt: h.now.Add(time.Hour),
			}, time.Now()); err != nil {
				t.Fatal(err)
			}
			if c.admitted {
				admit, err := h.teams.Call(first, &hostpb.CallRequest{
					OpId: callID("admit", l.Controller, "run-8", 1, "create0000000001"), RunId: "run-8", Generation: 1, Seq: 1, Op: "admit",
				})
				if err != nil || admit.GetStatus() != hostcall.StatusDone {
					t.Fatalf("admit: %v, %v", admit, err)
				}
			}

			h.reopen()
			first, l = h.on(teamA, firstOfA)
			if c.withdraw {
				if err := h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if reply := h.create(first, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() {
					t.Errorf("the create cut short, asked again: %v", reply)
				}
			}
			if got := h.did(); len(got) != 0 {
				t.Fatalf("the create reached the machine's VMs: %v", got)
			}
			if c.withdraw {
				return
			}
			if reply := h.create(first, h.stated(firstOfA, teamA, "run-8", 2, 2, nil), asks("run-8", 2)); reply.GetStatus() != hostcall.StatusDone {
				t.Errorf("the next create: %v", reply)
			}
			if record, ok := h.record(l, "run-8"); !ok || record.Generation != 2 {
				t.Errorf("the checks record the VM as %+v, %t", record, ok)
			}
		})
	}
}

// A statement used for a create that another has since taken the place
// of, with no VM made under either, makes none now.
func TestAStatementWhoseCreateNoLongerStandsMakesNothing(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	ask := workercheck.Request{
		Session: "run-8", Kind: kindSession, Class: "standard", Shape: placementv1.Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndsAt: h.now.Add(time.Hour),
	}
	earlier := h.stated(firstOfA, teamA, "run-8", 1, 1, nil)
	for n, statement := range []string{earlier, h.stated(firstOfA, teamA, "run-8", 2, 2, nil)} {
		if _, err := h.s.worker.CreateUnderOrder(l, statement, ask, time.Now()); err != nil {
			t.Fatalf("create %d: %v", n+1, err)
		}
	}
	if reply := h.create(first, earlier, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create under a statement whose create no longer stands: %v", reply)
	}
	if got := h.did(); len(got) != 0 {
		t.Errorf("the create reached the machine's VMs: %v", got)
	}
	if record, ok := h.record(l, "run-8"); !ok || record.Generation != 2 {
		t.Errorf("the checks record the session as %+v, %t", record, ok)
	}
}

// One session's create waits for no other's: while a team's VM is being
// made, another team and another session of the same team make theirs.
func TestACreateWaitsForNoOtherSessions(t *testing.T) {
	h := newCreateHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	making := make(chan string)
	h.engine.mu.Lock()
	h.engine.making = making
	h.engine.mu.Unlock()

	slow := make(chan *hostpb.CallReply, 1)
	go func() { slow <- h.create(first, h.stated(firstOfA, teamA, "run-8", 1, 1, nil), asks("run-8", 1)) }()
	if key := <-making; key != teamA+"-run-8" {
		t.Fatalf("the machine is making %s", key)
	}
	h.engine.mu.Lock()
	h.engine.making = nil
	h.engine.mu.Unlock()
	for _, c := range []struct {
		ctx     context.Context
		host    ed25519.PrivateKey
		team    string
		session string
	}{{other, onlyOfB, teamB, "run-8"}, {first, firstOfA, teamA, "run-6"}} {
		done := make(chan *hostpb.CallReply, 1)
		go func() { done <- h.create(c.ctx, h.stated(c.host, c.team, c.session, 1, 2, nil), asks(c.session, 1)) }()
		select {
		case reply := <-done:
			if reply.GetStatus() != hostcall.StatusDone {
				t.Errorf("the create of team %s's %s while another VM is made: %v", c.team, c.session, reply)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the create of team %s's %s waited for another session's", c.team, c.session)
		}
	}
	select {
	case reply := <-slow:
		t.Fatalf("the first create ended before its VM was made: %v", reply)
	default:
	}
	<-making
	if reply := <-slow; reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the first create: %v", reply)
	}
}

// Two creates of one session at once make one VM, and the checks record
// the generation the machine made.
func TestTwoCreatesOfOneSessionMakeOneVM(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	const sessions = 40
	for i := range sessions {
		run := fmt.Sprintf("run-%d", 100+i)
		var wg sync.WaitGroup
		replies := make([]*hostpb.CallReply, 3)
		start := make(chan struct{})
		for n, c := range []struct {
			ctx        context.Context
			host       ed25519.PrivateKey
			generation int64
		}{{first, firstOfA, 1}, {first, firstOfA, 2}, {second, secondOfA, 3}} {
			statement := h.stated(c.host, teamA, run, c.generation, 100+10*i+n, nil)
			wg.Go(func() {
				<-start
				replies[n], _ = h.service.Create(c.ctx, statement, asks(run, c.generation))
			})
		}
		close(start)
		wg.Wait()
		var done []int64
		for n, reply := range replies {
			if reply.GetStatus() == hostcall.StatusDone {
				done = append(done, int64(n+1))
			}
		}
		if len(done) != 1 {
			t.Fatalf("%d creates of %s made a VM: %v", len(done), run, replies)
		}
		link, ctx := l, first
		if done[0] == 3 {
			ctx, link = h.on(teamA, secondOfA)
		}
		if record, ok := h.record(link, run); !ok || record.Generation != done[0] {
			t.Errorf("the checks record %s as %+v, %t, and the machine made generation %d", run, record, ok, done[0])
		}
		if reply := h.call(ctx, "op-pause", run, done[0], 3, "pause"); reply.GetStatus() != hostcall.StatusDone {
			t.Errorf("a call on %s by the controller that made it: %v", run, reply)
		}
	}
	creates := 0
	for _, call := range h.did() {
		if strings.HasPrefix(call, "create ") {
			creates++
		}
	}
	if creates != sessions {
		t.Errorf("the machine made %d VMs for %d sessions", creates, sessions)
	}
}

// A create that waited its turn until its statement's end takes nothing.
func TestACreateThatWaitedPastItsEndTakesNothing(t *testing.T) {
	h := newCreateHouse(t)
	first, l := h.on(teamA, firstOfA)
	end := time.Now().Add(3 * time.Second).Truncate(time.Second)
	statement := h.stated(firstOfA, teamA, "run-8", 1, 1, func(s *placementv1.Statement) {
		s.EndBy, s.CreateBy = signed.At(end), signed.At(end.Add(30*time.Second))
	})
	unlock := h.service.creating.lock(teamA + "/run-8")
	done := make(chan *hostpb.CallReply, 1)
	go func() { done <- h.create(first, statement, asks("run-8", 1)) }()
	for waiting := 0; waiting != 2; time.Sleep(time.Millisecond) {
		if !time.Now().Before(end) {
			t.Fatal("the create did not wait its session's turn")
		}
		h.service.creating.mu.Lock()
		waiting = h.service.creating.held[teamA+"/run-8"].waiting
		h.service.creating.mu.Unlock()
	}
	time.Sleep(time.Until(end) + 10*time.Millisecond)
	unlock()
	if reply := <-done; reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create that waited past its statement's end: %v", reply)
	}
	if _, ok := h.record(l, "run-8"); ok || len(h.did()) != 0 {
		t.Errorf("a create that waited past its statement's end left a record, %t, or reached the machine: %v", ok, h.did())
	}
}

// What lets a create begin is asked again once it has waited at the
// machine's gate, just before the VM is made: a create whose statement
// ended, whose link closed, whose team was withdrawn or whose machine may
// start no VM by then makes none, gives back the room it was admitted,
// and stays refused when asked again.
func TestACreateWhoseAuthorityWentAtTheGateMakesNothing(t *testing.T) {
	var end time.Time
	for _, c := range []struct {
		name string
		gone func(h *house, l *workercheck.Link)
		back func(h *house)
	}{
		{"its statement ended", func(*house, *workercheck.Link) { time.Sleep(time.Until(end) + 10*time.Millisecond) }, nil},
		{"the machine may start no VM", func(h *house, _ *workercheck.Link) { h.s.LocalReady(false) }, func(h *house) { h.s.LocalReady(true) }},
		{"its link closed", func(h *house, l *workercheck.Link) { h.s.CloseLink(l) }, nil},
		{"its team was withdrawn", func(h *house, _ *workercheck.Link) {
			if err := h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
				h.t.Error(err)
			}
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCreateHouse(t)
			h.tight.Store(true)
			first, l := h.on(teamA, firstOfA)
			spare, _ := h.on(teamA, firstOfA)
			other, _ := h.on(teamB, onlyOfB)
			end = time.Now().Add(3 * time.Second).Truncate(time.Second)
			statement := h.stated(firstOfA, teamA, "run-8", 1, 1, func(s *placementv1.Statement) {
				s.EndBy, s.CreateBy = signed.At(end), signed.At(end.Add(30*time.Second))
			})
			passed := 0
			h.atGate = func(string) {
				if passed++; passed == 2 {
					c.gone(h, l)
				}
			}
			reply := h.create(first, statement, asks("run-8", 1))
			h.atGate = nil
			if reply.GetStatus() != hostcall.StatusRefused || passed != 2 {
				t.Errorf("a create whose authority went at the gate, passed %d times: %v", passed, reply)
			}
			if got := h.did(); len(got) != 0 {
				t.Fatalf("the create reached the machine's VMs: %v", got)
			}
			if c.back != nil {
				c.back(h)
			}
			// The room for the machine's one start is free again.
			if reply = h.create(other, h.stated(onlyOfB, teamB, "run-8", 1, 1, nil), asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
				t.Errorf("another team's create after the refused one: %v", reply)
			}
			if reply = h.create(spare, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusRefused {
				t.Errorf("the refused create asked again: %v", reply)
			}
			if got := h.did(); !slices.Equal(got, []string{"create " + teamB + "-run-8"}) {
				t.Errorf("the machine's VMs were asked %v", got)
			}
		})
	}
}
