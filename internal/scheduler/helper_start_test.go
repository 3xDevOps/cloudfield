package scheduler

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeHelperVMs reaches one fake guest for every session. A helper's main
// process is a container of the fake runtime under the helper's ID, so the
// commands the scheduler starts for the helper are found by that ID.
type fakeHelperVMs struct {
	rt    *fakeRuntime
	guest *fakeHelperGuest

	mu       sync.Mutex
	mains    map[runtime.ID]runtime.ExecSpec
	links    map[uint32]string
	linked   int
	linkErr  error
	unlinked []uint32
	// address is what every helper's packets leave the VM under.
	address netip.Addr
	// forgetErr is what the next ForgetHelper answers, once.
	forgetErr error
	// down reports a session whose VM does not run: its guest answers
	// nothing.
	down func(domain.RunID) bool
	// unbounded counts the lookups of a guest made with no deadline.
	unbounded atomic.Int32
	// lookups counts every lookup of a guest.
	lookups atomic.Int32
	// silent is a guest that answers no lookup: one ends at its deadline,
	// and one without a deadline when its caller goes.
	silent atomic.Bool
	// valuesErr is what HelperValues answers, asked the environment and
	// the secret names it was last asked with, and secret the names each
	// helper's main process was started with.
	valuesErr error
	asked     [2][]string
	secret    map[runtime.ID][]string
}

func (f *fakeHelperVMs) HelperValues(_ domain.RunID, env, secret []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = [2][]string{env, secret}
	return f.valuesErr
}

func (f *fakeHelperVMs) HelperGuest(ctx context.Context, host domain.RunID) (HelperGuest, error) {
	f.lookups.Add(1)
	if _, ok := ctx.Deadline(); !ok {
		f.unbounded.Add(1)
	}
	if f.silent.Load() {
		if _, ok := ctx.Deadline(); !ok {
			<-ctx.Done()
		}
		return nil, status.Error(codes.DeadlineExceeded, "fake vm runtime: the guest did not answer")
	}
	if f.down != nil && f.down(host) {
		return nil, errors.New("fake vm runtime: the VM is not running")
	}
	return f.guest, nil
}
func (f *fakeHelperVMs) HelperGit(_ context.Context, host domain.RunID) (HelperGit, error) {
	if f.down != nil && f.down(host) {
		return nil, errors.New("fake vm runtime: the VM is not running")
	}
	return f.guest, nil
}
func (f *fakeHelperVMs) LinkHelperSockets(_ domain.RunID, links map[uint32]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.linkErr != nil {
		return f.linkErr
	}
	f.links = links
	f.linked++
	return nil
}
func (f *fakeHelperVMs) UnlinkHelperSockets(_ domain.RunID, ports []uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlinked = append(f.unlinked, ports...)
}
func (f *fakeHelperVMs) HelperAddress(context.Context, domain.RunID, domain.RunID) (netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.address, nil
}
func (f *fakeHelperVMs) HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return runtime.ID("helper-of-" + string(host) + "-" + ref.Run)
}
func (f *fakeHelperVMs) StartHelperMain(_ context.Context, id runtime.ID, spec runtime.ExecSpec, secret []string) error {
	f.mu.Lock()
	f.mains[id] = spec
	if f.secret == nil {
		f.secret = map[runtime.ID][]string{}
	}
	f.secret[id] = secret
	f.mu.Unlock()
	f.rt.mu.Lock()
	defer f.rt.mu.Unlock()
	f.rt.containers[id] = &fakeContainer{id: id, spec: runtime.Spec{Name: string(id), User: "1000:1000"}, state: "running", done: make(chan struct{})}
	return nil
}
func (f *fakeHelperVMs) HelperEnvKept(id runtime.ID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, kept := f.mains[id]
	return kept, nil
}
func (f *fakeHelperVMs) ForgetHelper(id runtime.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.forgetErr; err != nil {
		f.forgetErr = nil
		return err
	}
	delete(f.mains, id)
	return nil
}
func (f *fakeHelperVMs) HostFrozen(host domain.RunID) (bool, error) {
	c := f.rt.byName(string(host))
	if c == nil {
		return false, runtime.ErrNotFound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state == "paused", nil
}
func (f *fakeHelperVMs) HelperUser(context.Context, domain.RunID) (int, int, error) {
	return 1000, 1000, nil
}
func (f *fakeHelperVMs) HelperSockets(_ []runtime.Mount, ports []uint32) ([]guest.Socket, map[uint32]string, error) {
	return []guest.Socket{{Port: ports[0], Path: coordtransport.MountDir + "/coord3.sock"}}, map[uint32]string{ports[0]: "/host/coord3.sock"}, nil
}

func newHelperEnv(t *testing.T, opts ...func(*Config)) (*testEnv, *acpRuntime, *fakeHelperVMs) {
	t.Helper()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, rt := newACPEnv(t, append([]func(*Config){func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
	}}, opts...)...)
	vms.rt = rt.fakeRuntime
	return e, rt, vms
}

func (e *testEnv) slot(t *testing.T, run domain.RunID) *store.HelperSlot {
	t.Helper()
	slot, err := e.cfg.HelperSlots.GetHelperSlot(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return slot
}

// A subsession placed beside its session starts no sandbox: it takes a
// place in the session's VM, gets its own sockets, session directory and
// tree there, and its agent runs under a keeper as any Enhanced agent's
// does, the keeper as root and the agent as the session's user. Its end
// commits its tree and follows the guest's order.
func TestASubsessionStartsAndEndsBesideItsSession(t *testing.T) {
	t.Parallel()
	e, rt, vms := newHelperEnv(t)
	vms.address = netip.MustParseAddr("10.201.0.7")
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))

	tree := string(child.ID)
	if got, want := vms.guest.made(), []string{"start", "cut " + tree}; !slices.Equal(got, want) {
		t.Fatalf("guest calls = %v, want %v", got, want)
	}
	vms.guest.mu.Lock()
	spec := vms.guest.started[0]
	vms.guest.mu.Unlock()
	if want := (guest.HelperTree{Key: tree, ParentKey: string(parent.ID), Commit: child.BaseCommit, Branch: child.Branch}); len(spec.Trees) != 1 || spec.Trees[0] != want || child.Branch == "" {
		t.Errorf("trees = %+v, want %+v", spec.Trees, want)
	}
	if len(spec.Sockets) != 1 || spec.Sockets[0].Port < guest.HelperPortBase || spec.UID != 1000 || spec.Ref.Run != tree || spec.Ref.Incarnation == "" {
		t.Errorf("helper = %+v, want its own socket on a helper's port, the session's user and a life of its own", spec)
	}
	if spec.Address != vms.address {
		t.Errorf("the helper sends from %s, want the address the runtime gave it, %s", spec.Address, vms.address)
	}
	if slices.Contains(spec.Private, acpkeeper.SocketRoot) || !slices.Equal(spec.RootPrivate, []string{acpkeeper.SocketRoot}) {
		t.Errorf("private = %v, root's = %v: want the keeper's directory root's and not the agent's user's", spec.Private, spec.RootPrivate)
	}
	id := vms.HelperID(parent.ID, spec.Ref)
	vms.mu.Lock()
	main := vms.mains[id]
	vms.mu.Unlock()
	if !slices.Contains(main.Env, coordtransport.RunIDEnv+"="+tree) || len(main.Argv) == 0 {
		t.Errorf("main process = %+v, want one that names the subsession", main)
	}
	rt.fakeRuntime.mu.Lock()
	created := rt.seq
	rt.fakeRuntime.mu.Unlock()
	rt.mu.Lock()
	specs := append(slices.Clone(rt.specs), rt.bridges...)
	rt.mu.Unlock()
	if created != 1 {
		t.Errorf("%d sandboxes were created, want the session's alone", created)
	}
	if len(specs) != 4 {
		t.Fatalf("%d execs, want a keeper and its bridge for the session and for the subsession", len(specs))
	}
	for _, s := range specs {
		if s.User != "0" || s.Argv[0] != coordtransport.CLIPath || s.Argv[1] != acpkeeper.Command {
			t.Errorf("%v runs as %q, want the server's own program as root", s.Argv, s.User)
		}
		if at := slices.Index(s.Argv, "--user"); s.Argv[2] == "serve" && (at < 0 || s.Argv[at+1] == "" || s.Argv[at+1] == "0" || s.Argv[at+1] == "root") {
			t.Errorf("keeper %v starts its agent as root", s.Argv)
		}
	}
	sc, err := e.sched.readSidecar(child.ID)
	if err != nil || sc.ContainerID != string(id) || sc.AgentKeeper == nil || !strings.HasPrefix(sc.AgentKeeper.Socket, acpkeeper.SocketRoot+"/") {
		t.Fatalf("record = %+v, %v; want the helper's ID and a keeper under %s", sc, err, acpkeeper.SocketRoot)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || slot.Host != parent.ID {
		t.Fatalf("slot = %+v, want placed beside %s", slot, parent.ID)
	}
	e.sched.mu.Lock()
	hostAwake, helperAwake := heldAwakeLocked(e.sched.runs[parent.ID]), heldAwakeLocked(e.sched.runs[child.ID])
	e.sched.mu.Unlock()
	if hostAwake == "" || helperAwake == "" {
		t.Errorf("held awake: session %q, subsession %q; want both", hostAwake, helperAwake)
	}

	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := vms.guest.made()[2:], []string{"quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the end = %v, want %v", got, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the end = %s, want removed", slot.State)
	}
	rt.fakeRuntime.mu.Lock()
	commit := slices.IndexFunc(rt.execRunCalls, func(c fakeExecCall) bool { return c.id == id && slices.Contains(c.argv, helperCommitScript) })
	_, session := rt.containers[runtime.ID("fc-1")]
	rt.fakeRuntime.mu.Unlock()
	if commit < 0 {
		t.Error("the subsession's tree was not committed before its end")
	}
	if !session {
		t.Error("the session's sandbox was removed with its subsession")
	}
	e.sched.mu.Lock()
	hostAwake = heldAwakeLocked(e.sched.runs[parent.ID])
	e.sched.mu.Unlock()
	if strings.Contains(hostAwake, "subsession") {
		t.Errorf("the session is still held awake for a subsession that ended: %s", hostAwake)
	}
	if got, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil || !got.Status.Terminal() {
		t.Fatalf("subsession = %+v, %v; want ended", got, getErr)
	}
}

// A helper gets the files of its run's session directory under the path a
// session finds them at, and nothing else that is there.
func TestAHelperGetsTheFilesOfItsSessionDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "co-authors"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	files, err := helperFiles(dir)
	if want := []guest.HelperFile{{Path: coordtransport.MountDir + "/co-authors", Data: []byte("a\n")}}; err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("files = %+v, %v; want %+v", files, err, want)
	}
}

// A subsession starts beside its session only where the guest says, at
// the start itself, that it gives a helper directories of root's: the
// start asks nothing of a guest that does not, and takes no place.
func TestASubsessionStartsOnlyBesideAGuestThatKeepsRootsDirectories(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	vms.guest.mu.Lock()
	vms.guest.noKeepers = true
	vms.guest.mu.Unlock()
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err == nil || !strings.Contains(err.Error(), "no directory of root's") {
		t.Fatalf("launch = %v, want it refused for the guest", err)
	}
	if got := vms.guest.made(); len(got) != 0 {
		t.Fatalf("guest calls = %v, want none", got)
	}
	slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 0 {
		t.Fatalf("live slots = %+v, %v; want none", slots, err)
	}
}

// An agent that looks for its conversations inside a directory a helper
// gets its own of starts beside its session only where the guest says, at
// the start itself, that it shows the helper its layer's there: the start
// asks nothing of a guest that does not, and takes no place. A guest that
// does is told which directories.
func TestASubsessionStartsOnlyBesideAGuestThatShowsItsLayer(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t, func(cfg *Config) {
		cfg.Harnesses["omp"] = HarnessSpec{TUIArgs: []string{"fake-agent", "{task}"}, ACPArgs: []string{"acp-mock"}}
	})
	parent, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "lead the work", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, parent.ID)
	_, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err == nil || !strings.Contains(err.Error(), "shows a helper no directory of its layer") {
		t.Fatalf("launch = %v, want it refused for the guest", err)
	}
	if got := vms.guest.made(); len(got) != 0 {
		t.Fatalf("guest calls = %v, want none", got)
	}
	slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 0 {
		t.Fatalf("live slots = %+v, %v; want none", slots, err)
	}

	vms.guest.mu.Lock()
	vms.guest.shown = true
	vms.guest.mu.Unlock()
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	vms.guest.mu.Lock()
	started := slices.Clone(vms.guest.started)
	vms.guest.mu.Unlock()
	e.sched.mu.Lock()
	home := e.sched.runs[parent.ID].home
	e.sched.mu.Unlock()
	want := []guest.HelperShown{
		{Dir: filepath.Join(home, ".omp/plugins"), At: filepath.Join(home, ".local/share/omp/plugins")},
		{Dir: filepath.Join(home, ".omp/agent/sessions"), At: filepath.Join(home, ".local/share/omp/sessions")},
		{Dir: filepath.Join(home, ".omp/agent/blobs"), At: filepath.Join(home, ".local/share/omp/blobs")},
	}
	if len(started) != 1 || !slices.Equal(started[0].Shown, want) {
		t.Fatalf("the guest started %+v, want one helper shown %+v", started, want)
	}
}

// A start that fails after the subsession took its place ends through the
// guest's order and leaves the place free.
func TestASubsessionThatDoesNotStartBesideItsSessionLeavesNoPlace(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	vms.guest.fail = func(call string, _ int) error {
		if strings.HasPrefix(call, "cut ") {
			return errors.New("guest: the checkout has that branch at another commit")
		}
		return nil
	}
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err == nil || !strings.Contains(err.Error(), "another commit") {
		t.Fatalf("launch = %v, want the guest's refusal", err)
	}
	slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 0 {
		t.Fatalf("live slots = %+v, %v; want none", slots, err)
	}
	if got := vms.guest.made(); !slices.Contains(got, "quiesce") || got[len(got)-1] != "remove" {
		t.Fatalf("guest calls = %v, want the helper quiesced and removed", got)
	}
	e.sched.mu.Lock()
	hostAwake := heldAwakeLocked(e.sched.runs[parent.ID])
	e.sched.mu.Unlock()
	if strings.Contains(hostAwake, "subsession") {
		t.Errorf("the session is held awake for a subsession that never started: %s", hostAwake)
	}
}

// A server that starts takes up a subsession beside its session where the
// last one left it: it links the helper's sockets again, reaches the agent
// its keeper kept, and counts the helper beside its session, so the
// session stays awake and the subsession's end parks its work.
func TestAServerRestartTakesUpASubsessionBesideItsSession(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	vms.mu.Lock()
	links, linked := vms.links, vms.linked
	vms.mu.Unlock()
	calls := len(vms.guest.made())

	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the subsession's agent to be reached again", func() bool { return next.acp.session(child.ID) != nil })
	checkHelperAwakeRuns(t, next, parent.ID, child.ID)
	if got, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the restart = %+v, %v; want it open", got, getErr)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the restart = %s, want placed", slot.State)
	}
	vms.mu.Lock()
	relinked, again := vms.links, vms.linked
	vms.mu.Unlock()
	if again != linked+1 || !maps.Equal(relinked, links) {
		t.Fatalf("sockets linked %d times as %v, want once more than %d and as before, %v", again, relinked, linked, links)
	}
	if got := vms.guest.made()[calls:]; !slices.Equal(got, []string{"thaw"}) {
		t.Fatalf("the restart made the guest calls %v, want a thaw alone: the helper stands", got)
	}
	next.mu.Lock()
	host, helper := next.runs[parent.ID], next.runs[child.ID]
	awake := heldAwakeLocked(host)
	beside := helper != nil && helper.helper != nil && helper.helper.host == parent.ID
	next.mu.Unlock()
	if !strings.Contains(awake, "subsession") || !beside {
		t.Fatalf("after the restart the session is held awake for %q and the subsession is beside it = %v; want both", awake, beside)
	}

	if err = next.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := vms.guest.made(), []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got[calls+1:], want) {
		t.Fatalf("guest calls of the subsession's end = %v, want %v", got[calls+1:], want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the subsession's end = %s, want removed", slot.State)
	}
	next.mu.Lock()
	awake = heldAwakeLocked(next.runs[parent.ID])
	next.mu.Unlock()
	if strings.Contains(awake, "subsession") {
		t.Fatalf("the session is still held awake for an ended subsession: %s", awake)
	}
}

// A subsession the starting server cannot take up ends as interrupted, by
// the end that parks its work and frees its place, and its session stays
// open.
func TestAServerRestartEndsASubsessionItCannotTakeUp(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	calls := len(vms.guest.made())
	vms.mu.Lock()
	vms.linkErr = errors.New("the port is taken")
	vms.mu.Unlock()

	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the subsession to end as interrupted", func() bool {
		got, getErr := e.db.GetRun(t.Context(), child.ID)
		return getErr == nil && got.Status == domain.RunInterrupted && e.slot(t, child.ID).State == store.HelperRemoved
	})
	if got, want := vms.guest.made(), []string{"thaw", "quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got[calls:], want) {
		t.Fatalf("guest calls after the restart = %v, want a thaw and the end's %v", got[calls:], want)
	}
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || got.Status.Terminal() {
		t.Fatalf("session after the restart = %+v, %v; want it open", got, getErr)
	}
	next.mu.Lock()
	awake := heldAwakeLocked(next.runs[parent.ID])
	next.mu.Unlock()
	if strings.Contains(awake, "subsession") {
		t.Fatalf("the session is held awake for a subsession that ended: %s", awake)
	}
}

// A start that failed and could not end its helper keeps the run's record
// as one that owes a removal. The retry of that removal ends the helper,
// in this server and in the next, and frees its place while its session
// runs on.
func TestAHelperAFailedStartLeftIsEndedByTheRetry(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		name := "same server"
		if restart {
			name = "next server"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms := newHelperEnv(t)
			parent := e.launchACP(t, "lead the work")
			vms.guest.fail = func(call string, made int) error {
				if strings.HasPrefix(call, "cut ") || call == "remove" && made == 0 {
					return errors.New("guest: not now")
				}
				return nil
			}
			if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID}); err == nil {
				t.Fatal("launch succeeded, want the guest's refusal")
			}
			slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
			if err != nil || len(slots) != 1 {
				t.Fatalf("live slots = %+v, %v; want the one the failed end left", slots, err)
			}
			child := slots[0].Run
			if restart {
				// The next server takes the record up with its end due, and
				// starts that end at a poll.
				if err = e.sched.Close(); err != nil {
					t.Fatal(err)
				}
				e.startNextACP(t).drainOne(t.Context())
			} else {
				e.sched.mu.Lock()
				entry := e.sched.runs[child]
				e.sched.mu.Unlock()
				e.sched.retryDestroyPending(t.Context(), entry)
			}
			waitFor(t, "the helper's place to be free", func() bool { return e.slot(t, child).State == store.HelperRemoved })
			if got := vms.guest.made(); got[len(got)-1] != "remove" {
				t.Fatalf("guest calls = %v, want the helper removed last", got)
			}
			if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || got.Status.Terminal() {
				t.Fatalf("session = %+v, %v; want it open", got, getErr)
			}
		})
	}
}

// A helper that a server from before its environment and sockets were
// stored placed is not taken up: the starting server starts no process of
// the subsession and ends it as interrupted. Only where the VM's record
// holds the helper's environment does that end commit its tree, by a
// process in the helper; where it does not, nothing is started in it and
// the end parks what it had committed.
func TestAServerRestartEndsAHelperAnEarlierServerPlaced(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		commits bool
		strip   func(sc *sidecar, vms *fakeHelperVMs, id runtime.ID)
	}{
		{name: "no record of its host or sockets", commits: true, strip: func(sc *sidecar, _ *fakeHelperVMs, _ runtime.ID) { sc.HelperHost, sc.HelperLinks = "", nil }},
		{name: "no environment kept", strip: func(_ *sidecar, vms *fakeHelperVMs, id runtime.ID) {
			vms.mu.Lock()
			delete(vms.mains, id)
			vms.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms := newHelperEnv(t)
			parent := e.launchACP(t, "lead the work")
			child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			e.opened(t, child.ID)
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(child.ID)
			if err != nil {
				t.Fatal(err)
			}
			id := runtime.ID(sc.ContainerID)
			tc.strip(&sc, vms, id)
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			calls := len(vms.guest.made())
			// A bridge names the keeper's socket it attaches to.
			commands := func() int {
				rt.mu.Lock()
				defer rt.mu.Unlock()
				n := len(rt.specs)
				for _, bridge := range rt.bridges {
					if bridge.Argv[3] == sc.AgentKeeper.Socket {
						n++
					}
				}
				return n
			}
			execs := commands()

			e.startNextACP(t)
			waitFor(t, "the subsession to end as interrupted", func() bool {
				got, getErr := e.db.GetRun(t.Context(), child.ID)
				return getErr == nil && got.Status == domain.RunInterrupted && e.slot(t, child.ID).State == store.HelperRemoved
			})
			want := []string{"quiesce", "park " + string(child.ID), "copy", "remove"}
			if tc.commits {
				want = append([]string{"thaw"}, want...)
			}
			if got := vms.guest.made(); !slices.Equal(got[calls:], want) {
				t.Fatalf("guest calls after the restart = %v, want the end's %v", got[calls:], want)
			}
			started := commands() - execs
			rt.fakeRuntime.mu.Lock()
			ran := slices.ContainsFunc(rt.execRunCalls, func(c fakeExecCall) bool { return c.id == id })
			other := slices.ContainsFunc(rt.execRunCalls, func(c fakeExecCall) bool { return c.id == id && !slices.Contains(c.argv, helperCommitScript) })
			rt.fakeRuntime.mu.Unlock()
			if started != 0 || ran != tc.commits || other {
				t.Fatalf("after the restart %d commands were started for the subsession, one ran in its helper = %v and one other than the commit = %v; want none started and a commit = %v", started, ran, other, tc.commits)
			}
			if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || got.Status.Terminal() {
				t.Fatalf("session after the restart = %+v, %v; want it open", got, getErr)
			}
		})
	}
}

// A helper whose launch the last server did not finish has no record. The
// starting server frees its place and leaves behind a tree the checkout
// cannot take, whether or not its main process had started: no subsession
// worked in it.
func TestAServerRestartEndsAHelperWhoseLaunchDidNotFinish(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ran  bool
	}{
		{name: "no process ran"},
		{name: "its main process ran", ran: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms := newHelperEnv(t)
			parent := e.launchACP(t, "lead the work")
			child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			e.opened(t, child.ID)
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			slot := e.slot(t, child.ID)
			if err = e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, slot.Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced); err != nil {
				t.Fatal(err)
			}
			if err = os.Remove(e.sched.sidecarPath(child.ID)); err != nil {
				t.Fatal(err)
			}
			if !tc.ran {
				rt.fakeRuntime.mu.Lock()
				delete(rt.containers, vms.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID)}))
				rt.fakeRuntime.mu.Unlock()
			}
			// The session's checkout does not take the tree.
			vms.guest.fail = func(call string, _ int) error {
				if call == "park "+string(child.ID) {
					return status.Error(codes.FailedPrecondition, "the checkout moved")
				}
				return nil
			}
			calls := len(vms.guest.made())

			e.startNextACP(t)
			if got, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil || got.Status != domain.RunInterrupted {
				t.Fatalf("subsession after the restart = %+v, %v; want interrupted", got, getErr)
			}
			tree := string(child.ID)
			if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + tree, "park-discard " + tree, "copy", "remove"}; !slices.Equal(got, want) {
				t.Fatalf("guest calls after the restart = %v, want %v", got, want)
			}
			if got := e.slot(t, child.ID); got.State != store.HelperRemoved {
				t.Fatalf("slot after the restart = %s, want removed", got.State)
			}
		})
	}
}

// The end of a subsession whose helper has no environment in the VM's
// record, as one placed by a server from before the record held it,
// leaves behind the files it had not committed and says so on the
// subsession: no commit is started in its helper, and no end waits on
// them.
func TestAnEndLeavesBehindWhatAHelperWithNoEnvironmentDidNotCommit(t *testing.T) {
	t.Parallel()
	e, rt, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc, err := e.sched.readSidecar(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	vms.mu.Lock()
	delete(vms.mains, runtime.ID(sc.ContainerID))
	vms.mu.Unlock()
	rt.fakeRuntime.mu.Lock()
	execs := len(rt.execRunCalls)
	rt.fakeRuntime.mu.Unlock()
	tree := string(child.ID)
	vms.guest.mu.Lock()
	// The guest's reply to a discard that left the branch as it was.
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+tree {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)

	e.startNextACP(t)
	waitFor(t, "the subsession to end as interrupted", func() bool {
		got, getErr := e.db.GetRun(t.Context(), child.ID)
		return getErr == nil && got.Status == domain.RunInterrupted && e.slot(t, child.ID).State == store.HelperRemoved
	})
	if got, want := vms.guest.made(), []string{"quiesce", "park " + tree, "park-discard " + tree, "copy", "remove"}; !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls = %v, want the end to leave behind what the checkout cannot take", got)
	}
	rt.fakeRuntime.mu.Lock()
	ran := slices.ContainsFunc(rt.execRunCalls[execs:], func(c fakeExecCall) bool { return slices.Contains(c.argv, helperCommitScript) })
	rt.fakeRuntime.mu.Unlock()
	if ran {
		t.Fatal("a commit was started in a helper whose environment the VM's record does not hold")
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "commit 0a1b2c3") || !strings.Contains(note, "files it had not committed, and commits its branch did not hold") {
		t.Fatalf("note on the subsession = %q, want it to name the commit and say what was not kept", note)
	}
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want it open", got, getErr)
	}
}
