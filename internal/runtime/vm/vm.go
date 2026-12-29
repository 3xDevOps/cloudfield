// Package vm runs each session in its own Cloud Hypervisor virtual machine
// behind runtime.Runtime. Every other container kind, and every image
// operation, still goes to Docker until it moves into a VM as well.
package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// idPrefix marks a VM's runtime.ID; Docker IDs are hex and never carry it.
const idPrefix = "vm-"

// Runtime sends session containers to VMs and everything else to the
// embedded Docker runtime, whose optional methods it keeps.
type Runtime struct {
	*runtime.Docker
	vms *engine
	// stopped are the Docker terminal containers RetireDockerContainers
	// kept, with their creation keys. Only RemoveReplacedContainer removes
	// them, so a server switched back to docker finds them as they were,
	// even when a terminal open finds one first by the ID its record kept.
	stopped sync.Map
	// remote runs the session VMs on hosts; nil on a server with none.
	remote *remote
}

var (
	_ runtime.Runtime              = (*Runtime)(nil)
	_ runtime.ManagedExecRuntime   = (*Runtime)(nil)
	_ runtime.SudoRuntime          = (*Runtime)(nil)
	_ runtime.CapacityRuntime      = (*Runtime)(nil)
	_ runtime.InitPIDRuntime       = (*Runtime)(nil)
	_ runtime.MemoryEventsRuntime  = (*Runtime)(nil)
	_ runtime.MemoryUseRuntime     = (*Runtime)(nil)
	_ runtime.BrowserRuntime       = (*Runtime)(nil)
	_ runtime.SaveRuntime          = (*Runtime)(nil)
	_ runtime.StartPriorityRuntime = (*Runtime)(nil)
	_ runtime.HaltRuntime          = (*Runtime)(nil)
	_ runtime.EndRuntime           = (*Runtime)(nil)
)

// Config names what a VM is built from. Monitor is the command that runs
// Monitor inside each VM's systemd unit: the server binary and its
// vm-monitor subcommand.
// BrowserImage is the development browser's image, whose disk every session
// VM gets.
type Config struct {
	Docker       *runtime.Docker
	DataDir      string
	Images       Images
	Monitor      []string
	Helper       string
	BrowserImage string
	// CheckoutDisks, when set, puts the session checkouts it knows on disks
	// of their own instead of sharing them from the server.
	CheckoutDisks CheckoutDisks
	// ProgramUnit, when set, finds the file or directory in home that
	// ~/.local/bin/<executable> runs from, which a session VM may load from a
	// disk of its own (memberhome.ProgramUnit).
	ProgramUnit func(home, executable string) (string, error)
	// MinFreeDisk is the server's free-disk reserve override, which every
	// VM's file service holds the data filesystem to (home.Reserve).
	MinFreeDisk int64
	// HostCheck runs before each new VM: its error is why this host may
	// start none, and Create fails with it. VMs that exist keep running,
	// sleeping and waking.
	HostCheck func() error
	// Hosts, when set, is how a session whose run lives on another machine
	// reaches its VM there.
	Hosts Hosts
	// PinnedLogin, when set, reports whether an unmarked mount of a VM is a
	// login file the scheduler now marks runtime.MountPinned. A cold start
	// marks it, so a VM made before the mark gets it with no guest handle of
	// the file alive.
	PinnedLogin func(runtime.Mount) bool
	// Helpers lets each VM booted from now on run its session's helpers
	// beside it (engineering/vm-guest.md#helpers). Off, as it is unless a
	// caller sets it, the guest refuses every helper call.
	Helpers bool
	// Teams, when set, keeps each team's VMs on a host apart. Only NewHost
	// takes one.
	Teams *TeamLayout
	// controller, which NewController sets, refuses every VM here.
	controller bool
}

// New returns a Runtime that keeps its VMs under DataDir/vm, and starts
// building the browser's disk.
func New(cfg Config) (*Runtime, error) {
	if cfg.Teams != nil {
		return nil, errors.New("vm runtime: a team layout is a host's (NewHost); a server's runtime keeps no teams apart")
	}
	if cfg.Docker == nil || cfg.Images == nil || len(cfg.Monitor) == 0 || cfg.Helper == "" || cfg.HostCheck == nil {
		return nil, errors.New("vm runtime: Docker, the image store, the monitor command, the helper binary and the host check are required")
	}
	rt := &Runtime{Docker: cfg.Docker}
	if cfg.Hosts != nil {
		var err error
		if rt.remote, err = newRemote(context.Background(), cfg.Hosts); err != nil {
			return nil, err
		}
	}
	rt.vms = newEngine(cfg, SystemdUnits{}, dialHelper)
	if rt.remote != nil {
		rt.vms.remoteGuest = rt.remote.guest
	}
	go rt.vms.settle(context.Background())
	go rt.vms.dropRescue(context.Background())
	rt.vms.warmBrowser()
	return rt, nil
}

// isSession matches a session container, which carries its run ID both as
// creation key and in CLOUDFIELD_RUN_ID.
func isSession(spec runtime.Spec) bool {
	return spec.CreationKey != "" && spec.Env[coordtransport.RunIDEnv] == spec.CreationKey
}

// kindVM is the VM name and options of a creation key of one of the kinds
// the scheduler makes by key: the rest of the key is the member, and for
// the agent updater the agent too.
func kindVM(key string) (string, options, bool) {
	k, name, ok := vmkind.ByCreationKey(key)
	if !ok {
		return "", options{}, false
	}
	return name, options{Kind: k.Kind, Lifetime: k.Lifetime}, true
}

// vmFor is the routing rule: sessions and the kinds run in VMs, everything
// else in Docker.
func vmFor(spec runtime.Spec) (string, options, bool) {
	if name, opts, ok := kindVM(spec.CreationKey); ok {
		return name, opts, true
	}
	return spec.CreationKey, options{Kind: vmkind.Session, Browser: true}, isSession(spec)
}

func vmKey(id runtime.ID) (string, bool) {
	return strings.CutPrefix(string(id), idPrefix)
}

func (r *Runtime) Create(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	name, opts, ok := vmFor(spec)
	if !ok {
		return r.Docker.Create(ctx, spec)
	}
	if r.remote != nil && isSession(spec) {
		host, generation, err := r.remote.hosts.Machine(ctx, name)
		if err != nil {
			return "", fmt.Errorf("vm runtime: find the machine of session %s: %w", name, err)
		}
		if host != "" {
			err = r.remote.create(ctx, name, host, generation, spec)
			if errors.Is(err, ErrGivenUp) {
				if host, generation, err = r.remote.hosts.Machine(ctx, name); err == nil {
					err = r.remote.create(ctx, name, host, generation, spec)
				}
			}
			if err != nil {
				return "", err
			}
			return runtime.ID(idPrefix + name), nil
		}
		// What a create that made nothing left known of another machine.
		r.remote.forget(name)
	}
	if err := r.vms.cfg.HostCheck(); err != nil {
		return "", err
	}
	return r.vms.create(ctx, name, spec, opts)
}

// dockerStopGrace is short: a terminal's interactive shell ignores SIGTERM,
// and a kill loses nothing of a container's filesystem.
const dockerStopGrace = time.Second

// RetireDockerContainers ends the containers Docker still has of members'
// kinds that now run in VMs, as the server left them when it ran them in
// Docker. FindByCreationKey no longer finds them, so each is replaced by a
// VM at its next use. A terminal's is stopped and kept: it holds its
// member's unsaved changes for a server switched back to docker, until
// RemoveReplacedContainer. The others are removed: a docker server reuses
// none of them, it removes each before it creates the next. Only these
// members' containers are touched: another server may share the daemon. The
// server runs it at start, before it recovers anything; it logs each
// container.
func (r *Runtime) RetireDockerContainers(ctx context.Context, members []string) {
	keys, err := r.CreationKeys(ctx)
	if err != nil {
		slog.Warn("vm runtime: list Docker's containers to retire the ones VMs replace", "error", err)
		return
	}
	for key, id := range keys {
		if !memberKind(key, members) {
			continue
		}
		// A terminal's is the one such container that holds anything.
		if k, _, _ := vmkind.ByCreationKey(key); k.Kind != vmkind.Terminal {
			if err := r.Docker.Destroy(ctx, id); err != nil {
				slog.Warn("vm runtime: remove a container a VM replaces", "creation_key", key, "container", id, "error", err)
				continue
			}
			slog.Info("vm runtime: removed a container a VM replaces", "creation_key", key, "container", id)
			continue
		}
		r.stopped.Store(id, key)
		if err := r.Docker.Stop(ctx, id, dockerStopGrace); err != nil {
			slog.Warn("vm runtime: stop a terminal container a VM replaces", "creation_key", key, "container", id, "error", err)
			continue
		}
		slog.Info("vm runtime: stopped a terminal container a VM replaces; it stays in Docker until its member resets or is removed, or disk space runs low", "creation_key", key, "container", id)
	}
}

// RemoveReplacedContainer removes the terminal container that
// RetireDockerContainers kept for key, with the unsaved changes it holds,
// and reports whether it did. With onlyStopped it leaves a running one: a
// terminal open adopts a container that would not stop as the live terminal.
func (r *Runtime) RemoveReplacedContainer(ctx context.Context, key string, onlyStopped bool) (bool, error) {
	var id runtime.ID
	r.stopped.Range(func(kept, of any) bool {
		if of == key {
			id = kept.(runtime.ID)
		}
		return id == ""
	})
	if id == "" {
		return false, nil
	}
	if onlyStopped {
		switch pid, err := r.Docker.InitPID(ctx, id); {
		case err != nil && !errors.Is(err, runtime.ErrNotFound):
			return false, fmt.Errorf("vm runtime: inspect the container a VM replaced as %s: %w", key, err)
		case pid != 0:
			return false, nil
		}
	}
	if err := r.Docker.Destroy(ctx, id); err != nil {
		return false, fmt.Errorf("vm runtime: remove the container a VM replaced as %s: %w", key, err)
	}
	r.stopped.Delete(id)
	slog.Info("vm runtime: removed a terminal container a VM replaced", "creation_key", key, "container", id)
	return true, nil
}

// memberKind reports whether key is the creation key of one of members'
// containers of a kind that runs in a VM: after the kind's prefix comes the
// member, alone or followed by a dash and the agent.
func memberKind(key string, members []string) bool {
	k, name, ok := vmkind.ByCreationKey(key)
	rest := strings.TrimPrefix(name, k.NamePrefix)
	return ok && slices.ContainsFunc(members, func(m string) bool { return rest == m || strings.HasPrefix(rest, m+"-") })
}

func (r *Runtime) Start(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.boot(ctx, v)
	}
	if v, ok := r.onHostBrowser(id); ok {
		return r.remote.startBrowser(ctx, v)
	}
	if key, ok := browserKey(id); ok {
		return r.vms.startBrowser(ctx, key)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.startKept(ctx, key)
	}
	return r.Docker.Start(ctx, id)
}

func (r *Runtime) Pause(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "pause")
	}
	if v, ok := r.onHostBrowser(id); ok {
		return r.remote.pauseBrowser(ctx, v, true)
	}
	if key, ok := browserKey(id); ok {
		return r.vms.pauseBrowser(ctx, key, true)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.pause(ctx, key)
	}
	if place, ok := helperPlace(id); ok {
		return r.freezeHelper(ctx, place, true)
	}
	return r.Docker.Pause(ctx, id)
}

func (r *Runtime) Resume(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "resume")
	}
	if v, ok := r.onHostBrowser(id); ok {
		return r.remote.pauseBrowser(ctx, v, false)
	}
	if key, ok := browserKey(id); ok {
		return r.vms.pauseBrowser(ctx, key, false)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.resume(ctx, key)
	}
	if place, ok := helperPlace(id); ok {
		return r.freezeHelper(ctx, place, false)
	}
	return r.Docker.Resume(ctx, id)
}

func (r *Runtime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "stop")
	}
	if key, ok := vmKey(id); ok {
		return r.vms.stop(ctx, key, grace)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.stopSessionHelper(ctx, place)
	}
	return r.Docker.Stop(ctx, id, grace)
}

// End kills a VM's unit, which a halted or frozen guest does not hold up as
// it does a graceful stop; a container is killed with no grace.
func (r *Runtime) End(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "end")
	}
	if key, ok := vmKey(id); ok {
		return r.vms.end(ctx, key)
	}
	return r.Docker.Stop(ctx, id, 0)
}

func (r *Runtime) Destroy(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.destroy(ctx, v)
	}
	if _, ok := r.stopped.Load(id); ok {
		return nil
	}
	if v, ok := r.onHostBrowser(id); ok {
		return r.remote.stopBrowser(ctx, v)
	}
	if key, ok := browserKey(id); ok {
		return r.vms.destroyBrowser(ctx, key)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.destroy(ctx, key)
	}
	return r.Docker.Destroy(ctx, id)
}

func (r *Runtime) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	if v, ok := r.onHost(id); ok {
		return r.remote.attach(ctx, v)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.attach(ctx, key)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.attachSessionHelper(ctx, place)
	}
	return r.Docker.Attach(ctx, id)
}

func (r *Runtime) ContainerIP(ctx context.Context, id runtime.ID) (string, error) {
	if v, ok := r.onHost(id); ok {
		return "", v.notHere("read the address of")
	}
	if key, ok := vmKey(id); ok {
		return r.vms.containerIP(ctx, key)
	}
	return r.Docker.ContainerIP(ctx, id)
}

func (r *Runtime) ExecTTY(ctx context.Context, id runtime.ID, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.execTTY(ctx, key, argv, workDir, cols, rows)
	}
	return r.Docker.ExecTTY(ctx, id, argv, workDir, cols, rows)
}

func (r *Runtime) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.exec(ctx, key, argv, workDir)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.execIn(ctx, place, argv, workDir)
	}
	return r.Docker.Exec(ctx, id, argv, workDir)
}

// WorkerSignal binds a Background turn's completion to its current VM.
// A retry must never signal a replacement with the same runtime ID.
func (r *Runtime) WorkerSignal(id runtime.ID, sig syscall.Signal) func(context.Context) error {
	v, ok := r.onHost(id)
	if !ok {
		return nil
	}
	return func(ctx context.Context) error {
		if sig != syscall.SIGUSR1 && sig != syscall.SIGUSR2 {
			return v.notHere("signal")
		}
		if current, _ := r.remote.on(v.run); current != v {
			return v.gone()
		}
		if _, err := r.remote.running(ctx, v, "signal"); err != nil {
			return err
		}
		h, err := r.remote.helperOf(v)
		if err != nil {
			return err
		}
		if err := h.Process(guest.MainID).Signal(ctx, sig); err != nil {
			return fmt.Errorf("vm runtime: signal the main process of VM %s on machine %s: %w", v.run, v.host, err)
		}
		return nil
	}
}

func (r *Runtime) Signal(ctx context.Context, id runtime.ID, sig syscall.Signal) error {
	if send := r.WorkerSignal(id, sig); send != nil {
		return send(ctx)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.signal(ctx, key, sig)
	}
	return r.Docker.Signal(ctx, id, sig)
}

func (r *Runtime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	if v, ok := r.onHost(id); ok {
		return r.remote.wait(ctx, v)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.wait(ctx, key)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.waitSessionHelper(ctx, place)
	}
	return r.Docker.Wait(ctx, id)
}

func (r *Runtime) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	if v, ok := r.onHost(id); ok {
		return r.remote.inspect(ctx, v)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.inspect(ctx, key)
	}
	// A helper runs as its session does, in the image and under the mounts
	// of the session's VM.
	if place, ok := helperPlace(id); ok {
		return r.vms.inspect(ctx, place.key)
	}
	return r.Docker.Inspect(ctx, id)
}

// FindByCreationKey finds the kinds only among VMs, and a session among VMs
// first: its key names a VM only when it was created under this runtime.
func (r *Runtime) FindByCreationKey(ctx context.Context, key string) (runtime.ID, error) {
	if _, ok := r.remote.on(key); ok {
		return runtime.ID(idPrefix + key), nil
	}
	if name, _, ok := kindVM(key); ok {
		return r.vms.find(name)
	}
	if id, ok := r.remote.findBrowser(key); ok {
		return id, nil
	}
	if id, err := r.vms.findBrowser(key); !errors.Is(err, runtime.ErrNotFound) {
		return id, err
	}
	id, err := r.vms.find(key)
	if !errors.Is(err, runtime.ErrNotFound) {
		return id, err
	}
	return r.Docker.FindByCreationKey(ctx, key)
}

// EgressGateway is where session VMs reach the egress proxy. It sets up the
// VMs' network whether or not create is set, so the server's start
// rebuilds the firewall of VMs that outlived the last server.
func (r *Runtime) EgressGateway(ctx context.Context, _ bool) (netip.Addr, error) {
	if err := r.vms.ensureNetwork(ctx); err != nil {
		return netip.Addr{}, err
	}
	return proxyAddr, nil
}

// EgressCreationKey answers only for VMs: Docker's egress containers have
// no route to the VMs' proxy address.
func (r *Runtime) EgressCreationKey(_ context.Context, ip netip.Addr) (string, error) {
	return r.vms.egressKey(ip)
}

// Cgroups names a VM's unit, in which its monitor runs, and a container's
// Docker cgroup.
func (r *Runtime) Cgroups(ctx context.Context) func(runtime.ID) (string, error) {
	docker := r.Docker.Cgroups(ctx)
	return func(id runtime.ID) (string, error) {
		if key, ok := vmKey(id); ok {
			return "/" + runtime.SessionSlice + "/" + unitName(key), nil
		}
		return docker(id)
	}
}

func (r *Runtime) CheckCodexHome(ctx context.Context, id runtime.ID, base, target string) error {
	_, isVM := vmKey(id) // Local and remote VMs share the same ID prefix.
	_, isBrowser := browserKey(id)
	if isVM || isBrowser {
		return fmt.Errorf("vm runtime: verifying a named Codex home requires a Docker container: %w", errors.ErrUnsupported)
	}
	return r.Docker.CheckCodexHome(ctx, id, base, target)
}

func (r *Runtime) InitPID(ctx context.Context, id runtime.ID) (int, error) {
	if v, ok := r.onHost(id); ok {
		return 0, v.notHere("read the init process of")
	}
	if key, ok := vmKey(id); ok {
		return r.vms.initPID(ctx, key)
	}
	return r.Docker.InitPID(ctx, id)
}

func (r *Runtime) MemoryEvents(ctx context.Context, id runtime.ID) (runtime.MemoryEvents, bool, error) {
	if v, ok := r.onHost(id); ok {
		// Its machine counts them: there is no counter here to read.
		return runtime.MemoryEvents{}, true, fmt.Errorf("%w: %w", v.notHere("read the memory events of"), fs.ErrNotExist)
	}
	key, ok := vmKey(id)
	if !ok {
		return runtime.MemoryEvents{}, false, nil
	}
	events, err := r.vms.memoryEvents(ctx, key)
	return events, true, err
}

func (r *Runtime) StartExecTTY(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.startManagedExec(ctx, key, spec, true)
	}
	if place, ok := helperPlace(id); ok {
		return nil, fmt.Errorf("vm runtime: helper %s runs beside its session in VM %s, where no terminal is opened for it", place.helper.Run, place.key)
	}
	return r.Docker.StartExecTTY(ctx, id, spec)
}

func (r *Runtime) StartExecPipe(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.startManagedExec(ctx, key, spec, false)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.startExecIn(ctx, place, spec, false)
	}
	return r.Docker.StartExecPipe(ctx, id, spec)
}

func (r *Runtime) RecoverExec(ctx context.Context, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	if key, ok := vmKey(identity.ContainerID); ok {
		return r.vms.recoverExec(ctx, key, identity)
	}
	if place, ok := helperPlace(identity.ContainerID); ok {
		return r.vms.recoverExecIn(ctx, place, identity)
	}
	return r.Docker.RecoverExec(ctx, identity)
}

func (r *Runtime) DialSocket(ctx context.Context, id runtime.ID, path string) (io.ReadWriteCloser, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.dialSocket(ctx, execPlace{key: key}, path)
	}
	if place, ok := helperPlace(id); ok {
		return r.vms.dialSocket(ctx, place, path)
	}
	return nil, fmt.Errorf("runtime: connect to a socket in container %s: %w", id, errors.ErrUnsupported)
}

func (r *Runtime) SettingUp(id runtime.ID) bool {
	if v, ok := r.onHost(id); ok {
		return r.remote.booting(v)
	}
	if key, ok := vmKey(id); ok {
		return r.vms.settingUp(key)
	}
	return r.Docker.SettingUp(id)
}

func (r *Runtime) ExecAttached(ctx context.Context, id runtime.ID, spec runtime.AttachedExec) (int, error) {
	if key, ok := vmKey(id); ok {
		return r.vms.execAttached(ctx, key, spec)
	}
	return r.Docker.ExecAttached(ctx, id, spec)
}

func (r *Runtime) CreateBrowser(ctx context.Context, spec runtime.BrowserSpec) (runtime.ID, error) {
	if v, ok := r.onHost(spec.RunContainer); ok {
		base, err := r.vms.cfg.Images.LookupBase(r.vms.cfg.BrowserImage)
		if errors.Is(err, runtime.ErrNotFound) {
			r.vms.warmBrowser()
		}
		if err != nil {
			return "", fmt.Errorf("vm runtime: the browser's image, which this server builds first: %w", err)
		}
		return r.remote.createBrowser(ctx, v, spec, base.Config.Env)
	}
	if key, ok := vmKey(spec.RunContainer); ok {
		return r.vms.createBrowser(ctx, key, spec)
	}
	return r.Docker.CreateBrowser(ctx, spec)
}

func (r *Runtime) InspectBrowser(ctx context.Context, id runtime.ID) (runtime.BrowserInfo, error) {
	if v, ok := r.onHostBrowser(id); ok {
		return r.remote.inspectBrowser(ctx, v)
	}
	if key, ok := browserKey(id); ok {
		return r.vms.inspectBrowser(ctx, key)
	}
	return r.Docker.InspectBrowser(ctx, id)
}

func (r *Runtime) Capacity(ctx context.Context) (runtime.HostCapacity, error) {
	capacity, err := r.Docker.Capacity(ctx)
	if err != nil {
		return capacity, err
	}
	fs, err := r.vms.filesystem()
	if err != nil {
		return runtime.HostCapacity{}, fmt.Errorf("vm runtime: VM disk capacity: %w", err)
	}
	capacity.Filesystems = append(capacity.Filesystems, fs)
	return capacity, nil
}

// ContainerStats adds every running VM to Docker's sample. A VM that cannot
// be sampled is left out and named in the error, like a failed container.
func (r *Runtime) ContainerStats(ctx context.Context) ([]runtime.ContainerStat, error) {
	stats, dockerErr := r.Docker.ContainerStats(ctx)
	vms, vmErr := r.vms.stats(ctx)
	return append(stats, vms...), errors.Join(dockerErr, vmErr)
}

func (r *Runtime) Saves(id runtime.ID) bool {
	_, ok := vmKey(id)
	return ok
}

func (r *Runtime) Save(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "save")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM can be saved; Docker containers cannot")
	}
	return r.vms.save(ctx, key)
}

// WarmWakeOnly keeps a worker guest resident until the runtime can also
// boot its disks with a new agent command.
func (r *Runtime) WarmWakeOnly(id runtime.ID) bool {
	if _, ok := r.onHost(id); !ok {
		return false
	}
	_, ok := r.remote.hosts.(SessionSleeper)
	return ok
}

func (r *Runtime) Halt(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		hosts, ok := r.remote.hosts.(SessionSleeper)
		if !ok {
			return v.notHere("halt")
		}
		r.remote.mu.Lock()
		at := HostRun{Run: v.run, Host: v.host, Generation: v.generation}
		r.remote.mu.Unlock()
		saved, err := hosts.SleepSession(ctx, at)
		r.remote.mu.Lock()
		v.savedPause = saved
		r.remote.mu.Unlock()
		return err
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM can be halted; Docker containers cannot")
	}
	return r.vms.halt(ctx, key)
}

func (r *Runtime) Unhalt(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		hosts, ok := r.remote.hosts.(SessionSleeper)
		if !ok {
			return v.notHere("unhalt")
		}
		r.remote.mu.Lock()
		at, saved := HostRun{Run: v.run, Host: v.host, Generation: v.generation}, v.savedPause
		r.remote.mu.Unlock()
		if err := hosts.WakeSession(ctx, at, saved); err != nil {
			return fmt.Errorf("%w: %w", runtime.ErrHaltPending, err)
		}
		return nil
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM can be halted; Docker containers cannot")
	}
	return r.vms.unhalt(ctx, key)
}

func (r *Runtime) Halted(ctx context.Context, id runtime.ID) bool {
	if v, ok := r.onHost(id); ok {
		if _, ok := r.remote.hosts.(SessionSleeper); !ok {
			return false
		}
		st, err := r.remote.running(ctx, v, "check pause of")
		return err == nil && st.GetPaused() && !st.GetPartial() && !r.remote.replaced(v)
	}
	key, ok := vmKey(id)
	return ok && r.vms.halted(ctx, key)
}

func (r *Runtime) SavedMemory(ctx context.Context, id runtime.ID) (uint64, error) {
	if v, ok := r.onHost(id); ok {
		return 0, v.notHere("read the saved memory of")
	}
	key, ok := vmKey(id)
	if !ok {
		return 0, nil
	}
	return r.vms.savedMemory(ctx, key)
}

func (r *Runtime) Restore(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.call(ctx, v, "restore")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM can be restored; Docker containers cannot")
	}
	err := r.vms.restore(ctx, key)
	runtime.Step(ctx, "saved_state")
	return err
}

func (r *Runtime) SetCommand(_ context.Context, id runtime.ID, command []string) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("set the command of")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM takes a new command; Docker containers cannot")
	}
	return r.vms.setCommand(key, command)
}

func (e *engine) setCommand(key string, command []string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	rec.Command = command
	return e.store(rec)
}

func (r *Runtime) PublishCache(_ context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("publish the cache of")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM has a cache disk to publish; Docker containers cannot")
	}
	return r.vms.publishCache(key)
}

func (e *engine) publishCache(key string) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	rec.CacheUnpublished = false
	return e.store(rec)
}

func (r *Runtime) SetCacheMount(_ context.Context, id runtime.ID, m runtime.Mount) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("set the cache mount of")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM has a cache mount; Docker containers cannot")
	}
	return r.vms.setCacheMount(key, m)
}

// setCacheMount sets the record's cache mount, which names the pool a cold boot
// builds a disk over and a stop promotes one to, and whose overlay keeps an
// isolated session's cache out of the pool. It adds the mount when the record
// has none, as a migrated record does, and overwrites one already present.
func (e *engine) setCacheMount(key string, m runtime.Mount) error {
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	for i := range rec.Mounts {
		if rec.Mounts[i].Kind == runtime.MountCache {
			if rec.Mounts[i] == m {
				return nil
			}
			rec.Mounts[i] = m
			return e.store(rec)
		}
	}
	rec.Mounts = append(rec.Mounts, m)
	return e.store(rec)
}

// SessionVMs tells the scheduler that sessions run in VMs, whose host files
// need no ownership pass.
func (r *Runtime) SessionVMs() {}
