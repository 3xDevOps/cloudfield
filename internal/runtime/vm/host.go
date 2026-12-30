package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Host is the engine as the agent of a host drives it: one call per
// operation on a session VM, named by its key, the session's run ID. The
// VMs live under DataDir/vm, as on a server; no Docker runtime is needed.
type Host struct{ e *engine }

// NewHost returns the engine of a host, which ends the VMs a stopped agent
// left lingering as a server's engine does.
func NewHost(cfg Config) (*Host, error) {
	if cfg.Images == nil || len(cfg.Monitor) == 0 || cfg.Helper == "" || cfg.HostCheck == nil {
		return nil, errors.New("vm runtime: the image store, the monitor command, the helper binary and the host check are required")
	}
	if err := cfg.Teams.check(cfg.DataDir); err != nil {
		return nil, err
	}
	e := newEngine(cfg, SystemdUnits{}, dialHelper)
	go e.settle(context.Background())
	e.warmBrowser()
	return &Host{e: e}, nil
}

type endKey struct{}

// EndingAt is ctx for a Create of a session VM that ends at end: systemd
// ends it then, however often the VM or this machine started before it.
func EndingAt(ctx context.Context, end time.Time) context.Context {
	return context.WithValue(ctx, endKey{}, end)
}

// End is the end EndingAt gave ctx, and zero where it gave none.
func End(ctx context.Context) time.Time {
	end, _ := ctx.Value(endKey{}).(time.Time)
	return end
}

// WorkerEnvironment names immutable raw disks verified for one create by
// the worker. Only Target is a path in the guest.
type WorkerEnvironment struct {
	Digest, Base, Program, Target string
}

type workerEnvironmentKey struct{}

// WithWorkerEnvironment keeps worker-local paths out of the controller's spec.
func WithWorkerEnvironment(ctx context.Context, env WorkerEnvironment) context.Context {
	return context.WithValue(ctx, workerEnvironmentKey{}, env)
}

// OverlapsWorkerState reports whether a guest mount would cover or be
// covered by the recovery disk at the standard worker target.
func OverlapsWorkerState(target string) bool {
	target = path.Clean(target)
	const state = hostproto.StateTarget
	return target == "/" || target == state || strings.HasPrefix(target, state+"/") || strings.HasPrefix(state, target+"/")
}

type ownDisksKey struct{}

// OnOwnDisks is ctx for a Create of a session VM whose checkout is on a
// disk of its own: one this machine would share from its files instead is
// not made, and the targets of its state mounts are made its user's.
func OnOwnDisks(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownDisksKey{}, true)
}

// Create makes a session, sign-in, or team sandbox VM. The
// guest of a session carries its run ID, which is the VM's key and, on a
// host that keeps teams apart, the key of a team's VM without its team.
// The VM has the end EndingAt gave ctx, which has not passed, or none.
//
// A host that keeps teams apart also makes the VM of a team's sign-in
// (vmkind.IsSignIn), which carries no run ID and always has an end.
func (h *Host) Create(ctx context.Context, spec runtime.Spec) error {
	at := h.e.place(spec.CreationKey)
	signIn := at.team != "" && vmkind.IsSignIn(at.name)
	kind, sandbox := vmkind.WorkerSandbox(at.name)
	run := at.name
	if signIn || sandbox {
		run = ""
	}
	if at.name == "" || spec.Env[coordtransport.RunIDEnv] != run {
		return fmt.Errorf("vm runtime: %q is not a session; a host runs session VMs only", spec.CreationKey)
	}
	if err := h.e.cfg.HostCheck(); err != nil {
		return err
	}
	end := End(ctx)
	if !end.IsZero() && !end.After(time.Now()) {
		return fmt.Errorf("vm runtime: session %q ended at %s", spec.CreationKey, end.UTC().Format(time.RFC3339))
	}
	env, selected := ctx.Value(workerEnvironmentKey{}).(WorkerEnvironment)
	onOwnDisks, _ := ctx.Value(ownDisksKey{}).(bool)
	if selected && (at.team == "" || signIn || sandbox || !onOwnDisks || !vmimage.ValidDigest(env.Digest) || len(spec.Programs) != 0) {
		return errors.New("vm runtime: expected a selected environment for a team session on its own disks")
	}
	if sandbox {
		if at.team == "" || end.IsZero() || !spec.Offline || onOwnDisks || spec.WorktreeHostPath != "" || len(spec.ExtraWorktrees) != 0 || len(spec.Programs) != 0 {
			return errors.New("vm runtime: expected a bounded offline team sandbox")
		}
		opts := options{Kind: kind, EndsAt: end}
		if kind == vmkind.Terminal {
			if len(spec.Mounts) != 1 || spec.Mounts[0].Kind != runtime.MountState || spec.Mounts[0].Subpath != "0" || spec.Mounts[0].ContainerPath != "/draft" {
				return errors.New("vm runtime: expected a private draft disk")
			}
			opts.Draft = true
			opts.OwnedDirs = []string{"/draft"}
		}
		_, err := h.e.create(ctx, spec.CreationKey, spec, opts)
		return err
	}
	if signIn {
		if end.IsZero() {
			return fmt.Errorf("vm runtime: sign-in %q has no end", spec.CreationKey)
		}
		_, err := h.e.create(ctx, spec.CreationKey, spec, options{Kind: vmkind.SignIn, EndsAt: end})
		return err
	}
	opts := options{Kind: vmkind.Session, Browser: true, EndsAt: end}
	if selected {
		opts.Environment = &env
	}
	if onOwnDisks {
		opts.OwnDisks = true
		// A host has no home to give a state mount's target its owner.
		for _, m := range spec.Mounts {
			if m.Kind == runtime.MountState {
				opts.OwnedDirs = append(opts.OwnedDirs, m.ContainerPath)
			}
		}
	}
	_, err := h.e.create(ctx, spec.CreationKey, spec, opts)
	return err
}

// Start boots the VM, guest calls included: the helper's ping, the user,
// the checkouts and the setup script.
func (h *Host) Start(ctx context.Context, key string) error   { return h.e.start(ctx, key) }
func (h *Host) Save(ctx context.Context, key string) error    { return h.e.save(ctx, key) }
func (h *Host) Restore(ctx context.Context, key string) error { return h.e.restore(ctx, key) }
func (h *Host) Pause(ctx context.Context, key string) error   { return h.e.pause(ctx, key) }
func (h *Host) Resume(ctx context.Context, key string) error  { return h.e.resume(ctx, key) }

// The longest each call that needs a VM's monitor runs on a host, past
// which the group freeze waits for it no longer: its own timers, some of
// which run on after their caller gave up, and a minute for the untimed
// rest (systemctl, fsync). A pause or resume of the monitor is two of its
// calls when the first fails (chAPI.move); a resume and a stop first ask
// for its state. A stop then thaws the session, signals Main twice and
// powers the VM off. A boot waits for the guest's helper, then sets up its
// checkouts, each for up to BootTimeout.
const (
	BootBound    = 2*BootTimeout + time.Minute
	RestoreBound = restoreTimeout + BootTimeout + time.Minute
	PauseBound   = 2*chAPITimeout + time.Minute
	ResumeBound  = 3*chAPITimeout + sessionFreezeTimeout + time.Minute
	StopBound    = 3*chAPITimeout + sessionFreezeTimeout + 2*helperCallTimeout + defaultStopGrace + killGrace + powerOffTimeout + time.Minute
	DestroyBound = destroySyncTimeout + powerOffTimeout + time.Minute
)

// SaveBound is a save's of a VM whose unit has memoryMiB (MemoryMiB): the
// monitor's state, two guest syncs and the wait between them, the pause,
// the snapshot's own timer, then either the monitor's shutdown or, after a
// failure, the resume, and a minute for the untimed fsync, renames and unit
// calls.
func SaveBound(memoryMiB int64) time.Duration {
	snapshot := chAPITimeout + time.Duration(memoryMiB<<20/snapshotRate)*time.Second
	return chAPITimeout + 2*syncTimeout + reportTimeout + 2*chAPITimeout + snapshot + 2*chAPITimeout + time.Minute
}

// MemoryMiB is the memory of key's unit, the guest's and its monitor's,
// read from its record alone: it asks nothing of a monitor a freeze may
// hold.
func (h *Host) MemoryMiB(key string) (int64, error) {
	if err := checkKey(key); err != nil {
		return 0, err
	}
	rec, err := h.e.load(key)
	if err != nil {
		return 0, err
	}
	return unitMemoryMiB(rec), nil
}

// End kills the VM without asking the guest; see engine.end.
func (h *Host) End(ctx context.Context, key string) error { return h.e.end(ctx, key) }

// ErrGroupFrozen refuses a graceful stop while the machine's VMs are
// frozen.
var ErrGroupFrozen = errors.New("the machine's VMs are frozen; a stop now would run the VM")

// Stop ends Main gracefully, which needs the guest to run: it is refused
// while the machine's VMs are frozen, and End is the way to end one then.
func (h *Host) Stop(ctx context.Context, key string, grace time.Duration) error {
	if h.e.groupFrozen(key) {
		return ErrGroupFrozen
	}
	return h.e.stop(ctx, key, grace)
}

// Destroy removes the VM, made or half made. While the machine's VMs are
// frozen the unit's stop would wait out its timeout, so it is killed first.
func (h *Host) Destroy(ctx context.Context, key string) error {
	if h.e.groupFrozen(key) {
		if err := h.e.end(ctx, key); err != nil {
			return err
		}
	}
	return h.e.destroy(ctx, key)
}

// StartNetwork records the primary's addresses, which no VM may reach,
// and sets the VMs' network up again for VMs that outlived the agent.
func (h *Host) StartNetwork(ctx context.Context, primary []netip.Addr) error {
	return h.e.startHostNetwork(ctx, primary)
}

// EgressGateway and EgressCreationKey are the VM network as the host's
// egress proxy reads it, as on a server.
func (h *Host) EgressGateway(ctx context.Context, _ bool) (netip.Addr, error) {
	if err := h.e.ensureNetwork(ctx); err != nil {
		return netip.Addr{}, err
	}
	return proxyAddr, nil
}

func (h *Host) EgressCreationKey(_ context.Context, ip netip.Addr) (string, error) {
	return h.e.egressKey(ip)
}

// BlockNewConnections rejects, or stops rejecting, every new connection a
// VM starts; open ones go on.
func (h *Host) BlockNewConnections(ctx context.Context, block bool) error {
	return h.e.blockNewConnections(ctx, block)
}

// VsockPath is the host side of the VM's vsock device, which guest.Dial
// takes.
func (h *Host) VsockPath(key string) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	return h.e.path(key, vsockSocket), nil
}

// Freeze and Thaw are the memory brake's freeze of one VM (freeze.go). The
// key names a cgroup path, so it is checked first.
func (h *Host) Freeze(key string) (bool, error) {
	if err := checkKey(key); err != nil {
		return false, err
	}
	return h.e.freeze(key)
}

func (h *Host) Thaw(key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return h.e.thaw(key)
}

// groupFrozen reads the freezer of each slice that holds key's unit: the
// one that holds every VM and, for a team's VM, its team's and those
// between the two. A frozen slice freezes what is in it, whatever the
// freezer of the unit itself reads.
func (e *engine) groupFrozen(key string) bool {
	top := filepath.Join(e.cgroupRoot, runtime.SessionSlice)
	dirs := []string{top}
	if team := e.place(key).team; team != "" {
		for dir := e.cfg.Teams.Cgroup(e.cgroupRoot, team); strings.HasPrefix(dir, top+string(filepath.Separator)); dir = filepath.Dir(dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		if data, err := os.ReadFile(filepath.Join(dir, "cgroup.freeze")); err == nil && strings.TrimSpace(string(data)) == "1" {
			return true
		}
	}
	return false
}

// VM is what the record and the unit say of one VM. Partial is a directory
// with no record, a create that stopped half way, or with a record from an
// earlier release that was refused (migrate): only Destroy and End act on
// it.
type VM struct {
	Key string
	// Kind is empty for a partial VM and for one made before VMs kept
	// their kind, which is a session's.
	Kind vmkind.Kind
	// EndsAt is set for a VM with an end.
	EndsAt      time.Time
	Partial     bool
	UnitActive  bool
	Frozen      bool
	Booted      bool
	Booting     bool
	Boots       int
	WakeCount   uint64
	Exited      bool
	ExitCode    int
	Saved       bool
	Snapshot    bool
	Paused      bool
	Image       string
	Fingerprint string
	User        string
	Env         []string
	// SecretEnv names the variables of Env whose values are secrets.
	SecretEnv    []string
	WorkingDir   string
	Sudo         bool
	MountTargets []string
}

// State reads key's VM, recording a booted one whose unit is gone as lost,
// as Inspect does. It returns runtime.ErrNotFound when key has no directory.
func (h *Host) State(ctx context.Context, key string) (VM, error) {
	return h.state(ctx, key, h.e.halted)
}

func (h *Host) state(ctx context.Context, key string, isHalted func(context.Context, string) bool) (VM, error) {
	if err := checkKey(key); err != nil {
		return VM{}, fmt.Errorf("%w: %w", runtime.ErrNotFound, err)
	}
	if _, err := os.Stat(h.e.dir(key)); errors.Is(err, fs.ErrNotExist) {
		return VM{}, fmt.Errorf("vm runtime: VM %q: %w", key, runtime.ErrNotFound)
	}
	up, err := h.e.running(ctx, key)
	if err != nil {
		return VM{}, err
	}
	vm := VM{Key: key, UnitActive: up, Frozen: h.e.frozen(key)}
	rec, err := h.e.current(ctx, key)
	if errors.Is(err, runtime.ErrNotFound) {
		// A destroy may have removed the whole VM since the first look.
		if _, statErr := os.Stat(h.e.dir(key)); errors.Is(statErr, fs.ErrNotExist) {
			return VM{}, err
		}
		vm.Partial = true
		return vm, nil
	}
	if errors.Is(err, errRecordRefused) {
		slog.Warn("vm runtime: a VM's record was refused; only a destroy acts on it", "vm", key, "error", err)
		vm.Partial = true
		return vm, nil
	}
	if err != nil {
		return VM{}, err
	}
	_, err = os.Stat(filepath.Join(h.e.path(key, snapshotDir), "config.json"))
	vm.Snapshot = err == nil
	vm.Kind, vm.EndsAt = rec.Kind, rec.EndsAt
	vm.Booted, vm.Booting, vm.Boots = rec.Booted, h.e.flag(h.e.booting, key), rec.Boots
	vm.WakeCount = rec.WakeCount
	// A frozen monitor takes the API's connection and never answers.
	halted := up && !vm.Frozen && !h.e.groupFrozen(key) && isHalted(ctx, key)
	vm.Exited, vm.ExitCode, vm.Saved, vm.Paused = rec.Exited, rec.ExitCode, rec.Saved, rec.Frozen || halted
	vm.Image, vm.Fingerprint, vm.User, vm.Env, vm.SecretEnv = rec.Image, rec.Fingerprint, rec.User, rec.Env, rec.SecretEnv
	vm.WorkingDir, vm.Sudo, vm.MountTargets = rec.WorkingDir, rec.Sudo, mountTargets(rec)
	return vm, nil
}

// List reads every VM directory, partial ones included.
func (h *Host) List(ctx context.Context) ([]VM, error) {
	return h.list(ctx, false)
}

// ListForCensus gives each monitor a share of the observation budget.
// An unanswered probe is no evidence of a pause. The unit and record
// reads still have the full census deadline.
func (h *Host) ListForCensus(ctx context.Context) ([]VM, error) {
	return h.list(ctx, true)
}

func (h *Host) list(ctx context.Context, census bool) ([]VM, error) {
	folders, err := h.e.folders()
	if err != nil {
		return nil, err
	}
	isHalted := h.e.halted
	if census && len(folders) > 0 {
		share := time.Until(meterDeadline(ctx)) / time.Duration(len(folders))
		isHalted = func(ctx context.Context, key string) bool {
			probe, cancel := context.WithTimeout(ctx, share)
			defer cancel()
			return h.e.halted(probe, key)
		}
	}
	var vms []VM
	for _, key := range folders {
		vm, err := h.state(ctx, key, isHalted)
		if errors.Is(err, runtime.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		vms = append(vms, vm)
	}
	return vms, nil
}
