// Package scheduler owns the run lifecycle: provisioning, legal status
// transitions, supervision, stall detection, recovery and checkout GC. It is the
// single writer of run statuses; docs/failure-handling.md covers its guards.
package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/ompbroker"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/profile"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/signing"
	"github.com/cloudfield-ai/cloudfield/internal/stoplog"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var ErrInvalidTransition = errors.New("scheduler: invalid session state transition")

// ErrWorksOn refuses Mark all complete for a session whose agent works on
// while it still shows its success.
var ErrWorksOn = errors.New("scheduler: the session's agent is working")

// ErrReviewNotReported refuses a reportedOnly complete of a live run whose
// reported success does not await review.
var ErrReviewNotReported = errors.New("scheduler: the session has no reported success awaiting review")

type BaseCapture interface {
	Capture(context.Context, domain.WorkspaceID, string) (mirror.CaptureResult, error)
}

// BaseCaptureError keeps the sanitized capture result so callers can show a
// cached retry token without creating a run row.
type BaseCaptureError struct {
	Capture mirror.CaptureResult
	Err     error
}

func (e *BaseCaptureError) Error() string {
	if e == nil || e.Err == nil {
		return "scheduler: base capture failed"
	}
	return e.Err.Error()
}

func (e *BaseCaptureError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type EgressProxy interface {
	Prepare(context.Context) (map[string]string, error)
}

// Confiner decides at each sandbox start whether a carried session runs
// confined, and keeps the decision once the sandbox exists.
type Confiner interface {
	Confine(ctx context.Context, run *domain.Run, ws *domain.Workspace, f carry.Facts) (carry.Confinement, error)
	Record(ctx context.Context, run domain.RunID, c carry.Confinement) error
	Wanted(ctx context.Context, run *domain.Run) (bool, error)
	EverMarked(ctx context.Context, run domain.RunID) (bool, error)
	// Sandbox is the stored confinement of run's newest sandbox; ok is
	// false for an unconfined one.
	Sandbox(ctx context.Context, run domain.RunID) (c carry.Confinement, ok bool, err error)
	// InScope reports, from memory, whether run or its tree's root is
	// carried or started a sandbox confined.
	InScope(run domain.RunID) bool
}

// CarryStarts is the carry service's side of a start held to a carried
// session: TakeStart uses up a start the owner allowed, RequestStart asks
// them for one, RequestHeldStart asks for one when none was asked for a
// held start, WithdrawStarts withdraws the requests of a held start
// another start ended, and FailStart records the error of an allowed start
// that failed on the request it took.
type CarryStarts interface {
	RequestStart(ctx context.Context, run domain.Run, why reason.Reason) (string, error)
	RequestHeldStart(ctx context.Context, run domain.Run) error
	TakeStart(ctx context.Context, run domain.RunID) (bool, error)
	WithdrawStarts(ctx context.Context, run domain.RunID) error
	FailStart(ctx context.Context, run domain.RunID, err error) error
}

type Config struct {
	AwakeChanged   func(AwakeChange)
	AwakeAtStart   map[domain.RunID]domain.MemberID
	Operator       *operator.Policy
	DurableHistory bool
	Store          store.Store
	// Holds keeps the operator's holds on single sessions; nil runs
	// without any.
	Holds        store.HoldStore
	Runtime      runtime.Runtime
	Bus          events.Bus
	StatePoints  StatePointStore
	StateObjects *artifact.Folder
	// NativeDir enables native profiles for timed worker releases. NativeVM
	// opens the Codex SQLite directory from the exact stopped point.
	NativeDir string
	NativeVM  func(context.Context, store.WorkerCaptureIntent, artifact.Point, func(*os.Root) error) error
	// WaitConditions reads the conditions agents' waiting reports name; nil
	// leaves every reported wait unverified.
	WaitConditions WaitConditions
	// EventSeq reads the newest sequence of the log behind Bus, nil when Bus
	// keeps none. A usage-limit stream that drops events replays from it.
	EventSeq func(context.Context) (uint64, error)
	Git      GitEngine
	PTY      PTYHost
	Bases    BaseCapture
	StateDir string
	// DataDir is the data filesystem protected by admission. Direct scheduler
	// callers may omit it to use StateDir.
	DataDir string
	Homes   *memberhome.Manager
	// Logins keeps members' added logins; nil keeps none.
	Logins *memberhome.Logins
	// OMPBrokers run omp's auth broker for session VMs; nil in Docker.
	OMPBrokers *ompbroker.Manager
	// Signing holds members' commit signing keys and serves each member's
	// agent into their containers; nil leaves commits unsigned.
	Signing *signing.Service
	// Memory supplies the brief that follows the run instructions; nil
	// launches without one.
	Memory TeamMemory
	// RemoveAll deletes a directory container processes wrote into; nil
	// uses os.RemoveAll.
	RemoveAll     func(ctx context.Context, path string) error
	Profiles      profileService
	ReposDir      string
	WorktreeMount string
	StandardImage string
	BrowserImage  string
	Control       *control.Service
	// Secrets holds workspace secret variables; nil runs without any.
	Secrets *secretstore.Store
	// Egress points a run of a workspace with egress control on at the egress
	// proxy; nil fails such a launch.
	Egress EgressProxy
	// WorkerSessions has workers make the sandboxes of the sessions it
	// takes; nil has this server make every sandbox.
	WorkerSessions WorkerSessions
	// Machines picks the joined machine a new session goes to; nil keeps
	// every session where WorkerSessions says.
	Machines Machines
	// Environments says which joined machines hold a member's saved
	// environment; nil has none hold any.
	Environments Environments
	// ControllerOnly runs every sandbox on workers. Local CPU and memory
	// capacity do not limit starts, and the memory guard stays off.
	ControllerOnly bool
	// Carry confines carried sessions; nil confines none.
	Carry Confiner
	// CarryStarts asks the owner of a session held to a carried start that
	// cannot be one to let it start as an ordinary session; nil asks nobody.
	CarryStarts CarryStarts
	// DefaultStandardImage is this build's image; a server update moves the
	// standard image only when StandardImage still equals it.
	DefaultStandardImage string
	StallThreshold       time.Duration
	FirstEventGrace      time.Duration // default 3m; see Config.stallLimit
	StreamQuietGrace     time.Duration // default 5m; see Config.stallLimit
	PollInterval         time.Duration
	StopGrace            time.Duration // default 10s
	// LimitNotices tells a session's agent of the limits the session runs
	// into and answers run.size.
	LimitNotices bool
	// Sizes lists the additional memory limits an owner can approve.
	// An empty list disables size changes.
	Sizes []Size
	// Helpers is how the scheduler reaches the helpers in session VMs, and
	// PlaceHelpers lets a subsession run as one beside its parent, in the
	// parent's VM, where placeHelper allows it; HelperRoom is how many
	// helpers one VM holds. Without PlaceHelpers every subsession gets a
	// VM of its own, and the helpers an earlier server placed are still
	// ended through Helpers. HelperSlots keeps the helpers placed.
	Helpers      HelperRuntime
	PlaceHelpers bool
	HelperRoom   int
	HelperSlots  store.HelperSlotStore
	// RunSleepAfter is how long an Enhanced session of an agent with
	// harness.Capabilities.Sleep stays idle before its
	// container is stopped; zero keeps every session awake. VMSleepAfter is
	// the same for any Standard or Enhanced session VM, which a sleep keeps
	// with every process: halted in memory for VMUnloadAfter, then saved to
	// disk. Zero saves it as it falls asleep.
	RunSleepAfter time.Duration
	VMSleepAfter  time.Duration
	VMUnloadAfter time.Duration
	// ScopedSessions gives a session less of its member and its machine: a
	// home of its own with only the running agent's login, conversations,
	// settings and program from the member home, a GitHub token for the
	// workspace's repository from RepositoryTokens in place of the member's
	// own login, and no memory saved to disk at VMUnloadAfter, where its VM
	// is stopped with its disks kept. It needs session VMs and a
	// VMUnloadAfter above zero.
	ScopedSessions bool
	// RepositoryTokens is where a scoped session's GitHub token comes
	// from; nil gives scoped sessions none.
	RepositoryTokens RepositoryTokens
	// SleepWaiting lets a session VM that only waits fall asleep: one whose
	// agent is disconnected, and an Enhanced one whose agent waits for a
	// person's answer, halted in memory with the request kept.
	SleepWaiting bool
	// RunReleaseAfter is how long an open session goes without use before
	// the end job releases its sandbox and leaves the session open; zero
	// never releases one.
	RunReleaseAfter time.Duration
	// FinishedReleaseAfter and HelperReleaseAfter are how long the sandbox
	// of a session whose agent reported finished, and of a subsession whose
	// report its parent's agent read, waits before its timed release
	// (timed_release.go); zero never releases one on that clock. A release
	// needs proof of saved work and a return path through admission.
	FinishedReleaseAfter time.Duration
	HelperReleaseAfter   time.Duration
	// StateExpireAfter is how long after its last use an ended
	// session keeps its state disk and recovery points; zero keeps them
	// until the session is deleted.
	StateExpireAfter time.Duration
	WorkProof        WorkProof
	ReturnProof      ReturnProof
	// DefaultBrowserImage is this build's browser image; its repository is
	// swept of unused tags.
	DefaultBrowserImage string
	// ExitProbeTimeout bounds the Wait probes that tell a running terminal or
	// usage-moved container from an exited one.
	ExitProbeTimeout time.Duration
	// Now defaults to time.Now; tests set it to control the second-granularity
	// saved-environment image tag.
	Now func() time.Time
	// MinFreeBytes overrides the filesystem reserve; zero is automatic and
	// negative disables disk admission only. Existing work is never evicted.
	MinFreeBytes int64
	// Ledger books what the server writes to the data filesystem, and is
	// the one the VM image store books in. Nil makes one over DataDir that
	// keeps no room for saving VM memory.
	Ledger *disk.Ledger
	// Managed run and member-environment ceilings; zero selects automatic
	// up-to-8 CPUs, 8 GiB memory, and 4096 processes.
	RunCPULimit    float64
	RunMemoryBytes int64
	RunPidsLimit   int64
	// RunDiskBytes bounds what one session's sandbox takes of the server's
	// disk, saved memory left out: zero selects 32 GiB, and a negative value
	// measures every sandbox without a bound.
	RunDiskBytes int64
	// SessionDisks reads what each session's container takes of the disk,
	// for a runtime that does not measure its own: its writable layer as
	// Root, its /tmp as Data and its checkout directories as Checkouts. The
	// time is no later than the start of the reading; a session started
	// after it may be missing or part-measured. A runtime with
	// runtime.DiskUseRuntime measures its own, and this goes unread.
	SessionDisks func(context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error)
	// Harnesses overrides or extends the shipped harness registry. An override
	// replaces the registry argv and drops its coordination flag, which would be
	// appended to an argv nothing has checked.
	Harnesses map[string]HarnessSpec
	// ServerBinary is staged into run and terminal containers for the
	// coordination CLI; empty means DefaultServerBinary.
	ServerBinary string
	// AssistantDir holds each member's assistant directory: the home,
	// instructions and tool socket of their assistant container. Empty
	// leaves the assistant unable to start.
	AssistantDir string
	// AssistantSandbox is the server's assistant-sandbox option: the
	// assistant container has no network but AssistantEgress.
	AssistantSandbox bool
	// AssistantEgress serves each member's sandbox its agent's hosts; the
	// sandbox needs it.
	AssistantEgress AssistantEgress
	// AssistantIssuer is where assistant sign-ins are checked; the zero
	// value is the vendors' own sign-in services.
	AssistantIssuer AssistantIssuer
	// HarnessUpdateDisabled stops pre-launch updates of shipped harnesses
	// installed in the member home.
	HarnessUpdateDisabled bool
	// CaptureBootLimit is the most a boot of a stopped VM to commit its work
	// takes: the VM runtime's wait for its guest's helper to answer. Zero
	// sets no limit.
	CaptureBootLimit time.Duration
	// Test-only overrides: turnTail of defaultTurnTail, agentSettle of
	// tuiSettle,
	// captureAnswer of captureAnswerWait,
	// conversationCopy of conversationCopyLimit,
	// harnessUpdateContext of context.WithTimeout for a harness update,
	// hostMemory of the memory guard's /proc/meminfo read, wakeWaited,
	// called when Wake's wait for a wake under way ends,
	// reattachTimeout of acpReattachTimeout, spareDepth of how many
	// spares of a kind a member keeps, uncarriedCheck of
	// uncarriedCheckTimeout, workerRetry of workerRetryInitial, and
	// cachesSwept, called when Start's first cache sweep ends.
	sleepAnyAgent        bool
	agentSettle          time.Duration
	spareDepth           int
	reattachTimeout      time.Duration
	workerRetry          time.Duration
	turnTail             time.Duration
	captureAnswer        time.Duration
	conversationCopy     time.Duration
	uncarriedCheck       time.Duration
	harnessUpdateContext func(context.Context, time.Duration) (context.Context, context.CancelFunc)
	filesystemCapacity   func(string) (disk.Usage, error)
	hostMemory           func() (total, available uint64, err error)
	wakeWaited           func(domain.RunID)
	cachesSwept          func()
}

// DefaultServerBinary is the running server binary, /proc/self/exe rather
// than os.Args[0].
const DefaultServerBinary = "/proc/self/exe"

// HarnessSpec is an administrator-supplied harness definition. An empty
// Executable keeps the argv-only override for shipped profiles and "fake".
type HarnessSpec struct {
	TUIArgs         []string
	HeadlessArgs    []string
	ACPArgs         []string
	ACPMode         string
	Executable      string
	ProfileRoot     string
	CredentialPaths []string
	DenyNames       []string
}

// fakeAgentEnv names the environment variable the "fake" harness reads its
// argv from (whitespace-split) when no explicit spec overrides it.
const fakeAgentEnv = "CLOUDFIELD_FAKE_AGENT"

func defaultHarnesses() map[string]HarnessSpec {
	return map[string]HarnessSpec{
		"fake": {},
	}
}

// Scheduler is the run lifecycle engine behind the sshd.RunController seam.
type Scheduler struct {
	images    checkoutImages
	parks     checkoutParks
	capture   workCapturer
	saves     savedPublisher
	captures  captureStore
	parkIndex parkIndex

	interruptionMu sync.Mutex // serializes replacement and expiry of dead VM consoles

	setupStarts sync.Map // member whose cache lock is held to starting container ID
	// leftHelpers holds, while recovery installs the runs, the helpers the
	// stored places name beside each session. Guarded by mu.
	leftHelpers map[domain.RunID][]domain.RunID
	// recoveredConfined holds, while recovery installs a run, the stored
	// confinement of its newest sandbox.
	recoveredConfined sync.Map // domain.RunID to carry.Confinement
	// linkat, when set, links a carried install in place of linkat(2).
	linkat linkFunc

	// owners serializes a handoff's transfer of a run with the first
	// delivery of its launch's context pack (holdForLaunch). launchHolds
	// are the releases of the holds launches took, kept until whoever
	// gives that delivery takes them.
	// packFiles serializes, per run, recording a pack with putting it
	// where the agent reads it, and taking a pack out of those files.
	ownersMu    sync.Mutex
	owners      map[domain.RunID]*ownerLock
	launchHolds map[domain.RunID]func()
	packFiles   map[domain.RunID]*packFileLock

	cfg       Config
	harnesses map[string]HarnessSpec
	// repositoryTokensRenewing is set while renewRepositoryTokens runs.
	repositoryTokensRenewing atomic.Bool
	// ompFront serves session VMs' omp logins; nil without session VMs.
	ompFront *ompbroker.Front

	oom        oomWatcher
	held       cpuHolds
	ties       sizeTies
	sizeUse    sizeUsage
	livePoints ctxlock.Mutex

	// recoveryReady closes after startup reconciliation; room delivery waits
	// for it so overdue steers cannot claim before recovered PTYs are injectable.
	recoveryReady     chan struct{}
	recoveryReadyOnce sync.Once
	// retainedListed is set once a pass over the terminal sidecars has read
	// every one, so every retained container is in runs. Until then
	// retainedUnread holds the latest pass's first sidecar it could not
	// settle, with why.
	retainedListed atomic.Bool
	retainedUnread atomic.Value
	// recovering is set while Start recovers runs.
	recovering atomic.Bool
	// superCtx bounds every supervision goroutine; cancelling it never stops a
	// container.
	superCtx    context.Context
	superCancel context.CancelFunc
	// operatorHolds are the sessions the operator holds, guarded by mu.
	// operatorHoldMu orders the changes to it with their stored rows.
	operatorHolds map[domain.RunID]store.RunHold
	// holdEvictions counts the holds dropped with their deleted sessions,
	// which tells a sweep that its read of the store is stale.
	holdEvictions int
	// holdSweepMu lets one sweep of the holds run at a time.
	holdSweepMu    sync.Mutex
	operatorHoldMu sync.Mutex
	wg             sync.WaitGroup

	// capacityGate protects admission probes/accounting, never lifecycle state.
	capacityGate chan struct{}
	// capacityCounts carries capacity events to countCapacityEvents.
	capacityCounts chan capacityCount
	reclaimMu      sync.Mutex
	// releaseSweepMu serializes releaseIdle.
	releaseSweepMu sync.Mutex
	// reclaimSpent is the last pass that ran the whole ladder and left the
	// filesystem short. Guarded by reclaimMu.
	reclaimSpent reclaimPass
	// reclaimSweptAt is when reclaim last swept caches, images and scratch
	// above the low watermark. Guarded by reclaimMu.
	reclaimSweptAt time.Time
	// imageRecordMu serializes reads and writes of imageRecordFile.
	imageRecordMu   sync.Mutex
	pressureSkipLog sync.Once
	// memoryClaims is guarded by capacityGate.
	memoryClaims []*memoryClaim
	// sizeClaims counts the full memory of each resized VM while it holds
	// memory. Guarded by capacityGate.
	sizeClaims map[runtime.ID]uint64
	// Only one start saves idle VMs at a time, under vmMemoryMu. Other
	// probes need to count its claim without waiting for the saves.
	savingFor atomic.Pointer[memoryClaim]
	// startsClosed counts what refuses every admission: a server update
	// that is committed (CloseStarts) and a sleep being checked
	// (SleepHolds). Each reopens only its own. Guarded by capacityGate.
	startsClosed int
	rebooting    atomic.Bool

	// members is what the spare sessions follow of each member, and
	// sparesLeft the spares whose removal failed, both guarded by mu.
	members    map[domain.MemberID]*memberSpare
	sparesLeft []domain.RunID
	// sparesGoing is the spares being removed, each with the channel that
	// closes once it is gone, guarded by mu.
	sparesGoing map[*spare]<-chan struct{}
	// spareVMs is the spares that may hold a VM, each with the channel that
	// closes once it holds none, guarded by mu.
	spareVMs map[*spare]chan struct{}
	// sparesKept counts the spares members holds, for the memory brake,
	// which reads it before it may take a lock.
	sparesKept atomic.Int32
	// maxSpares is the setting max_spares or its default, as last applied.
	maxSpares atomic.Int32
	// applyMu makes one ApplyAwakeSettings read the settings and put them
	// into force before the next reads them.
	applyMu sync.Mutex
	// operatorApplied is the digest of the operator's policy whose
	// settings ApplyOperator last put into force, under operatorMu.
	operatorMu      sync.Mutex
	operatorApplied string

	// vmDiskMu serializes the disk guard's checks. vmDiskBase is each VM's
	// disk use when the filesystem first fell below the reserve, held while
	// vmDiskLow until it recovers. vmDiskErr is the last measure's error,
	// logged once until it changes.
	vmDiskMu   sync.Mutex
	vmDiskLow  bool
	vmDiskBase map[runtime.ID]int64
	vmDiskErr  string

	// vmMemoryMu serializes the memory guard's checks. vmMemoryLow holds
	// from the host falling short of memory until it has its stop level
	// free again, and vmMemoryStallSince is when the host's memory stall
	// last rose to its limit, zero below it.
	vmMemoryMu         sync.Mutex
	vmMemoryLow        bool
	vmMemoryStallSince time.Time
	// vmLockReadFailing holds, under vmMemoryMu, the VMs whose last read of
	// whether they hold a home file lock failed.
	vmLockReadFailing map[runtime.ID]bool
	// vmMemoryBraked holds from the brake's first freeze until every VM
	// runs again, and vmBrakeTargets are the VMs its next check freezes;
	// only the brake's own goroutine touches them.
	vmMemoryBraked bool
	// vmFreezeCounted is set once that freeze was counted.
	vmFreezeCounted bool
	vmBrakeTargets  []runtime.ID
	// vmMemoryWaking holds, under mu, while a wake the guard started runs.
	vmMemoryWaking bool
	vmCPU          vmCPURings
	mapReadings    mapReadings
	awake          awakeGate
	vmFreezes      vmFreezes

	mu   sync.Mutex
	runs map[domain.RunID]*supervised
	// moves records the moves of sessions here from joined machines. It is
	// read whatever this server can do now (canMove).
	moves transferStore
	// deleteAnyway is the sessions whose delete was refused once because
	// their saved files are not on their branch.
	deleteAnyway map[domain.RunID]bool
	// guestsNeeded counts, by VM, the recoveries that need its guest to
	// answer, which keeps the memory brake off it.
	guestsNeeded map[runtime.ID]int
	// loginRefusals are the sign-in refusals agents gave on an account.
	loginRefusals map[loginKey]loginRefusal
	// loginSignIns are the sign-ins of new logins, from agent.login.add
	// until their result is collected.
	loginSignIns map[domain.LoginID]*loginSignIn
	// loginImports are the added logins an import is creating, whose
	// directories have no row yet.
	loginImports map[domain.LoginID]bool
	// signInSweeps are the members whose default sign-in a stopped server
	// left is being swept from the workers: none of theirs is reserved
	// meanwhile.
	signInSweeps map[domain.MemberID]bool
	// archiveMu serializes SetArchived against Relaunch restoring an archived run.
	archiveMu sync.Mutex
	// workspaceLocks fence launch and retained relaunch during deletion.
	workspaceLocks map[domain.WorkspaceID]*sync.RWMutex
	// homeLocks serialize the ownership passes that chown inside one
	// member's home, so a long walk there never holds mu.
	homeLocks map[domain.MemberID]*sync.Mutex
	// pending holds runs whose row exists but whose provisioning has not reached
	// runs yet; Delete waits on it and Kill records its request for the handoff.
	pending map[domain.RunID]*pendingRun
	// A worker may answer after RecoveryReady. Until then the previous
	// agent might still own messages queued before the restart.
	workerRecovering map[domain.RunID]bool
	// launchRows is held for reading from a launch's row write until the
	// run is in pending, and for writing while recovery lists active runs,
	// so recovery never lists a launch's row that pending does not name.
	launchRows sync.RWMutex
	// runShellLocks serialize shell lifecycle within one run.
	runShellLocks map[domain.RunID]*sync.Mutex
	// runShellReservationMu protects the cross-run reservation map. A Go map
	// cannot be written under independent per-run locks.
	runShellReservationMu sync.Mutex
	runShellReservations  map[string]*shellTabState
	runShellTerminals     map[domain.RunID]*runTerminalSet
	developmentMu         sync.Mutex
	development           *developmentState
	terminalLocks         map[domain.MemberID]*sync.Mutex
	assistantLocks        map[domain.MemberID]*sync.Mutex
	assistantLoginLocks   map[domain.MemberID]*sync.Mutex
	loginLocks            map[domain.MemberID]*sync.Mutex
	terminals             map[domain.MemberID]*terminalSupervision
	// environments maps a member to their environment's generation; any
	// open, stop, exit, save or reset of it drops the entry.
	environments    map[domain.MemberID]string
	credentialUsers map[*credentialUserReservation]struct{}
	// assistantReady holds each member's ready assistant container. Guarded
	// by mu; an entry changes only under the member's assistantLock.
	assistantReady map[domain.MemberID]*readyAssistant
	// assistantNetworks holds the proxy listener of each member's running
	// assistant container. Guarded by mu; an entry changes only under the
	// member's assistantLock.
	assistantNetworks map[domain.MemberID]io.Closer
	// assistantDisks holds the last measure of each member's Assistant
	// directory. Guarded by mu; an entry changes only under the member's
	// assistantLock.
	assistantDisks map[domain.MemberID]protocol.AssistantDisk
	// unstartableImages maps a saved environment image that failed to start
	// a session container to the cause. Guarded by mu.
	unstartableImages map[string]string
	// evidenceUnavailable holds the cleanup note of active runs whose
	// capture found the checkout gone or gave up on its VM, for the reason
	// they are interrupted with. Guarded by mu.
	evidenceUnavailable map[domain.RunID]string
	// publishRefused holds what the bound refused of the last publish of a
	// run that has not ended, for the run's rows once it ends: none when
	// that publish succeeded. publishRetrying is whether a pass over the
	// kept checkouts is running. slowChecks counts, per session, the checks
	// for work a commit cannot carry in a row that ran out their budget;
	// the pass takes the sessions with the fewest first. All are guarded by
	// publishRefusedMu, which may be taken under mu.
	publishRefused   map[domain.RunID][]domain.PublishRefusal
	publishRetrying  bool
	slowChecks       map[domain.RunID]int
	publishRefusedMu sync.Mutex
	// captureBoots backs off boots of stopped VMs to capture their work.
	// Guarded by mu. captureBootGate lets one such boot run at a time.
	captureBoots    map[domain.RunID]cleanupRetry
	captureBootGate *bootGate
	// holds holds each run some path holds (runHold). captureFailed holds
	// the error of each run's capture job that failed after its starter
	// stopped waiting for it, for the run's next capture. captureBooting
	// is the job that holds captureBootGate. Guarded by mu.
	holds          map[domain.RunID]*runHold
	captureFailed  map[domain.RunID]error
	captureBooting *captureJob
	titleMu        sync.Mutex
	titleUpdates   map[domain.RunID]*pendingRunTitle
	// coordination is nil when new containers get no coordination assets.
	coordination *coordination
	// waits is nil when runs register no wait conditions.
	waits RunWaits
	// evidence is nil when evidence capture is not enabled.
	evidence EvidenceService
	// updates is nil when a scheduled update never applies.
	updates UpdateTicker
	// shells counts live terminal attaches, which hold the idle-restart check
	// open like an active run, since a restart would drop them.
	shells         int
	harnessUpdates map[harnessUpdateKey]*harnessUpdateState
	// agentInstalls maps a member with an agent.install in flight to its home's
	// host path.
	agentInstalls map[domain.MemberID]string
	installLogs   map[domain.MemberID]*installLog
	agentModelsMu sync.Mutex
	agentModels   map[agentModelsKey]agentModelsEntry
	modelProbes   singleflight.Group
	// GitHub OAuth commands belong to the scheduler, not to an RPC channel.
	savedGitHubLogin  func(context.Context, domain.MemberID) (github.Account, string, error)
	githubOAuthMu     sync.Mutex
	githubOAuth       map[domain.MemberID]*githubOAuthAttempt
	githubOAuthClosed bool
	githubOAuthWG     sync.WaitGroup
	acp               *acpDriver
	appServer         *appServerDriver
	// parked holds the prompts people sent to runs whose conversation was
	// not open, until one opens or the run stops. parkedMu guards it and
	// every entry; it is taken before s.mu and the Enhanced driver's lock,
	// never under them.
	parkedMu sync.Mutex
	parked   map[domain.RunID]*parked
	// transfers are the hand-overs of a run's prompts from one of its
	// holders to the next under way, and transfersEnded counts those of
	// every run that ended. transferMu guards them; it is taken under a
	// holder's lock, and no lock is taken under it.
	transferMu sync.Mutex
	// refused holds the refusals of each run mail starts no turn in.
	refused        sync.Map
	transfers      map[domain.RunID]*transfer
	transfersEnded int
	holdChanged    func(domain.RunID, []string) error
	itemLogs       acphost.ReadOnlyLogCache
	subscriptions  *SubscriptionServices
	// sudoWait is sudoTimeout outside tests.
	sudoWait time.Duration
	// carry are the requests carried sessions raised to a person, by run,
	// oldest first; guarded by mu.
	carry map[domain.RunID][]carryInput
	// carryLogin closes the GitHub login requests of a member who connected
	// GitHub; nil when no session is carried.
	carryLogin func(context.Context, domain.MemberID) error
}

// credentialUserReservation stops ownership changes to the member home and
// shared login a pending or live container mounts. Root containers skip chown
// and need none.
type credentialUserReservation struct {
	home domain.MemberID
	// login is the account owner whose login paths the container mounts,
	// empty when it mounts none.
	login    domain.MemberID
	user     string
	owner    string
	run      *supervised
	terminal *terminalSupervision
	// pending covers reserveTerminalUser to registerTerminal; the reservation
	// must survive registry sync then, or a concurrent run could chown the home.
	pending bool
}

// blocks reports whether r keeps a container that mounts home, and login's
// login paths when login is set, from running as user. The owner of a home
// always wins: a reservation that only mounts a login from home never blocks
// a container whose home it is, while the owner's live containers and other
// runs on the same login block a run on that login with another mapping.
// holder names the reservation's owner in a conflict; the caller holds s.mu.
func (r *credentialUserReservation) holder() string {
	if r.run != nil && (r.run.destroyPending || r.run.end != nil) {
		return "session " + string(r.run.runID) + " (cleanup pending)"
	}
	return r.owner
}

func (r *credentialUserReservation) blocks(home, login domain.MemberID, user string) bool {
	if r.user == user {
		return false
	}
	if r.home == home {
		return true
	}
	return login != "" && (r.home == login || r.login == login)
}

// supervised is the in-memory state of one run with a live container.
type supervised struct {
	onMachine   bool
	runID       domain.RunID
	workspaceID domain.WorkspaceID
	containerID runtime.ID
	// A new sandbox on this entry can reuse the previous VM's ID.
	sandboxGen uint64
	// helper is set for a run that runs beside its session, in that
	// session's VM, and has no sandbox of its own: containerID is then the
	// helper's runtime ID. helpers holds the runs that are helpers beside
	// this one, and helperHolds counts the launches that hold a place
	// beside it and have not taken one yet.
	helper      *helperSandbox
	helpers     map[domain.RunID]struct{}
	helperHolds int
	// canCopy is what the sandbox's guest said of whether its checkout
	// disk can make working copies; nil until it said.
	canCopy *bool
	task    string
	// packed is the launch's reading of its workspace's knowledge switch,
	// and launchPack the context pack its provision resolved, which its
	// task or its Enhanced agent's first conversation carries.
	packed     bool
	launchPack *contextPack
	// memberID identifies the persistent home the container mounts
	// (domain.Run.HomeMember), shared by every live container of that member.
	memberID domain.MemberID
	// loginMember is the account owner whose login paths the container
	// mounts; empty when none.
	loginMember domain.MemberID
	// loginID is loginMember's added login the container mounts; empty for
	// their default login.
	loginID domain.LoginID
	// account is the run's account and login the container was planned on.
	account domain.Account
	// reporter is recovered from the sidecar, since only the launch or mode
	// switch knew which command the container runs.
	reporter harness.Reporter
	// egress is the workspace's egress control when the run launched; an
	// account move keeps it, since turning it off applies to new runs only.
	egress bool
	// confined is what the current sandbox start decided for a carried
	// session; mutated only under Scheduler.mu.
	confined carry.Confinement
	// allowedStart is whether the current sandbox start took a start its
	// owner allowed; mutated only under Scheduler.mu.
	allowedStart bool
	// Mutated only under Scheduler.mu. reason and activity are the row's
	// since its last transition; cause is what chose activity and wait is
	// the evidence behind the reported wait it shows.
	status   domain.RunStatus
	reason   string
	activity domain.RunActivity
	cause    events.RunStatusCause
	wait     *domain.RunWait
	// waitsFailingSince is when reads of the run's wait conditions started
	// failing, zero after one succeeds. A restart forgets it.
	waitsFailingSince time.Time
	// guestFailingSince is when the sleep's probe of the run's VM began to
	// fail to start in its guest, zero after any other answer. A restart
	// forgets it.
	guestFailingSince time.Time
	startedAt         time.Time
	pointPending      bool
	nextPoint         time.Time
	quietFrom         time.Time // a resume or restart; the stall clock starts no earlier
	stallTurnAt       time.Time // when the Enhanced turn the last stall parked started
	paused            bool
	diskHeld          bool // the pause is the disk guard's, which ends it
	// pauseNote is why the operator paused the session, shown while that
	// pause lasts.
	pauseNote string
	// pausing is set while the record says paused and the runtime has not
	// yet answered the pause: a restart that finds it freezes again.
	pausing bool
	// memberPausing counts the members' pauses of the session that wait
	// or run: the pause one ends in is theirs.
	memberPausing int
	// memorySaved is the host memory of a working session VM the memory
	// guard saved, which it wakes once that much is free again; zero for
	// every other run.
	memorySaved uint64
	// memorySavedAt is when the memory guard, or an admission, last saved
	// an open session's VM, and lastMemorySave that sleep, once it woke.
	memorySavedAt  time.Time
	lastMemorySave domain.HeldSpan
	diskReleasedAt time.Time
	killRequested  bool
	killActor      domain.MemberID
	killBy         domain.RunID // the parent that stopped this child run
	// killAllowed is asked again where that stop would end a launch.
	killAllowed func() error
	// killShown is set once a stop's entry is on the timeline, which shows
	// a standing stop once however many stops and launch steps see it.
	killShown bool
	// diskRetries counts the guard's failed resumes of this hold, and
	// diskRetryAt is when it tries next. A restart forgets both.
	diskRetries int
	diskRetryAt time.Time
	// agentReport is the last native execution report, independent of outcome
	// presentation. Input deltas are never retained or replayed.
	agentReport agentstatus.Report
	// pendingInputs is an immutable, sorted set for this execution lifetime.
	pendingInputs []domain.RunInputRequest
	// inputPublishPending keeps the current snapshot owed to the event log,
	// including an empty set after the last request closes.
	inputPublishPending bool
	// sudo are the run's sudo commands waiting for a person, oldest first.
	// They are published with pendingInputs but never saved: each waits on
	// a shim connection, which a restart ends.
	sudo []*sudoRequest
	// sandboxFrom is when the sandbox's processes last ended, by a stop or a
	// replacement; a sudo command runs only from a connection accepted
	// after it. It keeps the monotonic clock reading, so never UTC().
	sandboxFrom time.Time
	// stopping is set while a stop acts on the container of a session its
	// launch, exit or move ends. Unlike killRequested, it does not outlive
	// a stop that failed.
	stopping bool
	// end is the end under way or waiting to go on (endIntent), and endDone
	// closes as its job stops; nil while none runs.
	end     *endIntent
	endDone chan struct{}
	// lastWorking is when the agent last said it was working. The hook leaves
	// no other trace, so the stall detector counts it as activity.
	lastWorking time.Time
	// parkedAt and postParkActivity judge a turn-end reporter (see unparks);
	// both are zero unless the agent's own waiting report parked the run.
	parkedAt         time.Time
	postParkActivity time.Time
	launchMode       domain.LaunchMode
	acp              bool
	destroyPending   bool
	// evidencePending persists a completed terminalization whose required
	// evidence capture did not finish, so a same-status retry resolves it first.
	evidencePending bool
	// finalizing is the claim on the session's end: set with end, and by an
	// exit or a move to another account before either records one.
	finalizing   bool
	cleanupError string
	done         chan struct{}
	doneOnce     sync.Once
	waitStarted  bool
	// endWait ends the latest wait on the container, which goWaitLocked
	// replaces.
	endWait context.CancelFunc
	// lifecycleMu serializes close, relaunch, expiry and steering admission for
	// this container. It is separate from Scheduler.mu: runtime and git calls
	// must not run under the scheduler lock.
	lifecycleMu ctxlock.Mutex
	// runUser is the resolved "uid:gid" for the container and ownership pass;
	// empty means root (no ownership pass).
	runUser string
	// home is the container-side HOME resolved at provisioning, kept so a
	// restart need not reconstruct an old image/profile choice.
	home string
	// scoped says the sandbox was planned with a scoped home.
	scoped          bool
	userReservation *credentialUserReservation
	// spare is set while the run is a spare session no launch has claimed.
	spare *spare
	// exitObserved / exitCode are the durable Wait result, persisted
	// before finalize so a crash can resume the original exit.
	exitObserved bool
	exitCode     int
	// exitDetail is the enhanced background session's failure, which its
	// terminal does not show.
	exitDetail string
	// evidenceIdentity is the stable finish-capture identity. It is mirrored
	// to the sidecar so a retry after a crash cannot create another packet.
	evidenceIdentity string
	// The coordination assets mounted into this run's container, mirrored
	// into the sidecar before the container is created (coordination.go).
	bridgeDigest string
	bridgePath   string
	coordDir     string
	// workerLayout is the layout of the spec this session's sandbox on a
	// worker was created from, as the runtime gave it. No sandbox is made
	// in its place on another worker without one that matches.
	workerLayout string
	// gitAuthorEmail is fixed at container creation, so it tells the agent's
	// own commits apart from Cloudfield's even after a handoff or identity edit.
	gitAuthorEmail string
	agentSessionID string
	sideBoundary   *standardSideBoundary
	// replacedSession is the id a Standard agent's report replaced in
	// agentSessionID, until recordAgentSession writes it to the timeline.
	replacedSession string
	// conversationErr is why agentSessionID's conversation is not open, set
	// while none is for want of a person's choice: an Enhanced agent did
	// not restore it, or a Standard session's terminal runs a shell and not
	// the agent. resumable says Cloudfield can bring a Standard session's
	// back by itself. setConversationError writes both.
	conversationErr string
	resumable       bool
	// terminalReading is set while TerminalChanged's reader waits or reads,
	// and terminalChanged by a call its current read may have missed.
	terminalReading, terminalChanged bool
	// agentStartedAt is when a server last started a Standard session's
	// agent command, zero when none has: the terminal takes no typed input
	// until the settle time after it.
	agentStartedAt time.Time
	// conversationReturned says this start wrote the kept files of the
	// session's conversation into its new sandbox, which then has it. The
	// files stay kept until the start is recorded as done.
	conversationReturned bool
	// conversationLeft says a person chose to leave the conversation the
	// session recorded, as the timeline says, until another opens.
	conversationLeft bool
	// conversationChosen says a person once started a conversation in place
	// of one the session recorded. The earlier one may hold turns the item
	// log does not show, as a task the agent's terminal ran.
	conversationChosen bool
	// ownConversation is agentSessionID while it names a conversation the
	// Enhanced host started and the agent's terminal never held: the item
	// log shows every prompt it was sent.
	ownConversation string
	// refusedTurns counts the prompt turns in a row the model provider
	// refused, and refusedSince is when they reached refusedTurnsStop.
	refusedTurns int
	refusedSince time.Time
	// agentCost is the agent's running cost the session was last charged,
	// which each Enhanced open reads from the session's row.
	// agentCostUnknown says the row has none, from before the server
	// recorded it: the agent's next total is taken as it, charging nothing.
	agentCost        float64
	agentCostUnknown bool
	sessionMu        sync.Mutex
	// branchMu orders the session's branch renames with the checks that
	// end them; branchFinal is set once its branch's name is known final.
	branchMu    sync.Mutex
	branchFinal bool
	agentExec   *runtime.ExecIdentity
	// agentKeeper is how to reattach to the keeper agentExec runs, nil for
	// an adapter an older server ran without one.
	agentKeeper *keeperRecord
	// keeperDelivered are the tags of requests a server process before this
	// one left with the agent, once this one reattached to its keeper.
	keeperDelivered []string
	keeperAdopted   bool
	// openCause is why the next Enhanced open happens, when the kind of
	// open does not say it: a pause or sleep its open restores after.
	openCause string
	// resuming is set while Resume reconnects to the agent's keeper.
	resuming bool
	// spendMu orders charge calls; uncharged holds the tokens of a spend
	// whose publish failed.
	spendMu   sync.Mutex
	uncharged events.RunCostPayload
	// appServer marks a Standard run whose terminal is attached to the
	// agent's app-server (appServerDriver). serverTurn marks a turn mail or
	// a report reminder started there, which does not answer a shown question.
	appServer  bool
	serverTurn bool
	// idleWake marks a Standard run whose terminal loads an idle wake
	// (harness.NativeLaunch.IdleWake).
	idleWake bool
	// harness is the run's agent, which names how its idle wake arrives.
	harness string
	// adapterHarness names the adapter started by a harness switch. The
	// sandbox's original environment stays in place across switches.
	adapterHarness string
	harnessIntent  *harnessIntent
	// switching is the destination mode, also ACP during an agent switch.
	// The switch holds lifecycleMu throughout.
	switching    domain.LaunchMode
	switchTarget string
	switchIntent *switchIntent
	// coAuthorMu serializes the co-author list's read-modify-write so
	// concurrent steers cannot leave the shorter list on disk.
	coAuthorMu sync.Mutex
	// reported is the background terminal outcome awaiting settlement (also
	// present on legacy retained sidecars), reportedAt when it was armed,
	// and reportFinishing is set while finishReported owns the finish.
	reported        domain.RunStatus
	reportedAt      time.Time
	reportFinishing bool
	// idleReason carries blocked and interactive success/failure outcomes. It
	// is shown only at a settled turn; Working clears it only after that park.
	// The report identity/time outlive the reason to fence stale deliveries.
	idleReason   string
	idleShown    bool
	idleReportID string
	idleReportAt time.Time
	// answeredAt is when the server last took a person's message for the
	// agent after it asked a question or reported success, or mail that
	// reopens a success: a question asked before it has its answer, and a
	// success reported before it is set aside by the next turn, though the
	// agent may not have read it yet.
	answeredAt time.Time
	// injectedAt is when the member's message last typed into a Standard
	// run's terminal was sent. In memory only.
	injectedAt time.Time
	// lineAt is when a member last pressed Enter in a Standard run's
	// terminal with no dialog open, as its reports saw it, and dialogAt when
	// a dialog was last seen open: an Enter up to then answered it. In
	// memory only.
	lineAt, dialogAt time.Time
	// noticeAt is when mail that leaves a success standing was last handed
	// to a Standard run's agent (KeepSuccess), and noticeSeen the last
	// activity its turn explains. promptsLost marks a recovered run: a line
	// submitted before the restart is not known.
	noticeAt, noticeSeen time.Time
	promptsLost          bool
	// laterReport is the report whose success the owner had put off when
	// another reason took its place, so that it shows as put off again.
	laterReport string
	// workersReason is the reason Cloudfield wrote for a parent waiting on its
	// child runs, so a hook's reason that reads the same is never rewritten.
	workersReason string
	// betweenTurns says an Enhanced agent works only on background tasks
	// with no turn running, which settles a needs-input outcome's turn.
	betweenTurns bool
	// warning is an Enhanced session's TurnState.Warning, and warned the
	// one the run shows beside reason; both in memory only.
	warning, warned string
	// parkedSince is when the run last left running for needs-attention; a
	// restart sets it to its own time unless the run already showed a
	// broken wait. owedWake names the mail a parked run was to be woken by
	// and was not, as refreshActivities last read it. stalled and
	// stalledOver are the fact that made the run need a member and the raw
	// reason that need replaced.
	parkedSince time.Time
	owedWake    string
	// behindTurn is the reason naming what has waited behind the run's
	// quiet turn, as refreshActivities last read it.
	behindTurn string
	// midTurn says the parked run's turn is still in progress (turnShown),
	// as the last transition's raw reason had it.
	midTurn     bool
	stalled     domain.Stall
	stalledOver string
	// inputOpened is when each of pendingInputs opened: what a person's
	// answer has been owed since.
	inputOpened map[domain.RunInputRequest]time.Time
	// inputRestored is inputOpened as a restart restored it for an Enhanced
	// session, until inputRestoredUntil: adopted after the restart it
	// reports no request, a turn start, then the same requests again, and
	// they are not new.
	inputRestored      map[domain.RunInputRequest]time.Time
	inputRestoredUntil time.Time
	// turnStartedAt is when the agent's last turn started; child mail a
	// parent got before it is mail that turn could handle.
	turnStartedAt time.Time
	// reportAsked is the turnStartedAt of the last turn whose end was held
	// for a missing report (HoldTurnEnd), and stopHeld marks a Standard run
	// whose held stop no idle report has followed yet. heldMessage is the
	// agent's last message at that stop, until a turn starts.
	reportAsked time.Time
	stopHeld    bool
	heldMessage string
	// relaunchedAt is when the last relaunch reopened the run; a report
	// finalized before it belongs to the launch that relaunch ended.
	relaunchedAt time.Time
	// sessionLostAt is when the agent last lost the run's Enhanced session.
	sessionLostAt time.Time
	// authLostAt is when the agent last refused a turn for want of a sign-in,
	// authStamp the account's login files at its last restart for one,
	// authReread whether a changed login already earned a second restart
	// since, and authRefused that refusal until the restarted session shows
	// it.
	authLostAt  time.Time
	authStamp   string
	authReread  bool
	authRefused error
	// usageLimit is the agent's usage-limit message its headless output
	// carried, and accountSwap the move to another account in progress.
	usageLimit  string
	accountSwap *accountSwap
	// usageHeld is the report of a usage limit the agent reported while a
	// move's claim held the run, which a revoke recheck that gives its claim
	// back follows. Only its reason counts for an Enhanced or Background
	// run.
	usageHeld *agentstatus.Report
	// usageReplay is the held Standard report a released claim replays,
	// until any report the run accepts after the release replaces it.
	usageReplay *agentstatus.Report
	// failReason replaces the exit code in the reason of a run finalize
	// fails.
	failReason string
	// moving is set while a move holds the run's finalizing claim, and
	// moveFrom is the container it replaces. replacing is set once the
	// replacement is the entry's container, which on the VM runtime has the
	// replaced one's id.
	moving     bool
	rechecking bool // A revoke check holds the claim without replacing the agent.
	moveFrom   runtime.ID
	replacing  bool
	// captureRetry backs off the periodic tries at the evidence capture this
	// session's sandbox is kept for, and ends them once spent. captureWaived
	// is set once the sandbox may go without that capture: it was given up,
	// and the checkout is on the server or a delete's own try at it failed.
	// The sidecar keeps both across a restart; a relaunch clears them.
	captureRetry  cleanupRetry
	captureWaived bool
	// waitYielded is set when the wait for the container's exit returned
	// because a move held the claim: nothing waits on the container until
	// the move finalizes it or restarts supervision. exitYielded stays set
	// for the container's life: nobody can answer the run any more.
	waitYielded, exitYielded bool
	// asleepSince is when the sleep that stopped the container set sleeping,
	// from which a delivery waits for a wake; zero while awake. sleeping is
	// set while the sleep is stopping the container, until sleepDone
	// closes. sleepGen counts sleeps and wakes: a Wait that began under
	// another one ignores the exit it sees. waking is closed when the wake
	// in flight settles, wakeErr is the last wake's failure and
	// wakeErrSince when the wakes that failed without a break began.
	// wakeTries counts the wakes this server process began since the
	// sleep or the last wake that succeeded, wakeFailures those of them
	// that failed once the container had started, and wakeRetryAt is
	// when the next wake no member asked for may run.
	asleepSince  time.Time
	sleeping     bool
	sleepDone    chan struct{}
	sleepGen     uint64
	waking       chan struct{}
	wakeErr      error
	wakeErrSince time.Time
	wakeTries    int
	wakeFailures int
	wakeRetryAt  time.Time
	// revivedAt is when the session last fell asleep because its VM died:
	// the asleepSince of that sleep.
	revivedAt time.Time
	// wakingSince is when the wake in flight, or the first wake waiting for
	// a sleep's save, began, and wakeBy when it gives up, zero until it has
	// measured the saved memory it loads. loadErr is the boot error of a
	// sleeping VM whose last wake failed while the runtime kept its state:
	// a close that acknowledges it discards that state. The sidecar keeps
	// loadErr; a save, a sleep or the start of the next wake clears it.
	wakingSince time.Time
	wakeBy      time.Time
	loadErr     string
	// abortSleep, set while the sleep sweep saves a VM that still
	// answers, makes it give up if its guest has yet to be paused.
	// wakeWaits is set once a wake waits for the sleep, which a sleep that
	// has yet to set abortSleep reads instead.
	abortSleep context.CancelFunc
	wakeWaits  bool
	// asleepSaved is set while a sleeping VM holds its saved memory, which
	// a wake restores with every process. asleepRunning is set while a
	// sleeping VM is not saved and still holds its memory, halted or as
	// recovery left it, so a wake only resumes it. asleepHeld is set while
	// this server is still attached to the agent of a VM it halted, so a
	// wake reattaches nothing. asleepHalted, read only with asleepRunning,
	// is set while that VM's CPUs are known to be stopped, so the memory
	// brake leaves it thawed. asleepCard is set for a sleep that began with a
	// request the agent waits on, whatever the settings say since. saveFailedAt is the last failed save, which the sleep sweep waits
	// a full sleep delay after. saveRefusedAt is the last save bookSave did
	// not let start, which the sleep sweep waits saveRefusedRetry after and
	// the memory guard does not wait for.
	// memorySaving counts the saves running that sleeping does not mark: one
	// the memory guard or an admission started, also once heldSave stopped
	// waiting for it, and the save again after a failed wake.
	asleepSaved   bool
	asleepRunning bool
	asleepHeld    bool
	asleepHalted  bool
	asleepCard    bool
	// asleepOnWorker is a session on a worker that recovery took up asleep.
	asleepOnWorker bool
	// A capture pauses the guest without detaching its terminals.
	captureAttached bool
	// Messages queued during capture wait for the first successful wake.
	drainAfterCapture bool
	// workerReopening is set while reopenOnWorker tries to open the
	// conversation again, workerReopened is when it last did, and
	// workerReopenWait what it waits first after a loss soon after that.
	workerReopening  bool
	workerReopened   time.Time
	workerReopenWait time.Duration
	// asleepUnstopped is set while a sleeping container's stop failed and
	// it is not yet seen exited: its processes may run on, so it still
	// holds its awake session.
	asleepUnstopped bool
	saveFailedAt    time.Time
	saveRefusedAt   time.Time
	memorySaving    int
	// frozenNotedAt is when the timeline last said the memory brake froze
	// the session's VM. frozenSave is set while the memory guard saves the
	// VM frozen, and admitting while a wake holding the lifecycle lock
	// waits on admission; both keep the brake from thawing it.
	frozenNotedAt time.Time
	frozenSave    bool
	admitting     bool
	// awake counts callers the container must not stop under: a delivery,
	// an exec or a browser operation in flight. conns counts those of them
	// that are connections, which hold a sleep off but never a release.
	awake int
	conns int
	// lastUsed is when a person or the agent's work last used the session,
	// which the release clock reads, and lastUsedSaved the time the row
	// holds.
	lastUsed      time.Time
	lastUsedSaved time.Time
	// timed is the clock of the session's timed release, timedHold what
	// last held its sandbox past its time and timedCheck when it is judged
	// next.
	// timedKept is the clock as last written, and timedBase the latest
	// time it counted from when last judged.
	timed      timedClock
	timedHold  string
	timedCheck time.Time
	timedKept  timedClock
	timedBase  time.Time
	// releaseDue is why the host sweep marked the sandbox due for release,
	// empty when it did not, and withdrawn the text of the request the last
	// release withdrew, until a new sandbox's line says it.
	releaseDue string
	withdrawn  string
	// disk is the disk guard's last measure of the sandbox. diskNoticed is
	// set once the session was told it nears the limit, and diskFull once
	// it was told its sandbox reached its bound, until it is under 80
	// percent again. diskAllowance is the size of a sandbox already over
	// the limit at its first measure after its start, which it may keep;
	// diskAdopted marks a sandbox this server did not start, which gets no
	// new one. diskOverrunFrom is the size the sandbox had when it was
	// first measured past its bound's margin, until a sleep or the end of a
	// pause.
	// diskBudgetMu orders the disk budgets told the sandbox's
	// guest and an end's lift of them. diskTold is set once its guest
	// answered one, diskEnforced while it holds the last, and diskBudgetErr
	// is the class of why it did not take the last (budgetFailure), empty
	// once one landed.
	disk            diskMeasure
	diskAdopted     bool
	diskNoticed     bool
	diskFull        bool
	diskAllowance   int64
	diskOverrunFrom int64
	diskBudgetMu    sync.Mutex
	diskTold        bool
	diskEnforced    bool
	diskBudgetErr   string
	// browserLeft marks a browser companion a sleep could not remove,
	// which the next Browser call removes before it acts.
	browserLeft bool
	sizeAsk     *sizeAsking
	// A wake must wait for the new size to be committed or rolled back.
	resizing chan struct{}
	// typedAt, browsedAt and execAt are when a member last typed in the
	// composer, used the development browser, and had an exec running.
	typedAt   time.Time
	browsedAt time.Time
	execAt    time.Time
	// gone is set while the session has no sandbox it can use: none, or one
	// a build is still making. starting is that build, startStop ends it for
	// a kill, close or delete, and startClaim is the admission a resume took
	// for it. startErr is why the last build failed or was refused: until a
	// person asks, nothing builds again. releasedAt is when the sandbox was
	// found gone. ending counts the kills and closes that stopped a build
	// and have yet to end the session, during which none starts.
	gone bool
	// launchStep is the protocol.SandboxStep a launch is at, empty once it
	// ended. Unlike starting it is no build to wait for or take over.
	launchStep string
	// yielding marks the next sleep as one a start that waits asked for:
	// it does not wait out the sleep delay.
	yielding   bool
	ending     int
	starting   *startIntent
	startStop  context.CancelCauseFunc
	startClaim func()
	startErr   string
	// heldReason is the carry reason of startErr when it holds the start
	// for the run's owner.
	heldReason reason.Reason
	// returnWaits is set while the last build was refused for room: the
	// scheduler builds again in the session's turn, with no person asking.
	returnWaits *returnWait
	// returnRefused is when the build that waits was last refused.
	returnRefused time.Time
	releasedAt    time.Time
	// personPaused is a person's pause. It outlives the sandbox, and only
	// Resume ends it.
	personPaused bool
	// endedBefore is how the session had ended before a resume reopened it,
	// until a sandbox starts: a close after a failed start writes it back.
	endedBefore *endedBefore
}

type pendingRun struct {
	done          chan struct{}
	killRequested bool
	killActor     domain.MemberID
	killBy        domain.RunID
	killAllowed   func() error
}

func (s *Scheduler) beginPending(run domain.RunID) *pendingRun {
	pending := &pendingRun{done: make(chan struct{})}
	s.mu.Lock()
	if s.pending == nil {
		s.pending = make(map[domain.RunID]*pendingRun)
	}
	s.pending[run] = pending
	s.mu.Unlock()
	return pending
}

func (s *Scheduler) finishPending(run domain.RunID, pending *pendingRun) {
	s.mu.Lock()
	if s.pending[run] == pending {
		delete(s.pending, run)
		close(pending.done)
	}
	s.mu.Unlock()
}

func (s *Scheduler) waitPending(ctx context.Context, run domain.RunID) error {
	for {
		s.mu.Lock()
		pending := s.pending[run]
		s.mu.Unlock()
		if pending == nil {
			return nil
		}
		select {
		case <-pending.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// startSupervision installs exactly one wait owner for a run already in
// s.runs that has a sandbox; two recovery paths may race to adopt the same
// sidecar.
func (s *Scheduler) startSupervision(entry *supervised) {
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.waitStarted || entry.containerID == "" {
		s.mu.Unlock()
		return
	}
	entry.waitStarted = true
	s.goWaitLocked(entry)
	s.mu.Unlock()
	if len(s.cfg.Sizes) > 0 {
		s.observeSizes(context.WithoutCancel(s.superCtx))
	}
}

func (s *Scheduler) closeDone(entry *supervised) {
	if entry != nil && entry.done != nil {
		entry.doneOnce.Do(func() { close(entry.done) })
	}
}

// RetainsContainer reports whether an ended session's record still names a
// sandbox or an end, which saves its work and removes the sandbox.
// Coordination recovery asks on a fresh boot, so it reads the record file
// and no in-memory state: a VM booted to be saved mounts the session's
// coordination directory. A row on another machine counts whatever its
// status: this server cannot tell.
func (s *Scheduler) RetainsContainer(ctx context.Context, run domain.RunID) bool {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return false
	}
	if s.heldElsewhere(ctx, r) {
		return true
	}
	if !r.Status.Terminal() {
		return false
	}
	sc, err := s.readSidecar(run)
	return err == nil && sc.RunID == string(run) && (sc.ContainerID != "" || sc.DestroyPending || sc.Ending != nil)
}

// New validates cfg, applies defaults, and prepares the state directory.
func New(cfg Config) (*Scheduler, error) {
	if err := ValidateRunBudgets(cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit); err != nil {
		return nil, err
	}
	resolveRunBudgets(&cfg)
	if cfg.RemoveAll == nil {
		cfg.RemoveAll = func(_ context.Context, path string) error { return os.RemoveAll(path) }
	}
	switch {
	case (cfg.StateObjects == nil) != (cfg.StatePoints == nil):
		return nil, errors.New("scheduler: state recovery requires both object storage and a point index")
	case cfg.Store == nil:
		return nil, errors.New("scheduler: config requires a Store")
	case cfg.Runtime == nil:
		return nil, errors.New("scheduler: config requires a Runtime")
	case cfg.Bus == nil:
		return nil, errors.New("scheduler: config requires a Bus")
	case cfg.Git == nil:
		return nil, errors.New("scheduler: config requires a GitEngine")
	case cfg.PTY == nil:
		return nil, errors.New("scheduler: config requires a PTYHost")
	case cfg.StateDir == "":
		return nil, errors.New("scheduler: config requires a StateDir")
	}
	if cfg.WorktreeMount == "" {
		cfg.WorktreeMount = domain.PrimaryRepoPath
	}
	if cfg.StallThreshold <= 0 {
		cfg.StallThreshold = 10 * time.Minute
	}
	if cfg.FirstEventGrace <= 0 {
		cfg.FirstEventGrace = 3 * time.Minute
	}
	if cfg.StreamQuietGrace <= 0 {
		cfg.StreamQuietGrace = 5 * time.Minute
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 30 * time.Second
	}
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = 10 * time.Second
	}
	if cfg.captureAnswer <= 0 {
		cfg.captureAnswer = captureAnswerWait
	}
	if cfg.conversationCopy <= 0 {
		cfg.conversationCopy = conversationCopyLimit
	}
	if cfg.uncarriedCheck <= 0 {
		cfg.uncarriedCheck = uncarriedCheckTimeout
	}
	if cfg.ExitProbeTimeout <= 0 {
		cfg.ExitProbeTimeout = defaultExitProbeTimeout
	}
	if cfg.turnTail <= 0 {
		cfg.turnTail = defaultTurnTail
	}
	if cfg.agentSettle <= 0 {
		cfg.agentSettle = tuiSettle
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	harnesses := defaultHarnesses()
	for name, spec := range cfg.Harnesses {
		if err := validateHarnessSpec(name, spec); err != nil {
			return nil, err
		}
	}
	maps.Copy(harnesses, cfg.Harnesses)
	if cfg.ServerBinary == "" {
		cfg.ServerBinary = DefaultServerBinary
	}
	if cfg.Profiles == nil {
		if db, ok := cfg.Store.(*store.DB); ok {
			svc, err := profile.New(db)
			if err != nil {
				return nil, fmt.Errorf("scheduler: profile service: %w", err)
			}
			cfg.Profiles = svc
		}
	}
	if err := os.MkdirAll(cfg.StateDir, 0o755); err != nil {
		return nil, fmt.Errorf("scheduler: create state dir: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Scheduler{
		cfg:                  cfg,
		harnesses:            harnesses,
		capacityGate:         make(chan struct{}, 1),
		awake:                awakeGate{admitted: map[*domain.AwakeSession]struct{}{}, waiting: map[domain.RunID]awakeWait{}},
		capacityCounts:       make(chan capacityCount, capacityCountBacklog),
		captureBootGate:      newBootGate(),
		operatorHolds:        map[domain.RunID]store.RunHold{},
		superCtx:             ctx,
		superCancel:          cancel,
		recoveryReady:        make(chan struct{}),
		sudoWait:             sudoTimeout,
		runs:                 make(map[domain.RunID]*supervised),
		guestsNeeded:         make(map[runtime.ID]int),
		runShellLocks:        make(map[domain.RunID]*sync.Mutex),
		runShellReservations: make(map[string]*shellTabState),
		savedGitHubLogin:     github.New(cfg.Homes).ExistingLogin,
		terminalLocks:        make(map[domain.MemberID]*sync.Mutex),
		terminals:            make(map[domain.MemberID]*terminalSupervision),
		credentialUsers:      make(map[*credentialUserReservation]struct{}),
		unstartableImages:    make(map[string]string),
		publishRefused:       make(map[domain.RunID][]domain.PublishRefusal),
		slowChecks:           make(map[domain.RunID]int),
		parked:               make(map[domain.RunID]*parked),
	}
	if cfg.NativeDir != "" {
		workers, ok := cfg.WorkerSessions.(interface{ NativeScheduler(*Scheduler) })
		db, _ := any(cfg.StatePoints).(*store.DB)
		if !ok || db == nil || cfg.StateObjects == nil {
			cancel()
			return nil, errors.New("scheduler: native profiles require worker session storage")
		}
		if err := os.MkdirAll(cfg.NativeDir, 0700); err != nil {
			cancel()
			return nil, err
		}
		workers.NativeScheduler(s)
	}
	if len(cfg.AwakeAtStart) > 0 {
		s.awake.known = make(map[domain.RunID]domain.AwakeSession, len(cfg.AwakeAtStart))
		for run, member := range cfg.AwakeAtStart {
			s.awake.known[run] = domain.AwakeSession{Run: run, Member: member, Since: time.Now().UTC()}
		}
		s.cfg.AwakeAtStart = nil
	}
	s.maxSpares.Store(domain.DefaultMaxSpares)
	if cfg.ReturnProof == nil {
		s.cfg.ReturnProof = s
	}
	if cfg.StateObjects != nil {
		s.images, _ = cfg.Git.(checkoutImages)
		s.parks, _ = cfg.StatePoints.(checkoutParks)
		s.capture, _ = cfg.Git.(workCapturer)
		s.saves, _ = cfg.Git.(savedPublisher)
		s.captures, _ = cfg.StatePoints.(captureStore)
	}
	s.parkIndex, _ = cfg.Store.(parkIndex)
	s.moves, _ = cfg.Store.(transferStore)
	if cfg.WorkProof == nil && cfg.StateObjects != nil {
		if verifier, ok := cfg.Git.(releaseVerifier); ok {
			s.cfg.WorkProof = releaseWork{git: verifier, parks: s.parks, db: cfg.Store, budget: cfg.uncarriedCheck}
		}
	}
	s.cfg.Git = refusalRecordingGit{GitEngine: cfg.Git, s: s}
	if s.cfg.Ledger == nil {
		s.cfg.Ledger = disk.NewLedger(s.dataFilesystem, cfg.MinFreeBytes, 0)
	}
	s.acp = newACPDriver(s)
	s.appServer = newAppServerDriver(s)
	// vm-single held launch records that servers before omp's broker and
	// seeded VM state wrote; nothing reads them now.
	if err := os.RemoveAll(filepath.Join(cfg.StateDir, "vm-single")); err != nil {
		slog.Warn("scheduler: remove the old one-VM-session records", "error", err)
	}
	s.useOMPBroker(cfg.OMPBrokers)
	if cfg.Holds != nil {
		holds, err := cfg.Holds.RunHolds(ctx)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("scheduler: read the operator's holds: %w", err)
		}
		for _, h := range holds {
			s.operatorHolds[h.Run] = h
		}
	}
	s.wg.Go(func() { s.countCapacityEvents(ctx, cfg.Store) })
	return s, nil
}

// RecoveryReady returns a channel closed once all persisted runtime state has
// been reconciled and recovered sessions are eligible for injection.
func (s *Scheduler) RecoveryReady() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.recoveryReady
}

func (s *Scheduler) Start(ctx context.Context) error {
	s.recovering.Store(true)
	defer s.recovering.Store(false)
	watchCtx, stopWatch := context.WithCancel(ctx)
	brakeWatched := make(chan struct{})
	go func() {
		defer close(brakeWatched)
		s.watchVMBrake(watchCtx)
	}()
	defer func() {
		stopWatch()
		<-brakeWatched
	}()
	// Subscribed before recovery, so a usage limit published meanwhile
	// waits for the run recovery brings back.
	var (
		start uint64
		err   error
	)
	// A shutdown during either read is a clean stop, as during recovery.
	if s.cfg.EventSeq != nil {
		if start, err = s.cfg.EventSeq(ctx); err != nil {
			return recoveryError(ctx, fmt.Errorf("scheduler: read the event log's position: %w", err))
		}
	}
	limits, err := s.subscribeUsageLimits(ctx, start, true)
	if errors.Is(err, events.ErrBusClosed) {
		return nil
	}
	if err != nil {
		return recoveryError(ctx, fmt.Errorf("scheduler: subscribe to usage limits: %w", err))
	}
	if err := s.recordStateDiskDirs(ctx); err != nil {
		_ = limits.Close()
		return recoveryError(ctx, err)
	}
	if err := s.recoverRuns(ctx); err != nil {
		_ = limits.Close()
		return recoveryError(ctx, err)
	}
	// Before the spares are recovered, which the settings limit.
	if err := s.ApplyAwakeSettings(ctx); err != nil {
		slog.Warn("scheduler: apply the awake settings", "error", err)
	}
	s.recoverSpares(ctx)
	if err := s.recoverTerminals(ctx); err != nil {
		_ = limits.Close()
		return recoveryError(ctx, err)
	}
	if err := s.recoverDevelopment(ctx); err != nil {
		_ = limits.Close()
		return recoveryError(ctx, err)
	}
	s.recoverSizes(ctx)
	// Reconcile usage and rank waiting returns before admitting starts.
	s.noteAwake("recovery")
	s.recoveryReadyOnce.Do(func() { close(s.recoveryReady) })
	s.recovering.Store(false)
	s.goMove(func() { s.sweepHolds(s.superCtx) })
	s.goMove(func() { s.takeUpHalted(s.superCtx) })
	// Only now is every container that may mount a login known.
	if err := s.ReconcileLogins(ctx, ""); err != nil {
		slog.Warn("scheduler: reconcile member logins after recovery", "error", err)
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		s.watchUsageLimits(watchCtx, limits, start)
	}()
	disksWatched := make(chan struct{})
	go func() {
		defer close(disksWatched)
		s.watchVMDisks(watchCtx)
	}()
	memoryWatched := make(chan struct{})
	go func() {
		defer close(memoryWatched)
		s.watchVMMemory(watchCtx)
	}()
	cpuWatched := make(chan struct{})
	go func() {
		defer close(cpuWatched)
		s.watchVMCPU(watchCtx)
	}()
	defer func() {
		stopWatch()
		<-watched
		<-disksWatched
		<-memoryWatched
		<-cpuWatched
	}()
	interval := s.cfg.PollInterval
	if interval > time.Minute {
		interval = time.Minute
	}
	sweep := time.NewTicker(interval)
	defer sweep.Stop()
	s.sweepConsoles(ctx)
	s.goExpireStates()
	s.sweepRecovery()
	s.goRetryKept(ctx)
	s.sweepCaches(ctx, false)
	if s.cfg.cachesSwept != nil {
		s.cfg.cachesSwept()
	}
	s.sweepBrowsers(ctx)
	gc := time.NewTicker(time.Hour)
	defer gc.Stop()
	for {
		select {
		case <-ctx.Done():
			s.superCancel()
			return nil
		case <-s.superCtx.Done():
			return nil
		case <-sweep.C:
			s.goMove(func() { s.sweepHolds(s.superCtx) })
			s.checkStalls(ctx)
			s.queueLivePoints(time.Now())
			s.sleepIdle(ctx)
			s.settleUnstopped(ctx)
			s.noteAwake("observed")
			s.renewRepositoryTokens(ctx)
			s.sweepSpares()
			s.refreshActivities(ctx)
			s.finishOverdueReports()
			s.sweepRetained(ctx)
			s.flushLastUsed(ctx)
			s.releaseIdle(ctx)
			s.cleanHelpers(ctx, time.Now().UTC())
			s.drainOne(ctx)
			s.drainEvidencePublications(ctx)
			s.tickUpdates(ctx)
			s.checkOOMKills(ctx)
			s.retellLimits(ctx)
			s.retellSizes(ctx)
			s.stopRevokedRuns(ctx)
			if s.reclaimMu.TryLock() {
				s.reclaimDiskLocked(ctx, "", false)
				s.reclaimMu.Unlock()
			}
		case <-gc.C:
			s.sweepConsoles(ctx)
			s.goExpireStates()
			s.sweepRecovery()
			s.goRetryKept(ctx)
			s.cleanupTerminalSidecars(ctx)
			s.sweepScratch(ctx)
			s.sweepBrowsers(ctx)
			s.sweepCaches(ctx, false)
		}
	}
}

// recoveryError drops only the cancellation the caller's own shutdown caused,
// so a stopped scheduler reports a clean shutdown while a real failure that
// merely raced it still reaches Server.Run. A store read cut short by the
// shutdown usually wraps ctx.Err(), but can surface as SQLITE_INTERRUPT when
// the cancel lands as the query returns its first row. A write transaction
// the shutdown rolled back reports sql.ErrTxDone at its commit.
func recoveryError(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	if ctx.Err() != nil && (store.IsInterrupted(err) || errors.Is(err, sql.ErrTxDone)) {
		return nil
	}
	return err
}

// Close stops supervision and the Start loops and destroys the ready
// assistant containers. Other containers keep running.
func (s *Scheduler) Close() error {
	s.mu.Lock()
	s.superCancel()
	s.mu.Unlock()
	step := func(name, waitsOn string, fn func()) {
		_ = stoplog.Step("scheduler: "+name, waitsOn, func() error {
			fn()
			return nil
		})
	}
	step("github sign-ins", "GitHub sign-ins under way to end", s.closeGitHubOAuth)
	step("background work", "what the scheduler started on its own to return: the supervision of each session and terminal, sleeps under way, spare sessions being made or removed, account moves, the start of an Enhanced session's agent, and the restart of a killed one", s.wg.Wait)
	step("enhanced agents", "each agent's keeper to confirm the detach, and each session's connection to close", s.acp.shutdown)
	step("codex app-servers", "each app-server's connection to close", s.appServer.shutdown)
	step("session titles", "the store to take the titles not yet written", s.flushPendingRunTitles)
	step("last use", "the store to take when each session was last used, for 30 seconds at most", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.flushLastUsed(ctx)
	})
	released := stoplog.Step("scheduler: ready assistant containers", "each to be destroyed, for 30 seconds at most", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return s.ReleaseReadyAssistantContainers(ctx)
	})
	networks := stoplog.Step("scheduler: Assistant networks", "each member's Assistant proxy listener to close", s.closeAssistantNetworks)
	return errors.Join(released, networks, stoplog.Step("scheduler: session terminals", "each session terminal's attachment to close", s.DetachDevelopmentTerminals))
}

func (s *Scheduler) ContainerAddr(ctx context.Context, run domain.RunID) (string, error) {
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil {
		s.mu.Unlock()
		return "", errors.New("session has no live sandbox")
	}
	containerID := entry.containerID
	s.mu.Unlock()
	return s.cfg.Runtime.ContainerIP(ctx, containerID)
}

func validateHarnessSpec(name string, spec HarnessSpec) error {
	registered, known := harness.Lookup(name)
	if spec.Executable == "" {
		// "fake" resolves its argv from CLOUDFIELD_FAKE_AGENT at launch, so an
		// empty fixture entry is not a custom definition.
		if !known && name != "fake" {
			return fmt.Errorf("scheduler: custom harness %q requires an explicit definition", name)
		}
		for _, argv := range [][]string{spec.TUIArgs, spec.HeadlessArgs} {
			if len(argv) > 0 && strings.ContainsAny(argv[0], `/\`) {
				return fmt.Errorf("scheduler: harness %q executable %q is a host path", name, argv[0])
			}
		}
		return nil
	}
	def := harness.Definition{
		Name:            name,
		TUIArgs:         spec.TUIArgs,
		HeadlessArgs:    spec.HeadlessArgs,
		ACPArgs:         spec.ACPArgs,
		ACPMode:         spec.ACPMode,
		Executable:      spec.Executable,
		ProfileRoot:     spec.ProfileRoot,
		CredentialPaths: spec.CredentialPaths,
		DenyNames:       spec.DenyNames,
	}
	if err := def.Validate(); err != nil {
		return fmt.Errorf("scheduler: harness %q: %w", name, err)
	}
	if known && name != "custom" && registered.Name != name {
		return fmt.Errorf("scheduler: harness %q has invalid registry entry", name)
	}
	return nil
}

func (s *Scheduler) backgroundACP(member, account domain.MemberID, profile harness.Profile, argvs map[domain.LaunchMode][]string) bool {
	if !profile.Capabilities.BackgroundACP || s.cfg.Homes == nil {
		return false
	}
	installed, err := s.adapterInstalled(member, account, profile, argvs)
	if err != nil {
		slog.Warn("scheduler: look for the agent's ACP server; the background run uses its command line", "agent", profile.Name, "error", err)
	}
	return installed
}

// adapterInstalled reports whether the agent's ACP server is installed next
// to its CLI in the home a launch by member on account uses.
func (s *Scheduler) adapterInstalled(member, account domain.MemberID, profile harness.Profile, argvs map[domain.LaunchMode][]string) (bool, error) {
	adapter := argvs[domain.LaunchACP]
	if len(adapter) == 0 {
		return false, nil
	}
	cli := adapter[0]
	if tui := argvs[domain.LaunchTUI]; len(tui) > 0 {
		cli = tui[0]
	}
	_, installed, err := s.cfg.Homes.AgentInstalled(member, account, cli, adapter[0], profile.InstallPaths)
	return installed, err
}

// launchProfile resolves the profile and argv templates. Precedence: the
// server-wide admin spec, then member's stored definition, then the shipped
// registry.
func (s *Scheduler) launchProfile(ctx context.Context, member, account domain.MemberID, harnessName string) (harness.Profile, map[domain.LaunchMode][]string, error) {
	if member != account {
		return harness.Profile{}, nil, errForeignAccount
	}
	profile, inRegistry := harness.Lookup(harnessName)
	var tui, headless, acp []string
	spec, ok := s.harnesses[harnessName]
	if !ok {
		memberSpec, found, err := s.memberHarnessSpec(ctx, member, harnessName)
		if err != nil {
			return harness.Profile{}, nil, err
		}
		spec, ok = memberSpec, found
	}
	switch {
	case ok:
		tui, headless, acp = spec.TUIArgs, spec.HeadlessArgs, spec.ACPArgs
		if spec.Executable != "" {
			profile = (harness.Definition{
				Name:            harnessName,
				TUIArgs:         spec.TUIArgs,
				HeadlessArgs:    spec.HeadlessArgs,
				ACPArgs:         spec.ACPArgs,
				ACPMode:         spec.ACPMode,
				Executable:      spec.Executable,
				ProfileRoot:     spec.ProfileRoot,
				CredentialPaths: spec.CredentialPaths,
				DenyNames:       spec.DenyNames,
			}).Profile()
		}
		// An explicit argv override is respected verbatim. Registry discovery
		// and status assets belong to the shipped CLI, not an override.
		profile.Capabilities = harness.Capabilities{BackgroundACP: profile.Capabilities.BackgroundACP}
		profile.StatusArgs = nil
		profile.StatusEnv = nil
		profile.StatusFiles = nil
		profile.InstructionArgs = nil
		profile.InstructionEnv = nil
		profile.ACPSystemPrompt = false
		profile.UpdateScript = ""
		profile.HeadlessResumeArgs = nil
		profile.SideQuestionArgs = nil
	case inRegistry:
		tui, headless, acp = profile.TUIArgs, profile.HeadlessArgs, profile.ACPArgs
	default:
		return harness.Profile{}, nil, fmt.Errorf("scheduler: unknown harness %q; register it with: cloudfield agent add %s", harnessName, harnessName)
	}
	return profile, map[domain.LaunchMode][]string{domain.LaunchTUI: tui, domain.LaunchHeadless: headless, domain.LaunchACP: acp}, nil
}

// memberHarnessSpec loads the member's stored definition for name. A corrupt
// blob is an error, not a miss, or a shipped profile the member did not ask
// for would launch. A row shadowing a shipped name is rejected here too, in
// case the store is corrupted.
func (s *Scheduler) memberHarnessSpec(ctx context.Context, member domain.MemberID, name string) (HarnessSpec, bool, error) {
	if member == "" {
		return HarnessSpec{}, false, nil
	}
	if _, shipped := harness.Lookup(name); shipped || name == "fake" {
		return HarnessSpec{}, false, nil
	}
	row, err := s.cfg.Store.GetHarnessDefinition(ctx, member, name)
	if errors.Is(err, store.ErrNotFound) {
		return HarnessSpec{}, false, nil
	}
	if err != nil {
		return HarnessSpec{}, false, fmt.Errorf("scheduler: load member harness definition: %w", err)
	}
	var def harness.Definition
	if err := json.Unmarshal(row.Definition, &def); err != nil {
		return HarnessSpec{}, false, fmt.Errorf("scheduler: member harness definition %q: %w", name, err)
	}
	if err := harness.ValidateMemberDefinition(def); err != nil {
		return HarnessSpec{}, false, fmt.Errorf("scheduler: member harness definition %q: %w", name, err)
	}
	return HarnessSpec{
		TUIArgs:         def.TUIArgs,
		HeadlessArgs:    def.HeadlessArgs,
		ACPArgs:         def.ACPArgs,
		ACPMode:         def.ACPMode,
		Executable:      def.Executable,
		ProfileRoot:     def.ProfileRoot,
		CredentialPaths: def.CredentialPaths,
		DenyNames:       def.DenyNames,
	}, true, nil
}

// containerSpec converts one fully assembled environment plan into a runtime
// spec. Callers must not assemble workspace mounts or environment fields here.
func (s *Scheduler) containerSpec(run *domain.Run, member *domain.Member, argv []string, plan *EnvironmentPlan, limits domain.RunLimits) runtime.Spec {
	env := make(map[string]string, len(plan.Env)+8)
	maps.Copy(env, plan.Env)
	env[coordtransport.RunIDEnv] = string(run.ID)
	env[coordtransport.WorkspaceIDEnv] = string(run.WorkspaceID)
	env[coordtransport.AccountMemberEnv] = string(run.AccountMember())
	env[coordtransport.HarnessEnv] = run.Harness
	identity := member.GitIdentity()
	env["GIT_AUTHOR_NAME"] = identity.Name
	env["GIT_COMMITTER_NAME"] = identity.Name
	env["GIT_AUTHOR_EMAIL"] = identity.Email
	env["GIT_COMMITTER_EMAIL"] = identity.Email
	if run.ACP {
		// An adapter cannot open a browser in a container; its login
		// prints a URL instead.
		env["NO_BROWSER"] = "1"
	}
	if run.Mode == domain.LaunchACP {
		env[coordtransport.EnhancedEnv] = "1"
	}
	if run.Mode == domain.LaunchHeadless {
		env[coordtransport.BackgroundEnv] = "1"
	}
	if run.Mode.Interactive() || run.ACP {
		argv = wrapTUICommand(argv)
	}
	return runtime.Spec{
		Name:              string(run.ID),
		Image:             plan.Image,
		Env:               env,
		SetupScript:       plan.SetupScript,
		SecretEnv:         plan.SecretEnv,
		WorktreeHostPath:  run.Worktree,
		WorktreeMountPath: s.cfg.WorktreeMount,
		WorkingDir:        s.cfg.WorktreeMount,
		Command:           argv,
		TTY:               true,
		Mounts:            plan.Mounts,
		Programs:          plan.Programs,
		ExtraWorktrees:    plan.Worktrees,
		User:              plan.User,
		CPULimit:          limits.CPUs,
		MemoryLimitBytes:  limits.MemoryBytes,
		PidsLimit:         limits.Pids,
		CreationKey:       string(run.ID),
		NestedDocker:      run.Permission != domain.PermissionIsolated,
		Egress:            plan.Egress,
		Sudo:              plan.Sudo,
		CacheUnpublished:  run.Spare,
	}
}
