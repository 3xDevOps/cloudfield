// Package coord is conflict coordination: the bounded channel two agents
// use to settle a file overlap the conflict radar found, without waiting
// for a human.
//
// The radar (internal/overlap) says runs A and B are both editing the
// same file. This package exposes that advisory state and a durable mailbox
// through each run's private unix socket under the server data directory.
// Native harness hooks discover pending context without writing to terminals.
//
// The same socket carries run.report, a harness lifecycle hook. Durable
// outcomes use coord.report and remain available after the request
// returns. Nothing here locks or arbitrates, and the only thing unread mail
// blocks is a success or failure report. A send is authorized
// by the sender owner's message permission on any live run on the server,
// including a parent or child; it is size-capped, rate-limited, depth-capped, and stamped into the
// workspace timeline;
// beyond that the agents are on their own, and the radar chips remain the
// human safety net.
package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/evidence"
	"github.com/3xDevOps/cloudfield/internal/overlap"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// DefaultGrace is how long a peer stays messageable after its overlap
// clears, so a reply already being written still lands.
const DefaultGrace = 10 * time.Minute

var (
	// ErrClosed is returned once the service has been closed.
	ErrClosed = errors.New("coord: service closed")
	// ErrNoReportSink is returned when run.report arrives with no sink
	// wired behind it.
	ErrNoReportSink = errors.New("coord: no agent status sink is attached")
	// ErrNoEvidenceCapture is returned when coord.report is used without the
	// mandatory automatic evidence callback.
	ErrNoEvidenceCapture = errors.New("coord: no evidence capture service is attached")
	// ErrNoOutcomeSink is returned when a needs-input report arrives with no
	// scheduler behind it.
	ErrNoOutcomeSink = errors.New("coord: no session outcome sink is attached")
	// ErrCannotAsk is returned by OutcomeSink.ReportNeedsInput for a run
	// that cannot take its user's answer.
	ErrCannotAsk = errors.New("a Background session cannot ask its user; report blocked or failure instead")
	// ErrRunFinished is returned by an OutcomeSink for a run that already
	// finished or is ending.
	ErrRunFinished = errors.New("the session already finished or is ending; its outcome stands, so this report cannot take effect")
	// ErrReportSuperseded is returned by an OutcomeSink for a report older
	// than one the run already recorded, or than its relaunch.
	ErrReportSuperseded = errors.New("a newer report or a relaunch of this session already replaced this report; report again with a new idempotency key")
	// ErrHumanOpen is returned by an OutcomeSink for an answered report
	// while the run's question or blocker still waits on a member.
	ErrHumanOpen = errors.New("your needs-input or blocked report is still open and stays shown; end your turn without another report")
)

// EvidenceCapture is the narrow evidence seam needed by coord.report.
// *evidence.Service satisfies it; keeping the interface here prevents the
// coordination wire from depending on evidence implementation details.
type EvidenceCapture interface {
	Capture(context.Context, evidence.Request) (protocol.EvidencePacket, error)
}

// EvidencePacketLookup loads retained evidence for publication replay without
// recapturing or mutating the report.
type EvidencePacketLookup interface {
	GetEvidencePacket(context.Context, string) (*store.EvidencePacket, error)
	GetRunEvidencePacket(context.Context, domain.WorkspaceID, domain.RunID, string) (*store.EvidencePacket, error)
}

// Runs resolves the runs and members a message is attributed to;
// satisfied by store.Store.
type Runs interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	ListActiveRuns(ctx context.Context) ([]*domain.Run, error)
	ListLiveRunSummaries(ctx context.Context, workspace domain.WorkspaceID, taskBytes int) ([]*store.RunSummary, error)
}

// ContextPacks reads the context pack a session was last given, "" for
// none it may be given again: see protocol.CoordStatusResult.ContextPack.
type ContextPacks interface {
	CurrentContextPack(ctx context.Context, run domain.RunID) (string, error)
}

// DevelopmentService supplies only implemented run-scoped development methods.
// The transport binds identity, applies its explicit allowlist, and owns request
// cancellation. Capabilities must describe current availability for this run.
type DevelopmentService interface {
	Capabilities(context.Context, domain.RunID) ([]string, error)
	HandleAgent(context.Context, domain.RunID, string, json.RawMessage) (any, error)
}

// MemoryService answers the run-scoped team memory methods. The transport
// binds identity and applies its allowlist; the service fills the
// workspace, author, harness and commit from the run.
type MemoryService interface {
	Capabilities(context.Context, domain.RunID) ([]string, error)
	HandleAgent(context.Context, domain.RunID, string, json.RawMessage) (any, error)
}

// RunWaits is the evidence behind the reported wait a live run shows with
// activity, nil when it shows none.
type RunWaits interface {
	Wait(run domain.RunID, activity domain.RunActivity) *domain.RunWait
}

// RunHeld is what held a run's VM back for CPU or memory.
type RunHeld interface {
	Held(domain.RunID) domain.RunHeld
}

// Peers is the conflict radar's read side.
type Peers interface {
	Overlaps(ctx context.Context) ([]overlap.Entry, error)
}

// Config wires the service. Dir, Store, Mail, Bus, and Peers are required.
// RetainsContainer may be nil; when set, it identifies ended runs whose
// sandbox, not yet removed, still owns this coordination directory during
// recovery.
type Config struct {
	// Dir is the coordination state root, <data>/coord.
	Dir string
	// Store resolves runs and members.
	Store Runs
	// ContextPacks, when set, gives a command hook that asks for it the
	// session's context pack.
	ContextPacks ContextPacks
	// Self reads the row of the run that calls, which may be a spare
	// session no member can see; Store.GetRun when unset.
	Self func(context.Context, domain.RunID) (*domain.Run, error)
	// RetainsContainer reports whether an ended run still has a sandbox,
	// which owns its coordination assets until its end removes it.
	RetainsContainer func(context.Context, domain.RunID) bool
	// Mail persists the mailbox.
	Mail store.MessageStore
	// Bus carries the radar's overlap changes in and
	// timeline entries out.
	Bus events.Bus
	// Peers is the radar index sends are authorized against.
	Peers Peers
	// PeerFiles looks up changed paths independently of whether the caller
	// has edited them yet. A match never confers permission to message.
	PeerFiles    func(domain.WorkspaceID, string, []string) map[domain.RunID][]string
	PeerRisks    func(context.Context, domain.RunID, domain.RunID) map[string]string
	SteerOverlap func(context.Context, domain.RunID, string) (bool, error)
	// Children is the optional child-run authority. It owns the child
	// methods, lets a parent and child message each other, and routes a
	// child's reports to its parent.
	Children ChildService
	// Carry answers a confined session's carry.pr methods. Nil leaves them
	// not found.
	Carry CarryPR
	// Development is independent of conflict policy. Nil advertises
	// no development methods and leaves their dispatch unavailable.
	Development DevelopmentService
	// Memory is team memory, independent of conflict policy like
	// Development. Nil advertises no memory methods and leaves them
	// unavailable.
	Memory MemoryService
	// WakeAdmission orders the final native wake frame with human control.
	// An absent seam disables native dispatch without affecting legacy hooks.
	WakeAdmission WakeAdmission
	// Nil leaves the runs it wakes to read mail on their own.
	Waker SessionWaker
	// ReminderAdmission is WakeAdmission for a report reminder and for a
	// wake typed into a terminal (SessionWaker.TypedWake), which also
	// refuses a run a member controls: the next prompt is theirs. Nil sends
	// no reminders.
	ReminderAdmission WakeAdmission
	// HoldWake holds a typed wake for the member connected in control of
	// run and shows it to them as notice, one notice per key. held reports
	// a notice that stands, which TypeHeldWake or the member's dismissal
	// ends, and settled that key's notice ended either way. With neither
	// the wake is typed under ReminderAdmission, at once when nobody is
	// connected in control. Nil leaves every such wake to that admission.
	HoldWake func(ctx context.Context, run domain.RunID, key, notice string) (held, settled bool, err error)
	// Waits judges a peer's reported wait (the scheduler); nil shows none.
	Waits RunWaits
	// Held tells a run's own agent what held its VM back (the scheduler);
	// nil tells nothing.
	Held RunHeld
	// Reports is where run.report lands: the scheduler. Leaving it unset
	// makes run.report an internal error rather than a silent success -
	// the agent's hook would otherwise be told its state was recorded.
	Reports ReportSink
	// Outcomes is where an ordinary run's published coord.report lands: the
	// scheduler. Nil leaves the run's status to its process and hooks.
	Outcomes OutcomeSink
	// Branches names a session's own branch (the scheduler); nil leaves
	// run.branch.name unavailable.
	Branches BranchNamer
	// Sizes reads a session's size and limit episodes (the scheduler); nil
	// leaves run.size not found.
	Sizes SizeReader
	// Copies serves a session's working copies (the scheduler); nil leaves
	// run.copy.* not found.
	Copies Copies
	// Until keeps the conditions a waiting report registers with until.
	// Nil refuses until.
	Until UntilRegistry
	// Sudo runs a Default run's sudo commands (the scheduler); nil leaves
	// run.sudo unavailable.
	Sudo SudoRunner
	// CarryMail refuses a confined carried session's mail to a session that is
	// not; nil refuses none.
	CarryMail CarryMail
	// CarriedReads hides from a session what a carried session outside its
	// tree wrote; nil hides nothing.
	CarriedReads *carry.Service
	// Evidence captures and durably retains the run state before coord.report
	// accepts an outcome. It is required for coord.report.
	Evidence EvidenceCapture
	// EvidencePackets loads retained packets for pending publication replay.
	EvidencePackets EvidencePacketLookup
	// Controlled reports whether a member holds the run's control; mail to
	// a child run they hold is shown as held.
	Controlled func(domain.RunID) bool
	// Disabled blocks conflict coordination, peer/mailbox operations,
	// actions and lifecycle reporting, but not identity or development transport.
	Disabled bool
	// Questions keeps the questions sessions ask their owners; nil refuses
	// coord.ask to owner and files no report questions.
	Questions store.QuestionStore
	// MailWakes reports whether mail starts a turn in run's idle agent (the
	// scheduler); coord.ask to owner is refused where it does not. Nil
	// says every run's does.
	MailWakes func(domain.RunID) bool
	// SuccessStands reports whether run's agent reported a success that
	// still stands (the scheduler), asked at each wake for the mail that is
	// quiet while it does (store.DB.ListQuietRunMessageIDs). Nil says none
	// does.
	SuccessStands func(ctx context.Context, run domain.RunID) bool
	// Reopen sets run's reported success aside for mail that asks it for
	// work, which reached its agent at sent (the scheduler). A success
	// reported since stands. Nil sets none
	// aside.
	Reopen func(run domain.RunID, sent time.Time) error
	// KeepSuccess tells the scheduler that mail which leaves run's reported
	// success standing was handed to its agent at the given time, so the
	// turn that follows is no person's.
	KeepSuccess func(run domain.RunID, at time.Time) error
	// CLI is the coordination command's name in run's container, for an
	// error that tells run's agent to run it (the scheduler); nil says
	// coordhooks.OldCLI, which every container has.
	CLI func(ctx context.Context, run domain.RunID) string
	// Events records each question as its owner's event; nil records none.
	Events Events
	// QuestionSweep overrides questionSweepInterval, for tests.
	QuestionSweep time.Duration
	// PictureQuestions lets a question to the owner show pictures, take a
	// group or replace another. It stays off until every client that
	// answers questions sends the version a person saw, without which no
	// answer to such a question is accepted.
	PictureQuestions bool
	// Grace overrides DefaultGrace.
	Grace time.Duration
	// WakeSweep overrides wakeSweepInterval, for tests.
	WakeSweep time.Duration
	// now overrides the clock in tests.
	now func() time.Time
	// idle overrides idleTimeout in tests.
	idle time.Duration
}

// Service is the coordination mailbox plus the per-run socket listeners.
type Service struct {
	cfg   Config
	radar *radar
	now   func() time.Time

	// serveCtx bounds every connection handler and the radar consumer; it
	// is cancelled by Close.
	serveCtx context.Context
	stop     context.CancelFunc
	sub      events.Subscription

	mu               sync.Mutex
	listeners        map[socketKey]*net.UnixListener
	buckets          map[domain.RunID]*bucket
	inboxBuckets     map[domain.RunID]*bucket
	requestBuckets   map[domain.RunID]*bucket
	hookBuckets      map[domain.RunID]*bucket
	lifecycleBuckets map[domain.RunID]*bucket
	turnBuckets      map[domain.RunID]*bucket
	inboxWaiters     map[domain.RunID]*inboxWaiter
	hookWaiters      map[domain.RunID]map[*hookWaiter]struct{}
	inboxConsumers   map[domain.RunID]int
	reportLocks      map[domain.RunID]*sync.Mutex
	enhancedWoken    map[domain.RunID]map[string]struct{}
	enhancedOpens    map[domain.RunID]uint64
	// enhancedClears counts MailOwedAgain, for a wake still marking its mail.
	enhancedClears    map[domain.RunID]uint64
	enhancedRefusals  map[domain.RunID]wakeRefusal
	enhancedReads     map[domain.RunID]*turnRead
	enhancedOverlaps  map[domain.RunID]string
	enhancedWakeLocks map[domain.RunID]*sync.Mutex
	enhancedSweeps    map[domain.RunID]struct{}
	reportPackets     map[string]protocol.EvidencePacket
	runs              map[domain.RunID]*runLifecycle
	reportCursor      store.CoordOutboxCursor
	auditCursor       store.CoordOutboxCursor
	outboxKick        chan struct{}
	closed            bool
	wg                sync.WaitGroup

	// mailRefusals holds each run whose last success or failure report was
	// refused for unread mail; true once it has called coord.inbox since.
	// Guarded by mu.
	mailRefusals map[domain.RunID]bool
}

// socketKey identifies one listener: a run and the wire-version socket
// name it is bound to.
type socketKey struct {
	run  domain.RunID
	name string
}
type runLifecycle struct {
	refs       int
	closing    bool
	done       chan struct{}
	doneClosed bool
	// ctx ends when the run starts closing.
	ctx    context.Context
	cancel context.CancelFunc
	// Serializes Inbox registration with the final native wake frame, never
	// the mailbox query or long poll. Callers retain a run reference.
	inboxAdmission sync.Mutex
}

// New builds the service; call Start to recover listeners and begin
// consuming radar events.
func New(cfg Config) (*Service, error) {
	if cfg.Dir == "" || cfg.Store == nil || cfg.Mail == nil || cfg.Bus == nil || cfg.Peers == nil {
		return nil, errors.New("coord: config: Dir, Store, Mail, Bus, and Peers are required")
	}
	if cfg.Self == nil {
		cfg.Self = cfg.Store.GetRun
	}
	if cfg.Grace <= 0 {
		cfg.Grace = DefaultGrace
	}
	if cfg.now == nil {
		cfg.now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.idle <= 0 {
		cfg.idle = idleTimeout
	}
	if cfg.WakeSweep <= 0 {
		cfg.WakeSweep = wakeSweepInterval
	}
	if cfg.QuestionSweep <= 0 {
		cfg.QuestionSweep = questionSweepInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		cfg:               cfg,
		radar:             newRadar(cfg.Peers, cfg.Grace, cfg.now),
		now:               cfg.now,
		serveCtx:          ctx,
		stop:              cancel,
		listeners:         make(map[socketKey]*net.UnixListener),
		buckets:           make(map[domain.RunID]*bucket),
		inboxBuckets:      make(map[domain.RunID]*bucket),
		requestBuckets:    make(map[domain.RunID]*bucket),
		hookBuckets:       make(map[domain.RunID]*bucket),
		lifecycleBuckets:  make(map[domain.RunID]*bucket),
		turnBuckets:       make(map[domain.RunID]*bucket),
		inboxWaiters:      make(map[domain.RunID]*inboxWaiter),
		hookWaiters:       make(map[domain.RunID]map[*hookWaiter]struct{}),
		inboxConsumers:    make(map[domain.RunID]int),
		reportLocks:       make(map[domain.RunID]*sync.Mutex),
		mailRefusals:      make(map[domain.RunID]bool),
		enhancedWoken:     make(map[domain.RunID]map[string]struct{}),
		enhancedOpens:     make(map[domain.RunID]uint64),
		enhancedClears:    make(map[domain.RunID]uint64),
		enhancedRefusals:  make(map[domain.RunID]wakeRefusal),
		enhancedReads:     make(map[domain.RunID]*turnRead),
		enhancedOverlaps:  make(map[domain.RunID]string),
		enhancedWakeLocks: make(map[domain.RunID]*sync.Mutex),
		enhancedSweeps:    make(map[domain.RunID]struct{}),
		reportPackets:     make(map[string]protocol.EvidencePacket),
		runs:              make(map[domain.RunID]*runLifecycle),
		outboxKick:        make(chan struct{}, 1),
	}, nil
}

// Start recovers the host-side listeners left by the previous process and,
// while coordination is enabled, begins consuming the radar's overlap
// changes. ctx bounds only the setup; the service runs
// until Close.
func (s *Service) Start(ctx context.Context) error {
	if err := s.recoverListeners(ctx); err != nil {
		return err
	}
	if s.cfg.Disabled {
		return nil
	}
	sub, err := s.cfg.Bus.Subscribe(ctx, events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeRunOverlap, events.TypeRunProtected, events.TypeRunController, events.TypeTimeline}},
	})
	if err != nil {
		return fmt.Errorf("coord: subscribe to overlap, protection and control changes and handoffs: %w", err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = sub.Close()
		return ErrClosed
	}
	s.sub = sub
	s.wg.Add(3)
	if s.cfg.Questions != nil {
		s.wg.Add(1)
	}
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		s.consume(s.serveCtx, sub)
	}()
	go func() {
		defer s.wg.Done()
		s.retryOutbox()
	}()
	go func() {
		defer s.wg.Done()
		s.sweepEnhancedWakes()
	}()
	if s.cfg.Questions != nil {
		go func() {
			defer s.wg.Done()
			s.sweepQuestions()
		}()
	}
	return nil
}

// Close stops the listeners and the consumer and waits for them to
// return. The socket files stay on disk: they are the record of which
// runs were provisioned, and with which wire version, that the next start
// recovers from. Idempotent.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sub := s.sub
	listeners := make([]*net.UnixListener, 0, len(s.listeners))
	for k, l := range s.listeners {
		listeners = append(listeners, l)
		delete(s.listeners, k)
	}
	s.mu.Unlock()

	s.stop()
	if sub != nil {
		_ = sub.Close()
	}
	var errs []error
	for _, l := range listeners {
		if err := l.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	s.wg.Wait()
	return errors.Join(errs...)
}

// consume folds the radar's overlap changes into grace bookkeeping, and retries a run's owed
// wake when its protection or controller changes. Authorization
// also re-reads the live index, so a dropped event cannot extend a grace
// window beyond the last observed overlap.
func (s *Service) consume(ctx context.Context, sub events.Subscription) {
	for e := range sub.Events() {
		switch payload := e.Payload.(type) {
		case events.RunProtectedPayload, events.RunControllerPayload:
			s.WakeIdle(e.RunID)
			continue
		case events.TimelinePayload:
			// The handoff itself may have written the session mail.
			if payload.Kind == events.TimelineHandoff {
				s.wakeInbox(e.RunID)
			}
			continue
		}
		p, ok := e.Payload.(events.OverlapPayload)
		if !ok || e.RunID == "" {
			continue
		}
		current := make(map[domain.RunID][]string, len(p.With))
		for _, peer := range p.With {
			current[peer.RunID] = peer.Files
		}
		s.radar.observe(e.RunID, current)
		if ctx.Err() != nil {
			return
		}
	}
}

func (s *Service) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Service) enterRun(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	state := s.runLifecycleLocked(run)
	if state.closing {
		return false
	}
	state.refs++
	return true
}

func (s *Service) leaveRun(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.runs[run]
	if state == nil || state.refs == 0 {
		return
	}
	state.refs--
	if state.closing && state.refs == 0 && !state.doneClosed {
		close(state.done)
		state.doneClosed = true
	}
}

func (s *Service) closeRun(run domain.RunID) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.runLifecycleLocked(run)
	state.closing = true
	state.cancel()
	s.cancelHookWaitersLocked(run)
	if state.refs == 0 && !state.doneClosed {
		close(state.done)
		state.doneClosed = true
	}
	return state.done
}

func (s *Service) runLifecycleLocked(run domain.RunID) *runLifecycle {
	state := s.runs[run]
	if state == nil {
		ctx, cancel := context.WithCancel(s.serveCtx)
		state = &runLifecycle{done: make(chan struct{}), ctx: ctx, cancel: cancel}
		s.runs[run] = state
	}
	return state
}

// wakeContext bounds one wake admission, which may wait for a busy lock. It
// ends when the run starts closing, so the run's synchronous cleanup never
// waits for the reference the caller holds.
func (s *Service) wakeContext(parent context.Context, run domain.RunID, timeout time.Duration) (context.Context, context.CancelFunc) {
	s.mu.Lock()
	closing := s.runs[run].ctx
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, timeout)
	stop := context.AfterFunc(closing, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func runClosing(method string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + protocol.CoordRunClosingSuffix}
}
func (s *Service) isRunClosing(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.runs[run]
	return s.closed || (state != nil && state.closing)
}

func (s *Service) inboxAdmissionLock(run domain.RunID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &s.runs[run].inboxAdmission
}

func (s *Service) reportLock(run domain.RunID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock := s.reportLocks[run]
	if lock == nil {
		lock = &sync.Mutex{}
		s.reportLocks[run] = lock
	}
	return lock
}

// unavailable denies conflict/report actions before they touch the
// mailbox, radar, or timeline. coord.status remains the identity bootstrap.
func unavailable(method string) *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeUnavailable,
		Message: method + ": conflict coordination is disabled",
	}
}

// removeFile deletes path, tolerating an already-absent file.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
