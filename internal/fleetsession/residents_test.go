package fleetsession

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// engine is a machine's VMs: it lists what it was given and writes down
// every other call.
type engine struct {
	mu    sync.Mutex
	vms   []vm.VM
	lists int
	calls []string
	// listErr, when set, fails List; unreadable fails State of its keys.
	listErr    error
	unreadable map[string]error
	// failing fails every call that changes a VM.
	failing error
	// removing, when set, is how the engine releases a VM.
	removing *removing
}

func (e *engine) did(call, key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, call+" "+key)
	return e.failing
}

func (e *engine) Create(_ context.Context, spec runtime.Spec) error {
	return e.did("create", spec.CreationKey)
}
func (e *engine) Start(_ context.Context, key string) error { return e.did("start", key) }
func (e *engine) Stop(_ context.Context, key string, _ time.Duration) error {
	return e.did("stop", key)
}
func (e *engine) End(_ context.Context, key string) error     { return e.did("end", key) }
func (e *engine) Save(_ context.Context, key string) error    { return e.did("save", key) }
func (e *engine) Restore(_ context.Context, key string) error { return e.did("restore", key) }
func (e *engine) Pause(_ context.Context, key string) error   { return e.did("pause", key) }
func (e *engine) Resume(_ context.Context, key string) error  { return e.did("resume", key) }
func (e *engine) Destroy(_ context.Context, key string) error { return e.did("destroy", key) }
func (e *engine) Freeze(key string) (bool, error)             { return true, e.did("freeze", key) }
func (e *engine) Thaw(key string) error                       { return e.did("thaw", key) }
func (e *engine) MemoryMiB(string) (int64, error)             { return 0, nil }

func (e *engine) State(_ context.Context, key string) (vm.VM, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.unreadable[key]; err != nil {
		return vm.VM{}, err
	}
	for _, v := range e.vms {
		if v.Key == key {
			return v, nil
		}
	}
	return vm.VM{}, runtime.ErrNotFound
}

func (e *engine) List(context.Context) ([]vm.VM, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lists++
	return slices.Clone(e.vms), e.listErr
}

// reached is how often the machine's VMs were listed, and every other
// call on them.
func (e *engine) reached() (int, []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lists, slices.Clone(e.calls)
}

// lists is the machine's egress lists: each one set, as the VM's key and
// generation.
type lists struct {
	mu  sync.Mutex
	set []string
}

func (l *lists) Set(req *hostpb.EgressRequest) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set = append(l.set, fmt.Sprintf("%s@%d", req.GetRunId(), req.GetGeneration()))
	return req.GetVersion(), nil
}

func (l *lists) Remove(string) {}

func (l *lists) sets() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.set)
}

// group is the machine's group of every VM, frozen and fenced. asked is
// each action it was asked for.
type group struct {
	mu    sync.Mutex
	asked []string
	// held is the VM keys the operator holds, each at generation 2.
	held []string
}

func (g *group) Group(_ context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, req.GetAction())
	return &hostpb.GroupReply{Frozen: true, Fenced: true}, nil
}
func (g *group) Hold(string, int64, string) error    { return nil }
func (g *group) Release(string, int64, string) error { return nil }
func (g *group) Of(key string) (int64, []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if slices.Contains(g.held, key) {
		return 2, []string{"admin"}
	}
	return 0, nil
}
func (g *group) Operation(string, time.Duration) (func(), error) { return func() {}, nil }

func (g *group) actions() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked)
}

// resident is a VM as the checks record it and as the machine holds it:
// made by the controller that holds host, at generation by the checks'
// record and at onMachine by the machine's.
type resident struct {
	team       string
	session    string
	host       ed25519.PrivateKey
	generation int64
	onMachine  int64
}

// house is a machine with residents of two teams and three controllers.
type house struct {
	*bench
	s       *Sessions
	engine  *engine
	egress  *lists
	group   *group
	teams   *hostvm.Teams
	service *Residents
}

var (
	firstOfA  = testKey(11)
	secondOfA = testKey(12)
	onlyOfB   = testKey(13)
)

// newHouse starts a session path over what the checks and the machine
// were left holding: the residents, and a VM that is no team's.
func newHouse(t *testing.T) *house {
	t.Helper()
	residents := []resident{
		{teamA, "run-1", firstOfA, 2, 2},
		{teamA, "run-4", firstOfA, 2, 3},
		{teamA, "Run/5", firstOfA, 1, 1},
		{teamA, "run-2", secondOfA, 5, 5},
		{teamB, "run-1", onlyOfB, 2, 2},
		{teamB, "run-3", onlyOfB, 1, 1},
	}
	h := &house{bench: newBench(t), engine: &engine{vms: []vm.VM{{Key: "run-9", Booted: true}}}, egress: &lists{}, group: &group{}}
	h.twoTeams(h.start())

	store := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	onMachine := map[string]map[string]int64{teamA: {}, teamB: {}}
	for _, r := range residents {
		state.VMs = append(state.VMs, workercheck.VMRecord{
			Team: r.team, Session: r.session, Controller: encodeKey(r.host.Public().(ed25519.PublicKey)), Generation: r.generation,
		})
		onMachine[r.team][r.session] = r.onMachine
		h.engine.vms = append(h.engine.vms, vm.VM{
			Key: r.team + "-" + r.session, Booted: true, Env: []string{"TOKEN=value", "PLAIN=" + r.team}, SecretEnv: []string{"TOKEN"},
		})
	}
	if err = store.Save(state); err != nil {
		t.Fatal(err)
	}
	for team, generations := range onMachine {
		dir := filepath.Join(h.dir, "teams", team, "host")
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		data, marshalErr := json.Marshal(generations)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = os.WriteFile(filepath.Join(dir, "generations.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	h.open()
	return h
}

// open starts the session path and the machine's service over what the
// machine holds.
func (h *house) open() {
	h.t.Helper()
	h.s = h.start()
	h.teams = hostvm.NewTeams(h.engine, h.egress, h.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, h.dir, h.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	teams := h.teams
	h.t.Cleanup(func() { _ = teams.Close() })
	h.service = h.s.Residents(h.teams)
}

// machineGeneration writes generation as the machine's record of the VM
// of session run of team, for a service opened after it.
func (h *house) machineGeneration(team, run string, generation int64) {
	h.t.Helper()
	path := filepath.Join(h.dir, "teams", team, "host", "generations.json")
	data, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	generations := map[string]int64{}
	if err = json.Unmarshal(data, &generations); err != nil {
		h.t.Fatal(err)
	}
	generations[run] = generation
	if data, err = json.Marshal(generations); err != nil {
		h.t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// restart stops the machine's agent and starts it again over the checks'
// records as edit leaves them.
func (h *house) restart(edit func(record *workercheck.VMRecord)) {
	h.t.Helper()
	h.s.Close()
	if err := h.teams.Close(); err != nil {
		h.t.Fatal(err)
	}
	store := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}
	state, err := store.Load()
	if err != nil {
		h.t.Fatal(err)
	}
	for i := range state.VMs {
		edit(&state.VMs[i])
	}
	if err = store.Save(state); err != nil {
		h.t.Fatal(err)
	}
	h.open()
}

// on is the context of a call on a new link of the controller of team that
// holds host.
func (h *house) on(team string, host ed25519.PrivateKey) (context.Context, *workercheck.Link) {
	h.t.Helper()
	l, _, err := h.connect(h.s, team, 3, host)
	if err != nil {
		h.t.Fatal(err)
	}
	return WithLink(h.t.Context(), l), l
}

// listed is each VM of reply as its session and generation.
func listed(reply *hostpb.ListReply) []string {
	var vms []string
	for _, v := range reply.GetVms() {
		vms = append(vms, fmt.Sprintf("%s@%d", v.GetRunId(), v.GetGeneration()))
	}
	slices.Sort(vms)
	return vms
}

// A controller lists the VMs the checks record as its own, at the
// generation they record, and nothing of the machine: not its team's
// other controller's, not another team's under the same session ID, and
// not the machine's group.
func TestAControllerListsOnlyItsOwnVMs(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	other, _ := h.on(teamB, onlyOfB)

	// The team's service alone answers for the whole team and the group.
	whole, err := h.teams.List(first, &hostpb.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := listed(whole); !slices.Equal(got, []string{"run-1@2", "run-2@5", "run-4@3"}) || !whole.GetGroupFrozen() || !whole.GetFenced() {
		t.Fatalf("the team's service lists %v, group frozen %t, fenced %t", got, whole.GetGroupFrozen(), whole.GetFenced())
	}

	for _, c := range []struct {
		name string
		ctx  context.Context
		want []string
	}{
		{"team A's first controller", first, []string{"run-1@2"}},
		{"team A's second controller", second, []string{"run-2@5"}},
		{"team B's controller", other, []string{"run-1@2", "run-3@1"}},
	} {
		reply, listErr := h.service.List(c.ctx, &hostpb.ListRequest{})
		if listErr != nil {
			t.Fatalf("%s: %v", c.name, listErr)
		}
		if got := listed(reply); !slices.Equal(got, c.want) {
			t.Errorf("%s lists %v, want %v", c.name, got, c.want)
		}
		if reply.GetGroupFrozen() || reply.GetFenced() {
			t.Errorf("%s is told of the machine's group: frozen %t, fenced %t", c.name, reply.GetGroupFrozen(), reply.GetFenced())
		}
		for _, v := range reply.GetVms() {
			if !slices.Contains(v.GetEnv(), "TOKEN") || slices.Contains(v.GetEnv(), "TOKEN=value") {
				t.Errorf("%s is listed the environment %v of %s", c.name, v.GetEnv(), v.GetRunId())
			}
		}
	}
}

// An egress list is set for a controller's own VM at the generation the
// checks and the machine both record. Two teams set one for the same
// session ID and generation, each for its own VM.
func TestAnEgressListIsSetForAControllersOwnGeneration(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)

	for _, ctx := range []context.Context{first, other} {
		if _, err := h.service.Egress(ctx, &hostpb.EgressRequest{RunId: "run-1", Generation: 2, Hosts: []string{"example.test"}}); err != nil {
			t.Fatalf("an egress list for a controller's own VM: %v", err)
		}
	}
	want := []string{teamA + "-run-1@2", teamB + "-run-1@2"}
	if got := h.egress.sets(); !slices.Equal(got, want) {
		t.Fatalf("the machine set the egress lists %v, want %v", got, want)
	}

	for _, c := range []struct {
		name       string
		session    string
		generation int64
	}{
		{"an earlier generation", "run-1", 1},
		{"a later generation", "run-1", 3},
		{"no generation", "run-1", 0},
		{"the generation of the checks alone", "run-4", 2},
		{"the generation of the machine alone", "run-4", 3},
	} {
		if _, err := h.service.Egress(first, &hostpb.EgressRequest{RunId: c.session, Generation: c.generation}); err == nil {
			t.Errorf("an egress list was set for %s of %s", c.name, c.session)
		}
	}

	// Another's session and nobody's are refused alike.
	var refusals []string
	for _, c := range []struct {
		name       string
		session    string
		generation int64
	}{
		{"the team's other controller's session", "run-2", 5},
		{"another team's session", "run-3", 1},
		{"nobody's session", "run-7", 1},
		{"no session ID", "RUN 7", 1},
	} {
		_, err := h.service.Egress(first, &hostpb.EgressRequest{RunId: c.session, Generation: c.generation})
		if status.Code(err) != codes.NotFound {
			t.Errorf("an egress list for %s: %v", c.name, err)
		}
		refusals = append(refusals, fmt.Sprint(err))
	}
	if len(slices.Compact(slices.Clone(refusals))) != 1 {
		t.Errorf("another's session and nobody's are refused apart: %q", refusals)
	}
	if got := h.egress.sets(); !slices.Equal(got, want) {
		t.Errorf("a refused egress list reached the machine: %v", got)
	}
}

// No call makes, ends or holds a VM yet, a controller's own included, and
// the machine's group is no controller's. A boot is taken only for a VM
// that started before and is stopped, as its own tests show.
func TestNoControllerMakesOrEndsAVMOrChangesTheGroup(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	if _, err := h.service.List(first, &hostpb.ListRequest{}); err != nil {
		t.Fatal(err)
	}
	asked := h.group.actions()

	for _, op := range []string{"admit", "create", "end", "save", "restore", "hold", "release", "destroy", "start", ""} {
		reply, err := h.service.Call(first, &hostpb.CallRequest{OpId: "op-" + op, RunId: "run-1", Generation: 2, Seq: 1, Op: op})
		if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetOpId() != "op-"+op || reply.GetState() != nil {
			t.Errorf("the call %q on a controller's own VM: %v, %v", op, reply, err)
		}
	}
	for _, action := range []string{"freeze", "thaw", "state"} {
		if reply, err := h.service.Group(first, &hostpb.GroupRequest{Action: action}); status.Code(err) != codes.Unimplemented {
			t.Errorf("the group, asked to %s: %v, %v", action, reply, err)
		}
	}
	if _, calls := h.engine.reached(); len(calls) != 0 {
		t.Errorf("the calls reached the machine's VMs: %v", calls)
	}
	if got := h.group.actions(); !slices.Equal(got, asked) {
		t.Errorf("the machine's group was asked %v, before the calls %v", got, asked)
	}
}

// A call on no link, on a denied link, on a closed one and after the
// shutdown reaches nothing of the machine.
func TestACallOnNoOpenLinkReachesNothing(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	other, closed := h.on(teamB, onlyOfB)
	last, _ := h.on(teamB, onlyOfB)
	if err := h.deny(h.s, 1, firstOfA); err != nil {
		t.Fatal(err)
	}
	h.s.CloseLink(closed)

	nothing := func(name string, ctx context.Context) {
		t.Helper()
		listed, _ := h.engine.reached()
		asked := h.group.actions()
		_, callErr := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-1", RunId: "run-1", Generation: 2, Seq: 1, Op: "stop"})
		_, egressErr := h.service.Egress(ctx, &hostpb.EgressRequest{RunId: "run-1", Generation: 2})
		_, listErr := h.service.List(ctx, &hostpb.ListRequest{})
		_, groupErr := h.service.Group(ctx, &hostpb.GroupRequest{Action: "state"})
		for _, err := range []error{callErr, egressErr, listErr, groupErr} {
			if status.Code(err) != codes.PermissionDenied {
				t.Errorf("a call on %s: %v", name, err)
			}
		}
		if after, calls := h.engine.reached(); after != listed || len(calls) != 0 || len(h.egress.sets()) != 0 || !slices.Equal(h.group.actions(), asked) {
			t.Errorf("a call on %s reached the machine: %d lists, calls %v, egress lists %v, group %v", name, after-listed, calls, h.egress.sets(), h.group.actions())
		}
	}
	nothing("no link", t.Context())
	nothing("a nil link", WithLink(t.Context(), nil))
	nothing("a link the checks did not open", WithLink(t.Context(), &workercheck.Link{Team: teamA, Controller: encodeKey(secondOfA.Public().(ed25519.PublicKey)), Epoch: 3}))
	nothing("a denied controller's link", first)
	nothing("a closed link", other)

	// The denied controller's team and the closed link's controller go on.
	if reply, err := h.service.List(second, &hostpb.ListRequest{}); err != nil || !slices.Equal(listed(reply), []string{"run-2@5"}) {
		t.Errorf("the denied controller's team lists %v, %v", listed(reply), err)
	}
	if reply, err := h.service.List(last, &hostpb.ListRequest{}); err != nil || !slices.Equal(listed(reply), []string{"run-1@2", "run-3@1"}) {
		t.Errorf("the closed link's controller lists %v on its other link, %v", listed(reply), err)
	}
	h.s.Close()
	nothing("a link after the shutdown", second)
}

// A list reads a controller's own VMs and nothing else of the machine:
// not its other VMs, whose folders it may be unable to read, and not its
// group. What it cannot read of a controller's own VM it says without the
// machine's reason.
func TestAListReadsOnlyAControllersOwnVMs(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	h.engine.mu.Lock()
	h.engine.listErr = fmt.Errorf("vm runtime: list VMs: %w", &os.PathError{Op: "open", Path: "/data/teams/" + teamB + "/vm", Err: os.ErrPermission})
	// Team A's run-4 is here at another generation than the checks record:
	// the list does not read it at all.
	h.engine.unreadable = map[string]error{
		teamA + "-run-4": os.ErrPermission,
		teamA + "-Run/5": errors.New("the machine was asked for a VM it cannot name"),
		teamB + "-run-3": fmt.Errorf("vm runtime: %w", &os.PathError{Op: "open", Path: "/data/teams/" + teamB + "/vm/run-3/vm.json", Err: os.ErrPermission}),
	}
	h.engine.mu.Unlock()

	reply, err := h.service.List(first, &hostpb.ListRequest{})
	if err != nil || !slices.Equal(listed(reply), []string{"run-1@2"}) {
		t.Errorf("team A's controller lists %v, %v", listed(reply), err)
	}
	if reply, err = h.service.List(other, &hostpb.ListRequest{}); err == nil || strings.Contains(err.Error(), "/data") || strings.Contains(err.Error(), "permission") {
		t.Errorf("team B's controller, one of whose VMs cannot be read, lists %v, %v", listed(reply), err)
	}
	if lists, _ := h.engine.reached(); lists != 0 {
		t.Errorf("the lists read the machine's VMs %d times", lists)
	}
	if asked := h.group.actions(); len(asked) != 0 {
		t.Errorf("the lists asked the machine's group %v", asked)
	}
}

// A team whose record of its VMs' generations the machine cannot read is
// told so alike by an egress list and by a list, without the machine's
// reason or its paths, and no egress list is set for it. The other team
// goes on.
func TestATeamTheMachineCannotOpenIsToldSoWithoutItsPaths(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	// A folder in the file's place cannot be read, whoever runs the test.
	generations := filepath.Join(h.dir, "teams", teamB, "host", "generations.json")
	if err := os.Remove(generations); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(generations, 0o700); err != nil {
		t.Fatal(err)
	}

	_, egressErr := h.service.Egress(other, &hostpb.EgressRequest{RunId: "run-1", Generation: 2, Hosts: []string{"example.test"}})
	_, listErr := h.service.List(other, &hostpb.ListRequest{})
	for name, err := range map[string]error{"an egress list": egressErr, "a list": listErr} {
		if status.Code(err) != codes.Unavailable {
			t.Errorf("%s for a team the machine cannot open: %v", name, err)
			continue
		}
		for _, told := range []string{h.dir, "generations", teamB, "directory"} {
			if strings.Contains(err.Error(), told) {
				t.Errorf("%s for a team the machine cannot open tells of %q: %v", name, told, err)
			}
		}
	}
	if fmt.Sprint(egressErr) != fmt.Sprint(listErr) {
		t.Errorf("an egress list is refused with %q and a list with %q", egressErr, listErr)
	}
	if got := h.egress.sets(); len(got) != 0 {
		t.Errorf("the machine set the egress lists %v for a team it cannot open", got)
	}

	if _, err := h.service.Egress(first, &hostpb.EgressRequest{RunId: "run-1", Generation: 2}); err != nil {
		t.Errorf("an egress list for the other team's own VM: %v", err)
	}
	if got, want := h.egress.sets(), []string{teamA + "-run-1@2"}; !slices.Equal(got, want) {
		t.Errorf("the machine set the egress lists %v, want %v", got, want)
	}
}
