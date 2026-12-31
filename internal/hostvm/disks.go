package hostvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/envcopy"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Disks holds, on this machine, the disks of the session VMs that are made
// with a checkout and a state disk. A machine has none until BindDisks gives
// it one, and then makes such a VM only under a create statement (Stated).
type Disks interface {
	// Bound is the disks held ready for exactly the create b names. Any
	// error refuses the create: nothing is made or looked for elsewhere.
	Bound(ctx context.Context, b Binding) (Bound, error)
}

// Binding names one create of a session VM with disks. Team is the team of
// the link the create came on and Create the ID of the statement its
// controller signed for it; neither is read from the request.
type Binding struct {
	Team       teamkey.Key
	Run        string
	Generation int64
	Create     string
	Checkout   *hostpb.CheckoutStage
}

// Bound is where a Binding's disks are on this machine, each under the
// team's own folder.
type Bound struct {
	// Checkout is the checkout as the VM engine's record of checkout
	// disks (vm.Config.CheckoutDisks) knows it.
	Checkout string
	// State is the directory the session's state disk is kept in, outside
	// the VM's folder.
	State string
	// StateTarget is where the state appears in the VM.
	StateTarget string
	// settings is the file this machine keeps for
	// runtime.SessionSettingsTarget. It is the machine's to set, not a
	// Disks'.
	settings string
	// cache names the cache of this one create, which no other VM reads
	// or adds to. Nothing is kept at the path.
	cache string
	// streams is the mounts of the home and the sockets the create's VM
	// reaches its controller by, which Streams carries.
	streams     []runtime.Mount
	environment *vm.WorkerEnvironment
}

// stateSubpath is the one directory a bound state disk holds.
const stateSubpath = "0"

type statedKey struct{}

// Stated is ctx for a create Call made under the create statement of ID
// create, which its caller has checked.
func Stated(ctx context.Context, create string) context.Context {
	return context.WithValue(ctx, statedKey{}, create)
}

// BindDisks has the machine take a VM with one checkout and a state disk,
// which d holds. Without it every such VM is refused. It is called before
// the machine takes a call: a team whose calls began earlier binds none.
func (t *Teams) BindDisks(d Disks) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.disks = d
}

// BindStateDirs has the machine take a VM that sees directories of its state
// disk at paths of its home (HostSpec.state_dirs). A machine joined to one
// team's own server calls it, before the machine takes a call; every other
// refuses such a VM.
func (t *Teams) BindStateDirs() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stateDirs = true
}

type environmentConfig struct {
	joined  bool
	target  string
	resolve func(context.Context, Binding, string) (basePath, programPath string, err error)
}

// BindWorkerEnvironment lets a shared worker start a session from immutable
// disks verified for its exact create. Only the worker chooses the guest target.
func (t *Teams) BindWorkerEnvironment(target string, resolve func(context.Context, Binding, string) (basePath, programPath string, err error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !guestPath(target) || strings.ContainsRune(target, 0) || resolve == nil {
		return errors.New("hostvm: a worker environment needs a guest program target and a disk resolver")
	}
	if t.environments.joined || t.environments.resolve != nil || len(t.of) != 0 {
		return errors.New("hostvm: bind worker environments once before serving any team")
	}
	t.environments = environmentConfig{target: target, resolve: resolve}
	return nil
}

// BindEnvironments has the machine take a VM that starts from a saved
// environment, named by its digest (HostSpec.image_digest), of which its
// image store holds a copy as envcopy.Ref names it. A machine joined to one
// team's own server calls it, as it does BindStateDirs.
func (t *Teams) BindEnvironments() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.environments.joined = true
}

// Takes is Takes for this machine: where disks are bound it also takes a
// VM with one checkout and a state disk, of which it checks the shape and
// leaves the binding to the create. Such a VM may have a home and sockets
// where streams are bound too.
func (t *Teams) Takes(run string, generation int64, h *hostpb.HostSpec) error {
	t.mu.Lock()
	bound, streams, dirs, environments, draft := t.disks != nil, t.streams != nil, t.stateDirs, t.environments, t.draft
	t.mu.Unlock()
	if kind, ok := vmkind.WorkerSandbox(run); ok {
		_, err := draft.spec(kind, run, generation, h, streams)
		return err
	}
	if vmkind.IsSignIn(run) {
		return takesSignIn(run, h, streams)
	}
	if !bound || !onDisks(h) {
		return Takes(run, generation, h)
	}
	if err := diskShape(h); err != nil {
		return err
	}
	if _, _, err := streamMounts("/", h); err != nil {
		return err
	}
	return Takes(run, generation, withoutDisks(h, streams, dirs, environments))
}

// Streams carries, on this machine, the connections a session VM makes to
// its controller: to the file service of its home and to its sockets. A
// machine has none until BindStreams gives it one, and until then refuses a
// VM with a home or sockets.
type Streams interface {
	// Listen has each path of sockets, by port, carry the connections of
	// the VM of exactly the create b names to that port of its controller.
	// Each path is a socket in a directory of its own that only root
	// writes when it returns, and stays one while that VM exists. The same
	// call again changes nothing.
	Listen(ctx context.Context, b Binding, sockets map[uint32]string) error
	// Unlisten ends what Listen began for generation of team's session
	// run, and is nil where nothing listens for it.
	Unlisten(ctx context.Context, team teamkey.Key, run string, generation int64) error
}

// BindStreams has the machine take a VM on disks with a home and sockets,
// which s carries. It is called before the machine takes a call, as
// BindDisks is.
func (t *Teams) BindStreams(s Streams) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.streams = s
}

// unbind is how team's Service ends the streams of a VM it removes, and
// nil where the machine binds none.
func (t *Teams) unbind(team teamkey.Key) func(ctx context.Context, run string, generation int64) error {
	if t.streams == nil {
		return nil
	}
	streams := t.streams
	return func(ctx context.Context, run string, generation int64) error {
		return streams.Unlisten(ctx, team, run, generation)
	}
}

// unheard ends the streams asked had listen for req's create, which is
// refused while its session has no VM here and none is being made. A
// create whose VM may exist keeps them.
func (s *Service) unheard(ctx context.Context, req *hostpb.CallRequest) error {
	if s.unlisten == nil || !onStreams(req.GetSpec()) {
		return nil
	}
	if err := s.unlisten(ctx, req.GetRunId(), req.GetGeneration()); err != nil {
		// The reason may name this machine's paths: it is not answered.
		slog.Warn("hostvm: the streams of a refused create are not ended", "session", req.GetRunId(), "generation", req.GetGeneration(), "error", err)
		return fmt.Errorf("this machine did not end the streams of the refused create of session %s generation %d", req.GetRunId(), req.GetGeneration())
	}
	return nil
}

// onStreams reports whether h asks for a home or sockets.
func onStreams(h *hostpb.HostSpec) bool {
	return len(h.GetHome()) > 0 || len(h.GetSockets()) > 0
}

// homeSocketName is the socket of the file service's port under root.
const homeSocketName = "home.sock"

// streamMounts is the mounts of the home and the sockets h names, as the
// engine takes them, and the socket of each port under root that they are
// reached by: <root>/<port>/<name>. It refuses what the engine would read
// another way than the controller meant it.
func streamMounts(root string, h *hostpb.HostSpec) ([]runtime.Mount, map[uint32]string, error) {
	var mounts []runtime.Mount
	sockets := map[uint32]string{}
	at := func(port uint32, name string) string {
		return filepath.Join(root, strconv.FormatUint(uint64(port), 10), name)
	}
	for _, s := range h.GetSockets() {
		port := s.GetPort()
		_, used := sockets[port]
		switch {
		case used || port == 0 || port == home.Port || port == guest.APIPort || port == guest.GitPort:
			return nil, nil, fmt.Errorf("a socket's port %d is taken or is the VM's own", port)
		case !guestPath(s.GetPath()) || path.Dir(s.GetPath()) == "/":
			return nil, nil, errors.New("a socket is not at a path inside a directory of the VM")
		case s.GetLoopback() && port > math.MaxUint16:
			return nil, nil, fmt.Errorf("a socket's port %d is no loopback port", port)
		}
		sockets[port] = at(port, path.Base(s.GetPath()))
		if s.GetLoopback() {
			mounts = append(mounts, runtime.Mount{HostPath: filepath.Dir(sockets[port]), ContainerPath: path.Dir(s.GetPath()), Port: uint16(port)})
			continue
		}
		mounts = append(mounts, runtime.Mount{HostPath: sockets[port], ContainerPath: s.GetPath()})
	}
	if len(h.GetHome()) > 0 {
		sockets[home.Port] = at(home.Port, homeSocketName)
	}
	for _, share := range h.GetHome() {
		kind := runtime.MountRemoteHome
		switch {
		case !guestPath(share.GetTarget()):
			return nil, nil, errors.New("a part of the home is not at a path of the VM")
		case share.GetOverlay() && share.GetPinned(), share.GetReadOnly() && (share.GetOverlay() || share.GetPinned()):
			return nil, nil, errors.New("a part of the home is read-only, kept in the VM or rewritten in place, and only one of them")
		case share.GetOverlay():
			kind = runtime.MountRemoteOverlay
		case share.GetPinned():
			kind = runtime.MountRemotePinned
		}
		mounts = append(mounts, runtime.Mount{HostPath: sockets[home.Port], ContainerPath: share.GetTarget(), ReadOnly: share.GetReadOnly(), Kind: kind})
	}
	return mounts, sockets, nil
}

// bind is how team's Service finds the disks of a create, and nil where the
// machine binds none.
func (t *Teams) bind(team teamkey.Key) func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) (Bound, error) {
	if t.disks == nil {
		return nil
	}
	env := t.environments
	disks, streams, own, settings := t.disks, t.streams, filepath.Join(t.dataDir, "teams", team.String()), filepath.Join(t.dataDir, "session-settings")
	return func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) (Bound, error) {
		create, _ := ctx.Value(statedKey{}).(string)
		if create == "" {
			return Bound{}, errors.New("this machine makes a VM with a checkout and a state disk only under a create statement")
		}
		stage := h.GetCheckouts()[0]
		binding := Binding{Team: team, Run: run, Generation: generation, Create: create, Checkout: stage}
		b, err := disks.Bound(ctx, binding)
		if err == nil && env.resolve != nil && h.GetImageDigest() != "" {
			b.environment = &vm.WorkerEnvironment{Digest: h.GetImageDigest(), Target: env.target}
			b.environment.Base, b.environment.Program, err = env.resolve(ctx, binding, h.GetImageDigest())
		}
		if err == nil {
			err = b.within(own, stage.GetTarget())
		}
		if err == nil {
			b.settings, err = sessionSettings(settings)
		}
		b.cache = filepath.Join(own, "caches", run, strconv.FormatInt(generation, 10))
		if err == nil && onStreams(h) {
			var sockets map[uint32]string
			b.streams, sockets, err = streamMounts(filepath.Join(own, "streams", run, strconv.FormatInt(generation, 10)), h)
			if err == nil && b.environment != nil && b.StateTarget == hostproto.StateTarget && slices.ContainsFunc(b.streams, func(m runtime.Mount) bool {
				return vm.OverlapsWorkerState(m.ContainerPath)
			}) {
				err = errors.New("the home or a socket overlaps the recovery disk")
			}
			if err == nil {
				err = streams.Listen(ctx, binding, sockets)
			}
		}
		if err != nil {
			// The reason may name this machine's paths: it is not answered.
			slog.Warn("hostvm: a create's disks are not bound", "team", team, "session", run, "generation", generation, "error", err)
			return Bound{}, fmt.Errorf("this machine holds no disks bound to the create of session %s generation %d", run, generation)
		}
		return b, nil
	}
}

// within checks that the checkout and state are separate places inside
// own, and any selected disks belong to that same state directory.
func (b Bound) within(own, checkout string) error {
	for _, p := range []string{b.Checkout, b.State} {
		if rel, err := filepath.Rel(own, p); err != nil || !filepath.IsAbs(p) || filepath.Clean(p) != p || rel == "." || !filepath.IsLocal(rel) {
			return fmt.Errorf("%q is not inside the team's folder %s", p, own)
		}
	}
	if under(b.Checkout, b.State) || under(b.State, b.Checkout) {
		return fmt.Errorf("the checkout %s and the state disk's directory %s are not apart", b.Checkout, b.State)
	}
	if !guestPath(b.StateTarget) || under(b.StateTarget, checkout) || under(checkout, b.StateTarget) {
		return fmt.Errorf("the state target %q is not a path of the VM apart from the checkout at %s", b.StateTarget, checkout)
	}
	if e := b.environment; e != nil {
		for _, p := range []string{e.Base, e.Program} {
			if filepath.Clean(p) != p || !under(filepath.Dir(p), b.State) {
				return errors.New("the selected disk is outside this generation's state directory")
			}
		}
		if e.Base == e.Program {
			return errors.New("the program and base need separate disks")
		}
		if under(e.Target, checkout) || under(checkout, e.Target) {
			return errors.New("the program target overlaps the checkout")
		}
		if under(e.Target, b.StateTarget) || under(b.StateTarget, e.Target) {
			return errors.New("the program target overlaps the state disk")
		}
	}
	return nil
}

// under reports whether p is dir or inside it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func guestPath(p string) bool { return path.IsAbs(p) && path.Clean(p) == p && p != "/" }

// onDisks reports whether h asks for a checkout or a state disk.
func onDisks(h *hostpb.HostSpec) bool {
	return len(h.GetCheckouts()) > 0 || h.GetStateDisk()
}

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// diskShape refuses any VM on disks but one with a state disk and a single
// checkout, staged by the digest of its pack and owned by the VM's user.
func diskShape(h *hostpb.HostSpec) error {
	if len(h.GetCheckouts()) != 1 || !h.GetStateDisk() {
		return errors.New("this host takes a checkout and a state disk only together, one of each")
	}
	c := h.GetCheckouts()[0]
	switch {
	case sharedhost.ByDigest(c.GetPackDigest(), nil) != nil:
		return errors.New("the checkout's pack is not named by its sha256 digest")
	case !commitID.MatchString(c.GetCommit()):
		return errors.New("the checkout's base is not a commit ID")
	case c.GetBranch() == "":
		return errors.New("the checkout names no branch")
	case !guestPath(c.GetTarget()):
		return errors.New("the checkout's target is not a path of the VM")
	case h.GetUser() != fmt.Sprintf("%d:%d", c.GetUid(), c.GetGid()):
		return errors.New("the checkout is not owned by the VM's user")
	}
	return stateDirShape(h)
}

// The most directories of a state disk a VM sees at paths of its home, and
// the most files copied into one.
const (
	maxStateDirs  = 16
	maxStateSeeds = 64
)

// stateDirShape refuses directories of the state disk that are not each a
// plain number, once, at a path of its own inside a part of the home.
func stateDirShape(h *hostpb.HostSpec) error {
	dirs, parts := h.GetStateDirs(), h.GetHome()
	if len(dirs) > maxStateDirs {
		return fmt.Errorf("a state disk with more than %d directories", maxStateDirs)
	}
	names, after := map[string]bool{}, 0
	for i, d := range dirs {
		n, err := strconv.ParseUint(d.GetName(), 10, 16)
		inHome := slices.ContainsFunc(parts, func(p *hostpb.HomeShare) bool {
			return d.GetTarget() != p.GetTarget() && under(d.GetTarget(), p.GetTarget())
		})
		switch {
		case err != nil || strconv.FormatUint(n, 10) != d.GetName() || names[d.GetName()]:
			return errors.New("a directory of the state disk is not named by a number of its own")
		case !guestPath(d.GetTarget()) || !inHome:
			return errors.New("a directory of the state disk is not at a path inside the home")
		case int(d.GetAfter()) < after || int(d.GetAfter()) > len(parts):
			return errors.New("the directories of the state disk are not in the order of the home's parts")
		case len(d.GetSeed()) > maxStateSeeds:
			return fmt.Errorf("a directory of the state disk with more than %d files of the home", maxStateSeeds)
		}
		for _, other := range dirs[:i] {
			if under(d.GetTarget(), other.GetTarget()) || under(other.GetTarget(), d.GetTarget()) {
				return errors.New("two directories of the state disk are not at paths apart")
			}
		}
		for _, f := range d.GetSeed() {
			if !filepath.IsLocal(f) || path.Clean(f) != f || f == "." {
				return errors.New("a file copied onto the state disk is not a relative path")
			}
		}
		names[d.GetName()], after = true, int(d.GetAfter())
	}
	return nil
}

// withStateDirs is streams, the sockets and then the parts of h's home,
// with each directory of the state disk after the parts it follows.
func (b Bound) withStateDirs(h *hostpb.HostSpec) []runtime.Mount {
	mounts, sockets := slices.Clone(b.streams), len(h.GetSockets())
	for _, d := range slices.Backward(h.GetStateDirs()) {
		dir := []runtime.Mount{{HostPath: b.State, Subpath: path.Join(stateSubpath, d.GetName()), ContainerPath: d.GetTarget(), Kind: runtime.MountState}}
		for _, f := range d.GetSeed() {
			dir = append(dir, runtime.Mount{HostPath: b.State, ContainerPath: path.Join(d.GetTarget(), f), Kind: runtime.MountSeed})
		}
		mounts = slices.Insert(mounts, sockets+int(d.GetAfter()), dir...)
	}
	return mounts
}

// withoutDisks is h with no checkout, no state disk and no cache, as the
// checks of every other VM read it, and with no home and no sockets where streams
// carry them: a machine that binds none still refuses both. A joined
// machine keeps its own image tag; a shared worker resolves the disks.
func withoutDisks(h *hostpb.HostSpec, streams, dirs bool, env environmentConfig) *hostpb.HostSpec {
	h = proto.CloneOf(h)
	h.Checkouts, h.StateDisk, h.Cache = nil, false, false
	if dirs {
		h.StateDirs = nil
	}
	if vmimage.ValidDigest(h.GetImageDigest()) {
		switch {
		case env.resolve != nil:
			h.ImageDigest = ""
		case env.joined:
			h.Image, h.ImageDigest = envcopy.Ref(h.GetImageDigest()), ""
		}
	}
	if streams {
		h.Home, h.Sockets = nil, nil
	}
	return h
}

// asked is the VM req's create asks for. One on disks is taken only where
// disks are bound, with the disks bound to exactly this create.
func (s *Service) asked(ctx context.Context, req *hostpb.CallRequest) (runtime.Spec, *vm.WorkerEnvironment, error) {
	run, generation, h := req.GetRunId(), req.GetGeneration(), req.GetSpec()
	if kind, ok := vmkind.WorkerSandbox(run); ok {
		spec, err := s.draft.asked(ctx, kind, run, generation, h)
		return spec, nil, err
	}
	if vmkind.IsSignIn(run) {
		spec, err := s.askedSignIn(ctx, req)
		return spec, nil, err
	}
	if s.disks == nil || !onDisks(h) {
		spec, err := asked(run, generation, h)
		return spec, nil, err
	}
	if err := diskShape(h); err != nil {
		return runtime.Spec{}, nil, err
	}
	spec, err := asked(run, generation, withoutDisks(h, s.unlisten != nil, s.stateDirs, s.environments))
	if err != nil {
		return runtime.Spec{}, nil, err
	}
	if _, _, err = streamMounts("/", h); err != nil {
		return runtime.Spec{}, nil, err
	}
	b, err := s.disks(ctx, run, generation, h)
	if err != nil {
		return runtime.Spec{}, nil, err
	}
	spec.WorktreeHostPath, spec.WorktreeMountPath = b.Checkout, h.GetCheckouts()[0].GetTarget()
	spec.Mounts = sessionMounts(b, spec.Sudo)
	if h.GetCache() {
		// The engine names a VM's pool of caches by this path alone, and
		// one that is not published adds nothing to it: the cache starts
		// empty and goes with the VM.
		spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: b.cache, ContainerPath: runtime.SessionCache, Kind: runtime.MountCache})
		spec.CacheUnpublished = true
	}
	// The guest binds in order. A shared worker's fixed state directory
	// must follow every home share that would cover it.
	stateAt := 0
	if !s.stateDirs {
		for i, share := range h.GetHome() {
			if under(b.StateTarget, share.GetTarget()) {
				stateAt = len(spec.Mounts) + len(h.GetSockets()) + i + 1
			}
		}
	}
	spec.Mounts = append(spec.Mounts, b.withStateDirs(h)...)
	spec.Mounts = slices.Insert(spec.Mounts, stateAt, runtime.Mount{HostPath: b.State, Subpath: stateSubpath, ContainerPath: b.StateTarget, Kind: runtime.MountState})
	return spec, b.environment, spec.Validate()
}

// sessionMounts is what this machine gives every session VM on disks
// itself, as a server gives it to each of its own sessions: scratch space
// on the VM's own data disk, the managed settings file, and its own binary
// at the paths a session has the server's at. A controller sends none of
// them, and makes such a VM only for a session that has exactly these and
// only while it knows this machine to run its own build.
func sessionMounts(b Bound, sudo bool) []runtime.Mount {
	// The engine keeps scratch space on the VM's data disk and binds its
	// own binary: it reads no path of this machine for either.
	mounts := []runtime.Mount{
		{HostPath: b.State, ContainerPath: runtime.SessionScratch, Kind: runtime.MountScratch},
		{HostPath: b.settings, ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile},
	}
	for _, target := range coordtransport.ServerBinaryTargets(sudo) {
		mounts = append(mounts, runtime.Mount{HostPath: b.State, ContainerPath: target, ReadOnly: true, Kind: runtime.MountServerBinary})
	}
	return mounts
}

// sessionSettings keeps runtime.SessionSettings in a file of dir, which
// the engine reads at each boot, and returns that file.
func sessionSettings(dir string) (string, error) {
	file, want := filepath.Join(dir, "managed-settings.json"), runtime.SessionSettings()
	if got, err := os.ReadFile(file); err == nil && bytes.Equal(got, want) {
		return file, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "managed-settings-*")
	if err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(want)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	return file, nil
}
