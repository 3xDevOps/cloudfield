package fleetsession

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// yard is a machine's VMs as its engine makes, starts and destroys them.
// It writes down each create, start and destroy.
type yard struct {
	mu    sync.Mutex
	vms   map[string]*vm.VM
	calls []string
	// making, when set, runs inside each create while its VM is half made.
	making func()
	// destroyErr fails every destroy, which then removes nothing.
	destroyErr error
}

func (y *yard) Create(ctx context.Context, spec runtime.Spec) error {
	y.mu.Lock()
	y.calls = append(y.calls, "create "+spec.CreationKey)
	v := &vm.VM{Key: spec.CreationKey, Partial: true, EndsAt: vm.End(ctx)}
	y.vms[v.Key] = v
	making := y.making
	y.mu.Unlock()
	if making != nil {
		making()
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	v.Partial = false
	return nil
}

func (y *yard) Start(_ context.Context, key string) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.calls = append(y.calls, "start "+key)
	v := y.vms[key]
	if v == nil {
		return runtime.ErrNotFound
	}
	v.Booted, v.UnitActive, v.Boots = true, true, v.Boots+1
	return nil
}

func (y *yard) State(_ context.Context, key string) (vm.VM, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	if v := y.vms[key]; v != nil {
		return *v, nil
	}
	return vm.VM{}, runtime.ErrNotFound
}

func (y *yard) List(context.Context) ([]vm.VM, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	var vms []vm.VM
	for _, v := range y.vms {
		vms = append(vms, *v)
	}
	return vms, nil
}

func (y *yard) Stop(context.Context, string, time.Duration) error { return nil }
func (y *yard) End(context.Context, string) error                 { return nil }
func (y *yard) Save(context.Context, string) error                { return nil }
func (y *yard) Restore(context.Context, string) error             { return nil }
func (y *yard) Pause(_ context.Context, key string) error         { return y.pause(key, true) }
func (y *yard) Resume(_ context.Context, key string) error        { return y.pause(key, false) }
func (y *yard) Freeze(string) (bool, error)                       { return true, nil }
func (y *yard) Thaw(string) error                                 { return nil }
func (y *yard) MemoryMiB(string) (int64, error)                   { return 0, nil }

func (y *yard) Destroy(_ context.Context, key string) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.calls = append(y.calls, "destroy "+key)
	if y.destroyErr != nil {
		return y.destroyErr
	}
	delete(y.vms, key)
	return nil
}

func (y *yard) pause(key string, paused bool) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	v := y.vms[key]
	if v == nil {
		return runtime.ErrNotFound
	}
	v.Paused = paused
	return nil
}

// did is every create, start and destroy the engine was asked for.
func (y *yard) did() []string {
	y.mu.Lock()
	defer y.mu.Unlock()
	return slices.Clone(y.calls)
}

// lot is a machine that holds teams A and B to limits under a serve order
// each, numbered 1 at epoch 3, and has no VM.
type lot struct {
	*bench
	s       *Sessions
	yard    *yard
	teams   *hostvm.Teams
	service *Residents
	// clock is the service's time.
	clock time.Time
	// room is what the machine measures of itself for a start.
	room scheduler.MachineStatus
	// entering, when set, runs as a call that makes or first starts a VM
	// passes the machine's gate, with the number of such calls so far.
	entering func(entered int)
	entered  int
}

// newLot is a lot whose checks take create statements, or take none.
func newLot(t *testing.T, statements bool) *lot {
	t.Helper()
	h := &lot{bench: newBench(t), yard: &yard{vms: map[string]*vm.VM{}}}
	h.clock = h.now
	h.open(statements)
	h.twoTeams(h.s)
	for _, team := range []string{teamA, teamB} {
		if err := h.limit(h.s, team, 1); err != nil {
			t.Fatalf("limit %s: %v", team, err)
		}
	}
	return h
}

// open starts the session path and the machine's service over what the
// checks and the machine hold.
func (h *lot) open(statements bool) {
	h.t.Helper()
	s := &Sessions{limits: &applied{Enforcer: h.machine, teams: map[teamkey.Key]bool{}}, localReady: true, links: map[*workercheck.Link]*conn{}}
	var err error
	s.worker, err = workercheck.New(workercheck.Config{
		Operator: testOperator, Cell: testCell, Worker: testWorker, Enforcer: s.limits, StatementCreates: statements,
		Store:    workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")},
		Identity: keys(h.identity), Placement: keys(h.placement), Closed: s.cutLink,
	})
	if err == nil {
		err = s.worker.Reconcile(h.t.Context())
	}
	if err != nil {
		h.t.Fatal(err)
	}
	h.s, h.entered = s, 0
	h.teams = hostvm.NewTeams(h.yard, &lists{}, &group{}, func() scheduler.MachineStatus { return h.room }, h.dir, s.Team,
		func(string) (func(), error) {
			h.entered++
			if h.entering != nil {
				h.entering(h.entered)
			}
			return func() {}, nil
		})
	teams := h.teams
	h.t.Cleanup(func() { _ = teams.Close() })
	h.service = s.Residents(h.teams)
	h.service.now = func() time.Time { return h.clock }
}

// restart stops the machine's agent and starts it again.
func (h *lot) restart() {
	h.t.Helper()
	h.s.Close()
	if err := h.teams.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.open(true)
}

// restartAged is restart with the admit and the create in team's record of
// calls and answers made older by age while the agent is stopped.
func (h *lot) restartAged(team string, age time.Duration) {
	h.t.Helper()
	h.s.Close()
	if err := h.teams.Close(); err != nil {
		h.t.Fatal(err)
	}
	path := filepath.Join(h.dir, "teams", team, "host", "journal.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	var aged []byte
	older := 0
	for _, raw := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		var line map[string]json.RawMessage
		var call struct{ Op string }
		var at time.Time
		if err = json.Unmarshal(raw, &line); err == nil {
			err = json.Unmarshal(line["call"], &call)
		}
		if err == nil {
			err = json.Unmarshal(line["at"], &at)
		}
		if err == nil && (call.Op == "admit" || call.Op == "create") {
			line["at"], err = json.Marshal(at.Add(-age))
			older++
		}
		if err == nil {
			raw, err = json.Marshal(line)
		}
		if err != nil {
			h.t.Fatalf("team %s's record of calls and answers: %v", team, err)
		}
		aged = append(append(aged, raw...), '\n')
	}
	if older == 0 {
		h.t.Fatalf("team %s's record of calls and answers holds no admit and no create", team)
	}
	if err = os.WriteFile(path, aged, 0o600); err != nil {
		h.t.Fatal(err)
	}
	h.open(true)
}

// on is the context of a call on a new link of the controller of team that
// holds host.
func (h *lot) on(team string, host ed25519.PrivateKey) (context.Context, *workercheck.Link) {
	h.t.Helper()
	l, _, err := h.connect(h.s, team, 3, host)
	if err != nil {
		h.t.Fatal(err)
	}
	return WithLink(h.t.Context(), l), l
}

const orderCreate = "create0000000001"

// stated is the create statement the controller of team that holds host
// signs for generation 1 of run-1 under its team's order, as edit leaves
// it.
func (h *lot) stated(team string, host ed25519.PrivateKey, edit func(*placementv1.Statement)) string {
	h.t.Helper()
	s := placementv1.Statement{
		Version: placementv1.Version, Cell: testCell, Worker: testWorker, Team: team, Epoch: 3, Under: workercheck.UnderOrder, Seq: 1,
		Session: "run-1", Kind: "session", Class: "standard", Generation: 1, Shape: placementv1.Shape{CPUMillis: 2000, MemoryBytes: 2 << 30},
		EndBy: signed.At(h.now.Add(time.Hour)), CreateID: orderCreate, IssuedAt: signed.At(h.now), CreateBy: signed.At(h.now.Add(placementv1.Life)),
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

// createCall is a create Call of generation 1 of run-1.
func createCall(id string, seq int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 1, Seq: seq, Op: "create", Spec: &hostpb.HostSpec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "agent"}, Env: []string{"CLOUDFIELD_RUN_ID=run-1"}, User: "1000:1000",
		CpuLimit: 2, MemoryLimitBytes: 2 << 30,
	}}
}

func bootCall(id string, seq int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 1, Seq: seq, Op: "boot"}
}

// create asks for a create and fails the test unless it is answered.
func (h *lot) create(ctx context.Context, statement string, req *hostpb.CallRequest) *hostpb.CallReply {
	h.t.Helper()
	reply, err := h.service.Create(ctx, statement, req)
	if err != nil {
		h.t.Fatalf("the create %s: %v", req.GetOpId(), err)
	}
	if reply.GetOpId() != req.GetOpId() {
		h.t.Errorf("the create %s was answered as %q", req.GetOpId(), reply.GetOpId())
	}
	return reply
}

// boot asks for a first boot and fails the test unless it is answered.
func (h *lot) boot(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	h.t.Helper()
	reply, err := h.service.FirstBoot(ctx, req)
	if err != nil {
		h.t.Fatalf("the first boot %s: %v", req.GetOpId(), err)
	}
	if reply.GetOpId() != req.GetOpId() {
		h.t.Errorf("the first boot %s was answered as %q", req.GetOpId(), reply.GetOpId())
	}
	return reply
}

// recorded is the generation the checks keep for team A's run-1, and zero
// when they keep none.
func (h *lot) recorded() int64 {
	h.t.Helper()
	state, err := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}.Load()
	if err != nil {
		h.t.Fatal(err)
	}
	for _, record := range state.VMs {
		if record.Team == teamA && record.Session == "run-1" {
			return record.Generation
		}
	}
	return 0
}

// A controller makes a VM under its team's order once, to end when its
// statement says, and first starts it once. The same statement again,
// under the same call ID or another, is answered what the first was and
// makes nothing. Two teams do so with one session ID, generation, create
// ID, call IDs and sequence, each for its own VM.
func TestACreateUnderAnOrderMakesAVMOnceAndItsFirstBootStartsItOnce(t *testing.T) {
	h := newLot(t, true)
	var want []string
	for _, c := range []struct {
		team string
		host ed25519.PrivateKey
	}{{teamA, firstOfA}, {teamB, onlyOfB}} {
		ctx, l := h.on(c.team, c.host)
		statement, key := h.stated(c.team, c.host, nil), c.team+"-run-1"

		reply := h.create(ctx, statement, createCall("op-create", 2))
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetError() != "" || reply.GetState().GetGeneration() != 1 || reply.GetState().GetBooted() {
			t.Fatalf("team %s's create = %v", c.team, reply)
		}
		made, err := h.yard.State(t.Context(), key)
		if err != nil || made.Partial || !made.EndsAt.Equal(h.now.Add(time.Hour)) {
			t.Fatalf("team %s's VM is %+v, %v: want one made whole to end at its statement's end", c.team, made, err)
		}
		record, err := h.s.worker.VM(l, "run-1")
		if err != nil || record.Generation != 1 || record.Grant != orderCreate || record.Admission.Under != workercheck.UnderOrder ||
			record.Admission.CreateID != orderCreate || record.Kind != "session" || !record.EndsAt.Equal(h.now.Add(time.Hour)) {
			t.Fatalf("the checks record team %s's create as %+v, %v", c.team, record, err)
		}
		for _, again := range []*hostpb.CallRequest{createCall("op-create", 2), createCall("op-again", 4)} {
			if reply = h.create(ctx, statement, again); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
				t.Errorf("team %s's create asked again as %s = %v", c.team, again.GetOpId(), reply)
			}
		}

		reply = h.boot(ctx, bootCall("op-boot", 3))
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || !reply.GetState().GetBooted() || reply.GetState().GetGeneration() != 1 {
			t.Fatalf("team %s's first boot = %v", c.team, reply)
		}
		if reply = h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("team %s's first boot asked again = %v", c.team, reply)
		}
		if reply = h.boot(ctx, bootCall("op-boot-2", 4)); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("team %s's first boot of a VM that has started = %v", c.team, reply)
		}
		want = append(want, "create "+key, "start "+key)
	}
	if got := h.yard.did(); !slices.Equal(got, want) {
		t.Errorf("the engine was asked %v, want %v", got, want)
	}
}

// A machine whose checks take no statements makes nothing under one, and
// the Host service still takes no call that makes or starts a VM.
func TestAMachineThatTakesNoStatementsMakesNoVMUnderOne(t *testing.T) {
	h := newLot(t, false)
	ctx, _ := h.on(teamA, firstOfA)
	reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2))
	if reply.GetStatus() != hostcall.StatusRefused || !strings.Contains(reply.GetError(), workercheck.ErrNoStatements.Error()) {
		t.Errorf("a create under an order = %v", reply)
	}
	for _, req := range []*hostpb.CallRequest{createCall("op-create", 2), bootCall("op-boot", 3)} {
		answer, err := h.service.Call(ctx, req)
		if err != nil || answer.GetStatus() != hostcall.StatusRefused {
			t.Errorf("the Host call %s = %v, %v", req.GetOp(), answer, err)
		}
	}
	if reply = h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a first boot of a session with no VM = %v", reply)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 || h.entered != 0 {
		t.Errorf("the engine was asked %v, the checks record generation %d, and %d calls passed the gate", got, h.recorded(), h.entered)
	}
}

// A create that is not the one its link's controller stated, under the
// order its team has now, is refused before anything is written down,
// held or made.
func TestACreateThatIsNotWhatWasStatedChargesNothing(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	stated := func(edit func(*placementv1.Statement)) string { return h.stated(teamA, firstOfA, edit) }
	spec := func(id string, seq int64, edit func(*hostpb.HostSpec)) *hostpb.CallRequest {
		req := createCall(id, seq)
		if edit != nil {
			edit(req.Spec)
		}
		return req
	}
	for name, c := range map[string]struct {
		ctx       context.Context
		statement string
		req       *hostpb.CallRequest
	}{
		"the team's other controller stated it":    {ctx, h.stated(teamA, secondOfA, nil), createCall("op", 2)},
		"another team's controller stated it":      {ctx, h.stated(teamA, onlyOfB, nil), createCall("op", 2)},
		"it is stated for another team":            {other, h.stated(teamA, onlyOfB, nil), createCall("op", 2)},
		"it is stated for another session":         {ctx, stated(func(s *placementv1.Statement) { s.Session = "run-2" }), createCall("op", 2)},
		"it is stated for another generation":      {ctx, stated(func(s *placementv1.Statement) { s.Generation = 2 }), createCall("op", 2)},
		"it is stated for another machine":         {ctx, stated(func(s *placementv1.Statement) { s.Worker = "worker-2" }), createCall("op", 2)},
		"it is stated for a bare VM":               {ctx, stated(func(s *placementv1.Statement) { s.Kind = "bare" }), createCall("op", 2)},
		"it is stated under a later order":         {ctx, stated(func(s *placementv1.Statement) { s.Seq = 2 }), createCall("op", 2)},
		"it is stated at an earlier epoch":         {ctx, stated(func(s *placementv1.Statement) { s.Epoch = 2 }), createCall("op", 2)},
		"it is stated under a lease":               {ctx, stated(func(s *placementv1.Statement) { s.Under = workercheck.UnderLease }), createCall("op", 2)},
		"the team's limits are below its ceilings": {ctx, stated(func(s *placementv1.Statement) { s.Shape.CPUMillis = 9000 }), createCall("op", 2)},
		"its time to start has passed": {ctx, stated(func(s *placementv1.Statement) {
			s.IssuedAt, s.CreateBy = signed.At(h.now.Add(-10*time.Minute)), signed.At(h.now.Add(-9*time.Minute))
		}), createCall("op", 2)},
		"the VM asks for more CPU than stated":     {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.CpuLimit = 2.5 })},
		"the VM asks for more memory than stated":  {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.MemoryLimitBytes = 3 << 30 })},
		"the VM has no CPU ceiling":                {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.CpuLimit = 0 })},
		"the VM has no memory ceiling":             {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.MemoryLimitBytes = 0 })},
		"the VM is another session's":              {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.Env = []string{"CLOUDFIELD_RUN_ID=run-2"} })},
		"the VM is one this machine does not make": {ctx, stated(nil), spec("op", 2, func(s *hostpb.HostSpec) { s.Cache = true })},
		"the call leaves no room for its admit":    {ctx, stated(nil), createCall("op", 1)},
		"the call has no ID":                       {ctx, stated(nil), createCall("", 2)},
		"the call is no create":                    {ctx, stated(nil), bootCall("op", 2)},
		"the statement is no document":             {ctx, "statement", createCall("op", 2)},
	} {
		reply := h.create(c.ctx, c.statement, c.req)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetError() == "" || reply.GetRepeat() || reply.GetState() != nil {
			t.Errorf("%s: the create = %v", name, reply)
		}
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 || h.entered != 0 {
		t.Errorf("the engine was asked %v, the checks record generation %d, and %d calls passed the gate", got, h.recorded(), h.entered)
	}
	// None of them used the statement's create ID or the session's generation.
	if reply := h.create(ctx, stated(nil), createCall("op", 2)); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Errorf("the stated create after them = %v", reply)
	}
}

// A machine that takes no new VM for a team refuses its create before the
// checks write it down, and answers one they hold all the same.
func TestAMachineThatTakesNoNewVMRefusesOnlyANewCreate(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	h.s.LocalReady(false)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused || h.recorded() != 0 {
		t.Fatalf("a create on a machine that takes no new VM = %v, and the checks record generation %d", reply, h.recorded())
	}
	h.s.LocalReady(true)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the create once the machine takes a new VM = %v", reply)
	}
	h.s.LocalReady(false)
	if reply := h.create(ctx, statement, createCall("op-again", 4)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the create asked again on a machine that takes no new VM = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// A statement is used once: the same statement with another VM is refused
// and makes nothing, and the first create stands.
func TestAStatementMakesOnlyTheVMItWasFirstSentWith(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	smaller := createCall("op-smaller", 4)
	smaller.Spec.CpuLimit = 1
	reply := h.create(ctx, statement, smaller)
	if reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || !strings.Contains(reply.GetError(), workercheck.ErrGrantUsed.Error()) {
		t.Errorf("the statement with a smaller VM = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) || h.recorded() != 1 {
		t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
	}
}

// What the checks and the machine wrote down of a create outlasts the
// machine's agent: asked again after a restart it is answered what it was
// and makes nothing, and its VM is first started once.
func TestACreateIsAnsweredAgainAfterARestart(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	h.restart()
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.create(ctx, statement, createCall("op-after", 2)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() || h.recorded() != 1 {
		t.Errorf("the create asked again after a restart = %v, and the checks record generation %d", reply, h.recorded())
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
		t.Errorf("the first boot after a restart = %v", reply)
	}
	h.restart()
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the first boot asked again after a restart = %v", reply)
	}
	key := teamA + "-run-1"
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// The answer to a first boot outlives the day this machine keeps every
// answer for. Asked again by its controller after a restart, more than a
// day after the create, the boot is answered what it was and starts
// nothing, at that start and the next. The VM has started: another first
// boot of it is still refused.
func TestAFirstBootIsAnsweredAgainLongAfterItsCreate(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
		t.Fatalf("the first boot = %v", reply)
	}
	key := teamA + "-run-1"
	for start := 1; start <= 2; start++ {
		h.restartAged(teamA, 25*time.Hour)
		ctx, _ = h.on(teamA, firstOfA)
		if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("start %d: the first boot asked again long after its create = %v", start, reply)
		}
		if reply := h.boot(ctx, bootCall("op-boot-new-"+strconv.Itoa(start), 3+int64(start))); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil {
			t.Errorf("start %d: another first boot of a VM that has started = %v", start, reply)
		}
		if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
			t.Errorf("start %d: the engine was asked %v", start, got)
		}
	}
}

// A create the machine's agent stopped in the middle of may have made its
// VM. Its generation stays used: asked again it is answered as cut short
// and is not made again, and the VM it left half made is not started.
func TestACreateCutShortIsNotMadeAgain(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	reached, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h.yard.making = func() {
		close(reached)
		<-release
	}
	cut := h.service
	go func() {
		defer close(returned)
		_, _ = cut.Create(ctx, statement, createCall("op-create", 2))
	}()
	t.Cleanup(func() {
		close(release)
		<-returned
	})
	<-reached
	h.restart()

	ctx, _ = h.on(teamA, firstOfA)
	reply := h.create(ctx, statement, createCall("op-after", 4))
	if reply.GetStatus() != hostcall.StatusInterrupted || !reply.GetRepeat() || reply.GetError() == "" {
		t.Errorf("the create asked again after it was cut short = %v", reply)
	}
	if reply = h.boot(ctx, bootCall("op-boot", 5)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("the first boot of a VM left half made = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) || h.recorded() != 1 {
		t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
	}
}

// A create asks whether it still stands when its turn to make the VM has
// come, not when it was sent. One that does not is refused, makes nothing
// and stays written down: asked again it is refused again.
func TestACreateThatNoLongerStandsAtItsTurnMakesNothing(t *testing.T) {
	for name, change := range map[string]func(h *lot, l *workercheck.Link){
		"its team is withdrawn": func(h *lot, _ *workercheck.Link) {
			if err := h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
				h.t.Errorf("the change: %v", err)
			}
		},
		"its team's order is replaced": func(h *lot, _ *workercheck.Link) {
			if err := h.assign(h.s, teamA, 3, 2); err != nil {
				h.t.Errorf("the change: %v", err)
			}
		},
		"its statement's time to start has passed": func(h *lot, _ *workercheck.Link) {
			h.clock = h.now.Add(placementv1.Life + signed.ClockTolerance + time.Second)
		},
		"the machine takes no new VM": func(h *lot, _ *workercheck.Link) {
			h.s.LocalReady(false)
		},
		"its link has ended": func(h *lot, l *workercheck.Link) {
			h.s.CloseLink(l)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newLot(t, true)
			ctx, l := h.on(teamA, firstOfA)
			again, _ := h.on(teamA, firstOfA)
			statement := h.stated(teamA, firstOfA, nil)
			// The admit passes the gate first, then the create.
			h.entering = func(entered int) {
				if entered == 2 {
					change(h, l)
				}
			}
			reply := h.create(ctx, statement, createCall("op-create", 2))
			if reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil {
				t.Errorf("the create = %v", reply)
			}
			// The link it is asked again on may have ended with the change.
			if asked, err := h.service.Create(again, statement, createCall("op-again", 4)); err == nil && asked.GetStatus() != hostcall.StatusRefused {
				t.Errorf("the create asked again = %v", asked)
			}
			if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 {
				t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
			}
		})
	}
}

// A first boot asks whether its create still stands when its turn to start
// the VM has come. One that does not starts nothing. The VM is still as it
// was made, so it starts once what refused the boot is over.
func TestAFirstBootThatNoLongerStandsAtItsTurnStartsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		change func(h *lot) error
		// undo, when set, puts back what change took.
		undo func(h *lot)
	}{
		"its team is withdrawn":        {change: func(h *lot) error { return h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2) }},
		"its team's order is replaced": {change: func(h *lot) error { return h.assign(h.s, teamA, 3, 2) }},
		"the VM's end has come": {change: func(h *lot) error {
			h.clock = h.now.Add(time.Hour)
			return nil
		}},
		"the machine takes no new VM": {
			change: func(h *lot) error {
				h.s.LocalReady(false)
				return nil
			},
			undo: func(h *lot) { h.s.LocalReady(true) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newLot(t, true)
			ctx, _ := h.on(teamA, firstOfA)
			if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("the create = %v", reply)
			}
			// The admit and the create passed the gate; the boot is third.
			h.entering = func(entered int) {
				if entered == 3 {
					if err := c.change(h); err != nil {
						t.Errorf("the change: %v", err)
					}
				}
			}
			key := teamA + "-run-1"
			reply := h.boot(ctx, bootCall("op-boot", 3))
			if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
				t.Errorf("the first boot = %v", reply)
			}
			if got := h.yard.did(); !slices.Equal(got, []string{"create " + key}) {
				t.Fatalf("the engine was asked %v", got)
			}
			if c.undo == nil {
				return
			}
			c.undo(h)
			if reply = h.boot(ctx, bootCall("op-boot-2", 4)); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
				t.Errorf("the first boot once the machine takes a new VM = %v", reply)
			}
			if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
				t.Errorf("the engine was asked %v", got)
			}
		})
	}
}

// A first boot starts only the VM of the link's own controller, at the
// generation the checks and the machine record, that was made under a
// serve order. A session of another team, of the team's other controller
// and one nobody has are refused alike.
func TestAFirstBootStartsOnlyItsOwnControllersVM(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	nobody := bootCall("op-boot", 3)
	nobody.RunId = "run-7"
	for name, c := range map[string]struct {
		ctx  context.Context
		req  *hostpb.CallRequest
		want string
	}{
		"the team's other controller": {second, bootCall("op-boot", 3), "no such session"},
		"another team's controller":   {other, bootCall("op-boot", 3), "no such session"},
		"a session nobody has":        {ctx, nobody, "no such session"},
		"another generation":          {ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: "run-1", Generation: 2, Seq: 3, Op: "boot"}, "the session has no VM of generation 2 on this machine"},
		"a call with no ID":           {ctx, bootCall("", 3), "a first boot names its call, and is a boot"},
		"a call that is no boot":      {ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 3, Op: "stop"}, "a first boot names its call, and is a boot"},
	} {
		if reply := h.boot(c.ctx, c.req); reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != c.want || reply.GetState() != nil {
			t.Errorf("%s: the first boot = %v, want it refused with %q", name, reply, c.want)
		}
	}
	if _, err := h.service.FirstBoot(t.Context(), bootCall("op-boot", 3)); err == nil {
		t.Error("a first boot on no link was answered")
	}

	// A VM the checks did not admit under a serve order is not this path's.
	store := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}
	h.s.Close()
	if err := h.teams.Close(); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load()
	if err != nil || len(state.VMs) != 1 {
		t.Fatalf("the checks hold %+v, %v", state.VMs, err)
	}
	state.VMs[0].Admission.Under = string(signed.PlacementGrant)
	if err = store.Save(state); err != nil {
		t.Fatal(err)
	}
	h.open(true)
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("the first boot of a VM made under a grant = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
}

func (h *lot) recordBeforeCreate() string {
	h.t.Helper()
	_, l := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	s, err := placementv1.OpenStatement(statement, firstOfA.Public().(ed25519.PublicKey))
	if err != nil {
		h.t.Fatal(err)
	}
	// What Create has the checks write down for createCall, and no more.
	created, err := h.s.worker.CreateUnderOrder(l, statement, workercheck.Request{
		Session: "run-1", Kind: "session", Class: s.Class, Shape: s.Shape, EndsAt: s.EndBy.Time,
	}, h.clock)
	if err != nil || created.Repeat {
		h.t.Fatalf("the checks took the create as %+v, %v", created, err)
	}
	return statement
}

// A machine that stopped once the checks wrote a create down, before it
// took the create itself, has made nothing. The statement is used: sent
// again it is refused and makes nothing, under any call ID.
func TestACreateTheChecksHoldIsNotMadeAfterAStop(t *testing.T) {
	h := newLot(t, true)
	statement := h.recordBeforeCreate()
	h.restart()

	ctx, _ := h.on(teamA, firstOfA)
	for _, again := range []*hostpb.CallRequest{createCall("op-create", 2), createCall("op-again", 4)} {
		reply := h.create(ctx, statement, again)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil || !strings.Contains(reply.GetError(), "took no create of this VM") {
			t.Errorf("the create %s after the stop = %v", again.GetOpId(), reply)
		}
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 || h.entered != 0 {
		t.Errorf("the engine was asked %v, the checks record generation %d, and %d calls passed the gate", got, h.recorded(), h.entered)
	}
}

// A statement sent again with a VM that differs in what the checks do not
// weigh is not answered what its first VM was: it is refused and makes
// nothing, and the first VM asked again is still answered.
func TestAStatementSentAgainWithAnotherVMIsRefused(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	other := createCall("op-other", 4)
	other.Spec.Command = []string{"/bin/sh", "-c", "other"}
	if reply := h.create(ctx, statement, other); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil {
		t.Errorf("the statement with another command = %v", reply)
	}
	if reply := h.create(ctx, statement, createCall("op-again", 6)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the first VM asked again = %v", reply)
	}
	h.restart()
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.create(ctx, statement, other); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil {
		t.Errorf("the statement with another command after a restart = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) || h.recorded() != 1 {
		t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
	}
}

const laterCreate = "create0000000002"

// laterCall is a create Call of generation 2 of run-1, and laterStated the
// statement the controller of teamA that holds host signs for it.
func laterCall(id string) *hostpb.CallRequest {
	req := createCall(id, 2)
	req.Generation = 2
	return req
}

func (h *lot) laterStated(host ed25519.PrivateKey) string {
	return h.stated(teamA, host, func(s *placementv1.Statement) { s.Generation, s.CreateID = 2, laterCreate })
}

// A session that has a VM on the machine gets no later generation until
// that VM is removed, from its own controller or its team's other one. The
// checks keep their record of the VM, which stays its controller's to
// start, and the refusal gives nothing of it.
func TestASessionWithAVMGetsNoOtherGeneration(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	for _, c := range []struct {
		name string
		ctx  context.Context
		host ed25519.PrivateKey
	}{{"the team's other controller", second, secondOfA}, {"its own controller", ctx, firstOfA}} {
		reply := h.create(c.ctx, h.laterStated(c.host), laterCall("op-later"))
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil {
			t.Errorf("%s: the create of generation 2 = %v", c.name, reply)
		}
		record, err := h.s.worker.VM(l, "run-1")
		if err != nil || record.Generation != 1 || record.Grant != orderCreate {
			t.Fatalf("%s: after its create of generation 2 the checks record the VM's controller's session as %+v, %v", c.name, record, err)
		}
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() || reply.GetState().GetGeneration() != 1 {
		t.Errorf("the first boot of generation 1 = %v", reply)
	}
	key := teamA + "-run-1"
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// A create waits its turn behind an earlier create of its session that is
// still being carried out, and ends unanswered with its caller's time. It
// does not take the session's record from the VM that is being made.
func TestACreateWaitsBehindTheSessionsEarlierCreate(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	statement, later := h.stated(teamA, firstOfA, nil), h.laterStated(secondOfA)
	reached, release := make(chan struct{}), make(chan struct{})
	h.yard.making = func() {
		close(reached)
		<-release
	}
	type answer struct {
		reply *hostpb.CallReply
		err   error
	}
	first, asked := make(chan answer, 1), make(chan answer, 1)
	go func() {
		reply, err := h.service.Create(ctx, statement, createCall("op-create", 2))
		first <- answer{reply, err}
	}()
	<-reached
	waiting, cancel := context.WithTimeout(second, 200*time.Millisecond)
	defer cancel()
	go func() {
		reply, err := h.service.Create(waiting, later, laterCall("op-later"))
		asked <- answer{reply, err}
	}()
	select {
	case a := <-asked:
		if a.err == nil {
			t.Errorf("a create of generation 2 while generation 1 is being made = %v, want no answer", a.reply)
		}
	case <-time.After(10 * time.Second):
		t.Error("a create of generation 2 did not end with its caller's time while generation 1 was being made")
	}
	if record, err := h.s.worker.VM(l, "run-1"); err != nil || record.Generation != 1 || record.Grant != orderCreate {
		t.Errorf("while generation 1 is being made the checks record its controller's session as %+v, %v", record, err)
	}
	close(release)
	if a := <-first; a.err != nil || a.reply.GetStatus() != hostcall.StatusDone || a.reply.GetState().GetGeneration() != 1 {
		t.Errorf("the create of generation 1 = %v, %v", a.reply, a.err)
	}
	if reply := h.create(second, later, laterCall("op-later")); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
		t.Errorf("the create of generation 2 once generation 1 is made = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// A machine that stopped after its engine made a VM whole, before the
// create was answered, holds a whole VM of a create that was cut short.
// A first boot does not start it.
func TestAFirstBootStartsNoVMOfACreateCutShort(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	reached, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h.yard.making = func() {
		close(reached)
		<-release
	}
	cut := h.service
	go func() {
		defer close(returned)
		_, _ = cut.Create(ctx, statement, createCall("op-create", 2))
	}()
	<-reached
	h.restart()
	// The engine goes on to make the VM whole. The agent that asked it
	// has stopped, and wrote no answer down.
	close(release)
	<-returned

	key := teamA + "-run-1"
	if made, err := h.yard.State(t.Context(), key); err != nil || made.Partial || made.Boots != 0 {
		t.Fatalf("the VM is %+v, %v: want one made whole that has not started", made, err)
	}
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
		t.Errorf("the first boot of a whole VM whose create was cut short = %v", reply)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + key}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// limited hands the checks teamA's limits document numbered seq, with the
// operator's hold when hold is set.
func (h *lot) limited(seq uint64, hold *limitsv1.Hold) error {
	doc := checktest.Sign(limitsKey, signed.Limits, limitsv1.Document{
		Version: 1, MinReader: 1, Operator: testOperator, TeamID: teamA, Seq: seq,
		IssuedAt: signed.At(h.now.Add(-time.Minute)), NotAfter: signed.At(h.now.Add(time.Hour)),
		Limits: limitsv1.Limits{VCPUs: 8, MemoryBytes: 16 << 30}, Hold: hold,
	})
	return h.s.Options(fleetlink.Options{}).ApplyPolicy(h.t.Context(), testOperator, testCell, string(signed.Limits), doc, keys(limitsKey)(h.now), h.now)
}

// The operator's hold on a team, put on after the checks wrote its create
// down, stops the create at its turn and the first boot of a VM that was
// made. The VM is still as it was made, so it starts once the hold is
// lifted.
func TestAnOperatorsHoldStopsACreateAtItsTurnAndAFirstBoot(t *testing.T) {
	hold := &limitsv1.Hold{ReasonCode: "review"}
	key := teamA + "-run-1"
	t.Run("a create at its turn", func(t *testing.T) {
		h := newLot(t, true)
		ctx, _ := h.on(teamA, firstOfA)
		// The admit passes the gate first, then the create.
		h.entering = func(entered int) {
			if entered == 2 {
				if err := h.limited(2, hold); err != nil {
					t.Errorf("the hold: %v", err)
				}
			}
		}
		reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2))
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("the create = %v", reply)
		}
		if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 {
			t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
		}
	})
	t.Run("a first boot", func(t *testing.T) {
		h := newLot(t, true)
		ctx, _ := h.on(teamA, firstOfA)
		if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("the create = %v", reply)
		}
		if err := h.limited(2, hold); err != nil {
			t.Fatalf("the hold: %v", err)
		}
		if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("the first boot of a held team's VM = %v", reply)
		}
		if got := h.yard.did(); !slices.Equal(got, []string{"create " + key}) {
			t.Fatalf("the engine was asked %v", got)
		}
		if err := h.limited(3, nil); err != nil {
			t.Fatalf("the hold lifted: %v", err)
		}
		if reply := h.boot(ctx, bootCall("op-boot-2", 4)); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
			t.Errorf("the first boot once the hold is lifted = %v", reply)
		}
		if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
			t.Errorf("the engine was asked %v", got)
		}
	})
}

// A first boot the operator's hold refused leaves its VM as it was made.
// More than a day after the create and two restarts later, with the hold
// lifted, the controller's next first boot starts it, once.
func TestAFirstBootRefusedUnderAHoldStartsItsVMLongAfterItsCreate(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if err := h.limited(2, &limitsv1.Hold{ReasonCode: "review"}); err != nil {
		t.Fatalf("the hold: %v", err)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
		t.Fatalf("the first boot of a held team's VM = %v", reply)
	}
	for range 2 {
		h.restartAged(teamA, 25*time.Hour)
	}
	if err := h.limited(3, nil); err != nil {
		t.Fatalf("the hold lifted: %v", err)
	}
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.boot(ctx, bootCall("op-boot-2", 4)); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || !reply.GetState().GetBooted() {
		t.Errorf("the first boot once the hold is lifted, long after the create = %v", reply)
	}
	key := teamA + "-run-1"
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + key, "start " + key}) {
		t.Errorf("the engine was asked %v", got)
	}
}

// A create whose turn has come reads the time once it has waited for what
// it asks of the machine. A statement whose time to start passes during
// that wait makes nothing, though its VM's end has not come.
func TestACreateReadsTheTimeOnceItHasWaited(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	var mu sync.Mutex
	at := h.now
	h.service.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return at
	}
	// The admit passes the gate first, then the create. The session path
	// is kept busy from then until the statement's time to start is over.
	h.entering = func(entered int) {
		if entered != 2 {
			return
		}
		h.s.mu.Lock()
		go func() {
			time.Sleep(200 * time.Millisecond)
			mu.Lock()
			at = h.now.Add(placementv1.Life + signed.ClockTolerance + time.Second)
			mu.Unlock()
			h.s.mu.Unlock()
		}()
	}
	reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2))
	if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
		t.Errorf("the create = %v", reply)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 {
		t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
	}
}

// A create over its team's limits is refused with the class of the team's
// own limits, and nothing is written down or made.
func TestACreateOverItsTeamsLimitsIsRefusedWithTheTeamsClass(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	over := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.Shape.CPUMillis = 9000 })
	reply := h.create(ctx, over, createCall("op-create", 2))
	if reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != string(hostcall.ClassTeam) || reply.GetState() != nil {
		t.Errorf("a create of 9 CPUs for a team limited to 8 = %v, want it refused with class %q", reply, hostcall.ClassTeam)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 || h.entered != 0 {
		t.Errorf("the engine was asked %v, the checks record generation %d, and %d calls passed the gate", got, h.recorded(), h.entered)
	}
}

func TestSessionTimeLeftAcrossCreateRetry(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	h.clock = h.now.Add(time.Second)
	if reply := h.create(ctx, statement, createCall("op-again", 4)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Fatal(reply)
	}
	record, err := h.s.worker.VM(l, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range []time.Duration{time.Hour - time.Second, time.Nanosecond, 0, -time.Nanosecond} {
		h.clock = h.now.Add(time.Hour - left)
		if got := h.service.timeLeft(record); got != max(0, left) {
			t.Errorf("at %v remaining time = %v, want %v", h.clock, got, max(0, left))
		}
		for name, check := range map[string]func(*workercheck.Link, workercheck.VMRecord) error{"first boot": h.service.stands, "wake": h.service.wakes} {
			if err := check(l, record); (err == nil) != (left > 0) {
				t.Errorf("%s with %v left returned %v", name, left, err)
			}
		}
	}
}
