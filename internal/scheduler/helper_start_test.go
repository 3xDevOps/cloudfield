package scheduler

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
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
	unlinked []uint32
	// down reports a session whose VM does not run: its guest answers
	// nothing.
	down func(domain.RunID) bool
	// unbounded counts the lookups of a guest made with no deadline.
	unbounded atomic.Int32
}

func (f *fakeHelperVMs) HelperGuest(ctx context.Context, host domain.RunID) (HelperGuest, error) {
	if _, ok := ctx.Deadline(); !ok {
		f.unbounded.Add(1)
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
	f.links = links
	return nil
}
func (f *fakeHelperVMs) UnlinkHelperSockets(_ domain.RunID, ports []uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlinked = append(f.unlinked, ports...)
}
func (f *fakeHelperVMs) HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return runtime.ID("helper-of-" + string(host) + "-" + ref.Run)
}
func (f *fakeHelperVMs) StartHelperMain(_ context.Context, id runtime.ID, spec runtime.ExecSpec) error {
	f.mu.Lock()
	f.mains[id] = spec
	f.mu.Unlock()
	f.rt.mu.Lock()
	defer f.rt.mu.Unlock()
	f.rt.containers[id] = &fakeContainer{id: id, spec: runtime.Spec{Name: string(id), User: "1000:1000"}, state: "running", done: make(chan struct{})}
	return nil
}
func (f *fakeHelperVMs) ForgetHelper(runtime.ID) {}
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

func newHelperEnv(t *testing.T) (*testEnv, *acpRuntime, *fakeHelperVMs) {
	t.Helper()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
	})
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
	rt.mu.Lock()
	created, specs := rt.seq, append(slices.Clone(rt.specs), rt.bridges...)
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
	rt.mu.Lock()
	commit := slices.IndexFunc(rt.execRunCalls, func(c fakeExecCall) bool { return c.id == id && slices.Contains(c.argv, helperCommitScript) })
	_, session := rt.containers[runtime.ID("fc-1")]
	rt.mu.Unlock()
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

// A server that starts takes up no subsession beside a session again: it
// holds the helper still and ends the run as interrupted.
func TestAServerRestartInterruptsASubsessionBesideItsSession(t *testing.T) {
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
	rt.mu.Lock()
	execs := len(rt.execRunCalls)
	rt.mu.Unlock()
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(30 * time.Second):
		t.Fatal("recovery did not finish")
	}
	if got, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil || got.Status != domain.RunInterrupted {
		t.Fatalf("subsession after the restart = %+v, %v; want interrupted", got, getErr)
	}
	if got := vms.guest.made(); got[len(got)-1] != "quiesce" {
		t.Fatalf("guest calls = %v, want the helper held still last", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding {
		t.Fatalf("slot after the restart = %s, want it kept as one held still", slot.State)
	}
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || got.Status.Terminal() {
		t.Fatalf("session after the restart = %+v, %v; want it open", got, getErr)
	}
	if err = next.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := vms.guest.made(), []string{"quiesce", "quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls = %v, want the session's end to park and remove the helper the restart left", got)
	}
	rt.mu.Lock()
	ran := slices.ContainsFunc(rt.execRunCalls[execs:], func(c fakeExecCall) bool { return slices.Contains(c.argv, helperCommitScript) })
	rt.mu.Unlock()
	if ran {
		t.Fatal("a commit was started in a helper an earlier server left, whose environment this server does not hold")
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %s, want removed", slot.State)
	}
}

// The end of a session leaves behind the files a subsession an earlier
// server left had not committed, and says so on the subsession: no commit
// is started in its helper, and the end does not wait on them.
func TestASessionsEndLeavesBehindWhatAnEarlierServersSubsessionDidNotCommit(t *testing.T) {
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
	rt.mu.Lock()
	execs := len(rt.execRunCalls)
	rt.mu.Unlock()
	next := e.startNextACP(t)
	waitFor(t, "the subsession to end as interrupted", func() bool {
		got, getErr := e.db.GetRun(t.Context(), child.ID)
		return getErr == nil && got.Status == domain.RunInterrupted
	})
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

	if err = next.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := vms.guest.made(), []string{"quiesce", "park " + tree, "park-discard " + tree, "copy", "remove"}; !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls = %v, want the session's end to leave behind what the checkout cannot take", got)
	}
	rt.mu.Lock()
	ran := slices.ContainsFunc(rt.execRunCalls[execs:], func(c fakeExecCall) bool { return slices.Contains(c.argv, helperCommitScript) })
	rt.mu.Unlock()
	if ran {
		t.Fatal("a commit was started in a helper an earlier server left")
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %s, want removed", slot.State)
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "commit 0a1b2c3") || !strings.Contains(note, "files it had not committed, and commits its branch did not hold") {
		t.Fatalf("note on the subsession = %q, want it to name the commit and say what was not kept", note)
	}
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, getErr)
	}
}
