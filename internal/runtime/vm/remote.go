package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// Hosts is the primary's reach to the machines that run session VMs for
// it. Machine is where a run's VM lives (an empty host is this server) and
// at which generation; Runs is every run whose VM lives on a host, read
// once when the runtime starts; Call sends one numbered call, which the
// primary records first; List is what a host's VMs are now.
type Hosts interface {
	Machine(ctx context.Context, run string) (domain.HostID, int64, error)
	Runs(ctx context.Context) ([]HostRun, error)
	Call(ctx context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error)
	List(ctx context.Context, host domain.HostID) (*hostpb.ListReply, error)
	// DialGuest opens a stream to port of the very VM at names through its
	// host's tunnel, and never to one made of the session before or since;
	// a writer ends its half with CloseWrite.
	DialGuest(ctx context.Context, at HostRun, port uint32) (net.Conn, error)
}

// MovedHosts is a Hosts whose machines may make a session's VM again on
// another of them. It tells the runtime, which knows each VM by the
// machine and generation it last learned.
type MovedHosts interface {
	// OnMoved has moved called, from then on, once the record of run
	// names host and generation instead of where its VM was before.
	OnMoved(moved func(run string, host domain.HostID, generation int64))
}

// SessionStager is a Hosts whose machines take a session with a checkout,
// a state disk, a cache, a home and sockets. What this server holds of
// them it stages or serves itself: no create names a path on it.
type SessionStager interface {
	// Checkout is the stage of run's checkout for the create of
	// generation: its pack, its base and its branches, the same at every
	// call. Where the VM sees it and whose it is are the create's to set.
	Checkout(ctx context.Context, run string, generation int64) (*hostpb.CheckoutStage, error)
	// StateTarget is where every one of its machines has a VM see its
	// state disk, from this server's own trusted settings: a spec says
	// only that there is one. Empty where that is not known.
	StateTarget() string
	// Serve has this server answer the streams the VM of run at
	// generation opens to it: the file service's with files, nil for a
	// VM with no home, and each port of ports at its socket here. It is
	// called once the create of that generation is answered as made, with
	// the same values at every call, and the VM is not booted by this
	// runtime before it answered nil. spec is the very spec that create
	// sent, which files and ports were read with.
	Serve(ctx context.Context, run string, generation int64, spec *hostpb.HostSpec, files *home.Config, ports map[uint32]string) error
}

// StateDirStager is a SessionStager whose machines also take a list of
// directories of the state disk, each seen at a path of the session's home.
// The disk itself is then always there, at StateTarget.
type StateDirStager interface {
	StateDirs() bool
}

// EmptyStateStager keeps a recovery disk at the machine's fixed target
// even for a selected environment with no agent state directories.
type EmptyStateStager interface {
	EmptyStateDisk() bool
}

// EnvironmentStager is a SessionStager whose machines hold copies of saved
// environments, which no registry has.
type EnvironmentStager interface {
	// Environment names image by the digest run's machine holds, or refuses
	// a saved image that has not reached that machine.
	Environment(ctx context.Context, run, image string) (string, error)
	// EnvironmentDefaults supplies configuration that the raw disk
	// cannot carry. Joined machines read it from their local image.
	EnvironmentDefaults(ctx context.Context, run, image, digest string) ([]string, string, error)
}

// SessionSleeper pauses a worker session and keeps its state disk before
// acknowledging the pause. The sequence identifies that exact saved pause.
// After a restart, or if sleep failed, WakeSession gets zero and checks
// what the session still owes before letting the guest run.
type SessionSleeper interface {
	SleepSession(ctx context.Context, at HostRun) (int64, error)
	WakeSession(ctx context.Context, at HostRun, saved int64) error
}

// HostRun is a run whose VM lives on a host, at a generation.
type HostRun struct {
	Run        string
	Host       domain.HostID
	Generation int64
}

// remote runs the session VMs that live on hosts. It knows a run as on a
// host from Hosts.Runs when it starts and from each create since; every
// other call of a run it does not know goes to this server's engine. A VM's state is the
// host's last answer, kept in memory only: a directory under vm/ would
// read as a VM of this server.
type remote struct {
	hosts Hosts
	// newHelper is a helper client over a dialer, as dialHelper is over a
	// vsock path.
	newHelper func(guest.Dialer) (helper, error)
	// trusted is rootOnly, as planMounts takes it.
	trusted func(dir string) bool

	mu  sync.Mutex
	vms map[string]*remoteVM
}

type remoteVM struct {
	run        string
	host       domain.HostID
	generation int64
	spec       *hostpb.HostSpec
	state      *hostpb.VMState
	// listSeen is set once a List sources the state. A call reply carries no
	// user, so before the first List an empty User would read as root;
	// inspect reports success only after listSeen.
	listSeen   bool
	savedPause int64
	// fresh is a boot this server asked for whose Main no attach has
	// seen yet, as the engine's fresh.
	fresh bool
	// unserved is a VM a create of this runtime made whose home and
	// sockets its SessionStager does not serve yet.
	unserved bool
	// layout is Layout of the spec a create of this runtime sent, and
	// empty for a VM known only from Hosts.Runs.
	layout string
	// groupFrozen is the host's last answer that its VM group is frozen, so a
	// routed exec would stall on a frozen monitor; set from each List.
	groupFrozen bool
	browser     *remoteBrowser
	helper      helper
	git         *guest.Git
}

// remoteWaitPoll is how often Wait asks a host for its VMs.
const remoteWaitPoll = 2 * time.Second

// TODO(E3b): look a run missing from vms up by Hosts.Machine, so a run
// placed on a host after the runtime started is found without its create.
func newRemote(ctx context.Context, hosts Hosts) (*remote, error) {
	runs, err := hosts.Runs(ctx)
	if err != nil {
		return nil, fmt.Errorf("vm runtime: read the sessions that run on other machines: %w", err)
	}
	m := &remote{hosts: hosts, newHelper: tunnelHelper, trusted: rootOnly, vms: map[string]*remoteVM{}}
	for _, r := range runs {
		m.vms[r.Run] = &remoteVM{run: r.Run, host: r.Host, generation: r.Generation}
	}
	if moving, ok := hosts.(MovedHosts); ok {
		moving.OnMoved(m.moved)
	}
	if signing, ok := hosts.(SignInHosts); ok {
		signing.OnSignIns(m.reachSignIn, m.forget)
	}
	return m, nil
}

// moved has run's VM be the one on host at generation: every later list,
// call and stream goes there, and the connections into the VM it replaces
// are closed. The VM is a new one to this runtime, so what a list or a
// call still under way says of the one it replaces is not taken for it; a
// wait on that one goes on as a wait on this. A VM made again has the
// layout of the one it replaces, and no VM is served anything by this
// call. A generation that is not later than the one known changes
// nothing.
func (m *remote) moved(run string, host domain.HostID, generation int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := &remoteVM{run: run, host: host, generation: generation}
	if v := m.vms[run]; v != nil {
		if generation <= v.generation {
			return
		}
		closeGuest(v)
		next.layout = v.layout
	}
	m.vms[run] = next
}

// replaced reports whether another VM took v's place when its session's
// VM was made again.
func (m *remote) replaced(v *remoteVM) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.vms[v.run]
	return next != nil && next != v
}

// on is run's VM when it lives on a host. With no run on a host it is one
// map read.
func (m *remote) on(run string) (*remoteVM, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vms[run]
	return v, ok
}

// onHost is id's VM when it lives on a host.
func (r *Runtime) onHost(id runtime.ID) (*remoteVM, bool) {
	key, ok := vmKey(id)
	if !ok {
		return nil, false
	}
	return r.remote.on(key)
}

// errNotHere is a call that does not reach a VM on another machine yet.
var errNotHere = errors.New("this server does not reach a VM on another machine for that yet")

// ErrGivenUp is the create of a generation that Hosts gave up before it
// left, since it was reserved for another VM than the one now asked for. The
// session's record names the generation to make in its place.
var ErrGivenUp = errors.New("the generation was reserved for another VM, and is given up")

// errRefused is a host's definitive refusal of a call (a clean StatusRefused,
// not the never-received variant). A create it refuses made no VM.
var errRefused = errors.New("the host refused the call")

func (v *remoteVM) notHere(what string) error {
	return fmt.Errorf("vm runtime: %s session %s on machine %s: %w", what, v.run, v.host, errNotHere)
}

// booting reports whether v's host last said its boot was running.
func (m *remote) booting(v *remoteVM) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return v.state.GetBooting()
}

// destroy destroys v's VM on its host; from then on its run is this
// server's again.
func (m *remote) destroy(ctx context.Context, v *remoteVM) error {
	if err := m.call(ctx, v, "destroy"); err != nil {
		return err
	}
	m.forget(v.run)
	return nil
}

func (m *remote) forget(run string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v := m.vms[run]; v != nil {
		closeGuest(v)
	}
	delete(m.vms, run)
}

func closeGuest(v *remoteVM) {
	if v.helper != nil {
		_ = v.helper.Close()
	}
	if v.git != nil {
		_ = v.git.Close()
	}
	if v.browser != nil && v.browser.relay != nil {
		// A relay that still dials takes the lock this is called with.
		go v.browser.relay.close()
	}
	v.helper, v.git, v.browser = nil, nil, nil
}

// dialer opens streams to port of v alone: once the session's VM is made
// again, a client of v that dials again is refused.
func (m *remote) dialer(v *remoteVM, port uint32) guest.Dialer {
	return func(ctx context.Context) (net.Conn, error) {
		m.mu.Lock()
		at := HostRun{Run: v.run, Host: v.host, Generation: v.generation}
		m.mu.Unlock()
		return m.hosts.DialGuest(ctx, at, port)
	}
}

// running is v's VM as its host lists it now, when it runs Main. A VM the
// host definitively does not run carries guest.ErrVMNotRunning; a transient
// List failure surfaces as itself, so a caller does not read it as not
// running and serve a stale recorded tree.
func (m *remote) running(ctx context.Context, v *remoteVM, action string) (*hostpb.VMState, error) {
	st, err := m.up(ctx, v, action)
	if err == nil && st.GetExited() {
		return nil, v.notRunning(action)
	}
	return st, err
}

func (v *remoteVM) notRunning(action string) error {
	return fmt.Errorf("vm runtime: %s VM %s on machine %s: %w", action, v.run, v.host, guest.ErrVMNotRunning)
}

// up is running for what the VM's guest serves after Main has exited too:
// its machine keeps the VM up for a while then, for the work on its
// checkout.
func (m *remote) up(ctx context.Context, v *remoteVM, action string) (*hostpb.VMState, error) {
	st, err := m.listed(ctx, v)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, fmt.Errorf("%w: %w", guest.ErrVMNotRunning, v.gone())
	}
	if !st.GetUnitActive() || st.GetSaved() {
		return nil, v.notRunning(action)
	}
	return st, nil
}

// guest is the helper of key's VM on its host and what a command in it
// runs as, for engine.guestFor; ok is false for a VM of this server.
func (m *remote) guest(ctx context.Context, key string) (helper, *record, bool, error) {
	v, ok := m.on(key)
	if !ok {
		return nil, nil, false, nil
	}
	st, err := m.running(ctx, v, "exec in")
	if err != nil {
		return nil, nil, true, err
	}
	m.mu.Lock()
	frozen := v.groupFrozen
	m.mu.Unlock()
	// A frozen VM group holds the monitor, so an exec dialed into it would
	// stall until ctx ends; refuse it instead.
	if frozen {
		return nil, nil, true, fmt.Errorf("vm runtime: exec in VM %s on machine %s: the machine's VMs are frozen", v.run, v.host)
	}
	// A paused or frozen guest would hold the exec until ctx ends.
	if st.GetPaused() || st.GetFrozen() || len(st.GetHolds()) > 0 {
		return nil, nil, true, fmt.Errorf("vm runtime: exec in VM %s on machine %s: it is paused", v.run, v.host)
	}
	// A partial or half-created VM lists no real user; the guest reads an
	// empty user as root, so a routed exec must wait until the host has
	// sourced the run's own user rather than run it privileged.
	if st.GetPartial() || st.GetUser() == "" {
		return nil, nil, true, fmt.Errorf("vm runtime: exec in VM %s on machine %s: the host has not sourced its user yet", v.run, v.host)
	}
	h, err := m.helperOf(v)
	if err != nil {
		return nil, nil, true, err
	}
	return h, &record{Key: key, User: st.GetUser(), Env: withValues(st.GetEnv(), v.spec.GetEnv()), WorkingDir: st.GetWorkingDir(), Sudo: st.GetSudo(), remote: v}, true, nil
}

// withValues is listed with the value each variable had in sent, the
// environment a create of this runtime sent. A machine lists a secret by
// its name alone, and a VM known only from Hosts.Runs or from a move has no
// create here, so its secrets keep their bare names.
func withValues(listed, sent []string) []string {
	env := slices.Clone(listed)
	for i, name := range env {
		if strings.Contains(name, "=") {
			continue
		}
		if at := slices.IndexFunc(sent, func(pair string) bool { return strings.HasPrefix(pair, name+"=") }); at >= 0 {
			env[i] = sent[at]
		}
	}
	return env
}

// errReplaced is a call for a VM whose session has another one now.
var errReplaced = errors.New("the session's VM was made again on another machine")

func tunnelHelper(dial guest.Dialer) (helper, error) {
	c, err := guest.NewClient(dial)
	if err != nil {
		return nil, err
	}
	return guestClient{c}, nil
}

func (m *remote) helperOf(v *remoteVM) (helper, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v.helper == nil {
		h, err := m.newHelper(m.dialer(v, guest.APIPort))
		if err != nil {
			return nil, fmt.Errorf("vm runtime: connect to the helper of VM %s on machine %s: %w", v.run, v.host, err)
		}
		v.helper = h
	}
	return v.helper, nil
}

// attach is Main's output of v's VM, from its start for the first attach
// after a boot this server asked for. Main may have exited by that one: its
// machine records that by itself, and the output is still there.
func (m *remote) attach(ctx context.Context, v *remoteVM) (runtime.Attachment, error) {
	m.mu.Lock()
	reachable := m.running
	if v.fresh {
		reachable = m.up
	}
	m.mu.Unlock()
	if _, err := reachable(ctx, v, "attach to"); err != nil {
		return nil, err
	}
	h, err := m.helperOf(v)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	fromStart := v.fresh
	v.fresh = false
	m.mu.Unlock()
	return h.Process(guest.MainID).Attach(fromStart), nil
}

// gitClient is the git service of v's VM while it is up, also after Main has
// exited. A VM that is not up answers guest.ErrVMNotRunning; a transient List failure surfaces as
// itself, so Files does not serve the old recorded tree of a live VM.
func (m *remote) gitClient(ctx context.Context, v *remoteVM) (*guest.Git, error) {
	if _, err := m.up(ctx, v, "reach the git service of"); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if v.git == nil {
		g, err := guest.NewGit(m.dialer(v, guest.GitPort))
		if err != nil {
			return nil, fmt.Errorf("vm runtime: connect to the git service of VM %s on machine %s: %w", v.run, v.host, err)
		}
		v.git = g
	}
	return v.git, nil
}

// create admits run's VM on host and makes it.
func (m *remote) create(ctx context.Context, run string, host domain.HostID, generation int64, spec runtime.Spec) error {
	var (
		hs    *hostpb.HostSpec
		files *home.Config
		ports map[uint32]string
		err   error
	)
	stager, staged := m.hosts.(SessionStager)
	if staged {
		hs, files, ports, err = stagedSpec(ctx, stager, run, generation, spec, m.trusted)
	} else {
		hs, err = hostSpec(spec)
	}
	if err != nil {
		return err
	}
	v := &remoteVM{run: run, host: host, generation: generation, spec: hs, unserved: staged}
	if staged {
		if v.layout, err = Layout(hs); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.vms[run] = v
	m.mu.Unlock()
	// Routed even when the create fails: the host may have made the VM
	// before an answer that never came, and only a destroy there ends it. A
	// definitive refusal made no VM, so forget the run and its spec (which
	// carries the session's secret env) rather than route to it.
	if err = m.call(ctx, v, "create"); err != nil {
		if errors.Is(err, errRefused) {
			m.forget(run)
		}
		return err
	}
	// Where the machine is chosen by the create itself, it is known only
	// now: every later call goes to the machine the record names.
	made, placed, err := m.hosts.Machine(ctx, run)
	if err != nil {
		return fmt.Errorf("vm runtime: find the machine that made session %s: %w", run, err)
	}
	// What is served was made for the create of generation alone: a
	// record that names no machine or another generation is served
	// nothing, and its VM stays unbooted.
	if staged && (made == "" || placed != generation) {
		return fmt.Errorf("vm runtime: session %s was created at generation %d, and its record now names machine %q at generation %d", run, generation, made, placed)
	}
	if made != "" && made != host {
		m.mu.Lock()
		v.host, v.generation = made, placed
		m.mu.Unlock()
	}
	// A create asked again is answered by its machine as made and makes
	// nothing, so a Serve that failed is tried again by the same create.
	if staged {
		if err = stager.Serve(ctx, run, generation, hs, files, ports); err != nil {
			return fmt.Errorf("vm runtime: serve the home and sockets of session %s: %w", run, err)
		}
		m.mu.Lock()
		v.unserved = false
		m.mu.Unlock()
	}
	return nil
}

// boot boots v's VM, which a create of this runtime made only once its
// home and sockets are served.
func (m *remote) boot(ctx context.Context, v *remoteVM) error {
	m.mu.Lock()
	unserved := v.unserved
	m.mu.Unlock()
	if unserved {
		return fmt.Errorf("vm runtime: boot VM %s on machine %s: its home and sockets are not served yet", v.run, v.host)
	}
	return m.call(ctx, v, "boot")
}

// call sends op for v and, when the host says it came back interrupted or
// never reached it, the calls that carry on after it (hostcall.After).
func (m *remote) call(ctx context.Context, v *remoteVM, op string) error {
	reply, err := m.send(ctx, v, op)
	if err != nil {
		return err
	}
	if reply.GetStatus() != hostcall.StatusInterrupted && !hostcall.NeverReceived(reply) {
		return m.answer(v, op, reply)
	}
	listed, err := m.listed(ctx, v)
	if err != nil {
		return err
	}
	next, err := hostcall.After(op, listed)
	if err != nil {
		return fmt.Errorf("vm runtime: %s VM %s on machine %s: %w", op, v.run, v.host, err)
	}
	for _, again := range next {
		// send admits each create itself.
		if again == "admit" {
			continue
		}
		if reply, err = m.send(ctx, v, again); err == nil {
			err = m.answer(v, again, reply)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// send sends one call of op; a create is admitted first.
func (m *remote) send(ctx context.Context, v *remoteVM, op string) (*hostpb.CallReply, error) {
	req := &hostpb.CallRequest{RunId: v.run, Generation: v.generation, Op: op}
	if op == "create" {
		admitted, err := m.send(ctx, v, "admit")
		if err != nil {
			return nil, err
		}
		if admitted.GetStatus() != hostcall.StatusDone {
			return admitted, nil
		}
		req.Spec, req.Reservation = v.spec, admitted.GetReservation()
	}
	reply, err := m.hosts.Call(ctx, v.host, req)
	if err != nil {
		return nil, fmt.Errorf("vm runtime: %s VM %s on machine %s: %w", op, v.run, v.host, err)
	}
	return reply, nil
}

// answer keeps the state a done call carries and turns the rest into the
// host's own words.
func (m *remote) answer(v *remoteVM, op string, reply *hostpb.CallReply) error {
	if reply.GetStatus() != hostcall.StatusDone {
		err := fmt.Errorf("vm runtime: %s VM %s on machine %s: %s: %s", op, v.run, v.host, reply.GetStatus(), reply.GetError())
		if reply.GetStatus() == hostcall.StatusRefused {
			return fmt.Errorf("%w: %w", errRefused, err)
		}
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if op == "destroy" {
		v.state = nil
		return nil
	}
	if op == "boot" {
		v.fresh = true
	}
	if st := reply.GetState(); st != nil {
		// A call's reply carries no environment, user or working directory.
		if old := v.state; old != nil {
			st.User, st.Env, st.WorkingDir, st.Sudo = old.GetUser(), old.GetEnv(), old.GetWorkingDir(), old.GetSudo()
		}
		v.state = st
	}
	return nil
}

// listed is v's VM as its host lists it now, nil when it lists none, and
// keeps it as v's state.
func (m *remote) listed(ctx context.Context, v *remoteVM) (*hostpb.VMState, error) {
	// Read once: the list is of that machine, matched at that generation.
	m.mu.Lock()
	host, generation := v.host, v.generation
	m.mu.Unlock()
	list, err := m.hosts.List(ctx, host)
	if err != nil {
		return nil, &runtime.MachineListError{Host: string(host), Err: err}
	}
	var found *hostpb.VMState
	for _, st := range list.GetVms() {
		if st.GetRunId() == v.run && st.GetGeneration() == generation {
			found = st
		}
	}
	m.mu.Lock()
	v.state = found
	v.groupFrozen = list.GetGroupFrozen()
	if found != nil {
		v.listSeen = true
	}
	m.mu.Unlock()
	return found, nil
}

func (v *remoteVM) gone() error {
	return fmt.Errorf("vm runtime: machine %s lists no VM %s at generation %d: %w", v.host, v.run, v.generation, runtime.ErrNotFound)
}

// wait blocks until Main of v's current boot exits, the VM is saved or a
// later boot starts. It asks the host every remoteWaitPoll; a host it cannot
// reach is waited for, never an error. Once the session's VM is made again
// elsewhere it waits on that VM, from that VM's own boot: nothing it read
// of the one it replaces ends the wait.
func (m *remote) wait(ctx context.Context, v *remoteVM) (runtime.ExitStatus, error) {
	boot := int32(-1)
	for {
		// One hold for both: a list of the VM that was replaced, answered
		// late, is never read as the state of the one waited on.
		m.mu.Lock()
		if next := m.vms[v.run]; next != nil && next != v {
			v, boot = next, -1
		}
		st := v.state
		m.mu.Unlock()
		if boot < 0 && st.GetBooted() {
			boot = st.GetBoots()
		}
		if st.GetExited() || st.GetSaved() || (boot >= 0 && st.GetBoots() != boot) {
			return runtime.ExitStatus{Code: int(st.GetExitCode())}, nil
		}
		select {
		case <-ctx.Done():
			return runtime.ExitStatus{}, ctx.Err()
		case <-time.After(remoteWaitPoll):
		}
		// A host out of reach is waited for: the link may come back.
		if st, err := m.listed(ctx, v); err == nil && st == nil && !m.replaced(v) {
			return runtime.ExitStatus{}, v.gone()
		}
	}
}

// inspect is v as its host last answered, asked again when it can be.
func (m *remote) inspect(ctx context.Context, v *remoteVM) (runtime.ContainerInfo, error) {
	_, listErr := m.listed(ctx, v)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := v.state
	_, worker := m.hosts.(SessionSleeper)
	if (worker || st == nil) && listErr != nil {
		return runtime.ContainerInfo{}, listErr
	}
	if st == nil {
		return runtime.ContainerInfo{}, v.gone()
	}
	if !v.listSeen {
		// State only a call reply set has no user; reporting it as success
		// would read the empty user as root. Hold it until a List sources it.
		if listErr != nil {
			return runtime.ContainerInfo{}, listErr
		}
		return runtime.ContainerInfo{}, v.gone()
	}
	return runtime.ContainerInfo{
		Image: st.GetImage(), User: st.GetUser(), Env: withValues(st.GetEnv(), v.spec.GetEnv()), MountTargets: st.GetMountTargets(),
		Paused:      worker && st.GetPaused(),
		Fingerprint: st.GetFingerprint(), Exited: st.GetExited(), ExitCode: int(st.GetExitCode()),
	}, nil
}

// hostSpec is the spec a host takes for a session's VM: kinds and values,
// never a path on this server, so what needs one is refused until the
// steps that stage it.
func hostSpec(spec runtime.Spec) (*hostpb.HostSpec, error) {
	for _, k := range []struct {
		what string
		set  bool
	}{
		{"a worktree from this server", spec.WorktreeHostPath != "" || len(spec.ExtraWorktrees) > 0},
		{"mounts", len(spec.Mounts) > 0},
		{"program disks", len(spec.Programs) > 0},
		{"egress control", spec.Egress},
		{"no network", spec.Offline},
	} {
		if k.set {
			return nil, fmt.Errorf("vm runtime: a session with %s does not run on another machine yet", k.what)
		}
	}
	env := make([]string, 0, len(spec.Env))
	for _, k := range slices.Sorted(maps.Keys(spec.Env)) {
		env = append(env, k+"="+spec.Env[k])
	}
	return &hostpb.HostSpec{
		Image: spec.Image, User: spec.User, Env: env, WorkingDir: spec.WorkingDir, Command: spec.Command, Tty: spec.TTY,
		SetupScript: spec.SetupScript, SecretEnv: spec.SecretEnv, NestedDocker: spec.NestedDocker, Sudo: spec.Sudo,
		CpuLimit: spec.CPULimit, MemoryLimitBytes: spec.MemoryLimitBytes, PidsLimit: spec.PidsLimit, Fingerprint: spec.Fingerprint,
	}, nil
}

// BuildChecker is a SessionStager that knows which build its machines run.
// Without it no session with the server's binary runs on them.
type BuildChecker interface {
	// SameBuild is nil only while every machine a create may choose is
	// known to run the very binary this server runs. A session VM has its
	// machine's own binary at the paths the server's is mounted at.
	SameBuild(ctx context.Context) error
}

// stagedSpec is the spec a SessionStager's machines take for run's VM at
// generation, with what this server serves to that VM: the files of its
// home and the socket here of each port. It reads this server's files
// once, as planMounts does at a boot, and names none of them in the spec.
// What a session holds that no field of a HostSpec says is refused: the
// host would make the VM without it.
func stagedSpec(ctx context.Context, stager SessionStager, run string, generation int64, spec runtime.Spec, trusted func(dir string) bool) (*hostpb.HostSpec, *home.Config, map[uint32]string, error) {
	refuse := func(what string) (*hostpb.HostSpec, *home.Config, map[uint32]string, error) {
		return nil, nil, nil, fmt.Errorf("vm runtime: a session with %s does not run on another machine yet", what)
	}
	if len(spec.ExtraWorktrees) > 0 {
		return refuse("more than one repository")
	}
	if spec.CacheUnpublished {
		return refuse("a cache it does not publish")
	}
	// A program with no disk loads from the home, which is how every
	// program reaches a VM on another machine.
	plain := spec
	plain.WorktreeHostPath, plain.WorktreeMountPath, plain.Mounts, plain.Programs = "", "", nil, nil
	hs, err := hostSpec(plain)
	if err != nil {
		return nil, nil, nil, err
	}
	var uid, gid uint32
	if _, err = fmt.Sscanf(spec.User, "%d:%d", &uid, &gid); err != nil || spec.User != fmt.Sprintf("%d:%d", uid, gid) {
		return refuse("a user that is not a numeric uid:gid")
	}
	if e, ok := stager.(EnvironmentStager); ok {
		if hs.ImageDigest, err = e.Environment(ctx, run, spec.Image); err != nil {
			return nil, nil, nil, fmt.Errorf("vm runtime: %w", err)
		}
		env, dir, defaultsErr := e.EnvironmentDefaults(ctx, run, spec.Image, hs.ImageDigest)
		if defaultsErr != nil {
			return nil, nil, nil, fmt.Errorf("vm runtime: saved image defaults: %w", defaultsErr)
		}
		if dir != "" && (!path.IsAbs(dir) || strings.ContainsRune(dir, 0) || !utf8.ValidString(dir)) {
			return refuse("an invalid image working directory")
		}
		for _, entry := range env {
			if strings.IndexByte(entry, '=') < 1 || strings.ContainsRune(entry, 0) || !utf8.ValidString(entry) {
				return refuse("an invalid image environment entry")
			}
		}
		if len(env) != 0 {
			hs.Env = overrideEnv(env, hs.Env)
		}
		if hs.WorkingDir == "" {
			hs.WorkingDir = dir
		}
	}
	lister, listed := stager.(StateDirStager)
	listed = listed && lister.StateDirs()
	if spec.WorktreeHostPath != "" {
		// Its machine makes a checkout only with a state disk, and puts
		// that disk where its own settings say, not where a spec would.
		var state []runtime.Mount
		for _, mount := range spec.Mounts {
			if mount.Kind == runtime.MountState {
				state = append(state, mount)
			}
		}
		target := stager.StateTarget()
		empty, ok := stager.(EmptyStateStager)
		recoveryOnly := !listed && len(state) == 0 && target == hostproto.StateTarget &&
			ok && empty.EmptyStateDisk() && vmimage.ValidDigest(hs.GetImageDigest())
		switch {
		case !listed && !recoveryOnly && (len(state) != 1 || state[0].Subpath != "0"):
			return refuse("a checkout and not exactly one state directory")
		case target == "":
			return refuse("a state directory, which its machine is not known to keep anywhere")
		case recoveryOnly && (OverlapsWorkerState(spec.WorktreeMountPath) || slices.ContainsFunc(spec.Mounts, func(m runtime.Mount) bool {
			return m.Kind == runtime.MountSeed || OverlapsWorkerState(m.ContainerPath)
		})):
			return refuse("a checkout, mount or seed conflicting with its recovery disk")
		case listed || recoveryOnly:
			hs.StateDisk = true
		case state[0].ContainerPath != target:
			return refuse("a state directory at " + state[0].ContainerPath + ", where its machine keeps none")
		}
		stage, stageErr := stager.Checkout(ctx, run, generation)
		if stageErr == nil && stage == nil {
			stageErr = errors.New("no stage was given")
		}
		if stageErr != nil {
			return nil, nil, nil, fmt.Errorf("vm runtime: stage the checkout of session %s: %w", run, stageErr)
		}
		stage = proto.CloneOf(stage)
		stage.Target, stage.Uid, stage.Gid = spec.WorktreeMountPath, uid, gid
		hs.Checkouts = []*hostpb.CheckoutStage{stage}
	}
	files := &home.Config{UID: uid, GID: gid}
	ports := map[uint32]string{}
	// Its machine gives every such session scratch space and the managed
	// settings file itself, and nothing in a spec says either: a session
	// runs there only with exactly those two.
	var scratch, settings bool
	// Its machine has its own binary at every path the server's is at.
	var binary []string
	next := uint32(firstSocketPort)
	for _, mount := range spec.Mounts {
		switch mount.Kind {
		case runtime.MountState:
			if listed {
				hs.StateDirs = append(hs.StateDirs, &hostpb.StateDir{Name: mount.Subpath, Target: mount.ContainerPath, After: uint32(len(hs.Home))})
				continue
			}
			// The one directory a host's state disk holds is its first.
			if hs.StateDisk || mount.Subpath != "0" {
				return refuse("more than one state directory")
			}
			hs.StateDisk = true
			continue
		case runtime.MountCache:
			// Its machine gives it a cache of its own there, which starts
			// empty and is published to nobody.
			switch {
			case hs.Cache || mount.Overlay != "":
				return refuse("a cache it does not publish")
			case mount.ContainerPath != runtime.SessionCache:
				return refuse("a cache at " + mount.ContainerPath)
			}
			hs.Cache = true
			continue
		case runtime.MountScratch:
			if scratch || mount.ContainerPath != runtime.SessionScratch {
				return refuse("scratch space at " + mount.ContainerPath)
			}
			scratch = true
			continue
		case runtime.MountSeed:
			i := slices.IndexFunc(hs.StateDirs, func(d *hostpb.StateDir) bool { return strings.HasPrefix(mount.ContainerPath, d.GetTarget()+"/") })
			if i < 0 {
				return refuse("a file copied onto its state disk at each boot")
			}
			dir := hs.StateDirs[i]
			dir.Seed = append(dir.Seed, strings.TrimPrefix(mount.ContainerPath, dir.GetTarget()+"/"))
			continue
		case runtime.MountRootFile:
			data, readErr := os.ReadFile(mount.HostPath)
			if readErr != nil {
				return nil, nil, nil, fmt.Errorf("vm runtime: read the file a session gets at %s: %w", mount.ContainerPath, readErr)
			}
			if settings || mount.ContainerPath != runtime.SessionSettingsTarget || !bytes.Equal(data, runtime.SessionSettings()) {
				return refuse("a file written as root at " + mount.ContainerPath)
			}
			settings = true
			continue
		case runtime.MountServerBinary:
			binary = append(binary, mount.ContainerPath)
			continue
		}
		f, readErr := forwardedOf(mount, trusted)
		if readErr != nil {
			return nil, nil, nil, readErr
		}
		loopback := f.dir && mount.Port != 0
		if loopback && len(f.hosts) != 1 {
			return nil, nil, nil, fmt.Errorf("vm runtime: mount %s with a loopback port holds %d sockets, not one", mount.HostPath, len(f.hosts))
		}
		for i, host := range f.hosts {
			port := next
			if loopback {
				port = uint32(mount.Port)
			} else {
				next++
			}
			if _, used := ports[port]; used || port == home.Port || port == guest.APIPort || port == guest.GitPort {
				return nil, nil, nil, fmt.Errorf("vm runtime: port %d of a forwarded socket is taken", port)
			}
			ports[port] = host
			hs.Sockets = append(hs.Sockets, &hostpb.GuestSocket{Port: port, Path: f.targets[i], Loopback: loopback})
		}
		// A session's coordination directory without its socket, or with one
		// in a directory others may write, would start a session that
		// reaches nothing.
		if mount.ContainerPath == coordtransport.MountDir && !slices.Contains(f.targets, coordtransport.SocketPath) {
			return refuse("no coordination socket in a directory only root writes")
		}
		if f.whole {
			continue
		}
		share, file := homeShare(mount)
		hs.Home, files.Shares = append(hs.Home, share), append(files.Shares, file)
	}
	if !scratch || !settings {
		return refuse("no scratch space at " + runtime.SessionScratch + " or no managed settings file")
	}
	want := coordtransport.ServerBinaryTargets(spec.Sudo)
	slices.Sort(binary)
	slices.Sort(want)
	if !slices.Equal(binary, want) {
		return refuse("the server's binary at other paths than every session has it at")
	}
	builds, checked := stager.(BuildChecker)
	if !checked {
		return refuse("the server's binary, of which its machine is not known to run the same build")
	}
	if err = builds.SameBuild(ctx); err != nil {
		return nil, nil, nil, fmt.Errorf("vm runtime: a session with the server's binary does not run on a machine of another build: %w", err)
	}
	if len(files.Shares) == 0 {
		files = nil
	}
	return hs, files, ports, nil
}

// Layout is the sum of what of spec is no secret and stays the same when
// a session's VM is made again on another machine: its image, user,
// ceilings and setup script, its checkout but for the pack it is staged
// from, its state disk and cache, and every part of its home and every
// socket. The environment, the names of its secrets, the command and the
// fingerprint are left out: a VM made again may be given new ones.
func Layout(spec *hostpb.HostSpec) (string, error) {
	if spec == nil {
		return "", errors.New("vm runtime: no spec to take the layout of")
	}
	l := proto.CloneOf(spec)
	l.Env, l.SecretEnv, l.Command, l.Fingerprint = nil, nil, nil, ""
	for _, checkout := range l.GetCheckouts() {
		checkout.PackDigest = ""
	}
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(l)
	if err != nil {
		return "", fmt.Errorf("vm runtime: the layout of a spec: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// Layout is Layout of the spec this runtime's create of id sent to
// another machine, and false for any other VM: one of this server, and
// one known only from the record since this server started.
func (r *Runtime) Layout(id runtime.ID) (string, bool) {
	v, ok := r.onHost(id)
	if !ok {
		return "", false
	}
	r.remote.mu.Lock()
	defer r.remote.mu.Unlock()
	return v.layout, v.layout != ""
}

// Prepared is what a create of a session at one generation would send to
// another machine and serve its VM. It is kept in memory only: the spec
// holds the session's environment.
type Prepared struct {
	Spec  *hostpb.HostSpec
	Files *home.Config
	Ports map[uint32]string
	// Layout is Layout of Spec.
	Layout string
}

// Prepare is what a create of spec's session at generation would send
// and serve, read from this server as that create would read it. It
// sends nothing, serves nothing and changes no record of this runtime. It
// is an error where sessions do not run on machines that stage their
// disks, and for whatever such a create would refuse.
func (r *Runtime) Prepare(ctx context.Context, spec runtime.Spec, generation int64) (Prepared, error) {
	name, _, ok := vmFor(spec)
	if !ok || !isSession(spec) || r.remote == nil {
		return Prepared{}, errors.New("vm runtime: only a session that runs on another machine is prepared for one")
	}
	stager, staged := r.remote.hosts.(SessionStager)
	if !staged {
		return Prepared{}, errors.New("vm runtime: the machines sessions run on stage no disks")
	}
	p := Prepared{}
	var err error
	if p.Spec, p.Files, p.Ports, err = stagedSpec(ctx, stager, name, generation, spec, r.remote.trusted); err != nil {
		return Prepared{}, err
	}
	if p.Layout, err = Layout(p.Spec); err != nil {
		return Prepared{}, err
	}
	return p, nil
}

// PrepareReplacement is Prepare for the VM that would replace the one
// spec's session has on another machine, at generation. layout is the
// layout the session's VM was created with: without one, or where the
// prepared VM would be laid out otherwise, it is an error. Nothing is kept
// by this runtime: what it prepared is its caller's alone, and the VM it
// would replace stays routed as it is.
func (r *Runtime) PrepareReplacement(ctx context.Context, spec runtime.Spec, generation int64, layout string) (Prepared, error) {
	p, err := r.Prepare(ctx, spec, generation)
	switch {
	case err != nil:
		return Prepared{}, err
	case layout == "":
		return Prepared{}, fmt.Errorf("vm runtime: nothing kept says how the VM of session %s was laid out, so none is prepared in its place", spec.CreationKey)
	case p.Layout != layout:
		return Prepared{}, fmt.Errorf("vm runtime: the VM prepared in place of session %s's would not be laid out as that one was", spec.CreationKey)
	}
	return p, nil
}
