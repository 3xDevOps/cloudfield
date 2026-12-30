// Package runtime is the pluggable container runtime seam. It defines how
// Cloudfield creates, drives, and observes run containers without naming any
// concrete engine: Docker is the v1 implementation, and future backends
// (Podman, firecracker, remote runner nodes) implement the same interface.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ID identifies a container within the Runtime that created it. It is opaque
// to callers.
type ID string

// ErrNotFound reports that no container matches a lookup. Returned by
// FindByCreationKey when no container carries the key.
var ErrNotFound = errors.New("runtime: container not found")

// MachineListError means the machine could not say which VMs it runs.
type MachineListError struct {
	Host string
	Err  error
}

func (e *MachineListError) Error() string {
	return fmt.Sprintf("vm runtime: list the VMs of machine %s: %v", e.Host, e.Err)
}

func (e *MachineListError) Unwrap() error { return e.Err }

// ErrValuesChanged reports a VM that no longer holds the values of its
// named variables as they were written when it was made: it starts no
// process, now or at a later try.
var ErrValuesChanged = errors.New("runtime: the VM's kept values changed")

// ErrUnstartableImage reports a container that cannot start because of its
// image, not its settings: an older image may still start.
var ErrUnstartableImage = errors.New("runtime: the image cannot start a container")

// ErrStartLater reports a kept container that failed to start for a reason
// of the host's, not its own, such as a VM monitor that could not run: a
// later start may succeed, so a caller keeps the container, and what only it
// holds, rather than replace it.
var ErrStartLater = errors.New("runtime: the host could not start the container now")

// FilesystemCapacity is available capacity at a verified runtime storage root.
// Name describes its role, not a private host path. Roots may share a filesystem.
type FilesystemCapacity struct {
	Name       string
	TotalBytes uint64
	FreeBytes  uint64
	Holds      Storage
}

// Storage is the one kind of sandbox whose disks a storage root holds:
// removing a sandbox of the other kind frees nothing there. The zero value
// is a root not known to hold only one.
type Storage int

const (
	ContainerStorage Storage = iota + 1
	VMStorage
)

// HostCapacity samples actual available host resources, not container ceilings.
type HostCapacity struct {
	Filesystems          []FilesystemCapacity
	MemoryTotalBytes     uint64
	MemoryAvailableBytes uint64
}

// CapacityRuntime optionally provides verified host capacity for admission.
// An error means capacity is unknown; callers must not interpret it as zero.
type CapacityRuntime interface {
	Capacity(context.Context) (HostCapacity, error)
}

// InitPIDRuntime optionally reports a container's init process ID in the host
// PID namespace, so a caller on the same host can find its cgroup. A stopped
// container reports 0.
type InitPIDRuntime interface {
	InitPID(context.Context, ID) (int, error)
}

// CgroupRuntime optionally names the cgroup v2 path of a container's own
// cgroup, as "/cloudfield.slice/docker-<id>.scope": every process of the
// container runs in it or below it. The namer Cgroups returns asks a
// daemon at most once, its failure included.
type CgroupRuntime interface {
	Cgroups(context.Context) func(ID) (string, error)
}

// MemoryEventsRuntime optionally reports out-of-memory kills inside a
// container whose own kernel does the killing, where its host cgroup cannot
// see them. ok is false for a container its host cgroup accounts for.
type MemoryEventsRuntime interface {
	MemoryEvents(context.Context, ID) (events MemoryEvents, ok bool, err error)
}

// MemoryEvents counts kills since the container started; LimitBytes is 0
// when unknown.
type MemoryEvents struct {
	OOMKills   uint64
	LimitBytes uint64
}

// MemoryUseRuntime optionally reports what each running container holds of
// the host's memory, where the container's own count misses some of it, as
// a VM's guest counts its page cache as available while the host holds it.
// With an error it still reports every container it could measure.
type MemoryUseRuntime interface {
	MemoryUse(context.Context) (map[ID]uint64, error)
}

// SaveRuntime optionally writes a running container's memory and device
// state to disk and ends it, then later restores it with every process
// where it was. A container that was saved and not restored is stopped:
// Inspect reports it exited and Wait returns; Stop or Start discards the
// saved state. Saves reports whether a container can be saved at all, and
// SavedMemory the memory a Restore loads back, 0 for one not saved, once a
// save or restore under way has finished, or an error once ctx ends first;
// with an error, the most it may.
// Restore of a container that holds no saved state fails with ErrNotSaved,
// and one that failed before it loaded the saved state, which it keeps,
// with ErrNotLoaded.
// SetCommand replaces the main command the next Start of a stopped
// container runs, so one that starts again from its disk does not run its
// launch command, with the task, again.
type SaveRuntime interface {
	Saves(ID) bool
	Save(context.Context, ID) error
	Restore(context.Context, ID) error
	SavedMemory(context.Context, ID) (uint64, error)
	SetCommand(context.Context, ID, []string) error
}

// FreezeRuntime optionally stops a running container where it stands, at
// once and without its help, so it takes no more of the host's memory, and
// lets it run on later. A frozen container keeps its memory and answers
// nothing. Freeze reports whether it froze the container, false for one
// already frozen, and fails without waiting on one that does not run or
// that the runtime is starting, stopping, saving or restoring. Frozen lists
// the frozen containers, the longest frozen first. Save thaws the container
// it saves, and Stop and Destroy the one they end.
type FreezeRuntime interface {
	Freeze(ID) (bool, error)
	Frozen() []ID
	Thaw(ID) error
}

// HomeLockRuntime optionally reports, without asking the container, whether
// a frozen container holds a lock on a home file through the host's file
// service; one that is not frozen reports false.
type HomeLockRuntime interface {
	HoldsHomeLock(ID) (bool, error)
}

// StartPriorityRuntime optionally runs a session's container ahead of the
// others for the host's CPUs from the moment a Start or Restore runs it, so
// the session is not slow to start on a busy host. EndStartPriority says
// whoever waited for the session has it; the runtime ends the priority by
// itself for a start nobody reports, and for one a server that stopped left.
type StartPriorityRuntime interface {
	EndStartPriority(ID)
}

// SliceWeightRuntime optionally sets the CPU weight of the slice every
// session runs in, the share the sessions together get of a busy host.
type SliceWeightRuntime interface {
	SetSessionSliceWeight(ctx context.Context, weight int) error
	// SessionSliceWeight is the slice's CPU weight now.
	SessionSliceWeight(ctx context.Context) (int, error)
}

// ErrHaltPending leaves a session held for a retry. A pause may already
// have landed, or its recovery point or resume may still be outstanding.
var ErrHaltPending = errors.New("runtime: the session's sleep or wake is unfinished")

// HaltRuntime optionally stops a running container's CPUs and lets them run
// on later. A halted container keeps its memory, its processes and every
// connection the server holds into it, and answers nothing until Unhalt,
// which also sets its clock. Halted reports one whose CPUs are stopped.
// Save writes a halted container as it stands.
type HaltRuntime interface {
	Halt(context.Context, ID) error
	Unhalt(context.Context, ID) error
	Halted(context.Context, ID) bool
}

// ResidentRuntime identifies sessions whose only wake is Unhalt. Their
// guests must stay in memory, including across a controller restart.
type ResidentRuntime interface {
	HaltRuntime
	WarmWakeOnly(ID) bool
}

// EndRuntime optionally ends a container at once, asking nothing of what
// runs in it, so it waits for no guest and keeps nothing the guest had not
// written out: for a container removed with everything it holds. Stop and
// Destroy then find it ended.
type EndRuntime interface {
	End(context.Context, ID) error
}

// CacheRuntime optionally starts a container whose cache disk is never
// published to its member's pool of caches (Spec.CacheUnpublished), which
// PublishCache lifts for a container some member now owns. SetCacheMount sets a
// stopped container's cache mount, which names the pool its next start builds
// and promotes a disk over, so a resume uses the mount the scheduler derives
// rather than the one stored at creation; it adds the mount when the record has
// none and overwrites one already present.
type CacheRuntime interface {
	PublishCache(context.Context, ID) error
	SetCacheMount(context.Context, ID, Mount) error
}

// MemoryLimitRuntime optionally gives a stopped container another memory
// limit for its next Start, on the disks it has. FinishSizeStop ends any
// checkout service left by Stop before state capture. SetMemoryLimit refuses a
// container that runs or holds saved state, which belongs to the memory it
// was saved with. MemoryLimit is the limit a container has, or starts with.
// HostMemory is the most host memory a container with a limit of that many
// bytes holds: the limit and what runs the container around it.
type MemoryLimitRuntime interface {
	MemoryLimit(context.Context, ID) (int64, error)
	FinishSizeStop(context.Context, ID) error
	SetMemoryLimit(ctx context.Context, id ID, bytes int64) error
	HostMemory(limit int64) int64
}

var (
	ErrNotSaved  = errors.New("it has no saved state")
	ErrNotLoaded = errors.New("its saved state was not loaded")
)

// CaptureRuntime optionally starts a stopped session container with a main
// process that does nothing in place of its command, and without its setup
// script, so the server can make the session's final commit before the
// container is removed. Stop ends it as any start. From BootForCapture
// until EndCapture the container serves only a caller whose context
// ForCapture marked, and is never frozen.
type CaptureRuntime interface {
	BootForCapture(context.Context, ID) error
	EndCapture(ID)
}

// ColdCaptureRuntime optionally reports whether a container runs the main
// process a BootForCapture started it with, which it records with the
// container, so a server restart reads it too: its processes are none of
// the session's, unlike those of a saved container it restored or a halted
// one it ran again, and such a container is never saved. StopCold stops
// one and ends it at once, keeping nothing up for its checkout.
type ColdCaptureRuntime interface {
	CaptureCold(ID) bool
	StopCold(context.Context, ID, time.Duration) error
}

type captureKey struct{}

// ForCapture marks ctx as the capture's own, which a container booted for
// capture serves.
func ForCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, captureKey{}, true)
}

// IsForCapture reports whether ForCapture marked ctx.
func IsForCapture(ctx context.Context) bool {
	marked, _ := ctx.Value(captureKey{}).(bool)
	return marked
}

// Mount is one additional mount into a run container. Host paths are
// validated against Cloudfield-owned roots by the mount validator (see
// mounts.go) before a spec reaches any runtime; the runtime itself only
// requires both paths to be absolute and a Subpath to be local.
type Mount struct {
	// HostPath is the absolute host path of the bind source, or with
	// Subpath set, the directory the subpath is resolved beneath.
	HostPath string
	// Subpath, when set, mounts only HostPath/Subpath. The engine resolves
	// it at every container start and refuses a path that leaves HostPath
	// through a symlink, so the content of HostPath may be controlled by an
	// agent.
	Subpath string
	// ContainerPath is the absolute path inside the container.
	ContainerPath string
	// ReadOnly mounts the bind read-only.
	ReadOnly bool
	// Overlay, when set, mounts HostPath as the read-only lower layer of an
	// overlay whose writes land in Overlay/upper, so they never reach
	// HostPath. Overlay is a directory the caller owns and removes.
	Overlay string
	// Kind identifies mounts that need special handling by a runtime.
	Kind MountKind `json:",omitempty"`
	// Port, for a directory holding one socket, is where programs in a
	// session VM also reach that socket: 127.0.0.1:Port. Docker ignores it.
	Port uint16 `json:",omitempty"`
	// NoSymlinks refuses Subpath when any part of it is a symlink, at every
	// lookup a session VM makes. Docker resolves Subpath once, at container
	// start, and ignores it.
	NoSymlinks bool `json:",omitempty"`
	// Hidden holds paths relative to HostPath the sandbox never sees, one
	// per line; a string keeps Mount comparable. Only a session VM's file
	// service hides them, answering each as absent with everything beneath
	// it: Docker refuses such a mount.
	Hidden string `json:",omitempty"`
}

// HiddenPaths is m.Hidden as a list.
func (m Mount) HiddenPaths() []string {
	if m.Hidden == "" {
		return nil
	}
	return strings.Split(m.Hidden, "\n")
}

// MountKind names what a mount holds.
type MountKind string

const (
	// MountCodexLogin requires a verified private directory on every start.
	MountCodexLogin MountKind = "codex-login"
	// MountCodexSignIn is a new private directory for provisioning only.
	MountCodexSignIn MountKind = "codex-sign-in"
	// MountScratch is space only this container uses, such as /tmp.
	MountScratch MountKind = "scratch"
	// MountCache is a pool of tool caches the member's containers share;
	// HostPath names the pool.
	MountCache MountKind = "cache"
	// MountServerBinary is the server's own executable.
	MountServerBinary MountKind = "server-binary"
	// MountState is a directory, Subpath, on a disk of one session's own
	// that outlives each VM the session runs in. HostPath is the session's
	// directory the VM runtime keeps that disk in.
	MountState MountKind = "state"
	// MountSeed is no mount but a file of the home, ContainerPath, that a
	// session VM copies into the MountState mount covering it at every boot;
	// HostPath is that mount's.
	MountSeed MountKind = "seed"
	// MountPinned is a login file, Subpath, mounted over the path the agent
	// rewrites in place; a session VM's file helper holds a truncate to
	// zero of it until the first write. The scheduler marks it only when
	// sessions run in VMs.
	MountPinned MountKind = "pinned"
	// MountRootFile is a small read-only file. A session VM does not mount
	// it, since a mount's target lengthens the kernel command line: it
	// writes a copy as root at every boot.
	MountRootFile MountKind = "root-file"
	// MountRemoteHome is a part of a home that the file service of another
	// machine serves to a session VM. HostPath is the socket on this
	// machine that reaches that service, the same for every such mount of
	// a spec, and the i-th of them is the service's share i. This machine
	// reads no file for it. Only the VM engine of a host takes one.
	MountRemoteHome MountKind = "remote-home"
	// MountRemoteOverlay is a MountRemoteHome whose writes the VM keeps to
	// itself, as a home mount with an Overlay.
	MountRemoteOverlay MountKind = "remote-overlay"
	// MountRemotePinned is a MountRemoteHome of one file the agent
	// rewrites in place, as a MountPinned.
	MountRemotePinned MountKind = "remote-pinned"
)

// Program is ~/.local/bin/<Executable> in the home at Home on the host,
// which the session sees at Target. A session that runs another home's
// program instead names that home in Owner, and in Dirs the directories of
// it the session sees, each relative to Owner, with the path it sees it at;
// a program in none of them gets no disk. Home and Target stay the
// session's own even then: a server from before Owner boots the session's
// VM with what they name.
type Program struct {
	Home       string
	Target     string
	Executable string
	Owner      string            `json:",omitempty"`
	Dirs       map[string]string `json:",omitempty"`
}

// ContainerInfo is immutable metadata captured from a live or stopped
// container. Env contains the container's configured environment in
// KEY=value form; it is intentionally metadata-only and does not execute
// anything in the container.
type ContainerInfo struct {
	// Image is the image reference captured when the container was created.
	Image string
	// ImageID is the id the runtime reports for that image: Docker's image
	// ID, or the VM image store's base id. The two are not comparable.
	ImageID string
	// User is the configured uid:gid (empty means the image default).
	User string
	// Env is the configured environment, including values such as HOME.
	Env []string
	// MountTargets are the container paths of the container's mounts.
	MountTargets []string
	// ReadOnlyBinds maps the container path of each read-only bind mount
	// to its host source. Only Docker reports it.
	ReadOnlyBinds map[string]string
	// Fingerprint is the Spec.Fingerprint the container was created with.
	Fingerprint string
	// Exited reports that the container's main process has ended; ExitCode is
	// its exit status. A created or running container is not exited.
	Exited   bool
	ExitCode int
	// Paused reports a paused Docker container or a paused session on a worker.
	Paused bool
}

// Spec describes one run container, engine-neutrally: the image,
// environment, the run worktree bind-mounted into the container, resource
// limits, working directory, setup script hook, and the main command.
type Spec struct {
	// Name is an optional human-readable name hint; the runtime may
	// decorate or ignore it.
	Name string
	// Image is the container image reference. Missing images are pulled at
	// Create time.
	Image string
	// Env is the environment applied to both the setup script and the main
	// command.
	Env map[string]string
	// WorktreeHostPath is the absolute host path of the run's git worktree.
	// It is bind-mounted read-write at WorktreeMountPath. Both fields are
	// set together or left empty together.
	WorktreeHostPath string
	// WorktreeMountPath is the absolute path inside the container where the
	// worktree appears.
	WorktreeMountPath string
	// Callers must pass ExtraWorktrees through ValidateMounts first.
	ExtraWorktrees []Mount
	// WorkingDir is the working directory for the setup script and the main
	// command; empty means the image default.
	WorkingDir string
	// Command is the argv of the container's main process. It replaces any
	// entrypoint or command baked into the image.
	Command []string
	// TTY allocates a pseudo-terminal for the main process. All output
	// then arrives merged on the attachment's Stdout (Stderr stays empty)
	// and Attachment.Resize adjusts the terminal geometry.
	TTY bool
	// SetupScript, when non-empty, is a shell script executed inside the
	// container after Start but before Command runs. A nonzero setup exit
	// fails Start and the main command never runs. The script runs at most
	// once per container: restarting a container whose setup already
	// succeeded skips it. Requirements and caveats: the image must provide
	// /bin/sh and a sleep utility, and the script is persisted in container
	// metadata - like Env it is visible to anyone who can inspect the
	// container, so it must not embed secrets.
	SetupScript string
	// NestedDocker runs the container under the configured OCI runtime and,
	// when that is sysbox-runc, starts dockerd inside it before the main
	// process, so the image's docker CLI works without the host socket.
	NestedDocker bool
	// Egress starts the container on a network with no route out; the
	// caller points Env at a proxy it can reach.
	Egress bool
	// Offline gives the container or VM no network device but loopback.
	Offline bool
	// Sudo lets User run sudo as root without a password. Without it the
	// container gets no-new-privileges, so no setuid binary raises User.
	Sudo bool
	// SecretEnv names the Env entries whose values are masked wherever the
	// setup script's output is logged or returned.
	SecretEnv []string
	// CPULimit caps CPU usage in (possibly fractional) cores; 0 means
	// unlimited.
	CPULimit float64
	// MemoryLimitBytes caps memory usage; 0 means unlimited.
	MemoryLimitBytes int64
	// PidsLimit caps the number of processes and threads; 0 means unlimited.
	PidsLimit int64
	// Mounts are additional bind mounts (credential homes, materialized
	// profiles, coordination assets), applied after the worktree mount.
	// Callers must pass them through ValidateMounts first.
	Mounts []Mount
	// Programs are the agent programs the session starts from the member's
	// home. A session VM reads each from a read-only disk once one is built
	// for the version the home holds; Docker ignores them.
	Programs []Program
	// User is the numeric "uid:gid" the main process (and setup script)
	// runs as; empty means the image default.
	User string
	// CreationKey is an opaque caller-chosen key persisted with the
	// container (Docker: a cloudfield-owned label) so a container created
	// right before a crash can be found again via FindByCreationKey. The
	// caller is responsible for uniqueness.
	CreationKey string
	// Fingerprint is an opaque caller-chosen digest persisted with the
	// container (Docker: a cloudfield-owned label) so a caller can tell whether
	// a surviving container was created from the same settings. It is stored
	// in clear, so it must not be derived reversibly from secrets.
	Fingerprint string
	// CacheUnpublished keeps what the container writes to its MountCache
	// out of the member's pool, until CacheRuntime.PublishCache. Only a
	// CacheRuntime honors it.
	CacheUnpublished bool
}

// Validate reports every problem that makes the spec unusable by any
// runtime implementation.
func (s Spec) Validate() error {
	var errs []error
	if s.Image == "" {
		errs = append(errs, errors.New("image is required"))
	}
	if len(s.Command) == 0 {
		errs = append(errs, errors.New("command is required"))
	} else if s.Command[0] == "" {
		errs = append(errs, errors.New("command[0] must not be empty"))
	}
	switch {
	case (s.WorktreeHostPath == "") != (s.WorktreeMountPath == ""):
		errs = append(errs, errors.New("worktree host path and mount path must be set together"))
	case s.WorktreeHostPath != "":
		if !path.IsAbs(s.WorktreeHostPath) {
			errs = append(errs, fmt.Errorf("worktree host path %q must be absolute", s.WorktreeHostPath))
		}
		if !path.IsAbs(s.WorktreeMountPath) {
			errs = append(errs, fmt.Errorf("worktree mount path %q must be absolute", s.WorktreeMountPath))
		}
	}
	for _, m := range s.ExtraWorktrees {
		if !path.IsAbs(m.HostPath) || !path.IsAbs(m.ContainerPath) {
			errs = append(errs, fmt.Errorf("extra worktree %q at %q must use absolute paths", m.HostPath, m.ContainerPath))
		}
	}
	if s.Offline && s.Egress {
		errs = append(errs, errors.New("an offline spec has no network to reach the egress proxy on"))
	}
	if s.WorkingDir != "" && !path.IsAbs(s.WorkingDir) {
		errs = append(errs, fmt.Errorf("working dir %q must be absolute", s.WorkingDir))
	}
	if s.CPULimit < 0 || math.IsNaN(s.CPULimit) || math.IsInf(s.CPULimit, 0) {
		errs = append(errs, fmt.Errorf("cpu limit must be finite and nonnegative, got %v", s.CPULimit))
	}
	if s.CPULimit > 0 && (s.CPULimit < 0.5e-9 || s.CPULimit >= float64(math.MaxInt64)/1e9) {
		errs = append(errs, fmt.Errorf("cpu limit cannot be represented in nanocpus, got %v", s.CPULimit))
	}
	if s.MemoryLimitBytes < 0 {
		errs = append(errs, fmt.Errorf("memory limit must not be negative, got %d", s.MemoryLimitBytes))
	}
	if s.PidsLimit < 0 {
		errs = append(errs, fmt.Errorf("pid limit must not be negative, got %d", s.PidsLimit))
	}
	for k := range s.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			errs = append(errs, fmt.Errorf("invalid env var name %q", k))
		}
	}
	codexHome := false
	for i, m := range s.Mounts {
		if !path.IsAbs(m.HostPath) {
			errs = append(errs, fmt.Errorf("mount %d host path %q must be absolute", i, m.HostPath))
		}
		if !path.IsAbs(m.ContainerPath) {
			errs = append(errs, fmt.Errorf("mount %d container path %q must be absolute", i, m.ContainerPath))
		}
		if m.Kind == MountCodexLogin || m.Kind == MountCodexSignIn {
			if codexHome {
				errs = append(errs, errors.New("multiple named Codex homes"))
			}
			codexHome = true
			if m.ReadOnly || m.Subpath != ".codex" || m.ContainerPath != s.Env["CODEX_HOME"] || m.ContainerPath != path.Join(s.Env["HOME"], ".codex") {
				errs = append(errs, fmt.Errorf("mount %d must be a writable named Codex home", i))
			}
		}
		if m.Subpath != "" {
			if err := validateSubpath(m.Subpath); err != nil {
				errs = append(errs, fmt.Errorf("mount %d: %w", i, err))
			}
		}
	}
	if s.User != "" {
		if uid, gid, ok := strings.Cut(s.User, ":"); !ok || !allDigits(uid) || !allDigits(gid) {
			errs = append(errs, fmt.Errorf("user %q must be numeric uid:gid", s.User))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("runtime: invalid spec: %w", errors.Join(errs...))
	}
	return nil
}

// validateSubpath accepts only a clean relative path strictly below its
// base directory.
func validateSubpath(sub string) error {
	if sub == "." || path.Clean(sub) != sub || !filepath.IsLocal(sub) || strings.ContainsAny(sub, "\\\x00") {
		return fmt.Errorf("subpath %q must be a clean relative path below its base", sub)
	}
	return nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ExitStatus reports how a container's main process finished.
type ExitStatus struct {
	// Code is the process exit code; by convention 128+signal when the
	// process was killed by a signal.
	Code int
}

// ExecExitError reports an immediate exec process exit that prevented
// attachment. Code 126 and 127 commonly indicate a missing executable.
type ExecExitError struct {
	Code int
}

func (e *ExecExitError) Error() string {
	return fmt.Sprintf("runtime: exec exited with status %d", e.Code)
}

// SetupError reports a setup script that exited nonzero. Output is the end
// of what it printed, with Spec.SecretEnv values masked.
type SetupError struct {
	ExitCode int
	Output   string
}

func (e *SetupError) Error() string {
	return fmt.Sprintf("runtime: setup script exited %d: %s", e.ExitCode, strings.TrimSpace(e.Output))
}

// ContextWriter is an input writer that bounds and interrupts one physical
// write without closing or half-closing the shared stdin stream.
type ContextWriter interface {
	WriteContext(context.Context, []byte) (int, error)
}

// Attachment is a live stdio stream to a container's main process. A
// container supports any number of sequential attachments: detaching
// (Close) and re-attaching later is always safe.
type Attachment interface {
	// Stdin writes to the process's stdin. Closing it signals that this
	// attachment supplies no more input; the process's stdin stays open so
	// a later Attach can continue writing, which also means the process is
	// not sent EOF. Engines may end this attachment's output streams when
	// stdin is closed (Docker does) - re-attach to keep reading.
	Stdin() io.WriteCloser
	// Stdout streams the process's stdout; with Spec.TTY set it carries
	// the merged terminal output. Stdout and Stderr are buffered
	// independently: reading only one never stalls the other.
	Stdout() io.Reader
	// Stderr streams the process's stderr; it is empty when Spec.TTY is
	// set.
	Stderr() io.Reader
	// Resize sets the terminal geometry of a TTY attachment; it fails on
	// containers created without Spec.TTY.
	Resize(ctx context.Context, cols, rows uint) error
	// Close detaches the streams. It never stops the container, and the
	// run can be re-attached afterwards.
	Close() error
}

// Runtime creates and drives run containers. Implementations must be safe
// for concurrent use.
type Runtime interface {
	// Create materializes a container for spec without starting it,
	// pulling the image first if it is missing locally.
	Create(ctx context.Context, spec Spec) (ID, error)
	// Start launches the container: the setup script (if any) runs first,
	// and a nonzero setup exit fails Start with the container stopped, the
	// main command never having run.
	Start(ctx context.Context, id ID) error
	// Pause freezes every process in the container (SIGSTOP semantics).
	Pause(ctx context.Context, id ID) error
	// Resume thaws a paused container.
	Resume(ctx context.Context, id ID) error
	// Stop terminates the main process gracefully, escalating to a hard
	// kill after grace. A negative grace means the runtime default.
	Stop(ctx context.Context, id ID, grace time.Duration) error
	// Destroy force-removes the container and its resources. Destroying a
	// container that no longer exists is not an error.
	Destroy(ctx context.Context, id ID) error
	// Attach opens a stdio stream to the container's main process.
	Attach(ctx context.Context, id ID) (Attachment, error)
	// ContainerIP returns the bare IP address of a live container.
	ContainerIP(ctx context.Context, id ID) (string, error)
	// ExecTTY opens an additional TTY process inside a running container;
	// exit 126/127 surfaces as *ExecExitError so callers can retry with
	// /bin/sh -l.
	ExecTTY(ctx context.Context, id ID, argv []string, workDir string, cols, rows uint) (Attachment, error)
	// Exec runs argv to completion inside a running container without a
	// TTY and reports its exit code, stdout and stderr. The
	// process runs as the container's configured user with the
	// container's environment. A nonzero exit is reported in exitCode,
	// not as an error; err covers only failures to run the process at
	// all - including a command whose output passes the 1 MiB the two
	// streams share, which is refused rather than buffered.
	Exec(ctx context.Context, id ID, argv []string, workDir string) (exitCode int, stdout, stderr string, err error)
	// Signal sends sig to the main process from outside the container, as
	// a process Exec starts runs as the configured user and may not.
	Signal(ctx context.Context, id ID, sig syscall.Signal) error
	// Wait blocks until the main process exits and reports its exit code.
	Wait(ctx context.Context, id ID) (ExitStatus, error)
	// Inspect returns immutable container configuration metadata without
	// executing a process in the container.
	Inspect(ctx context.Context, id ID) (ContainerInfo, error)
	// FindByCreationKey returns the container created with
	// Spec.CreationKey == key, or ErrNotFound. It exists for crash
	// recovery: a container created before its ID was persisted can be
	// found and destroyed. Keys are assumed unique; with duplicates any
	// match may be returned.
	FindByCreationKey(ctx context.Context, key string) (ID, error)
	// Commit snapshots a running container as a tagged image with labels
	// set on it.
	Commit(ctx context.Context, id ID, tag string, labels map[string]string) error
	// ImageLabels returns the labels of a local image; a missing image is
	// ErrNotFound.
	ImageLabels(ctx context.Context, ref string) (map[string]string, error)
	// ImageExists reports whether an image reference exists locally.
	ImageExists(ctx context.Context, ref string) (bool, error)
	// ListImageTags returns the local tags under one repository.
	ListImageTags(ctx context.Context, repo string) ([]string, error)
	// TagImage adds target as another tag of the local image source.
	TagImage(ctx context.Context, source, target string) error
	// ExportImage streams the filesystem of a local image as a tar, with
	// owners as stored in the image.
	ExportImage(ctx context.Context, ref string) (io.ReadCloser, error)
	// RemoveImage untags a local image, or deletes one no tag names by its
	// ID. Removing one that does not exist is not an error.
	RemoveImage(ctx context.Context, tag string) error
	// ListUntaggedImages returns the IDs of the local images no tag names
	// that were committed from the container created with
	// Spec.CreationKey == key.
	ListUntaggedImages(ctx context.Context, key string) ([]string, error)
}
