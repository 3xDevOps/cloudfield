// Package sshd is the embedded SSH server every client rides: it authenticates
// members and multiplexes git, JSON-RPC control, events and PTY attach over one
// port, delegating every state change to the seam interfaces or the store.
package sshd

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/connection"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretstore"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/serverunit"
	"github.com/3xDevOps/cloudfield/internal/signing"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workeradmission"
)

// memberIDExtension is the ssh.Permissions extension carrying the
// authenticated member's ID.
const memberIDExtension = "cloudfield-member-id"

const (
	// defaultHandshakeTimeout bounds how long an unauthenticated TCP
	// connection may take to complete the SSH handshake (LoginGraceTime
	// analogue).
	defaultHandshakeTimeout = 30 * time.Second
	// defaultMaxHandshakes caps concurrent pre-auth handshakes
	// (MaxStartups analogue); connections over the cap are shed.
	defaultMaxHandshakes = 64
	// authTimeout bounds the store lookup in the publickey callback so a
	// stalled store cannot pin handshakes forever.
	authTimeout = 10 * time.Second
)

type Config struct {
	Operator *operator.Policy
	// Holds answers for the operator's holds on single sessions; nil
	// serves a server that has none.
	Holds            OperatorHolds
	ConnectionSignIn *connection.SignIns
	ConnectionAccess func(context.Context, domain.MemberID) bool
	Addr             string // default ":2222"
	HostKeyPath      string // <data>/ssh/host_ed25519_key; generated on first start if absent
	Store            store.Store
	// RunLimits are the server's flags with the automatic values filled in,
	// what a run gets when neither an admin nor the launch sets a limit.
	RunLimits      domain.RunLimits
	SessionVMs     bool
	ScopedSessions bool
	Bus            events.Bus
	Git            GitTransport
	PTY            PTYAttacher
	Runs           RunController
	// Recovered closes once the scheduler recovered the sessions a restart
	// left, so no waiting launch starts before that.
	Recovered       <-chan struct{}
	DeleteWorkspace func(context.Context, domain.WorkspaceID, domain.MemberID) error
	// Control owns the per-run controller lease shared by SSH and local
	// gateway attaches. Nil preserves deployments without controller
	// arbitration.
	Control *control.Service

	// Homes owns the persistent per-member home directories. It is optional
	// in narrow unit-test configurations.
	Homes *memberhome.Manager
	// Logins keeps members' added logins and LoginSignIns runs their
	// sign-ins; with either nil the server keeps none.
	Logins       *memberhome.Logins
	LoginSignIns LoginSignIns

	// Signing holds members' commit signing keys. Nil leaves the commits
	// the server makes unsigned.
	Signing *signing.Service

	// Secrets holds workspace secret variables. Nil refuses to store one.
	Secrets *secretstore.Store

	// WhoIs resolves connections to tailnet identities via tailscaled;
	// nil disables tailnet sign-in and the tailnet checks of hosts. WhoIs
	// runs once per connection, in the "none" auth attempt every SSH
	// client sends first; on any failure auth falls back to the publickey
	// path, a signed-in device's key.
	WhoIs WhoIsResolver
	// NoTailnetSignIn refuses sign-in by tailnet login while WhoIs still
	// checks hosts.
	NoTailnetSignIn bool
	// TailnetHostname is the server's MagicDNS name, discovered once at
	// startup by the reachability package; empty when the server is not
	// on a tailnet. Reported verbatim by server.info.
	TailnetHostname string
	// TailnetAddr is this listener at the MagicDNS name, host:port, while
	// it listens on the tailnet; empty otherwise. server.info announces it
	// as the direct route a signed-in client tries before the edge.
	TailnetAddr string
	// StagingGitUnconfined is reported by server.info: git-view is off.
	StagingGitUnconfined bool
	// AssistantMemory is -assistant-memory, announced as
	// protocol.FeatureAssistantMemory.
	AssistantMemory bool
	// AssistantScreens is -assistant-screens while AssistantMemory is on,
	// announced as protocol.FeatureAssistantScreens.
	AssistantScreens bool
	// RewriteMemoryFiles re-renders the member's instruction files from
	// memory. A Forget or Drop calls it after the purge commits, before it
	// answers.
	RewriteMemoryFiles func(ctx context.Context, member domain.MemberID) error
	// RecordScreens appends screen items to the member's Assistant
	// conversation, replacing the chips of the rule requests they name.
	RecordScreens func(ctx context.Context, member domain.MemberID, screens []protocol.Screen) error

	// MergedDir receives the home of each member a merge absorbs, in
	// <MergedDir>/<merge id>/home (<data>/merged). Empty leaves homes in
	// place.
	MergedDir string

	// ConfigPath is the server's options file, read again by server.edge
	// for an edge-url set since the start; empty reads none.
	ConfigPath string
	// EdgeReviewer lets an admin bind the edge's reviewer account to a
	// member who is no admin, and a connector authorized by signing in
	// with it act as that member. False refuses both.
	EdgeReviewer bool
	// CarryAnswers is whether the assistant-carry-answers option takes
	// effect: off, the setup methods are refused and server.info does not
	// list the feature.
	CarryAnswers bool
	// CarryAnswersNote is what server.info says of the option when it is
	// set but does not take effect.
	CarryAnswersNote string
	// Setup is what the setup methods read and write beside their own
	// record; nil refuses them.
	Setup SetupWiring
	// AssistantActions is the server's assistant-actions option; a handler
	// serves what it adds for the Assistant only with it on.
	AssistantActions bool
	// AwakeSettings is the server's awake-settings option: without it the
	// settings for sessions awake at once are neither read nor changed.
	AwakeSettings bool
	// Name is the server's host name, as its edge refusals name it.
	Name string

	// Profiles is the legacy agent-profile snapshot service. Nil disables
	// profile.push / profile.status / profile.rollback.
	Profiles ProfileService

	// Config provides authenticated access to the caller's persistent
	// harness configuration roots. It never accepts a member selector.
	Config ConfigBackend
	// AuthorizationMu is shared with child run admission so role
	// revocation cannot race a run launch. New allocates one when omitted.
	AuthorizationMu *ctxlock.Mutex
	// Services carries the team-feature service seams; see services.go.
	// Each nil field disables its methods with CodeUnavailable.
	Services Services
	// Carry holds carried sessions' lifts and requests; nil, its methods
	// answer CodeUnavailable.
	Carry *carry.Service
	// CarryAnswersOn reports whether assistant-carry-answers is on; nil is
	// off, and the assistant.carry methods answer CodeUnavailable.
	CarryAnswersOn func(context.Context) bool
	// ReleaseHeldTree releases member's held pushes in the session tree
	// rooted at root, once carry.set left it no longer carried, and has the
	// push path read their sessions again; nil releases none.
	ReleaseHeldTree func(ctx context.Context, member domain.MemberID, root domain.RunID) error
	// HostStreams takes each tunnel stream a host opens from a VM: it
	// accepts or rejects nc. Nil refuses them.
	HostStreams func(ctx context.Context, host domain.HostID, nc ssh.NewChannel)
	// HostFleet serves the fleet endpoints to a host on conn, one channel
	// the host opened on its control connection, and returns once conn is
	// closed. key is the host's own, which that connection proved. Nil
	// refuses the channel with HostFleetOff, which says why this server
	// makes no session on a joined machine.
	HostFleet    func(ctx context.Context, host domain.HostID, key ed25519.PublicKey, conn net.Conn)
	HostFleetOff string
	// HostCopy serves large downloads to a host on conn, one channel of a
	// connection that carries nothing else, as HostFleet serves the fleet
	// endpoints. Nil refuses the channel.
	HostCopy func(ctx context.Context, host domain.HostID, key ed25519.PublicKey, conn net.Conn)
	// MachineTakesNone is why host takes no new session though it is turned
	// on: protocol.Host.TakesNone. Nil says nothing.
	MachineTakesNone func(ctx context.Context, host domain.HostID) string
	// MachineEnvironments is how many saved environments host is to have a
	// copy of and how many it has; nil copies none.
	MachineEnvironments func(host domain.HostID) (held, wanted int)
	// MachineSettingsMissing names the settings this server started without
	// that a session on a joined machine needs: protocol.MachinesOff.
	MachineSettingsMissing []string
	// WorkerAdmit admits the connection of a certified worker, which has
	// no host record: p is the key the connection proved and what the
	// worker claims. It returns this controller's team certificate once it
	// holds a link for conn, and ended, which is called once when that
	// connection is gone. An error ends the connection, which was told
	// nothing of the team. Nil, the default, takes no such connection:
	// the worker's user name is then any other name.
	WorkerAdmit func(ctx context.Context, conn *HostConn, p workeradmission.Presented) (teamCertificate string, ended func(), err error)
	// WorkersAreHosts says that every worker is a host joined to this
	// server: the key of no such host, or of one removed or lost, signs in
	// as no worker.
	WorkersAreHosts bool
	// WorkerStreams takes each tunnel stream an admitted certified worker
	// opens from a VM: it accepts or rejects nc. Nil refuses them.
	WorkerStreams func(ctx context.Context, conn *HostConn, nc ssh.NewChannel)
	// MachineGone removes a joined machine that may have sessions, in place
	// of the store's RemoveHost. Nil, no joined machine has any.
	MachineGone func(ctx context.Context, by domain.MemberID, p protocol.HostRemoveParams) error
	// MachineReached is whether the link a joined machine's sessions are
	// served on is open. Without it such a link is as the machine's own.
	MachineReached func(ctx context.Context, host domain.HostID) bool
	// RunLeaving is whether a session was leaving a removed machine as its
	// move was cut short: it is resumed as run.start_elsewhere resumes it.
	RunLeaving func(ctx context.Context, run domain.RunID) (bool, error)
	// LastSave is when the work of a session on a joined machine was last
	// kept on this server, nil before the first time, and why the newest
	// save failed, if it did. Nil is a server that has no such session.
	LastSave func(ctx context.Context, run *domain.Run) (at *time.Time, failed string)

	// handshakeTimeout bounds the pre-auth SSH handshake; zero means
	// defaultHandshakeTimeout. Unexported: a knob for tests only.
	handshakeTimeout time.Duration
	// maxHandshakes caps concurrent pre-auth handshakes (MaxStartups
	// analogue); zero means defaultMaxHandshakes. Unexported test knob.
	maxHandshakes int
	// syncHandshakeTimeout bounds the cloudfield-sync setup handshake; zero
	// means defaultSyncHandshakeTimeout. Unexported test knob.
	syncHandshakeTimeout time.Duration
	// Control frames get a progress deadline and an absolute lifetime.
	// Unexported test knobs; zero selects the production defaults.
	controlReadIdleTimeout time.Duration
	controlFrameTimeout    time.Duration
	// revalidateInterval is how often a live sync bridge or PTY attach
	// re-checks its authorization; zero means defaultRevalidateInterval.
	// Unexported test knob.
	revalidateInterval time.Duration
	// ownCloseLimit bounds how long a connection whose own request ends its
	// sign-in stays open for that reply; zero means defaultOwnCloseLimit.
	// Unexported test knob.
	ownCloseLimit time.Duration
	// prSearchEvery is how often a session's pull requests are searched
	// for at most; zero means defaultPRSearchEvery. Unexported test knob.
	prSearchEvery time.Duration
	// closeLimits bound a close check; zero means defaultCloseLimits.
	// Unexported test knob.
	closeLimits closeLimits
	// release, build and hotfix are the release this server reports and
	// gates clients on; an empty release means this binary's.
	// Unexported test knobs.
	release       string
	build, hotfix int
}

type Server struct {
	connectionTabs map[string]connectionTab
	cfg            Config
	// homeLockLookups holds each member's *ctxlock.Mutex for home.locks.
	homeLockLookups sync.Map
	carryAsks       carryAskLocks
	// revisions holds the checkout reads Needs you shares.
	revisions revisionReads
	// landedRefreshed holds, under landedMu, when a close check last
	// started a fetch of each workspace's base branch, and landedFetched
	// what is closed once that fetch ended.
	landedMu        sync.Mutex
	landedRefreshed map[domain.WorkspaceID]time.Time
	landedFetched   map[domain.WorkspaceID]chan struct{}
	sshCfg          *ssh.ServerConfig
	hostKey         ssh.Signer
	// prSearched holds, under prMu, the sessions whose pull requests were
	// searched for in the last prSearchEvery, true for one to search again
	// when that ends. prSearches holds each member's *rate.Limiter of
	// those searches.
	prMu       sync.Mutex
	prSearched map[domain.RunID]bool
	// prTried holds, under prMu, when a close check last started to read a
	// pull request, for at most prTriedLimit of them. prReads holds each
	// member's *rate.Limiter of those reads.
	prTried    map[prKey]time.Time
	prReads    sync.Map
	prSearches sync.Map
	// handshakes and edgeHandshakes are separate pre-auth budgets, so a
	// flood relayed by an edge cannot shed direct and tailnet clients.
	handshakes     chan struct{}
	edgeHandshakes chan struct{}
	// directoryChanged signals, coalesced, that EdgeDirectory may differ.
	directoryChanged chan struct{}
	// edgeOwner records ownership at the edge; nil while no edge agent
	// runs. Guarded by mu.
	edgeOwner EdgeOwner
	// noticesErr is the last error reading the edge's stored notices,
	// empty after a read that succeeded, so server.edge logs each once.
	noticesErr atomic.Pointer[string]
	// configErr is the same for reading the options file's edge-url.
	configErr atomic.Pointer[string]
	// connectorNoticesErr is the last error reading the edge's stored
	// notices for connectors, empty after a read that succeeded, so each
	// is logged once.
	connectorNoticesErr atomic.Pointer[string]
	// tailnetDashboardURL and tailnetDashboardErr are what server.info
	// reports as dashboard_url and tailnet_dashboard_error. Guarded by mu.
	tailnetDashboardURL string
	tailnetDashboardErr string

	// wg counts every handler goroutine (per-connection, per-channel, and
	// per-subsystem); Close waits on it so no handler outlives shutdown.
	wg sync.WaitGroup

	// registerMu serializes membership writes that depend on a prior read
	// of the member table: two concurrent first contacts must not both
	// observe an empty table and both bootstrap as admin, and two
	// concurrent demotions must not both observe two admins and leave the
	// deployment with none.
	registerMu sync.Mutex
	// sealing holds a token while a sign-ins file is encrypted or opened,
	// which takes about 256 MiB, so the server does one at a time.
	sealing chan struct{}
	// sealWaiting counts the exports and imports waiting for sealing.
	sealWaiting atomic.Int32
	// authorizationMu is the credential-bearing admission invariant: run
	// launch/relaunch and terminal setup hold it from their fresh member or
	// account checks through the durable scheduler admission boundary, while
	// run handoff/protection, workspace steer policy, role
	// changes, and member removal hold it across their store writes. This
	// makes either admission or revocation the linearization point. Handlers
	// that also need registerMu acquire registerMu first; authorizationMu
	// paths never acquire registerMu or mu, so the lock order cannot cycle.
	authorizationMu *ctxlock.Mutex
	handoffSeq      atomic.Uint64
	// accessGen counts workspace access changes; see accessChanged.
	accessGen atomic.Uint64
	// accessWake is closed by the next accessChanged; see accessChange.
	accessWakeMu sync.Mutex
	accessWake   chan struct{}

	// Workspace gates fence repository access and live overlays against
	// deletion. Keep each gate stable even after deletion so queued readers
	// cannot acquire a replacement lock and recreate removed resources.
	workspaceLocksMu sync.Mutex
	workspaceLocks   map[domain.WorkspaceID]*sync.RWMutex
	// launchReclaimed is when a try of a waiting launch last went to free
	// disk, in Unix nanoseconds.
	launchReclaimed atomic.Int64
	// launchPruned is when ended waiting launches were last deleted.
	launchPruned atomic.Int64
	// launchPass keeps passes over the waiting launches from overlapping.
	launchPass sync.Mutex
	// launchRoom carries RoomAppeared to DispatchWaitingLaunches.
	launchRoom chan struct{}
	// resumeWaits are the resumes that wait for an awake session, and
	// resumeTrying holds, per session, what closes when the try under way
	// of its wait is over. resumeMu guards both and is held over no call.
	resumeMu     sync.Mutex
	resumeWaits  map[domain.RunID]*resumeWait
	resumeTrying map[domain.RunID]chan struct{}
	launchKeysMu sync.Mutex
	launchKeys   map[launchKey]*launchKeyLock

	// environmentMu makes workspace.environment.set's read, merge and write
	// of the workspace row and its secret file one step, also for
	// workspace.environment.get.
	environmentMu sync.Mutex

	// connectorCodes holds the live connector pairing codes by hash.
	// Guarded by connectorMu.
	connectorMu    sync.Mutex
	connectorCodes map[string]connectorCode

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]struct{}
	// connIdentities names who each authenticated connection is, so a
	// revocation closes that member's or device's connections at once.
	connIdentities map[net.Conn]connIdentity
	// syncChannels counts each member's live cloudfield-sync channels, for
	// the per-member concurrency cap (see claimSyncChannel).
	syncChannels map[domain.MemberID]int
	// Expanded control frames retain their slot through dispatch/response.
	controlFrames map[domain.MemberID]struct{}
	closed        bool
	// hostLinks counts the connections in conns that are worker hosts'
	// links, localCalls the in-process calls under way, and lastUse is when
	// a member's connection or call last began or ended. quiet, set while
	// the server is closed to clients (CloseToClients), holds each new
	// connection until it is closed: held counts those, arrived records
	// that one came, or a call, and stopping that the server stays closed
	// (KeepClosed). opening counts the connections the edge was told to
	// send that are not in conns or held yet (EdgeConnOpening).
	hostLinks  int
	localCalls int
	lastUse    time.Time
	quiet      chan struct{}
	held       int
	opening    atomic.Int32
	arrived    bool
	stopping   bool
	baseCtx    context.Context
	baseCancel context.CancelFunc

	// controlMu lets takeover cancel the displaced transport immediately;
	// the control service remains the fenced source of truth. Incarnations
	// prevent an old handler's deferred unregister from deleting a newer
	// attach that reused the same session ID.
	controlMu       sync.Mutex
	controlAttaches map[string]map[string]controlAttach
	controlAttachID atomic.Uint64
	takeovers       takeoverCoordinator
	draftNow        func() time.Time
	drives          driveBatches
	acpViewersMu    sync.Mutex
	acpViewers      map[domain.RunID]int

	// runSSHConns counts each run's open SSH connections by member, for the
	// caps claimRunSSH applies.
	runSSHMu    sync.Mutex
	runSSHConns map[domain.RunID]map[domain.MemberID]runSSHCount

	// hosts is what the server knows of its hosts' links.
	hosts *hostRegistry
	// tailscaledSocket is where a host check looks for a tailscaled that
	// started after this server.
	tailscaledSocket string
}

// New builds a server, loading (or generating) the host key.
func New(cfg Config) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = ":2222"
	}
	if cfg.HostKeyPath == "" {
		return nil, errors.New("sshd: config requires HostKeyPath")
	}
	if cfg.Store == nil || cfg.Bus == nil || cfg.Git == nil || cfg.PTY == nil || cfg.Runs == nil {
		return nil, errors.New("sshd: config requires Store, Bus, Git, PTY, and Runs")
	}
	if cfg.AuthorizationMu == nil {
		cfg.AuthorizationMu = &ctxlock.Mutex{}
	}
	if cfg.handshakeTimeout <= 0 {
		cfg.handshakeTimeout = defaultHandshakeTimeout
	}
	if cfg.maxHandshakes <= 0 {
		cfg.maxHandshakes = defaultMaxHandshakes
	}
	if cfg.syncHandshakeTimeout <= 0 {
		cfg.syncHandshakeTimeout = defaultSyncHandshakeTimeout
	}
	if cfg.controlReadIdleTimeout <= 0 {
		cfg.controlReadIdleTimeout = 30 * time.Second
	}
	if cfg.controlFrameTimeout <= 0 {
		cfg.controlFrameTimeout = 15 * time.Minute
	}
	if cfg.revalidateInterval <= 0 {
		cfg.revalidateInterval = defaultRevalidateInterval
	}
	if cfg.ownCloseLimit <= 0 {
		cfg.ownCloseLimit = defaultOwnCloseLimit
	}
	if cfg.prSearchEvery <= 0 {
		cfg.prSearchEvery = defaultPRSearchEvery
	}
	if cfg.closeLimits == (closeLimits{}) {
		cfg.closeLimits = defaultCloseLimits
	}
	if cfg.release == "" {
		running := selfupdate.Running()
		cfg.release, cfg.build, cfg.hotfix = running.Version, running.Build, running.Hotfix
	}
	signer, err := LoadOrCreateHostKey(cfg.HostKeyPath)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:              cfg,
		authorizationMu:  cfg.AuthorizationMu,
		hostKey:          signer,
		handshakes:       make(chan struct{}, cfg.maxHandshakes),
		edgeHandshakes:   make(chan struct{}, cfg.maxHandshakes),
		sealing:          make(chan struct{}, 1),
		directoryChanged: make(chan struct{}, 1),
		conns:            make(map[net.Conn]struct{}),
		connIdentities:   make(map[net.Conn]connIdentity),
		syncChannels:     make(map[domain.MemberID]int),
		controlFrames:    make(map[domain.MemberID]struct{}),
		controlAttaches:  make(map[string]map[string]controlAttach),
		runSSHConns:      make(map[domain.RunID]map[domain.MemberID]runSSHCount),
		prSearched:       make(map[domain.RunID]bool),
		baseCtx:          context.Background(),
		launchRoom:       make(chan struct{}, 1),
		resumeWaits:      make(map[domain.RunID]*resumeWait),
		resumeTrying:     make(map[domain.RunID]chan struct{}),
		hosts:            newHostRegistry(),
		tailscaledSocket: DefaultTailscaledSocket,
	}
	sc := &ssh.ServerConfig{PublicKeyCallback: s.authenticate, VerifiedPublicKeyCallback: s.verifiedKey}
	if cfg.WhoIs != nil && !cfg.NoTailnetSignIn {
		sc.NoClientAuth = true
		sc.NoClientAuthCallback = s.authenticateTailnet
	}
	sc.AddHostKey(signer)
	s.sshCfg = sc
	return s, nil
}

func (s *Server) authenticate(cm ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
	ctx, cancel := context.WithTimeout(s.authCtx(), authTimeout)
	defer cancel()
	if cm != nil {
		if s.cfg.WorkerAdmit != nil && cm.User() == linkwire.UserWorker {
			return s.authenticateWorker(ctx, key)
		}
		if kind, _ := hostproto.ParseUser(cm.User()); kind != hostproto.UserMember {
			return s.authenticateHost(ctx, cm, key, kind)
		}
	}
	if err := s.refuseHostKey(ctx, string(ssh.MarshalAuthorizedKey(key))); err != nil {
		return nil, err
	}
	if perms, ok, err := s.directDevice(ctx, key); err != nil || ok {
		return perms, err
	}
	return nil, signInRefusal(cm)
}

// signInRefusal refuses a key that is no member's signed-in device: an SSH
// key or an invite code, which a client from before GitHub sign-in still
// offers and prints the banner of as it is. The banner comes before the
// client gate, so a client older than the cloudfield command is told cloudfield.
func signInRefusal(cm ssh.ConnMetadata) error {
	return &ssh.BannerError{
		Err:     errors.New("sshd: the key is no member's signed-in device"),
		Message: "this server signs people in with GitHub, not SSH keys or invite codes: " + joinSteps(clientCommand(cm)) + "\n",
	}
}

// clientCommand is the command the client behind cm runs as.
func clientCommand(cm ssh.ConnMetadata) string {
	if cm != nil {
		if client, legacy := parseClientBanner(string(cm.ClientVersion())); legacy || client.Version == "" || selfupdate.Behind(client.Version, firstCloudfieldClient) {
			return "cloudfield"
		}
	}
	return "cloudfield"
}

// joinSteps is how a person joins with GitHub, in cli's commands.
func joinSteps(cli string) string {
	return fmt.Sprintf("run `%[1]s login`, then `%[1]s link '<invite link>'` with the link an admin sends you", cli)
}

// claimSteps names the way in to a server with no members and no edge:
// its machine's administrator turns the edge on and claims it.
func claimSteps(cli string) string {
	server := selfupdate.ServerCommand()
	return fmt.Sprintf("on the server run `sudo %[2]s config set edge-url %[3]s`, `sudo systemctl restart %[4]s` and `sudo %[2]s edge claim-code`, "+
		"then here `%[1]s login` and `%[1]s link --claim <code>`", cli, server, edgeclient.DefaultURL, serverunit.RestartName())
}

// fingerprintOf renders an authorized_keys line as a SHA256 fingerprint
// for audit logs, falling back to the raw line on parse failure.
func fingerprintOf(keyLine string) string {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keyLine))
	if err != nil {
		return keyLine
	}
	return ssh.FingerprintSHA256(pk)
}

// Serve listens on Addr and serves connections until ctx is done or the
// server is closed. Canceling ctx shuts the server down (equivalent to
// Close): the listener and every established connection are closed. A
// subsequent Close blocks until every handler goroutine has returned.
func (s *Server) Serve(ctx context.Context) error {
	outbox, ok := s.cfg.Store.(store.HandoffOutboxStore)
	if !ok {
		return errors.New("sshd: handoff outbox store is required")
	}
	rooms := s.cfg.Services.Rooms
	evidenceCapture, _ := s.cfg.Services.Evidence.(EvidenceCaptureService)
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("sshd: listen %s: %w", s.cfg.Addr, err)
	}
	serveCtx, serveCancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		serveCancel()
		_ = ln.Close()
		return errors.New("sshd: server closed")
	}
	s.ln = ln
	s.baseCtx = serveCtx
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.replayHandoffOutbox(serveCtx, outbox, rooms, evidenceCapture)
	}()
	s.followReports(serveCtx)
	s.mu.Unlock()

	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer func() {
		stop()
		serveCancel()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if serveCtx.Err() != nil || s.isClosed() {
				return nil
			}
			return fmt.Errorf("sshd: accept: %w", err)
		}
		if !s.beginHandler() {
			_ = conn.Close()
			continue
		}
		go func() {
			defer s.wg.Done()
			s.handleConn(serveCtx, conn)
		}()
	}
}

// beginHandler registers a goroutine with the shutdown WaitGroup unless
// the server is closed. The Add happens under mu - Close flips closed
// before it waits, so an Add can never race its Wait.
func (s *Server) beginHandler() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

// spawn runs fn on a goroutine tracked by the shutdown WaitGroup. Only
// call from a goroutine that already holds a tracked slot, so the counter
// stays positive while the Add happens.
func (s *Server) spawn(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
}

// HostKey is the host key the server presents, the one signer of it in
// the process.
func (s *Server) HostKey() ssh.Signer { return s.hostKey }

// Addr returns the listening address, or nil before Serve has bound it.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Close stops listening, closes every active connection, and waits for
// all in-flight handler goroutines to return, so after Close no handler
// can still be calling into the store or the seam collaborators.
func (s *Server) Close() error {
	var cancel context.CancelFunc
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		if s.quiet != nil && !s.stopping {
			close(s.quiet)
		}
		cancel = s.baseCancel
		if s.ln != nil {
			_ = s.ln.Close()
		}
		for c := range s.conns {
			_ = c.Close()
		}
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return nil
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// authCtx is the context the publickey callback derives its store lookup
// from, and a pull request search its GitHub calls: the Serve context once
// serving, Background before.
func (s *Server) authCtx() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseCtx
}

func (s *Server) trackConn(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := c.(interface{ EdgeConnCounted() }); ok {
		o.EdgeConnCounted()
	}
	for s.quiet != nil && !s.closed && !s.stopping {
		held := s.quiet
		s.arrived = true
		s.held++
		s.mu.Unlock()
		<-held
		s.mu.Lock()
		s.held--
	}
	if s.closed || s.stopping {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrackConn(c net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, bound := s.connIdentities[c]; bound {
		s.lastUse = time.Now()
	}
	delete(s.conns, c)
	delete(s.connIdentities, c)
}

func (s *Server) handleConn(ctx context.Context, c net.Conn) {
	s.serveConn(ctx, c, s.sshCfg, s.handshakes, s.directIdentity)
}

// serveConn runs one SSH connection, direct or relayed by an edge: the
// pre-auth handshake within budget, identity resolution once the key is
// proven, then the member's channels. resolve logs its own refusals.
func (s *Server) serveConn(ctx context.Context, c net.Conn, cfg *ssh.ServerConfig, budget chan struct{},
	resolve func(context.Context, *ssh.ServerConn) (connIdentity, error)) {
	if !s.trackConn(c) {
		_ = c.Close()
		return
	}
	defer s.untrackConn(c)
	defer func() { _ = c.Close() }()

	// Shed connections over the concurrent-handshake cap and bound the
	// pre-auth handshake so stalled clients cannot pin goroutines.
	select {
	case budget <- struct{}{}:
	default:
		return
	}
	_ = c.SetDeadline(time.Now().Add(s.cfg.handshakeTimeout))
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	<-budget
	if err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	defer func() { _ = sconn.Close() }()

	connCtx, cancelConn := context.WithCancel(ctx)
	defer cancelConn()
	// Channel.Close and exit-status share the SSH packet writer and can stall
	// behind a peer that stops reading. A peer can also withhold its close
	// acknowledgement and leave channel.Read blocked. Close-deadline expiry
	// uses this raw abort to unblock packet I/O and all channel readers.
	// Do not change shared transport deadlines for a single healthy channel.
	abortConn := func() {
		cancelConn()
		_ = c.Close()
	}
	// ssh.Conn has no context or Done channel. Wait observes transport
	// teardown, including a client that drops the whole SSH connection while
	// a channel handler is blocked outside SSH I/O.
	s.spawn(func() {
		_ = sconn.Wait()
		cancelConn()
	})

	if perms := sconn.Permissions; perms != nil && perms.Extensions[workerExtension] != "" {
		s.serveWorker(connCtx, sconn, chans, reqs, abortConn)
		return
	}
	if perms := sconn.Permissions; perms != nil && perms.Extensions[hostIDExtension] != "" {
		s.serveHost(connCtx, domain.HostID(perms.Extensions[hostIDExtension]), sconn, chans, reqs, abortConn)
		return
	}
	id, err := resolve(connCtx, sconn)
	if err != nil {
		return
	}
	id.client, id.legacyClient = parseClientBanner(string(sconn.ClientVersion()))
	// A revocation between authentication and this registration closed
	// nothing, so re-check once the connection is findable.
	s.bindConn(c, id)
	if err := s.checkConnIdentity(connCtx, id); err != nil {
		slog.Info("sshd: identity revoked during handshake; dropping connection", "member", id.member, "error", err)
		return
	}
	marks := &ownClose{abort: abortConn, after: s.cfg.ownCloseLimit}
	connCtx = context.WithValue(context.WithValue(context.WithValue(connCtx, connIdentityKey{}, id), ownConnKey{}, c), ownCloseKey{}, marks)
	if id.device != "" {
		s.spawn(func() { s.watchDevice(connCtx, id, marks, abortConn) })
	}
	member := id.member

	if svc := s.cfg.Services.Approvals; svc != nil {
		svc.ConnectionOpened(member)
		defer svc.ConnectionClosed(member)
	}

	// Deny every global request, including tcpip-forward (no reverse
	// forwarding).
	s.spawn(func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	})

	var forwards runForwards
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			s.spawn(func() { s.handleSession(connCtx, member, nc, abortConn) })
		case "direct-tcpip":
			if perr := s.upgradeRequired(connCtx); perr != nil {
				rejectDirectTCPIP(nc, ssh.Prohibited, perr.Message)
				continue
			}
			s.spawn(func() { s.handleDirectTCPIP(connCtx, member, nc, &forwards) })
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
}

// directIdentity resolves a direct or tailnet connection: a signed-in
// device's key or a tailnet login.
func (s *Server) directIdentity(_ context.Context, sconn *ssh.ServerConn) (connIdentity, error) {
	ext := sconn.Permissions.Extensions
	member := domain.MemberID(ext[memberIDExtension])
	if member == "" {
		return connIdentity{}, errors.New("sshd: connection authenticated without a member")
	}
	return connIdentity{member: member, device: domain.DeviceID(ext[deviceIDExtension]), direct: true}, nil
}
