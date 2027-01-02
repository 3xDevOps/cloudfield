// Package server wires the Wave 1 packages into one running Cloudfield
// server: store -> bus -> runtime -> gitengine -> ptyhost -> scheduler ->
// sshd, all fanned out from a single data directory.
package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/adapter"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/endpoint"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/connector"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/envcopy"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/hosthome"
	"github.com/cloudfield-ai/cloudfield/internal/localfleet"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/ompbroker"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/profile"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/servergw"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/serverunit"
	"github.com/cloudfield-ai/cloudfield/internal/serverupdate"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/signing"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/stoplog"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/version"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

// Defaults for the server configuration.
const (
	DefaultDataDir = "/var/lib/cloudfield"
	DefaultAddr    = ":2222"
	// standardImageRepo is the published image repository. Docker requires
	// repository names to be lowercase.
	standardImageRepo = "ghcr.io/cloudfield-ai/cloudfield-standard"
)

const (
	tailscaledTimeout = 5 * time.Second
	webRetryMin       = 5 * time.Second
	// webRetryMax bounds how often a dashboard that cannot start asks
	// tailscaled for a certificate, which can mean a Let's Encrypt order.
	webRetryMax = 5 * time.Minute
)

// DefaultStandardImage is the published image matching this build.
var DefaultStandardImage = standardImageRepo + ":" + releaseImageTag(version.Version)

// releaseImageTag reduces a build version to a published image tag. The
// release workflow tags every published image with the release ref name, so
// a release version is its own image tag.
func releaseImageTag(buildVersion string) string {
	tag, _ := version.TrimDescribe(buildVersion)
	if scheduler.ReleaseTag(tag) {
		return tag
	}
	return "latest"
}

// Config configures a Server. The zero value serves from DefaultDataDir on
// DefaultAddr with the Docker runtime and all port forwards denied.
type Config struct {
	Operator *operator.Policy
	// OperatorMembership is operator-membership: operator.sock answers
	// POST /v1/membership.
	OperatorMembership bool
	OperatorFirstOwner bool
	// DataDir is the server data directory (contract §1 layout); default
	// /var/lib/cloudfield.
	DataDir        string
	DurableCommits bool
	// Addr is the SSH listen address; default ":2222".
	Addr string
	// WebPort serves the dashboard over HTTPS on the server's tailnet
	// addresses at this port; 0 leaves the server SSH-only. It needs
	// tailscaled on this host with MagicDNS and HTTPS certificates
	// enabled for the tailnet; without them the server runs without the
	// dashboard and server.info reports why.
	WebPort int
	// Runtime overrides the Docker runtime, primarily for tests.
	Runtime runtime.Runtime
	// AssistantIssuer is where assistant sign-ins are checked; the zero
	// value is the vendors' own sign-in services.
	AssistantIssuer scheduler.AssistantIssuer

	AssistantConnections bool
	// Usage overrides the vendor quota reader, primarily for tests.
	Usage fallback.QuotaReader
	// WaitConditions replaces the watch service as the reader of the
	// conditions agents' waiting reports name, for tests.
	WaitConditions scheduler.WaitConditions
	// WakeSweep is how often the wake an idle Enhanced session is owed is
	// retried, for tests. Zero keeps 30 seconds.
	WakeSweep time.Duration
	// WaitPoll is how often a pull request an agent waits on is read, for
	// tests. It also sets the watch service's tick, which runs all its
	// periodic work, to a quarter of itself. Zero keeps reads one to five
	// minutes apart and a 15 second tick.
	WaitPoll time.Duration
	// StandardImage is the server-owned image used for all runs until member
	// image selection is available. Empty uses DefaultStandardImage.
	StandardImage string
	// BrowserImage is the pinned, sandboxed headless companion image.
	BrowserImage string
	// NoTailnetSignIn refuses sign-in by tailnet login; serve sets it from
	// tailnet-sign-in, on by default.
	NoTailnetSignIn bool
	// EdgeURL is the edge the server enrolls with (docs/edge.md); empty
	// keeps the server off every edge.
	EdgeURL string
	// EdgeReviewer lets a connector authorized by the edge's reviewer
	// account act as the member an admin bound it to.
	EdgeReviewer bool
	// ProvisioningFile is the provisioning file of a server a program
	// made (docs/edge.md); empty is a server its administrator claims.
	ProvisioningFile string
	// AssistantAccess lets each member's assistant reach the reads behind
	// the assistant-access option (docs/assistant.md#what-it-reads).
	AssistantAccess bool
	// AssistantCarryAnswers turns on step 1 of carried work: the setup
	// questions and the member's answers to them (docs/assistant.md).
	AssistantCarryAnswers bool
	// AssistantActions lets each member's assistant offer, each on a card,
	// the actions behind the assistant-actions option; it needs
	// AssistantAccess.
	AssistantActions bool
	// AwakeSettings serves the settings for sessions awake at once, the
	// awake-settings option.
	AwakeSettings bool
	// ConfigPath is the options file the server read at start; server.edge
	// reads its edge-url again to tell a move waiting for a restart.
	ConfigPath string
	// AssistantSandbox and AssistantWake are the assistant-sandbox and
	// assistant-wake options, read once at start.
	AssistantSandbox bool
	AssistantWake    bool
	// Installs connects isolated Assistant approvals to worker publications.
	// A nil controller leaves both paths off.
	Installs *InstallController
	// CoordinationDisabled turns the conflict coordination kill switch off.
	// The zero value keeps coordination enabled, which is the shipped
	// default.
	CoordinationDisabled bool
	// AssistantMemory is -assistant-memory: the Assistant keeps memory and
	// rules. Off, the server behaves as before release M1.
	AssistantMemory bool
	// AssistantScreens is -assistant-screens: the Assistant raises screens
	// beyond the rule chip. It takes effect only while AssistantMemory is
	// on.
	AssistantScreens bool
	// ResourceMap enables the team resource map in Insights.
	ResourceMap bool
	// CarryGitWork is -carry-git-work: a removed sandbox's git work that a
	// commit cannot hold goes to the session's private archive and comes
	// back in its next sandbox. Off, its checkout is kept for that work.
	CarryGitWork bool
	// HarnessUpdateDisabled stops pre-launch harness updates. The zero
	// value keeps them on, which is the shipped default.
	HarnessUpdateDisabled bool
	// GitView runs the git that stages or reads a session checkout in a
	// view of that checkout alone; serve sets it from git-view, on by
	// default.
	GitView bool
	// WhoIs overrides tailnet identity resolution; nil keeps the default
	// (the local tailscaled socket when present). The E2E suite stubs it
	// so join and fallback scenarios need no real tailnet.
	WhoIs sshd.WhoIsResolver
	// LifecycleSocket is -lifecycle-socket: the unix socket that answers
	// whether the server is ready and whether anything uses it, and stops
	// it by Sleep once nothing has for SleepAfter (0 = DefaultSleepAfter).
	// With it the server joins its edge only once it is ready. Empty opens
	// no socket and never stops the server.
	LifecycleSocket string
	SleepAfter      time.Duration
	Sleep           func()
	// SelfUpdate overrides the server self-update service's release feed
	// and restart mechanics; the zero value is the pinned GitHub releases
	// and no host controls. Store, Bus, StateDir, and Database are the
	// server's own and are ignored here. The E2E suite sets it so an update runs
	// against a stub release server and never replaces a real binary.
	SelfUpdate serverupdate.Config
	// PictureTransport carries the server's requests to GitHub for
	// members' and workspace owners' pictures. Nil fetches none, so no test
	// binary asks GitHub about made-up accounts; cmd/cloudfield-server supplies
	// http.DefaultTransport unless CLOUDFIELD_NO_GITHUB_PICTURES is set.
	PictureTransport http.RoundTripper
	// Harnesses are server-owned, administrator-supplied launch definitions.
	// They are validated before the scheduler starts; ordinary workspace
	// members have no request field that can alter them.
	Harnesses map[string]scheduler.HarnessSpec
	// ServerBinary overrides the binary staged into run containers to
	// serve the MCP bridge, and the one session VMs run as their monitor
	// and helper; empty takes this running server
	// (scheduler.DefaultServerBinary). The E2E suite points it at a
	// binary it built, because under `go test` /proc/self/exe is the test
	// binary and has none of the server's subcommands.
	ServerBinary string

	// The failure-handling tuning knobs, all passed through to the
	// scheduler and all documented in docs/failure-handling.md. Zero means
	// the scheduler's shipped default.
	//
	// StallThreshold is how long a run may go with no agent output and no
	// file changes before it parks at needs-attention; PollInterval is how
	// often that is checked. FirstEventGrace and StreamQuietGrace shorten
	// StallThreshold for an Enhanced turn with no first update yet, or quiet
	// with no tool running. RunSleepAfter stops an idle Enhanced session's
	// container after that long, and VMSleepAfter puts an idle session VM
	// to sleep (zero never does), paused in memory for VMUnloadAfter before
	// it is saved to disk (zero saves it at once). RunReleaseAfter releases
	// the sandbox of an open session unused that long and keeps the session
	// open (zero never does).
	// MinFreeDiskBytes overrides the automatic data/runtime filesystem
	// reserve. Negative disables disk admission, not host memory checks.
	StallThreshold   time.Duration
	FirstEventGrace  time.Duration
	StreamQuietGrace time.Duration
	PollInterval     time.Duration
	// LimitNotices is limit-notices: a session's agent is told of the
	// limits the session runs into, and run.size answers.
	LimitNotices bool
	// SessionSizes lists opt-in memory sizes that require restart consent.
	SessionSizes []scheduler.Size
	// SharedHelpers is shared-helpers: a session's VM runs its subsessions
	// beside the session where the scheduler places them there, at most
	// HelpersPerVM in one VM. Off, every subsession gets a VM of its own.
	SharedHelpers bool
	HelpersPerVM  int
	RunSleepAfter time.Duration
	VMSleepAfter  time.Duration
	VMUnloadAfter time.Duration
	SleepWaiting  bool
	// ScopedSessions and RepositoryTokens are the scheduler's.
	ScopedSessions   bool
	RepositoryTokens scheduler.RepositoryTokens
	RunReleaseAfter  time.Duration
	// FinishedReleaseAfter and HelperReleaseAfter release the sandbox of a
	// session that long after its agent reported finished, and of a
	// subsession that long after its parent's agent read its report (zero
	// never does).
	FinishedReleaseAfter time.Duration
	HelperReleaseAfter   time.Duration
	// StateExpireAfter drops an ended session's stored agent state
	// that long after its last use (zero never does).
	StateExpireAfter time.Duration
	MinFreeDiskBytes int64
	// Run budgets apply to runs and member environments. Zero selects
	// automatic up-to-8 CPUs, 8 GiB memory, and 4096 processes.
	RunCPULimit    float64
	RunMemoryBytes int64
	RunPidsLimit   int64
	// RunDiskBytes bounds what one session's sandbox takes of the disk;
	// zero selects 32 GiB and negative sets no bound.
	RunDiskBytes int64
	UsageMetrics bool

	// ContainerRuntime is the OCI runtime of run and member environment
	// containers: DefaultContainerRuntime picks sysbox-runc when Docker has
	// it registered, empty means the Docker daemon default.
	ContainerRuntime string

	// SessionRuntime is where sessions run: SessionRuntimeDocker (empty
	// means the same) or SessionRuntimeVM, one Cloud Hypervisor VM each.
	// Every other container stays on Docker either way.
	SessionRuntime string
	// VMKernel is the guest kernel session VMs boot; empty means
	// DefaultVMKernel.
	VMKernel string

	// SysboxInstaller lets admins install Sysbox on the host through the
	// control channel. Only cmd/cloudfield-server sets it; an embedded server
	// never runs host installers.
	SysboxInstaller bool

	// Workers has the server admit its team's workers and create sessions
	// on them. Nil, which nothing but a test changes yet, leaves every
	// session on this server and takes no worker's connection.
	Workers *WorkerSessions
	// ControllerOnly has every session run on Workers and nothing on this
	// machine: the server uses no Docker daemon, KVM or guest kernel, and
	// refuses what would need one. checkController names what it needs set.
	// VMKernel, BrowserImage and ContainerRuntime are not read. False, the
	// default, changes nothing.
	ControllerOnly bool

	// Log keeps the newest records of this process's log for
	// server.log.tail; nil answers that no log is kept.
	Log sshd.LogReader
}

const DefaultContainerRuntime = runtime.RuntimeAuto

const (
	SessionRuntimeDocker = "docker"
	SessionRuntimeVM     = "vm"
)

// Server is the assembled Cloudfield server.
type Server struct {
	installs  *installations
	db        *store.DB
	prefs     *preference.Service
	log       *events.SQLiteLog
	bus       *events.InProc
	rt        runtime.Runtime
	docker    *runtime.Docker // set only when the server constructed it
	egress    []*egress.Proxy // set with docker: Docker's, then the VM runtime's
	git       *gitengine.Engine
	gitView   *gitengine.View
	pty       *ptyhost.Host
	sched     *scheduler.Scheduler
	carry     *carry.Service
	carryGit  *endpoint.Handler
	disk      *storageGauge
	usage     *usageMeter
	signing   *signing.Service
	assistant *assistant.Service
	// wake starts the turns the Assistant takes on its own; nil with
	// assistant-wake off.
	wake     *wake.Consumer
	control  *control.Service
	evidence *evidence.Service
	adapters *adapter.Manager
	ssh      *sshd.Server
	edge     *edgeagent.Agent
	web      *servergw.Gateway
	tailnet  servergw.Tailnet
	services []namedService
	// lifecycle serves Config.LifecycleSocket; nil without one. connector
	// is the connector handler the edge serves, which it asks for holds.
	lifecycle *lifecycle
	connector sleepHolder
	// workers is nil without Config.Workers and where joinedMissing says why.
	workers workerLinks
	// issuer is the fleet service of the machines joined to this server,
	// nil where workers is not theirs.
	issuer *localfleet.Issuer
	// environments copies saved environments to those machines, nil where
	// issuer is.
	environments *envcopy.Server

	// controllerMu orders run.controller publishes: each reads the holder
	// under it, so the last one published names the current holder.
	controllerMu sync.Mutex

	closeOnce sync.Once
	closeErr  error

	// ompBrokers hold omp's logins for session VMs; nil in Docker.
	ompBrokers *ompbroker.Manager
}

type runTitleSetter interface {
	SetRunTitle(domain.RunID, string)
}

// runSteerRecorder records a member steering a run by typing into it. Who
// typed is known only at the attach, so the PTY host hands it back here.
type runSteerRecorder interface {
	RecordSteer(ctx context.Context, run domain.RunID, member domain.MemberID)
}

// A shell tab inside the run container is not the agent's terminal, so
// Run - which is false for one - is the right question here: opening a
// shell in someone else's run is not steering their agent.
func forwardRunSteer(rec runSteerRecorder, key ptyhost.SessionKey, member domain.MemberID) {
	run, ok := key.Run()
	if !ok || rec == nil {
		return
	}
	rec.RecordSteer(context.Background(), run, member)
}

func forwardRunTitle(setter runTitleSetter, key ptyhost.SessionKey, title string) {
	run, ok := key.Run()
	if !ok || setter == nil {
		return
	}
	setter.SetRunTitle(run, title)
}

// ptyTranscript exports the retained window and its atomic prefix-expiry
// metadata. Evidence independently bounds and preserves its artifact copy.
type ptyTranscript struct{ host *ptyhost.Host }

func (p ptyTranscript) Replay(run domain.RunID) (io.ReadCloser, bool, error) {
	window, err := p.host.Replay(run)
	return window.Reader, window.TruncatedBefore, err
}

// New constructs every component from cfg, fanning the data directory out
// per the Wave 1 contract's layout. The PTY write gate enforces the Wave 3
// permission model (steer capability) against the store.
func New(ctx context.Context, cfg Config) (srv *Server, err error) {
	if err = scheduler.ValidateRunBudgets(cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit); err != nil {
		return nil, err
	}
	if cfg.DataDir == "" {
		cfg.DataDir = DefaultDataDir
	}
	if cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}
	if cfg.StandardImage == "" {
		cfg.StandardImage = DefaultStandardImage
	}
	if cfg.BrowserImage == "" {
		cfg.BrowserImage = DefaultBrowserImage
	}

	s := &Server{}
	defer func() {
		if err != nil {
			_ = s.Close()
		}
	}()

	if err = os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("server: create data dir: %w", err)
	}
	cfg.Operator, err = cfg.Operator.WithProvisioning(cfg.ProvisioningFile, cfg.DataDir, time.Now())
	if err != nil {
		return nil, fmt.Errorf("server: load signed limits: %w", err)
	}
	if cfg.ControllerOnly {
		if err = checkController(cfg); err != nil {
			return nil, err
		}
		if err = cfg.Operator.UseWorkers(cfg.Workers.CPUs, cfg.VMUnloadAfter); err != nil {
			return nil, fmt.Errorf("server: Workers.CPUs: %w", err)
		}
		if cfg.RunCPULimit == 0 {
			cfg.RunCPULimit = float64(min(8, cfg.Workers.CPUs))
		}
	}
	// Only the server's user reaches the directory the Assistant's sockets
	// are under, whatever the data directory's own mode.
	assistantDir := filepath.Join(cfg.DataDir, "assistant")
	if err = keepAssistantDir(assistantDir); err != nil {
		return nil, err
	}
	if cfg.GitView {
		if s.gitView, err = gitengine.NewView("git", filepath.Join(cfg.DataDir, "checkouts")); err != nil {
			if _, ok := errors.AsType[*gitengine.ViewError](err); ok {
				err = fmt.Errorf("%w; to run git without a view, set git-view false: %s config set git-view false", err, selfupdate.ServerCommand())
			}
			return nil, err
		}
	}
	openDB := openStore
	if cfg.DurableCommits {
		openDB = openDurableStore
	}
	if s.db, err = openDB(StorePath(cfg.DataDir)); err != nil {
		return nil, err
	}
	if cfg.ControllerOnly {
		if err = cfg.Operator.RestoreForWorkers(auditOperator(ctx, s.db)); err != nil {
			return nil, fmt.Errorf("server: %w", err)
		}
	}
	s.db.SetAssistantMemory(cfg.AssistantMemory)
	memoryNeverOn := false
	if !cfg.AssistantMemory {
		used, uerr := s.db.AssistantMemoryUsed(ctx)
		if uerr != nil {
			return nil, fmt.Errorf("server: %w", uerr)
		}
		memoryNeverOn = !used
	}
	// Carried answers take effect only where the Assistant checks the
	// member's rules: assistant-memory is on, or its store was used. Where
	// they do not, no step is on, so a level's grants pass nothing; every
	// part takes this handle.
	carryAnswers := cfg.AssistantCarryAnswers && !memoryNeverOn
	if !carryAnswers {
		s.db = s.db.WithStepsOn([]int{})
	}
	preferences := preference.New(s.db, filepath.Join(cfg.DataDir, "preference-tombstones"))
	s.prefs = preferences
	if _, err = preferences.Restore(ctx); err != nil {
		return nil, err
	}
	if cfg.AssistantMemory {
		// A member whose preferences cannot be synced keeps them as they
		// are; the others are synced and the server starts.
		if syncErr := s.db.SyncAllPreferencesIntoMemory(ctx); syncErr != nil {
			slog.Error("assistant memory: preferences not synced", "err", syncErr)
		}
	}
	if s.log, err = events.OpenSQLiteLogWithDurability(StorePath(cfg.DataDir), cfg.DurableCommits); err != nil {
		return nil, err
	}
	if s.bus, err = events.NewInProc(ctx, s.log); err != nil {
		return nil, err
	}

	saves := cfg.SessionRuntime
	if cfg.ControllerOnly {
		// It keeps no room to save the memory of a VM: it runs none.
		saves = SessionRuntimeDocker
	}
	ledger, err := DataLedger(cfg.DataDir, cfg.MinFreeDiskBytes, saves)
	if err != nil {
		return nil, err
	}
	var statePoints scheduler.StatePointStore
	var stateObjects *artifact.Folder
	if cfg.CarryGitWork && cfg.DurableCommits && cfg.SessionRuntime == SessionRuntimeVM {
		stateObjects, err = artifact.OpenLocal(cfg.DataDir)
		if err != nil {
			return nil, fmt.Errorf("server: open session recovery storage: %w", err)
		}
		stateObjects.Ledger = ledger
		statePoints = s.db
	}
	missing := joinedMissing(cfg)
	off := protocol.MachinesOff(missing, selfupdate.ServerCommand())
	noMachine := false
	if cfg.Workers == nil && cfg.Runtime == nil && goruntime.GOOS == "linux" {
		joined, hostsErr := s.db.ListHosts(ctx)
		if hostsErr != nil {
			return nil, fmt.Errorf("server: read the joined machines: %w", hostsErr)
		}
		noMachine = len(joined) == 0
		if off == "" {
			if cfg.Workers, err = s.openJoined(cfg); err != nil && !noMachine {
				return nil, fmt.Errorf("server: sessions on joined machines: %w", err)
			}
			if err != nil {
				off = joinedFailed(err)
			}
		} else if !noMachine {
			slog.Warn("server: " + off)
		}
	}
	if cfg.Installs != nil {
		if s.installs, err = cfg.Installs.prepare(ctx, s, &cfg, stateObjects); err != nil {
			return nil, fmt.Errorf("server: prepare Environment publication: %w", err)
		}
	}
	if cfg.Workers != nil {
		if cfg.Workers.SandboxImage != "" && !cfg.AssistantSandbox {
			return nil, errors.New("server: worker sandboxes require the isolated Assistant")
		}
		if !cfg.DurableCommits || stateObjects == nil {
			return nil, errors.New("server: sessions on workers need durable-commits, carry-git-work and the VM session runtime")
		}
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return nil, fmt.Errorf("server: find the server binary for the homes of sessions on workers: %w", exeErr)
		}
		if s.workers, err = startWorkerSessions(*cfg.Workers, cfg.DataDir, cfg.Operator, s.db, stateObjects,
			func() *gitengine.Engine { return s.git }, hosthome.New(cfg.DataDir, exe, vm.SystemdUnits{}, cfg.MinFreeDiskBytes)); err != nil && !noMachine {
			return nil, fmt.Errorf("server: %w", err)
		}
		if err != nil {
			off, cfg.Workers, s.workers, s.issuer = joinedFailed(err), nil, nil, nil
		}
	}
	s.rt = cfg.Runtime
	var vmCheckouts *gitengine.VM
	var captureBootLimit time.Duration
	if s.rt == nil {
		if !cfg.ControllerOnly {
			if s.docker, err = runtime.NewDocker(runtime.WithContainerRuntime(cfg.ContainerRuntime)); err != nil {
				return nil, err
			}
			s.rt = s.docker
		}
		switch cfg.SessionRuntime {
		case "", SessionRuntimeDocker:
		case SessionRuntimeVM:
			var members []*domain.Member
			if members, err = s.db.ListMembers(ctx); err != nil {
				return nil, fmt.Errorf("server: list members: %w", err)
			}
			ids := make([]string, len(members))
			for i, m := range members {
				ids[i] = string(m.ID)
			}
			// The sessions on workers are the runtime's machines: it reads
			// them once as it starts.
			var onWorkers vm.Hosts
			if s.workers != nil {
				onWorkers = s.workers.hosts()
			}
			var vms *vm.Runtime
			var images *vmimage.Store
			if cfg.ControllerOnly {
				vms, images, err = newControllerRuntime(ctx, cfg.DataDir, ledger, onWorkers)
			} else {
				vms, images, err = newVMRuntime(ctx, cfg.DataDir, cfg.ServerBinary, cmp.Or(cfg.VMKernel, DefaultVMKernel), cfg.BrowserImage, cfg.MinFreeDiskBytes, ledger, ids, s.docker, gitCheckouts{s}, cfg.SharedHelpers, onWorkers)
			}
			if err != nil {
				return nil, err
			}
			if !cfg.ControllerOnly {
				// A new member's first sign-in waits on this disk, which takes minutes.
				go func() {
					if buildErr := images.Warm(ctx, cfg.StandardImage); buildErr != nil && ctx.Err() == nil {
						slog.Warn("session VMs: the standard image's disk was not built ahead; its first use builds it", "image", cfg.StandardImage, "error", buildErr)
					}
				}()
			}
			s.rt, vmCheckouts = vms, &gitengine.VM{Disks: images, Guest: vms.Git, RunDiskBytes: cfg.RunDiskBytes}
			if s.issuer != nil {
				if s.environments, err = s.openEnvironments(cfg.DataDir, images, func(ctx context.Context, member domain.MemberID) (string, error) {
					return s.sched.EnvironmentInUse(ctx, member)
				}); err != nil {
					return nil, fmt.Errorf("server: %w", err)
				}
			}
			captureBootLimit = vm.BootTimeout
			uid, gid, userErr := serversetup.EnsureSystemUser(ctx, serversetup.OMPBrokerUser)
			if userErr != nil {
				slog.Warn("server: no user for omp's auth broker; omp in session VMs cannot sign in", "error", userErr)
			}
			s.ompBrokers = ompbroker.NewManager(ompbroker.Config{
				Binary: serversetup.OMPBroker.Path, Release: serversetup.OMPBroker.Name, Fetch: serversetup.OMPBroker.Ensure,
				Dir:     filepath.Join(cfg.DataDir, "omp-broker"),
				DataDir: cfg.DataDir, Units: vm.SystemdUnits{}, Unbind: vm.Unbind, UID: uid, GID: gid,
				Bind: func(target, base, subpath string, onDiskUID, onDiskGID int) error {
					return vm.BindBeneath(target, base, subpath, vm.IDMap{OnDiskUID: onDiskUID, OnDiskGID: onDiskGID, ShownUID: uid, ShownGID: gid})
				},
			})
		default:
			return nil, fmt.Errorf("server: session-runtime %q: use %s or %s", cfg.SessionRuntime, SessionRuntimeDocker, SessionRuntimeVM)
		}
	}
	removeAgentFiles := runtime.Remover(s.rt, cfg.StandardImage)

	if s.git, err = gitengine.New(gitengine.Config{
		ReposDir:         filepath.Join(cfg.DataDir, "repos"),
		CheckoutsDir:     filepath.Join(cfg.DataDir, "checkouts"),
		Bus:              s.bus,
		EventLog:         s.log,
		RemoveCheckout:   removeAgentFiles,
		CarryGitWork:     cfg.CarryGitWork,
		VM:               vmCheckouts,
		View:             s.gitView,
		Refusals:         s.db,
		OnCheckoutBranch: s.db.RecordWorkingBranch,
		OnBranchPublished: func(run domain.RunID, commit string, at time.Time) {
			if s.sched == nil {
				return
			}
			if recordErr := s.sched.RecordCommit(context.Background(), run, commit, at); recordErr != nil {
				slog.Warn("server: record run commit failed", "run", run, "error", recordErr)
			}
		},
		TellRun: func(ctx context.Context, run domain.RunID, body, key string) error {
			if s.sched == nil {
				return errors.New("server: the scheduler is not running")
			}
			c, coordErr := s.sched.RequireCoordination()
			if coordErr != nil {
				return coordErr
			}
			inbox, ok := c.(watch.RunNotifier)
			if !ok {
				return errors.New("server: this server has no session inboxes")
			}
			_, notifyErr := inbox.NotifyRun(ctx, run, run, "", body, "", key)
			return notifyErr
		},
	}); err != nil {
		return nil, err
	}
	if s.pty, err = ptyhost.New(ptyhost.Config{
		DurableHistory: cfg.DurableCommits,
		TranscriptDir:  filepath.Join(cfg.DataDir, "transcripts"),
		Gate:           sshd.NewWriteGate(s.db),
		OnTitle: func(key ptyhost.SessionKey, title string) {
			forwardRunTitle(s.sched, key, title)
		},
		OnInput: func(key ptyhost.SessionKey, member domain.MemberID) {
			forwardRunSteer(s.sched, key, member)
			if len(cfg.SessionSizes) != 0 && s.sched != nil {
				if run, tab, ok := key.RunShell(); ok {
					s.sched.NoteShellInput(run, tab, member)
				}
			}
		},
	}); err != nil {
		return nil, err
	}
	prof, perr := profile.New(s.db)
	if perr != nil {
		return nil, perr
	}
	homesRoot := filepath.Join(cfg.DataDir, "homes")
	homes, herr := memberhome.New(homesRoot, filepath.Join(cfg.DataDir, "home-caches"), removeAgentFiles)
	if herr != nil {
		return nil, fmt.Errorf("server: create member homes: %w", herr)
	}
	for name, spec := range cfg.Harnesses {
		// A definition whose login is the home itself starts but never
		// mounts it (the scheduler refuses to share it), so it has nothing
		// to guard.
		if paths, pathErr := (harness.Profile{Name: name, CredentialPaths: spec.CredentialPaths}).LoginPaths(); pathErr == nil {
			homes.GuardLoginPaths(paths)
		}
	}
	logins, lerr := memberhome.NewLogins(filepath.Join(cfg.DataDir, "logins"))
	if lerr != nil {
		return nil, fmt.Errorf("server: create member logins: %w", lerr)
	}
	names := make([]string, 0, len(harness.Profiles()))
	for _, p := range harness.Profiles() {
		names = append(names, p.Name)
	}
	members, merr := s.db.ListMembers(ctx)
	if merr != nil {
		return nil, fmt.Errorf("server: list members for home migration: %w", merr)
	}
	for _, member := range members {
		definitions, derr := s.db.ListHarnessDefinitions(ctx, member.ID)
		if derr != nil {
			return nil, fmt.Errorf("server: list harness definitions for member %q: %w", member.ID, derr)
		}
		for _, definition := range definitions {
			names = append(names, definition.Name)
		}
	}
	if merr := memberhome.MigrateLegacyHomes(homesRoot, names); merr != nil {
		return nil, fmt.Errorf("server: migrate legacy homes: %w", merr)
	}
	if s.signing, err = signing.New(filepath.Join(cfg.DataDir, "signing-keys"), filepath.Join(cfg.DataDir, "sign"), homes); err != nil {
		return nil, err
	}
	if rerr := os.RemoveAll(filepath.Join(cfg.DataDir, "toolenv")); rerr != nil {
		return nil, fmt.Errorf("server: remove legacy toolenv: %w", rerr)
	}
	s.control = control.New(control.Config{OnHolderChange: s.publishController,
		PersistSurface: func(run domain.RunID, surface control.Surface, lease control.SurfaceLease) error {
			return s.sched.PersistDevelopmentLease(run, surface, lease)
		}})
	secrets := secretstore.New(filepath.Join(cfg.DataDir, "workspace-secrets"))
	mem, err := newMemory(Deps{Store: s.db, Spares: s.db.WithSpares(), Bus: s.bus, Events: s.log}, func(ctx context.Context, workspace domain.WorkspaceID) {
		s.sched.ClearWithdrawnPacks(ctx, workspace)
	})
	if err != nil {
		return nil, fmt.Errorf("server: build team memory: %w", err)
	}
	var egressProxy scheduler.EgressProxy
	if s.docker != nil {
		s.egress = []*egress.Proxy{egress.NewShared(s.docker, s.db.WithSpares(), s.bus)}
		// Docker's proxy keeps serving the sessions started on Docker before
		// session-runtime was vm.
		if vms, ok := s.rt.(*vm.Runtime); ok {
			s.egress = append(s.egress, egress.New(vms, s.db.WithSpares(), s.bus))
		}
		egressProxy = s.egress[len(s.egress)-1]
	}
	// The Assistant's sandbox reaches the proxy only by its member's socket,
	// so it needs no egress network.
	var assistantEgress scheduler.AssistantEgress
	if cfg.AssistantSandbox {
		if len(s.egress) > 0 {
			assistantEgress = s.egress[len(s.egress)-1]
		} else {
			assistantEgress = egress.New(nil, s.db.WithSpares(), s.bus)
		}
	}
	var waitConditions scheduler.WaitConditions = storeWaitConditions{s.db}
	if cfg.WaitConditions != nil {
		waitConditions = cfg.WaitConditions
	}
	var sessionDisks func(context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error)
	if _, ok := s.rt.(containerSizer); ok {
		sessionDisks = func(ctx context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error) {
			return s.disk.sessionDisks(ctx)
		}
	}
	openUsage, err := s.db.UsageAwake(ctx)
	if err != nil {
		return nil, fmt.Errorf("server: read open usage intervals: %w", err)
	}
	var changed func(scheduler.AwakeChange)
	if cfg.UsageMetrics {
		s.usage = &usageMeter{dir: cfg.DataDir, db: s.db}
		changed = s.usage.changed
	} else {
		now := time.Now().UTC()
		for run, member := range openUsage {
			if err = s.db.RecordAwake(ctx, store.AwakeChange{Run: run, Member: member, From: "awake", To: "none", Cause: "recording disabled", At: now}); err != nil {
				return nil, fmt.Errorf("server: stop recording usage: %w", err)
			}
		}
		openUsage = nil
	}
	var machines scheduler.Machines
	if s.issuer != nil {
		machines = joinedPicker{s.issuer}
	}
	var environments scheduler.Environments
	if s.environments != nil {
		environments = s.environments
	}
	nativeDir, nativeVM := nativeSessions(cfg, stateObjects)
	if s.sched, err = scheduler.New(scheduler.Config{
		NativeDir:      nativeDir,
		NativeVM:       nativeVM,
		AwakeChanged:   changed,
		AwakeAtStart:   openUsage,
		Operator:       cfg.Operator,
		DurableHistory: cfg.DurableCommits,
		StatePoints:    statePoints,
		StateObjects:   stateObjects,
		Store:          s.db.WithSpares(),
		Holds:          s.db,
		Runtime:        s.rt,
		Bus:            s.bus,
		WaitConditions: waitConditions,
		Egress:         egressProxy,
		WorkerSessions: s.workers,
		Machines:       machines,
		Environments:   environments,
		ControllerOnly: cfg.ControllerOnly,
		EventSeq:       s.log.LastSeq,
		Git:            lazyGit{s.git},
		PTY:            s.pty,
		StateDir:       filepath.Join(cfg.DataDir, "scheduler"),
		DataDir:        cfg.DataDir,
		Homes:          homes,
		Logins:         logins,
		OMPBrokers:     s.ompBrokers,
		Signing:        s.signing,
		Memory:         mem,
		RemoveAll:      removeAgentFiles,
		Secrets:        secrets,
		ReposDir:       filepath.Join(cfg.DataDir, "repos"),
		Profiles:       prof,
		StandardImage:  cfg.StandardImage,
		BrowserImage:   cfg.BrowserImage,
		Control:        s.control,
		// What this build ships with, so the scheduler can tell a member
		// whether a server update would move their environment image.
		DefaultStandardImage: DefaultStandardImage,
		DefaultBrowserImage:  DefaultBrowserImage,
		Harnesses:            cfg.Harnesses,
		StallThreshold:       cfg.StallThreshold,
		FirstEventGrace:      cfg.FirstEventGrace,
		StreamQuietGrace:     cfg.StreamQuietGrace,
		PollInterval:         cfg.PollInterval,
		LimitNotices:         cfg.LimitNotices,
		Sizes:                cfg.SessionSizes,
		Helpers:              sharedHelpers(s.rt),
		PlaceHelpers:         cfg.SharedHelpers,
		HelperRoom:           cfg.HelpersPerVM,
		HelperSlots:          s.db,
		RunSleepAfter:        cfg.RunSleepAfter,
		VMSleepAfter:         cfg.VMSleepAfter,
		VMUnloadAfter:        cfg.VMUnloadAfter,
		ScopedSessions:       cfg.ScopedSessions,
		RepositoryTokens:     cfg.RepositoryTokens,
		SleepWaiting:         cfg.SleepWaiting,
		RunReleaseAfter:      cfg.RunReleaseAfter,
		FinishedReleaseAfter: cfg.FinishedReleaseAfter,
		HelperReleaseAfter:   cfg.HelperReleaseAfter,
		StateExpireAfter:     cfg.StateExpireAfter,
		MinFreeBytes:         cfg.MinFreeDiskBytes,
		Ledger:               ledger,
		RunCPULimit:          cfg.RunCPULimit,
		RunMemoryBytes:       cfg.RunMemoryBytes,
		RunPidsLimit:         cfg.RunPidsLimit,
		RunDiskBytes:         cfg.RunDiskBytes,
		SessionDisks:         sessionDisks,
		ServerBinary:         cfg.ServerBinary,
		AssistantDir:         assistantDir,
		AssistantIssuer:      cfg.AssistantIssuer,
		AssistantSandbox:     cfg.AssistantSandbox,
		AssistantEgress:      assistantEgress,

		// An update runs in a sandbox of this machine.
		HarnessUpdateDisabled: cfg.HarnessUpdateDisabled || cfg.ControllerOnly,
		CaptureBootLimit:      captureBootLimit,
	}); err != nil {
		return nil, err
	}
	if s.carry, err = s.newCarry(ctx, carryAnswers); err != nil {
		return nil, err
	}
	mem.SetCarriedReads(s.carry)
	s.disk = newStorageGauge(Deps{DataDir: cfg.DataDir, Spares: s.db.WithSpares(), Runs: s.sched, Runtime: s.rt})
	authMu := &ctxlock.Mutex{}
	if s.evidence, err = evidence.New(evidence.Config{
		Store:           s.db,
		Git:             s.git,
		Runs:            s.db,
		Transcript:      ptyTranscript{host: s.pty},
		Events:          s.log,
		Artifacts:       s.sched,
		EvidenceDir:     filepath.Join(cfg.DataDir, "evidence"),
		AuthorizationMu: authMu,
	}); err != nil {
		return nil, err
	}
	s.sched.UseEvidence(s.evidence)
	s.adapters = adapter.NewManager(s.bus, s.db, s.pty, s.sched)
	whois := cfg.WhoIs
	var node reachability.Node
	tailscaled := reachability.NewTailscale("")
	if _, statErr := os.Stat(sshd.DefaultTailscaledSocket); whois == nil && statErr == nil {
		whois = sshd.NewLocalWhoIs("")
		// Read the node once at startup; server.info reports the MagicDNS
		// name verbatim. Best-effort: an unreachable LocalAPI leaves it
		// empty.
		discoverCtx, cancel := context.WithTimeout(ctx, tailscaledTimeout)
		node, _ = tailscaled.Self(discoverCtx)
		cancel()
	}
	workspaces := &workspaceDeletion{store: s.db, runs: s.sched, git: s.git, bus: s.bus, secrets: secrets}
	sshCfg := sshd.Config{
		Operator:        cfg.Operator,
		Addr:            cfg.Addr,
		HostKeyPath:     HostKeyPath(cfg.DataDir),
		RequireHostKey:  cfg.OperatorFirstOwner && cfg.OperatorMembership,
		Store:           s.db,
		SessionVMs:      cfg.SessionRuntime == SessionRuntimeVM,
		ScopedSessions:  cfg.ScopedSessions,
		RunLimits:       scheduler.ResolveRunLimits(domain.RunLimits{CPUs: cfg.RunCPULimit, MemoryBytes: cfg.RunMemoryBytes, Pids: cfg.RunPidsLimit}),
		Bus:             s.bus,
		Git:             lazyGit{s.git},
		PTY:             s.pty,
		Runs:            s.sched,
		Holds:           s.sched,
		Carry:           s.carry,
		Recovered:       s.sched.RecoveryReady(),
		Control:         s.control,
		Homes:           homes,
		Logins:          logins,
		LoginSignIns:    s.sched,
		Signing:         s.signing,
		Secrets:         secrets,
		WhoIs:           whois,
		NoTailnetSignIn: cfg.NoTailnetSignIn,
		TailnetHostname: node.DNSName,
		TailnetAddr:     tailnetAddr(cfg.Addr, node),
		MergedDir:       filepath.Join(cfg.DataDir, "merged"),
		Profiles:        prof,
		Config:          sshd.NewConfigBackend(homes, s.db),
		AuthorizationMu: authMu,
		DeleteWorkspace: workspaces.Delete,

		StagingGitUnconfined: !cfg.GitView,
		AssistantMemory:      cfg.AssistantMemory,
		AssistantScreens:     cfg.AssistantMemory && cfg.AssistantScreens,
	}
	if s.workers != nil {
		sshCfg.WorkerAdmit = s.workers.admit
		sshCfg.WorkerStreams = s.workers.streamsOf
		if cfg.Workers.Joined {
			sshCfg.MachineGone, sshCfg.LastSave = s.workers.machineGone, s.workers.lastSave
			sshCfg.MachineReached = s.workers.reached
			sshCfg.RunLeaving = func(ctx context.Context, run domain.RunID) (bool, error) { return s.sched.Leaving(ctx, run) }
		}
	}
	if s.issuer != nil {
		sshCfg.HostFleet, sshCfg.WorkersAreHosts = s.serveFleet, true
		if s.environments != nil {
			sshCfg.HostCopy = s.serveEnvironments
			sshCfg.MachineEnvironments = func(host domain.HostID) (held, wanted int) { return s.environments.Copied(string(host)) }
		}
		sshCfg.MachineTakesNone = func(ctx context.Context, host domain.HostID) string {
			return s.issuer.TakesNone(ctx, string(host))
		}
	} else {
		sshCfg.HostFleetOff, sshCfg.MachineSettingsMissing = off, missing
	}
	if cfg.AssistantScreens && !cfg.AssistantMemory {
		slog.Warn("assistant-screens is on but assistant-memory is off; screens stay off until assistant-memory is on")
	}
	if err = s.db.AssistantOptionsAtStart(ctx, cfg.AssistantSandbox, cfg.AssistantWake); err != nil {
		return nil, err
	}
	reach := wakeReach{db: s.db, control: s.control}
	levels := &contextlevel.Resolver{Trees: s.db, Logins: s.db, Reaches: reach.ReachesWorkspace,
		Holder: func(id domain.RunID) domain.MemberID {
			snap, held := s.control.Status(string(id))
			if !held {
				return ""
			}
			return snap.MemberID
		}}
	memberEvents := &memberevent.Recorder{Store: s.db, Now: time.Now, Wake: cfg.AssistantWake, Level: eventLevel(levels), Held: s.db.AssistantHeld}
	picks := &shadow.Recorder{Store: s.db, Reach: reach, Admit: shadow.LeaseAdmit(s.control)}
	var wakeStatus func(context.Context, domain.MemberID) (*protocol.AssistantWakeStatus, error)
	var cancelWake func(context.Context, domain.MemberID, error) error
	if cfg.AssistantWake {
		wakeStatus = func(ctx context.Context, member domain.MemberID) (*protocol.AssistantWakeStatus, error) {
			return s.wake.Status(ctx, member)
		}
		cancelWake = func(ctx context.Context, member domain.MemberID, cause error) error {
			return s.wake.Cancel(ctx, member, cause)
		}
	}
	assistantCfg := assistant.Config{
		DurableHistory:  cfg.DurableCommits,
		Dir:             assistantDir,
		Store:           s.db,
		Runs:            s.sched,
		Host:            s.sched,
		Caller:          func(member domain.MemberID) tools.Caller { return s.ssh.AssistantLocal(member) },
		Bus:             s.bus,
		Preferences:     preferences,
		Memory:          cfg.AssistantMemory,
		Screens:         cfg.AssistantMemory && cfg.AssistantScreens,
		ConnectorScopes: sshd.ConnectorScopes,
		QuestionScopes:  sshd.QuestionAnswerScopes,
		Events:          memberEvents,
		Sandbox:         cfg.AssistantSandbox,
		Wake:            cfg.AssistantWake,
		ConnectorGrant: func(ctx context.Context, member domain.MemberID, id string) ([]string, error) {
			return s.ssh.ConnectorGrantScopes(ctx, member, id)
		},
		Access:       cfg.AssistantAccess,
		Actions:      cfg.AssistantActions,
		CarryAnswers: carryAnswers,
		Rules:        s.db,
		Snapshots:    s.git,
		WakeReads:    s.db,
		Picks:        picks,
		Contexts:     s.db,
		Levels:       levels,
		NoteWakeCall: func(ctx context.Context, batch string, t store.WakeTry, card string) (bool, error) {
			if s.wake == nil {
				return false, errWakeOff
			}
			return s.wake.NoteCall(ctx, batch, t, card)
		},
		WakeStatus: wakeStatus,
		CancelWake: cancelWake,
		BriefCounts: map[string][]assistant.BriefCount{protocol.AssistantBriefAtLimit: {
			func(ctx context.Context, member domain.MemberID, since time.Time) (int, error) {
				if s.wake == nil {
					return 0, nil
				}
				return s.wake.AtLimit(ctx, member, since)
			},
		}},
		AuditWrite: func(ctx context.Context, member domain.MemberID, method string, params json.RawMessage,
			run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error) {
			return s.ssh.AuditAssistantWrite(ctx, member, method, params, run)
		},
	}
	// Rules saved while -assistant-memory was on keep loading and stay on
	// the Rules page after it is switched off; with none saved, both answer
	// as if M1 were not there.
	memory := assistant.StoreMemory{DB: s.db}
	assistantCfg.MemoryIndex = memory
	assistantCfg.MemoryNeverOn = memoryNeverOn
	sshCfg.Services.MemberRules = s.db
	if cfg.AssistantMemory {
		assistantCfg.MemoryStore = memory
	}
	if s.installs != nil {
		assistantCfg.Installs = s.installs.installs
	}
	s.assistant = assistant.New(assistantCfg)
	sshCfg.Services.Assistant = s.assistant
	sshCfg.RewriteMemoryFiles = s.assistant.RewriteMemoryFiles
	sshCfg.RecordScreens = s.assistant.RecordScreens
	sshCfg.Services.Disk = s.disk
	sshCfg.Services.Log = cfg.Log
	sshCfg.Services.Preferences = preferences
	sshCfg.EdgeReviewer = cfg.EdgeReviewer
	sshCfg.CarryAnswers = carryAnswers
	if sshCfg.CarryAnswers {
		sshCfg.Setup = sshd.StoreSetup{DB: s.db, Carry: s.sched.CarryReason, MemoryOn: cfg.AssistantMemory}
		sshCfg.CarryAnswersOn = func(context.Context) bool { return true }
	} else if cfg.AssistantCarryAnswers {
		sshCfg.CarryAnswersNote = protocol.CarryAnswersNoRules
		slog.Warn("server: " + protocol.CarryAnswersNoRules)
	}
	sshCfg.AssistantActions = cfg.AssistantActions
	sshCfg.AwakeSettings = cfg.AwakeSettings
	if len(cfg.SessionSizes) > 0 {
		sshCfg.Sizes = s.sched
	}
	sshCfg.ConfigPath = cfg.ConfigPath
	sshCfg.Services.Usage = cfg.Usage
	if sshCfg.Services.Usage == nil {
		usage := quota.New(homes, logins)
		usage.LoginChanged = fallback.ForgetLoginRunOuts
		usage.Disabled = func() bool { return cfg.Operator.Current().Settings.UsageReads == "off" }
		sshCfg.Services.Usage = usage
	}
	// The name the edge agent announces; an unreadable one leaves refusals
	// unnamed.
	sshCfg.Name, _ = os.Hostname()
	if err = s.buildServices(Deps{
		Config:     cfg,
		DataDir:    cfg.DataDir,
		Store:      s.db,
		Spares:     s.db.WithSpares(),
		Bus:        s.bus,
		Events:     s.log,
		Runs:       s.sched,
		Ledger:     ledger,
		Runtime:    s.rt,
		Git:        s.git,
		PTY:        s.pty,
		SSH:        &sshCfg,
		SSHServer:  func() *sshd.Server { return s.ssh },
		Control:    s.control,
		Evidence:   s.evidence,
		Workspaces: workspaces,
		Assistant:  s.assistant,
		Memory:     mem,

		MemberEvents: memberEvents,
	}); err != nil {
		return nil, err
	}
	if cfg.AssistantWake {
		notify, _ := sshCfg.Services.Push.(*push.Service)
		if notify == nil {
			return nil, errors.New("assistant-wake needs the push service")
		}
		runner := assistant.WakeRunner{S: s.assistant}
		if s.wake, err = wake.New(wake.Config{Store: s.db, Runner: runner, Agents: runner, Contexts: wakeContexts{s.db}, Notify: notify,
			Eligible: memberEvents, Pack: assistant.WakePack(s.carry), Handled: picks.Handled, HeldSince: heldSince(s.db),
			Limits: store.DefaultBudgetLimits}); err != nil {
			return nil, err
		}
		sshCfg.Services.Wake = s.wake
	}
	if err = s.wireCarry(&sshCfg); err != nil {
		return nil, err
	}
	if err = s.wireCarryEndpoint(cfg, &sshCfg.Services); err != nil {
		return nil, err
	}
	rooms := sshCfg.Services.Rooms
	s.sched.UseSubscriptionServices(scheduler.SubscriptionServices{
		Usage:           sshCfg.Services.Usage,
		AuthorizationMu: authMu,
		Note: func(ctx context.Context, run *domain.Run, body, key string) error {
			if rooms == nil {
				return errors.New("the room service is not configured")
			}
			_, postErr := rooms.Post(ctx, collab.MessageInput{
				WorkspaceID: run.WorkspaceID, RunID: run.ID, ActorID: run.MemberID,
				Kind: store.RoomMessageSystem, Body: body, IdempotencyKey: key,
			})
			return postErr
		},
	})
	if s.ssh, err = sshd.New(sshCfg); err != nil {
		return nil, err
	}
	warnSignIns(ctx, s.db, cfg.EdgeURL != "", whois != nil && !cfg.NoTailnetSignIn)
	if err = s.ssh.RecoverMergeArchives(ctx); err != nil {
		return nil, err
	}
	// A right to steer lost while the server was down ends the choices it
	// covered. A session this fails on keeps the server up.
	if sweepErr := scheduler.EndLostAutoAllow(ctx, s.db, s.bus); sweepErr != nil {
		slog.Warn("server: at start, ending Always allow choices whose member may no longer steer the session failed; a running session ends at its next request or read, a closed one only at a later sweep while the right is still lost", "error", sweepErr)
	}
	// A login left behind is retried at the next start; it never keeps the
	// server down.
	if reconcileErr := s.sched.ReconcileLogins(ctx, ""); reconcileErr != nil {
		slog.Warn("server: reconcile member logins", "error", reconcileErr)
	}
	// Containers that outlive a server restart still mount their member's
	// agent.
	for _, member := range members {
		if _, err = s.signing.Serve(member.ID); err != nil {
			return nil, err
		}
	}
	if cfg.EdgeURL != "" {
		if s.edge, s.connector, err = newEdgeAgent(cfg, s.db, s.ssh); err != nil {
			return nil, err
		}
		s.ssh.SetEdgeOwner(s.edge)
	}
	if s.lifecycle, err = newLifecycle(s, cfg); err != nil {
		return nil, err
	}
	if cfg.WebPort != 0 {
		if cfg.WebPort < 0 || cfg.WebPort > 65535 {
			return nil, fmt.Errorf("server: web-port %d is not a port", cfg.WebPort)
		}
		s.tailnet = servergw.Tailnet{Port: cfg.WebPort, Certs: tailscaled}
		var webErr error
		if s.web, webErr = servergw.New(servergw.Config{SSH: s.ssh}); webErr != nil {
			s.webFailed(fmt.Errorf("server: web-port %d: %w", cfg.WebPort, webErr))
		}
	}
	return s, nil
}

// warnSignIns logs what keeps people out: no way to sign in at all, no
// way to join, each member who can no longer sign in, and each who needs a
// GitHub account before a later release. The server keeps running, so the
// console commands each line names are the way back.
func warnSignIns(ctx context.Context, db *store.DB, edge, tailnet bool) {
	command := selfupdate.ServerCommand()
	turnOn := "sudo " + command + " config set edge-url " + edgeagent.DefaultURL + " && sudo systemctl restart " + serverunit.RestartName()
	switch {
	case !edge && !tailnet:
		slog.Error("server: nobody can sign in: edge-url is empty, and tailnet sign-in is off or tailscaled was not running at start; "+
			"only devices that signed in before reach this server, at its address", "fix", turnOn)
	case !edge:
		slog.Warn("server: edge-url is empty, so nobody new can join, and only tailnet logins and devices that signed in before reach this server, at its address: "+
			"people join with a GitHub invitation, which goes through the edge", "fix", turnOn)
	}
	if !edge {
		if members, err := db.ListMembers(ctx); err != nil {
			slog.Warn("server: list members", "error", err)
		} else if len(members) == 0 {
			slog.Error("server: this server has no members yet, and with edge-url empty nobody can join it: turn the edge on, restart, "+
				"then claim the server with a code", "fix", turnOn, "then", "sudo "+command+" edge claim-code", "and", "cloudfield login && cloudfield link --claim <code>")
		}
	}
	gaps, err := sshd.MemberSignInGaps(ctx, db, db, tailnet)
	if err != nil {
		slog.Warn("server: list the members without a GitHub account", "error", err)
	}
	link := func(m *domain.Member) string {
		return "sudo " + command + " member link " + string(m.ID) + " --github <login>"
	}
	for _, m := range gaps.Locked {
		slog.Warn("server: this member can no longer sign in: no GitHub account is linked to it",
			"member", m.ID, "name", m.DisplayName, "fix", link(m))
	}
	for _, m := range gaps.TailnetOnly {
		slog.Warn("server: this member signs in by a tailnet login alone, which a later release stops accepting; give them a GitHub account",
			"member", m.ID, "name", m.DisplayName, "login", m.TailnetLogin, "fix", link(m), "or_themselves", "cloudfield member link --github <login>")
	}
	for _, m := range gaps.Pending {
		slog.Warn("server: this member was never admitted, and was kept because it owns sessions, schedules, workspaces or grants; "+
			"a GitHub account linked to it admits it, or remove it", "member", m.ID, "name", m.DisplayName, "login", m.TailnetLogin,
			"fix", link(m), "or", "cloudfield member remove "+string(m.ID))
	}
}

// tailnetAddr is addr, where the SSH listener listens, at node's MagicDNS
// name, or "" unless it listens on node's tailnet addresses: the name
// resolves to those alone.
func tailnetAddr(addr string, node reachability.Node) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || node.DNSName == "" {
		return ""
	}
	if ip, perr := netip.ParseAddr(host); host == "" || perr == nil && (ip.IsUnspecified() || slices.Contains(node.Addrs, ip)) {
		return net.JoinHostPort(node.DNSName, port)
	}
	return ""
}

// webFailed reports why the tailnet dashboard is not serving. The
// dashboard is optional, so SSH and the edge keep serving.
func (s *Server) webFailed(err error) {
	slog.Error("server: the tailnet dashboard is not serving; the server runs without it", "error", err)
	s.ssh.SetTailnetDashboard("", err)
}

// serveWeb starts the tailnet dashboard and serves it until ctx ends. A
// failed start is retried: at boot tailscaled can answer before it knows
// the node, and HTTPS certificates can be enabled while the server runs.
// Each new reason is reported once, and cleared once the dashboard serves.
func (s *Server) serveWeb(ctx context.Context) {
	tn := s.tailnet
	reported := ""
	for delay := webRetryMin; ; delay = min(2*delay, webRetryMax) {
		lookupCtx, cancel := context.WithTimeout(ctx, tailscaledTimeout)
		node, err := tn.Certs.Self(lookupCtx)
		cancel()
		if err != nil {
			err = fmt.Errorf("server: web-port %d: tailscaled did not report this node: %w", tn.Port, err)
		} else {
			tn.Node = node
			err = s.web.Start(ctx, tn)
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if err.Error() != reported {
			reported = err.Error()
			s.webFailed(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
	url := fmt.Sprintf("https://%s:%d", tn.Node.DNSName, tn.Port)
	if tn.Port == 443 {
		url = "https://" + tn.Node.DNSName
	}
	s.ssh.SetTailnetDashboard(url, nil)
	slog.Info("server: serving the dashboard", "url", url+"/")
	select {
	case <-s.web.Done():
		s.webFailed(fmt.Errorf("server: web: %w", s.web.Err()))
	case <-ctx.Done():
	}
}

const databaseName = "cloudfield.db"

// StorePath resolves a database symlink so the write-ahead log and the
// update rollback record name the same file.
func StorePath(dataDir string) string {
	path := filepath.Join(dataDir, databaseName)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
	}
	return path
}

// openStore and openDurableStore are variables so the package's tests start
// a server on a copy of a migrated database (docs/testing.md).
var (
	openStore        = store.Open
	openDurableStore = store.OpenDurable
)

// HostKeyPath is where the server keeps its SSH host key under dataDir.
// The key derives the server's id at an edge.
func HostKeyPath(dataDir string) string {
	return filepath.Join(dataDir, "ssh", "host_ed25519_key")
}

func newEdgeAgent(cfg Config, db *store.DB, sshSrv *sshd.Server) (*edgeagent.Agent, sleepHolder, error) {
	hostKey := sshSrv.HostKey()
	origin, err := edgeproto.Origin(cfg.EdgeURL)
	if err != nil {
		return nil, nil, fmt.Errorf("server: edge-url: %w", err)
	}
	mcp, err := connector.New(connector.Config{
		BaseURL: origin + edgeproto.MCPPath(edgeproto.ServerID(hostKey.PublicKey())),
		Store:   db,
		SSH:     sshSrv,
		KeyPath: filepath.Join(cfg.DataDir, "connector", "hmac.key"),
	})
	if err != nil {
		return nil, nil, err
	}
	holds, _ := mcp.(sleepHolder)
	mcp = sshSrv.EdgeHTTP(mcp)
	if cfg.LifecycleSocket != "" {
		mcp = heldHTTP{next: mcp, ssh: sshSrv}
	}
	agentCfg := edgeagent.Config{EdgeURL: cfg.EdgeURL, DataDir: cfg.DataDir, HostKey: hostKey, SSH: sshSrv,
		HTTP: mcp, Committed: cfg.SelfUpdate.Committed}
	if cfg.ProvisioningFile != "" {
		agentCfg.FirstOwner = sshSrv.FirstOwner(cfg.ProvisioningFile, cfg.OperatorFirstOwner)
	}
	agent, err := edgeagent.New(agentCfg)
	return agent, holds, err
}

// Store is the server's persistence layer.
func (s *Server) Store() store.Store { return s.db }

// Bus is the server's event bus.
func (s *Server) Bus() events.Bus { return s.bus }

// SSHAddr returns the bound SSH listen address, or nil before Run has
// bound it.
func (s *Server) SSHAddr() net.Addr { return s.ssh.Addr() }

// Recovered is closed once the scheduler has reconciled the runs and
// terminals from before this start.
func (s *Server) Recovered() <-chan struct{} { return s.sched.RecoveryReady() }

// Run ensures every workspace has its bare repo, then serves SSH and runs
// the scheduler until ctx is done or one of them fails, and finally shuts
// everything down in dependency order. Run owns shutdown on every path:
// it closes the server before returning even when startup fails.
func (s *Server) Run(ctx context.Context) error {
	workspaces, err := s.db.ListWorkspaces(ctx)
	if err != nil {
		return errors.Join(err, s.Close())
	}
	ids := make([]domain.WorkspaceID, len(workspaces))
	for i, ws := range workspaces {
		if _, err := s.git.InitWorkspaceRepo(ctx, ws.ID); err != nil {
			return errors.Join(fmt.Errorf("server: init repo for workspace %s: %w", ws.ID, err), s.Close())
		}
		ids[i] = ws.ID
	}
	// Before the services, the scheduler, SSH and the dashboard start,
	// which clone and write the repositories.
	s.git.CompactWorkspaceRepos(ctx, ids)
	// Before the scheduler reads them, sessions' branches follow a rename
	// a stopped server moved the repository's branch for.
	if _, err := s.db.SetRunBranches(ctx, s.git.SettleRenames(ctx)); err != nil {
		return errors.Join(fmt.Errorf("server: record settled session branches: %w", err), s.Close())
	}
	if err := s.adapters.Start(ctx); err != nil {
		return errors.Join(fmt.Errorf("server: adapter manager: %w", err), s.Close())
	}
	if s.lifecycle != nil {
		if err := s.lifecycle.Start(); err != nil {
			return errors.Join(err, s.Close())
		}
	}
	if err := s.startServices(ctx); err != nil {
		return errors.Join(err, s.Close())
	}
	s.carryGit.Start(ctx)
	// Before the Assistant resumes: a call it then makes is not one a
	// restart cut off.
	if _, err := s.db.UncertainDelegateActions(ctx, time.Now()); err != nil {
		return errors.Join(err, s.Close())
	}
	// Before SSH serves: a side question asked from then on is not one the
	// previous server process left without its answer.
	cut, cutErr := s.db.FailPendingSideQuestions(ctx, "the server restarted before the answer arrived")
	if cutErr != nil {
		return errors.Join(cutErr, s.Close())
	}
	for _, q := range cut {
		if _, pubErr := s.bus.Publish(ctx, events.Event{WorkspaceID: q.WorkspaceID, RunID: q.RunID,
			Payload: events.RunSideQuestionPayload{ID: q.ID, State: q.State}}); pubErr != nil {
			return errors.Join(fmt.Errorf("server: publish a side question the restart cut off: %w", pubErr), s.Close())
		}
	}
	if err := s.assistant.Resume(ctx); err != nil {
		return errors.Join(err, s.Close())
	}
	// Not fatal: only egress-limited runs need the proxy, and the next
	// launch of one tries again.
	for _, proxy := range s.egress {
		if err := proxy.Resume(ctx); err != nil {
			slog.Warn("server: resume the egress proxy", "error", err)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 3)
	var wg sync.WaitGroup
	if s.usage != nil {
		wg.Go(func() {
			if err := s.usage.serve(runCtx, s.sched, s.rt); err != nil && runCtx.Err() == nil {
				errc <- fmt.Errorf("server: usage metrics: %w", err)
				cancel()
			}
		})
	}
	wg.Add(2)
	if s.edge != nil {
		// The agent never ends the server: it retries an unreachable
		// edge until runCtx is done.
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.lifecycle != nil {
				// A connection the edge held for this start is not sent
				// to a server that cannot serve it yet.
				select {
				case <-runCtx.Done():
					return
				case <-s.sched.RecoveryReady():
				}
			}
			s.edge.Run(runCtx)
		}()
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		s.offerRoom(runCtx)
	}()
	go func() {
		defer wg.Done()
		s.ssh.DispatchWaitingLaunches(runCtx)
	}()
	if s.web != nil {
		// Nor does the dashboard, and SSH does not wait on its
		// certificate fetch.
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveWeb(runCtx)
		}()
	}
	if s.wake != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.wake.Run(runCtx)
		}()
	}
	if s.workers != nil {
		wg.Go(func() { s.workers.run(runCtx) })
	}
	if s.issuer != nil {
		wg.Go(func() { s.issuer.Run(runCtx) })
	}
	if s.environments != nil {
		wg.Go(func() { s.environments.Run(runCtx) })
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		workspaceOf := func(ctx context.Context, key domain.RunID) (domain.WorkspaceID, error) {
			parent, _ := domain.ParentRun(key)
			run, err := s.db.GetRun(ctx, parent)
			if errors.Is(err, store.ErrNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			if run.ID == key {
				return run.WorkspaceID, nil
			}
			for _, extra := range run.Extras {
				if extra.Key == key {
					return extra.WorkspaceID, nil
				}
			}
			return "", nil
		}
		if err := s.git.PinRecordedTrees(runCtx); err != nil && runCtx.Err() == nil {
			slog.Warn("server: pin recorded snapshot trees in workspace repositories; an evidence prune pins its own first", "error", err)
		}
		if err := s.git.ShareDetachedHistory(runCtx, workspaceOf); err != nil && runCtx.Err() == nil {
			slog.Warn("server: share diff history with workspace repositories", "error", err)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		// A start is not kept waiting, nor slowed, by old events.
		select {
		case <-runCtx.Done():
			return
		case <-s.sched.RecoveryReady():
		}
		if err := s.log.CompactOverlaps(runCtx); err != nil && runCtx.Err() == nil {
			slog.Warn("server: compact stored overlap events; the next start resumes", "error", err)
		}
	}()
	wg.Go(func() { s.showCarryRequests(runCtx) })
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-runCtx.Done():
			return
		case <-s.sched.RecoveryReady():
		}
		recorded, err := resolveKnowledgeCites(runCtx, s.db, s.git.CitedBlobs)
		if err != nil && runCtx.Err() == nil {
			slog.Warn("server: look up the files knowledge cites; the next start resumes", "recorded", recorded, "error", err)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		sweep(runCtx, s.db, s.assistant, ticker.C, time.Now)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		expireMemory(runCtx, s.db, s.prefs)
	}()
	go func() {
		defer wg.Done()
		if err := s.sched.Start(runCtx); err != nil {
			errc <- fmt.Errorf("server: scheduler: %w", err)
			cancel()
		}
	}()
	go func() {
		defer wg.Done()
		if err := s.ssh.Serve(runCtx); err != nil {
			errc <- fmt.Errorf("server: sshd: %w", err)
			cancel()
		}
	}()
	<-runCtx.Done()
	_ = stoplog.Step("serve loops", "the SSH listener, the scheduler's loop and VM watchers, the edge link and the dashboard to return", func() error {
		wg.Wait()
		return nil
	})

	closeErr := s.Close()
	select {
	case err := <-errc:
		return errors.Join(err, closeErr)
	default:
	}
	return closeErr
}

// RefreshOMP brings omp's auth broker to this release's pin, in the
// background, where members have used omp in session VMs.
func (s *Server) RefreshOMP() {
	if s.ompBrokers != nil {
		s.ompBrokers.Refresh()
	}
}

// Close shuts the components down in dependency order: the PTY host is
// closed first so blocked/cancellable injections and attaches are released;
// transports then stop accepting requests, followed by scheduler/services,
// the git engine, and finally the bus, event log, runtime, and store.
// Idempotent.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		var errs []error
		step := func(name, waitsOn string, fn func() error) {
			if err := stoplog.Step(name, waitsOn, fn); err != nil {
				errs = append(errs, err)
			}
		}
		if s.lifecycle != nil {
			step("lifecycle socket", "open lifecycle requests to be answered", s.lifecycle.Close)
		}
		if s.pty != nil {
			step("terminals", "every kept terminal's attachment to close and its transcript to be written", s.pty.Close)
		}
		// A request the assistant holds, such as a memory flush, ends
		// before the transports wait for their handlers.
		if s.assistant != nil {
			s.assistant.BeginClose()
		}
		if s.web != nil {
			step("dashboard listener", "open dashboard requests, for 5 seconds at most", s.web.Close)
		}
		if s.ssh != nil {
			step("ssh", "the handler of every client connection to return", s.ssh.Close)
		}
		if s.assistant != nil {
			step("assistant", "each member's assistant to stop, for 10 seconds at most, and its turns to return", s.assistant.Close)
		}
		if s.sched != nil {
			step("scheduler", "its own steps, each logged before this one", s.sched.Close)
		}
		if s.signing != nil {
			step("signing", "the handlers of open signing-agent connections to return", s.signing.Close)
		}
		if s.adapters != nil {
			step("adapters", "the pumps that copy session output to adapters to return", s.adapters.Close)
		}
		// Registered services publish events, so they stop before the bus.
		for _, n := range s.services {
			step("service "+n.name, "the service's background work to return", n.svc.Close)
		}
		for _, proxy := range s.egress {
			step("egress proxy", "the proxy's listener to close", proxy.Close)
		}
		if s.git != nil {
			step("git engine", "diff watchers, evidence prunes and checkout preparations to finish", s.git.Close)
		}
		if s.gitView != nil {
			step("git view", "its root folder to be removed", s.gitView.Close)
		}
		if s.bus != nil {
			step("event bus", "every subscription to shut down", s.bus.Close)
		}
		if s.log != nil {
			step("event log", "SQLite to close the event log's connections", s.log.Close)
		}
		if s.docker != nil {
			step("container runtime client", "the client's connections to close", s.docker.Close)
		}
		if s.db != nil {
			step("store", "SQLite to write the write-ahead log into the database and close", s.db.Close)
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

// offerRoom tells the SSH server, which starts the launches that wait for
// room, whenever a session ends, goes to sleep or is deleted: each can free
// memory or disk. A start gives back what it had claimed only after its
// status says running, so the clock finds that room.
func (s *Server) offerRoom(ctx context.Context) {
	sub, err := s.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunStatus, events.TypeRunSleep, events.TypeRunDeleted}}})
	if err != nil {
		slog.Warn("server: subscribe to session status; waiting launches are tried on the clock only", "error", err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-sub.Events():
			if !ok {
				slog.Warn("server: the session status subscription ended; waiting launches are tried on the clock only")
				return
			}
			if status, isStatus := e.Payload.(events.RunStatusPayload); isStatus && !status.To.Terminal() {
				continue
			}
			// A wake that begins or ends publishes the same event and frees
			// nothing; one that failed gives back what it had claimed.
			if sleep, isSleep := e.Payload.(events.RunSleepPayload); isSleep && (sleep.AsleepSince == nil || sleep.Waking) {
				continue
			}
			s.ssh.RoomAppeared()
		}
	}
}
