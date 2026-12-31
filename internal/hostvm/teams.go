package hostvm

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Identity is the team of the link a call came on, as the link's own check
// established it. It never reads the request. An error, or a key that is
// not valid, refuses the call.
type Identity func(ctx context.Context) (teamkey.Key, error)

// maxKey is the longest creation key the VM engine takes.
const maxKey = 63

// Teams answers the Host calls of a machine that keeps each team's session
// VMs apart. A call reaches only what its link's team has here: the VM of
// session S of team K is the engine's K-S, so its unit is
// cloudfield-vm-K-S.service, and K's calls, answers and generations are in
// <data-dir>/teams/K/host. Two teams may use one session ID, one call ID
// and one generation. The machine's room is one admission, which every
// team's starts and every other VM share.
//
// A call acts on the VM of the generation it names and on no other: an
// end, a destroy or an egress list for another generation changes
// nothing. A list gives each secret variable as its name, with no "=" and
// no value.
type Teams struct {
	hostpb.UnimplementedHostServer
	identity Identity
	engine   Engine
	egress   Egress
	holds    Holds
	budget   *admission
	gate     func(key string) (leave func(), err error)
	dataDir  string
	now      func() time.Time

	mu     sync.Mutex
	closed bool
	disks  Disks
	// streams is what BindStreams gave, nil until then.
	streams Streams
	// stateDirs is set by BindStateDirs.
	stateDirs    bool
	environments environmentConfig
	draft        *workerSandboxes
	of           map[teamkey.Key]*Service
}

// NewTeams returns the service over engine, with dataDir the machine's
// data directory; holds may be nil. A team's journal is opened at its
// first call, so one team's unreadable journal refuses that team alone.
// gate is New's, shut for every team at once, and is given the engine's
// key of the VM.
func NewTeams(engine Engine, egress Egress, holds Holds, measure func() scheduler.MachineStatus, dataDir string, identity Identity, gate func(key string) (leave func(), err error)) *Teams {
	return &Teams{
		identity: identity, engine: engine, egress: egress, holds: holds, budget: newAdmission(measure, time.Now), gate: gate,
		dataDir: dataDir, now: time.Now, of: map[teamkey.Key]*Service{},
	}
}

// Reserve is Service.Reserve, in the room every team shares.
func (t *Teams) Reserve(memoryBytes int64) (release func(), err error) {
	return t.budget.reserve(uint64(memoryBytes))
}

// Close closes every team's journal; later calls are refused.
func (t *Teams) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	var first error
	for _, s := range t.of {
		if err := s.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// team is the Service of the team ctx's link speaks for.
func (t *Teams) team(ctx context.Context) (*Service, scope, error) {
	key, err := t.identity(ctx)
	if err != nil {
		return nil, scope{}, status.Errorf(codes.PermissionDenied, "this link speaks for no team: %v", err)
	}
	if !key.Valid() {
		return nil, scope{}, status.Errorf(codes.PermissionDenied, "this link speaks for no team: team key %q is not valid", key)
	}
	s, err := t.service(key)
	if err != nil {
		return nil, scope{}, err
	}
	return s, scope{key}, nil
}

// service is the Service of team key, which is valid, opened at its first
// use.
func (t *Teams) service(key teamkey.Key) (*Service, error) {
	sc := scope{key}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, status.Error(codes.Unavailable, "this machine's call service is closed")
	}
	if s := t.of[key]; s != nil {
		return s, nil
	}
	var holds Holds
	if t.holds != nil {
		holds = scopedHolds{sc, t.holds}
	}
	journal := filepath.Join(t.dataDir, "teams", key.String(), "host", "journal.jsonl")
	s, err := newService(scopedEngine{sc, t.engine, t}, scopedEgress{sc, t.egress}, holds, scopedRoom{sc, t.budget}, t.budget, journal, t.now(),
		func(run string) (func(), error) { return t.gate(sc.key(run)) }, true, t.bind(key))
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "team %s: %v", key, err)
	}
	s.unlisten, s.home = t.unbind(key), t.home(key)
	s.stateDirs = t.stateDirs
	s.environments = t.environments
	if t.draft != nil {
		bound := *t.draft
		bound.team, bound.own, bound.streams = key, filepath.Join(t.dataDir, "teams", key.String()), t.streams
		s.draft = &bound
	}
	t.of[key] = s
	return s, nil
}

func (t *Teams) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return nil, err
	}
	if !sc.fits(req.GetRunId()) {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: fmt.Sprintf("no session %q", req.GetRunId())}, nil
	}
	return s.Call(ctx, req)
}

func (t *Teams) Egress(ctx context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return nil, err
	}
	if !sc.fits(req.GetRunId()) {
		return nil, fmt.Errorf("no session %q", req.GetRunId())
	}
	return s.Egress(ctx, req)
}

func (t *Teams) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	s, _, err := t.team(ctx)
	if err != nil {
		return nil, err
	}
	return s.Group(ctx, req)
}

func (t *Teams) List(ctx context.Context, req *hostpb.ListRequest) (*hostpb.ListReply, error) {
	s, _, err := t.team(ctx)
	if err != nil {
		return nil, err
	}
	return s.List(ctx, req)
}

// Sessions is the VM of each session in generations that the team of
// ctx's link has here at exactly the generation given, as List gives it,
// in session order. It reads those VMs alone: no other VM of the machine,
// and not its group. A session with no VM here, or with one of another
// generation, is left out.
func (t *Teams) Sessions(ctx context.Context, generations map[string]int64) ([]*hostpb.VMState, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return nil, err
	}
	var vms []*hostpb.VMState
	for _, run := range slices.Sorted(maps.Keys(generations)) {
		// A VM of another generation is not read: reading may record what
		// the machine finds of it.
		if !sc.fits(run) || s.gens.get(run) != generations[run] {
			continue
		}
		v, err := s.engine.State(ctx, run)
		if errors.Is(err, runtime.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", run, err)
		}
		if st := s.listed(v); st.GetGeneration() == generations[run] {
			vms = append(vms, st)
		}
	}
	return vms, nil
}

// VMKey is the engine's key of the VM that session run of the team of
// ctx's link has here at exactly generation, and an error when it has none
// at that generation: Made says which it has.
func (t *Teams) VMKey(ctx context.Context, run string, generation int64) (string, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return "", err
	}
	none := fmt.Errorf("session %s has no VM of generation %d on this machine", run, generation)
	if !sc.fits(run) || generation < 1 {
		return "", none
	}
	made, err := s.made(ctx, run)
	if err != nil {
		return "", err
	}
	if made != generation {
		return "", none
	}
	return sc.key(run), nil
}

// Made is the generation of the VM this machine made for session run of
// the team of ctx's link and has not destroyed: zero when it has none. A
// create that made no VM leaves none, though its generation stays
// recorded; a VM that is being made, or was left half made, is its
// create's. A VM it holds with no generation recorded is an error.
//
// A VM that a Release took, with its removal not yet ended, is still the
// session's: Made answers its generation until Finish has ended the
// removal, so that nothing makes another VM for the session meanwhile.
// So is a VM that a Quarantine moved, until FinishQuarantine has ended
// the quarantine. VMKey answers for no such VM.
func (t *Teams) Made(ctx context.Context, run string) (int64, error) {
	s, sc, err := t.team(ctx)
	if err != nil {
		return 0, err
	}
	if !sc.fits(run) {
		return 0, fmt.Errorf("no session %q", run)
	}
	generation, err := s.made(ctx, run)
	if err != nil || generation != 0 {
		return generation, err
	}
	last, ok, err := s.removed.of(run)
	if err != nil {
		return 0, err
	}
	if ok && last.Marked && !last.Done {
		return last.Generation, nil
	}
	held, ok, err := s.quarantined.moved(run)
	if err != nil || !ok {
		return 0, err
	}
	return held.Generation, nil
}

// scope names what one team has on the machine. A team key holds no "-",
// so no team's names start with another's, and none starts with "run-" as
// the names of a machine that keeps no teams apart do.
type scope struct{ team teamkey.Key }

func (s scope) key(run string) string { return s.team.String() + "-" + run }

// WorkerSandboxes reports whether this worker accepts isolated terminals
// and Assistants under a create statement.
func (t *Teams) WorkerSandboxes() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.draft != nil
}

// StreamDir keeps the full Assistant ID in a shorter form so its Unix
// socket paths fit under the default worker data directory.
func StreamDir(run string) string {
	if kind, _ := vmkind.WorkerSandbox(run); kind == vmkind.Assistant {
		_, id, _ := strings.Cut(run, "-")
		raw, _ := hex.DecodeString(id)
		return "a-" + base64.RawURLEncoding.EncodeToString(raw)
	}
	return run
}

// StreamRun recovers the VM name from a stream directory on restart.
func StreamRun(dir string) string {
	if short, ok := strings.CutPrefix(dir, "a-"); ok {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(short)
		if err != nil || len(raw) != 16 {
			return ""
		}
		row, _ := vmkind.Of(vmkind.Assistant)
		return row.NamePrefix + hex.EncodeToString(raw)
	}
	return dir
}

// run returns the name from this team's VM key.
func (s scope) run(key string) (string, bool) {
	run, ok := strings.CutPrefix(key, s.team.String()+"-")
	return run, ok && s.fits(run)
}

// fits reports whether the engine can name this team's VM.
func (s scope) fits(run string) bool {
	_, sandbox := vmkind.WorkerSandbox(run)
	return (runPattern.MatchString(run) || vmkind.IsSignIn(run) || sandbox) && len(s.key(run)) <= maxKey
}

// scopedEngine is the engine as one team's Service drives it: every key it
// passes on is the team's, and it lists no other VM.
type scopedEngine struct {
	scope
	engine Engine
	teams  *Teams
}

func (e scopedEngine) Create(ctx context.Context, spec runtime.Spec) error {
	spec.CreationKey = e.key(spec.CreationKey)
	return e.engine.Create(ctx, spec)
}

func (e scopedEngine) Start(ctx context.Context, run string) error {
	if first, ok := ctx.Value(firstBootKey{}).(firstBoot); ok {
		leave, err := e.teams.gate(e.key(run))
		if err != nil {
			return refusal{err}
		}
		defer leave()
		if err = e.unstarted(ctx, run, first); err != nil {
			return refusal{err}
		}
	}
	if later, ok := ctx.Value(laterBootKey{}).(laterBoot); ok {
		leave, err := e.teams.gate(e.key(run))
		if err != nil {
			return refusal{err}
		}
		defer leave()
		if err = e.stopped(ctx, run, later); err != nil {
			return refusal{err}
		}
	}
	return e.engine.Start(ctx, e.key(run))
}

// stopped is why a later boot does not start run's VM now.
func (e scopedEngine) stopped(ctx context.Context, run string, later laterBoot) error {
	key := e.key(run)
	v, err := e.engine.State(ctx, key)
	switch {
	case err != nil:
		return fmt.Errorf("session %s has no VM this machine can read", run)
	case v.Partial || !v.Booted || !v.Exited || v.Booting || v.Saved || v.Paused || v.UnitActive:
		return fmt.Errorf("session %s has no VM that started before and is stopped", run)
	}
	if err = e.teams.budget.starting(key + "/" + strconv.FormatInt(later.generation, 10)); err != nil {
		return err
	}
	if e.teams.holds != nil {
		if generation, reasons := e.teams.holds.Of(key); generation == later.generation && len(reasons) > 0 {
			return fmt.Errorf("session %s is held (%s): it runs only once every hold is released", run, strings.Join(reasons, ", "))
		}
	}
	return later.still()
}

type laterBootKey struct{}

type laterBoot struct {
	generation int64
	still      func() error
}

// LaterBoot is ctx for a boot Call of a VM of generation that starts it
// only where it started before and is stopped now; a boot Call that names
// another generation is refused, and a VM that never started is a first
// boot's alone. The boot asks once it has waited its turn and the group's,
// just before it starts the VM: the machine's gate is open, and is held
// until the start has ended; the VM is whole, started before, exited, and
// is neither saved, paused nor running; the machine has room for one more
// start; the VM is not held; and, asked last, still returns nil. Any of
// them failing refuses the boot, which starts nothing.
func LaterBoot(ctx context.Context, generation int64, still func() error) context.Context {
	return context.WithValue(ctx, laterBootKey{}, laterBoot{generation, still})
}

// unstarted is why a first boot does not start run's VM now.
func (e scopedEngine) unstarted(ctx context.Context, run string, first firstBoot) error {
	key := e.key(run)
	v, err := e.engine.State(ctx, key)
	switch {
	case err != nil:
		return fmt.Errorf("session %s has no VM this machine can read", run)
	case v.Partial || v.Booted || v.Boots != 0 || v.Booting || v.Exited || v.Saved || v.UnitActive:
		return fmt.Errorf("session %s has no VM that was made and has never started", run)
	case first.end.IsZero() || !v.EndsAt.Equal(first.end):
		return fmt.Errorf("session %s has no VM that was made to end when its first boot says", run)
	}
	// The room is taken first, since the machine is measured for it: the
	// boot's release gives it back if what follows refuses the boot.
	if err = e.teams.budget.starting(key + "/" + strconv.FormatInt(first.generation, 10)); err != nil {
		return err
	}
	if e.teams.holds != nil {
		if generation, reasons := e.teams.holds.Of(key); generation == first.generation && len(reasons) > 0 {
			return fmt.Errorf("session %s is held (%s): it runs only once every hold is released", run, strings.Join(reasons, ", "))
		}
	}
	return first.still()
}

type firstBootKey struct{}

type firstBoot struct {
	generation int64
	end        time.Time
	still      func() error
}

// FirstBoot is ctx for a boot Call of a VM of generation that starts it
// only as its first start; a boot Call that names another generation is
// refused. The boot asks once it has waited its turn and
// the group's, just before it starts the VM: the machine's gate is open,
// and is held until the start has ended; the VM was made whole, to end at
// end, which is not zero, and has never started; the machine has room, counting once the room the VM's create
// still holds; the VM is not held; and, asked last, still returns nil.
// Any of them failing refuses the boot, which starts nothing.
func FirstBoot(ctx context.Context, generation int64, end time.Time, still func() error) context.Context {
	return context.WithValue(ctx, firstBootKey{}, firstBoot{generation, end, still})
}

func (e scopedEngine) Stop(ctx context.Context, run string, grace time.Duration) error {
	return e.engine.Stop(ctx, e.key(run), grace)
}

func (e scopedEngine) End(ctx context.Context, run string) error {
	return e.engine.End(ctx, e.key(run))
}

func (e scopedEngine) Save(ctx context.Context, run string) error {
	return e.engine.Save(ctx, e.key(run))
}

func (e scopedEngine) Restore(ctx context.Context, run string) error {
	return e.engine.Restore(ctx, e.key(run))
}

func (e scopedEngine) Pause(ctx context.Context, run string) error {
	return e.engine.Pause(ctx, e.key(run))
}

func (e scopedEngine) Resume(ctx context.Context, run string) error {
	return e.engine.Resume(ctx, e.key(run))
}

func (e scopedEngine) Destroy(ctx context.Context, run string) error {
	return e.engine.Destroy(ctx, e.key(run))
}

func (e scopedEngine) State(ctx context.Context, run string) (vm.VM, error) {
	v, err := e.engine.State(ctx, e.key(run))
	if err != nil {
		return vm.VM{}, err
	}
	return e.own(v, run), nil
}

// own is the team's VM as its controller may read it: under its session
// ID, with the name alone of each secret variable.
func (e scopedEngine) own(v vm.VM, run string) vm.VM {
	v.Key = run
	env := make([]string, len(v.Env))
	for i, kv := range v.Env {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(v.SecretEnv, name) {
			kv = name
		}
		env[i] = kv
	}
	v.Env = env
	return v
}

func (e scopedEngine) List(ctx context.Context) ([]vm.VM, error) {
	all, err := e.engine.List(ctx)
	if err != nil {
		return nil, err
	}
	var vms []vm.VM
	for _, v := range all {
		if run, ok := e.run(v.Key); ok {
			vms = append(vms, e.own(v, run))
		}
	}
	return vms, nil
}

func (e scopedEngine) Freeze(run string) (bool, error) { return e.engine.Freeze(e.key(run)) }
func (e scopedEngine) Thaw(run string) error           { return e.engine.Thaw(e.key(run)) }

func (e scopedEngine) MemoryMiB(run string) (int64, error) { return e.engine.MemoryMiB(e.key(run)) }

// scopedEgress keeps a team's lists under its own names for its sessions
// and its workspaces: a list is also its workspace's, and two teams may
// use one workspace ID.
type scopedEgress struct {
	scope
	egress Egress
}

func (e scopedEgress) Set(req *hostpb.EgressRequest) (int64, error) {
	req = proto.CloneOf(req)
	req.RunId, req.WorkspaceId = e.key(req.GetRunId()), e.key(req.GetWorkspaceId())
	return e.egress.Set(req)
}

func (e scopedEgress) Remove(run string) { e.egress.Remove(e.key(run)) }

// scopedHolds keeps a team's holds under its own names. The group is the
// machine's: the one team of a self-hosted server freezes and thaws it,
// and any other team only reads it.
type scopedHolds struct {
	scope
	holds Holds
}

func (h scopedHolds) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	if h.team != teamkey.Local && req.GetAction() != "state" {
		return nil, status.Errorf(codes.Unimplemented, "this machine does not %s one team's VMs as a group yet", req.GetAction())
	}
	return h.holds.Group(ctx, req)
}

func (h scopedHolds) Hold(run string, generation int64, reason string) error {
	return h.holds.Hold(h.key(run), generation, reason)
}

func (h scopedHolds) Release(run string, generation int64, reason string) error {
	return h.holds.Release(h.key(run), generation, reason)
}

func (h scopedHolds) Of(run string) (int64, []string) { return h.holds.Of(h.key(run)) }

func (h scopedHolds) Operation(kind string, bound time.Duration) (func(), error) {
	return h.holds.Operation(kind, bound)
}

// scopedRoom spends the machine's one admission under a team's names, so
// one team's start never spends or releases another's reservation.
type scopedRoom struct {
	scope
	budget *admission
}

func (r scopedRoom) admit(run string) ([]byte, time.Time, error) { return r.budget.admit(r.key(run)) }
func (r scopedRoom) spend(run string, token []byte) error        { return r.budget.spend(r.key(run), token) }
func (r scopedRoom) created(run string)                          { r.budget.created(r.key(run)) }
func (r scopedRoom) release(run string)                          { r.budget.release(r.key(run)) }
