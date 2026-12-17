// Package assistant hosts each member's Aether assistant: an Enhanced session
// of the member's own agent, run in a container of its own with a
// server-owned home and wired to a member-scoped tool socket.
package assistant

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/present"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// EpochStride separates conversation generations in the epoch viewers see.
	EpochStride  = 1 << 20
	startTimeout = protocol.AssistantStartTimeout
	stopGrace    = 3 * time.Second
	stderrTail   = 4 << 10
	maxKeys      = 128
)

var (
	// ErrNotRunning means the member's assistant has no live session.
	ErrNotRunning = errors.New("assistant: no live session; send a prompt or start it")
	// ErrTurnRunning means a turn is running; the member stops it first.
	ErrTurnRunning = errors.New("assistant: a turn is running; stop it first")
	// ErrClosed means the service is shutting down.
	ErrClosed = errors.New("assistant: the server is shutting down")
	// ErrRemoving means the member is being removed.
	ErrRemoving = errors.New("assistant: the member is being removed")
)

type Config struct {
	// Dir is the host directory holding <member>/items.jsonl and the
	// assistant container's <member>/home, <member>/instructions and
	// <member>/sock.
	Dir   string
	Store Store
	Runs  *scheduler.Scheduler
	// Host runs the assistant's container and adapter.
	Host   Host
	Caller func(domain.MemberID) tools.Caller
	Bus    events.Bus
	// Preferences are the members' private preferences the assistant reads
	// and saves.
	Preferences *preference.Service
	// Memory is -assistant-memory: the Assistant keeps memory and rules.
	Memory bool
	// Screens is -assistant-screens while Memory is on: the Assistant also
	// recommends, orders questions and offers buttons that open a place.
	Screens bool
	// MemoryIndex is what MEMORY.md is rendered from; nil writes no MEMORY.md.
	MemoryIndex MemoryIndex
	// MemoryStore keeps the members' memory entries; the memory tools need
	// it and Memory.
	MemoryStore MemoryStore
	// MemoryNeverOn means -assistant-memory was never on: no entry, rule or
	// conversation mark exists, so connector replies, confirmed calls and
	// instruction files read none.
	MemoryNeverOn bool
	// ConnectorScopes names the connector scopes, any one of which lets a
	// connector call method; none for a method no connector may call.
	ConnectorScopes func(method string) []string
	// ConnectorGrant returns the scopes member's connector connectorID holds
	// now, or why it no longer acts for them, such as a revocation. Nil keeps
	// the scopes a connector turn's prompt was sent with.
	ConnectorGrant func(ctx context.Context, member domain.MemberID, connectorID string) ([]string, error)
	// QuestionScopes names the connector scopes, any one of which lets a
	// connector answer a question.
	QuestionScopes func(q *store.Question) []string
	// Events records each failed card as its member's event; nil records
	// none.
	Events Events
	// Sandbox and Wake are the server's assistant-sandbox and
	// assistant-wake options.
	Sandbox bool
	Wake    bool
	// BriefCounts adds to the brief's counts by name: handled, prepared
	// or at_limit.
	BriefCounts map[string][]BriefCount
	// Rules are the members' rules the narrowing gate reads, and Snapshots
	// what reads a session's changed paths for a path rule.
	Rules     RuleGate
	Snapshots RunSnapshots
	// Access is the server's assistant-access option: it lets the assistant
	// reach the reads the tool socket serves only with it on.
	Access bool
	// WakeReads, Picks and NoteWakeCall serve the turns the Assistant
	// starts on its own: what their door reads, where their picks are
	// recorded, and the count of each of their calls, which reports
	// whether the turn was stopped (wake.Consumer.NoteCall).
	WakeReads WakeReads
	Picks     Picks
	// Contexts keeps the context level of each conversation and turn the
	// Assistant started on its own, read by Levels; nil keeps none. With
	// Sandbox on, a call the level says may not send its words asks first.
	Contexts     contextlevel.Store
	Levels       *contextlevel.Resolver
	NoteWakeCall func(ctx context.Context, batch string, t store.WakeTry, card string) (bool, error)
	// WakeStatus is the member's wake status for Status, and CancelWake
	// stops the member's turn the Assistant started on its own for cause
	// (wake.Consumer); both nil with Wake off.
	WakeStatus func(ctx context.Context, member domain.MemberID) (*protocol.AssistantWakeStatus, error)
	CancelWake func(ctx context.Context, member domain.MemberID, cause error) error
	// AuditWrite runs a write this service answers itself, remember and
	// forget, under the audit of the Assistant's writes
	// (sshd.Server.AuditAssistantWrite).
	AuditWrite func(ctx context.Context, member domain.MemberID, method string, params json.RawMessage,
		run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error)
	// Actions is the server's assistant-actions option: it lets the
	// assistant offer, each on a card, the actions served only with it on.
	Actions bool
}

// Events records a member's events. Satisfied by *memberevent.Recorder.
type Events interface {
	Record(ctx context.Context, e memberevent.Event) error
}

// Store keeps the assistant's state and is where grants are read.
type Store interface {
	store.AssistantStore
	grant.Store
	present.Store
}

// Host is the scheduler's side of the assistant: its container and the
// adapter in it.
type Host interface {
	AssistantAdapter(agent string) (scheduler.AssistantLaunch, error)
	StartAssistantExec(ctx context.Context, member domain.MemberID, agent, model string, spec runtime.ExecSpec, installing func()) (runtime.ManagedExec, error)
	StopAssistantExec(ctx context.Context, identity runtime.ExecIdentity) error
	DiscardAssistantState(ctx context.Context, member domain.MemberID) error
	RecordAssistantTitle(member domain.MemberID, agent, sessionID string) error
	RemoveAssistant(ctx context.Context, member domain.MemberID) error
	PrepareAssistantContainer(ctx context.Context, member domain.MemberID) error
	ReleaseReadyAssistantContainers(ctx context.Context) error
	StopAssistantContainers(ctx context.Context, member domain.MemberID) error
	AssistantContainerRemoved(ctx context.Context, id runtime.ID) (bool, error)
	AssistantLoginFound(member domain.MemberID, agent string) (bool, error)
	AssistantAccount(ctx context.Context, member domain.MemberID, agent string) (protocol.AssistantAccount, error)
	AssistantSignInRecorded(member domain.MemberID) (bool, error)
	AssistantDisk(member domain.MemberID) *protocol.AssistantDisk
	MeasureAssistantDisk(member domain.MemberID) error
}

type Service struct {
	cfg Config
	// privateCards holds the ids of cards found to send a saved
	// preference; they stay private for pushes whatever the preference
	// becomes.
	privateCards sync.Map
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	replaced     replaceHooks

	mu      sync.Mutex
	members map[domain.MemberID]*member
	// closing refuses new background work; it is set under mu.
	closing bool

	watches Watches
	grants  *grant.Decider
	doors   *grant.Doors
	// memory writes MEMORY.md; nil when Config.MemoryIndex is.
	memory *memoryFiles
}

func New(cfg Config) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{cfg: cfg, ctx: ctx, cancel: cancel, members: make(map[domain.MemberID]*member),
		grants: &grant.Decider{Store: cfg.Store, Scopes: cfg.ConnectorScopes, QuestionScopes: cfg.QuestionScopes, Now: time.Now, Holds: cfg.Wake, Actions: cfg.Actions}}
	s.doors = &grant.Doors{Decider: s.grants, Facts: wakeFacts{s}, WakeOn: cfg.Wake}
	if cfg.MemoryIndex != nil && !cfg.MemoryNeverOn {
		s.memory = &memoryFiles{index: cfg.MemoryIndex, dir: cfg.Dir, switchOn: cfg.Memory, now: time.Now}
	}
	if cfg.Sandbox && cfg.Memory {
		s.OnBeforeContextReplaced(s.memoryFlush(s.flushTurn).hook)
	}
	return s
}

type member struct {
	id       domain.MemberID
	confirms *confirmations
	actions  heldActions
	// notesSettled closes once the agent has answered the last prompt that
	// carried preference notes, so the next prompt takes any it refused.
	notesSettled chan struct{}
	// conv is cancelled when a reset discards the conversation, so an
	// action record that outlived it is dropped. Read it under mu.
	conv    context.Context
	endConv context.CancelFunc
	// op serializes starting, stopping and resetting the session.
	op sync.Mutex
	// reset is held while a reset runs, so a viewer that sees the session
	// end reads the new generation.
	reset sync.RWMutex
	// removing refuses new sessions and view contexts while the member is
	// being removed. It is written under both op and mu.
	removing bool
	// raising orders raising cards, so equal calls share one, and orders
	// decisions with them, so a decision never lands mid-raise.
	raising sync.Mutex
	// switching holds one token, taken to turn the assistant on or off, so
	// turning it on waits until a turn-off has stopped it.
	switching chan struct{}
	// settings orders changes to the member's settings with the calls they
	// decide.
	settings sync.Mutex
	// mem is the memory tools' state of the conversation running.
	mem memoryState
	// shown is the question versions its reads returned.
	shown shownVersions
	// rules counts the rule requests of the message running, under settings.
	rules ruleTurn
	// share orders turning view sharing off with the views it drops: a
	// prompt holds it read-locked through its send.
	share sync.RWMutex

	mu       sync.Mutex
	sess     *session
	starting bool
	// installing is set while a start installs the agent.
	installing bool
	err        string
	// changed is closed when the live session starts or ends, or the
	// conversation is reset, so a viewer resubscribes.
	changed chan struct{}
	// attempts holds the prompts by idempotency key: those in flight and
	// the last maxKeys that succeeded.
	attempts map[string]*attempt
	done     []string
	// view is the held view context, viewAt when it arrived, and viewSource
	// whether a prompt or a navigation update carried it.
	view       *protocol.AssistantViewContext
	viewAt     time.Time
	viewSource string
	// origin is the origin of the prompt of the turn running.
	origin Origin
	// fresh is a conversation known to have begun empty, and read one an
	// outside read passed in; any other counts as marked (outsideRead).
	fresh, read context.Context
	// connectorShell is set while an adapter a connector prompt went to
	// may still run after its session ended: its stop failed.
	connectorShell bool
	// running is the queue entry whose turn runs; once sent, sentOn is the
	// session it went to and sentAfter the turn before it.
	running   string
	sentOn    *session
	sentAfter int64
	// replaceTo is the generation a replacement that may run a memory
	// flush creates, set for its whole run and 0 otherwise: the tool socket
	// serves only memory and the guides, and prompts wait for that
	// generation.
	replaceTo atomic.Int64
	// queue serializes sending queued prompts.
	queue sync.Mutex
	// Side questions hold queue and op. Lifecycle changes cancel them
	// before waiting for op and bar new ones meanwhile, under mu.
	sideCancel context.CancelCauseFunc
	sideBlocks int
	// oneOff is the one-off that runs, which holds queue and op.
	oneOff *runningOneOff
	// modelChoice is the stored model choice applyModel last read, and
	// modelNoted keys the last model failure noted in this conversation;
	// both under op.
	modelChoice string
	modelNoted  string
	// floor is the highest seq known stored as the member's seq floor.
	floorMu sync.Mutex
	floor   int64

	wmu      sync.Mutex
	watchers map[chan struct{}]struct{}
}

type session struct {
	agent      string
	generation int64
	identity   string
	acp        *acphost.Session
	exec       runtime.ManagedExec
	// defaultModel is the agent's default for the harness session, empty
	// when unknown, and model the member's choice last applied to this
	// adapter, modelUnchecked before the first; model is under m.op.
	defaultModel string
	model        string
	// pinned is the model chosen for the agent when its adapter started,
	// which a sandboxed Codex adapter runs until it stops.
	pinned string
	// memory is this session's view of MEMORY.md, nil when it has none.
	memory *memoryContext
	cancel context.CancelFunc
	ended  chan struct{}
	// connector is set, under the member's mu, once a connector's prompt
	// went to this adapter.
	connector bool

	stopOnce sync.Once
	stopErr  error
}

func (s *Service) member(id domain.MemberID) *member {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.members[id]
	if m == nil {
		m = &member{id: id, switching: make(chan struct{}, 1), changed: make(chan struct{}), watchers: make(map[chan struct{}]struct{}), attempts: make(map[string]*attempt)}
		m.confirms = newConfirmations(m.notify)
		m.conv, m.endConv = context.WithCancel(context.Background())
		s.members[id] = m
	}
	return m
}

func (m *member) live() *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.liveLocked()
}

// liveLocked is the session unless its adapter already exited, which can
// precede its registration.
func (m *member) liveLocked() *session {
	if m.sess != nil {
		select {
		case <-m.sess.acp.Done():
			return nil
		default:
		}
	}
	return m.sess
}

func (m *member) signalLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
	m.notify()
}

func (m *member) notify() {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	for ch := range m.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *member) updates() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.wmu.Lock()
	defer m.wmu.Unlock()
	m.watchers[ch] = struct{}{}
	return ch, func() {
		m.wmu.Lock()
		defer m.wmu.Unlock()
		delete(m.watchers, ch)
	}
}

func (s *Service) logPath(id domain.MemberID) string {
	return filepath.Join(s.cfg.Dir, string(id), logName)
}

// BeginClose ends the service's work in progress, such as a memory flush,
// so the handlers a server stop waits for return; Close follows it.
func (s *Service) BeginClose() { s.cancel() }

func (s *Service) Close() error {
	s.cancel()
	s.mu.Lock()
	s.closing = true
	members := make([]*member, 0, len(s.members))
	for _, m := range s.members {
		members = append(members, m)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var errs []error
	for _, m := range members {
		m.op.Lock()
		errs = append(errs, s.stop(ctx, m))
		m.op.Unlock()
	}
	s.wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) agents(ctx context.Context, id domain.MemberID) ([]protocol.AssistantAgent, error) {
	raw, perr := s.cfg.Caller(id).Call(ctx, protocol.MethodAgentList, json.RawMessage("{}"))
	if perr != nil {
		return nil, fmt.Errorf("assistant: list agents: %w", perr)
	}
	var listed protocol.AgentListResult
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, fmt.Errorf("assistant: decode the agent list: %w", err)
	}
	return readiness(listed.Agents, func(agent string) (bool, error) { return s.cfg.Host.AssistantLoginFound(id, agent) })
}

// Account compares agent's assistant sign-in with the login in the member's
// environment. It is information only and starts nothing.
func (s *Service) Account(ctx context.Context, id domain.MemberID, agent string) (protocol.AssistantAccount, error) {
	account, err := s.cfg.Host.AssistantAccount(ctx, id, agent)
	if err != nil {
		return protocol.AssistantAccount{}, fmt.Errorf("assistant: compare the %s sign-in: %w", agent, err)
	}
	return account, nil
}

func (s *Service) stored(ctx context.Context, id domain.MemberID) (*store.AssistantSession, error) {
	row, err := s.cfg.Store.GetAssistantSession(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return &store.AssistantSession{MemberID: id}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("assistant: load the session: %w", err)
	}
	return row, nil
}

func (s *Service) Status(ctx context.Context, id domain.MemberID) (protocol.AssistantStatus, error) {
	agents, err := s.agents(ctx, id)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	row, err := s.stored(ctx, id)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	m := s.member(id)
	m.mu.Lock()
	live, starting, installing, failure := m.liveLocked(), m.starting, m.installing, m.err
	var oneOff *protocol.AssistantOneOff
	if m.oneOff != nil {
		oneOff = new(m.oneOff.status)
	}
	m.mu.Unlock()
	settings, err := s.Settings(ctx, id)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	cards, err := s.openCards(ctx, id)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	recorded, err := s.cfg.Host.AssistantSignInRecorded(id)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	queue, err := s.queueOf(ctx, id, row.Generation)
	if err != nil {
		return protocol.AssistantStatus{}, err
	}
	status := protocol.AssistantStatus{
		Agents: agents, Error: failure, Confirmations: cards, Queue: queue,
		AutoApprove: settings.AutoApprove, SuggestAutoApprove: settings.SuggestAutoApprove, ShareView: settings.ShareView,
		PreferencesEnabled: settings.PreferencesEnabled, Temporary: settings.Temporary, ApprovalChosen: settings.ApprovalChosen,
		SignInRecorded: recorded, UseAssistant: settings.UseAssistant, OneOff: oneOff,
	}
	if s.cfg.Sandbox {
		status.Disk = s.cfg.Host.AssistantDisk(id)
	}
	if settings.UseAssistant {
		list, held, rerr := s.ResumeList(ctx, id)
		if rerr != nil {
			return protocol.AssistantStatus{}, rerr
		}
		if held {
			status.Resume = &list
		}
	}
	if s.cfg.WakeStatus != nil {
		if status.Wake, err = s.cfg.WakeStatus(ctx, id); err != nil {
			return protocol.AssistantStatus{}, fmt.Errorf("assistant: read the turns your Assistant started on its own: %w", err)
		}
	}
	switch {
	case live != nil:
		status.Agent = live.agent
		status.State = protocol.AssistantStateIdle
		if live.acp.State().TurnInFlight {
			status.State = protocol.AssistantStateRunning
		}
		return status, nil
	case installing:
		status.State = protocol.AssistantStateInstalling
		return status, nil
	case starting:
		status.State = protocol.AssistantStateStarting
		return status, nil
	}
	var notReady *AgentNotReadyError
	if status.Agent, err = resolve(agents, "", row.Agent); errors.As(err, &notReady) {
		status.Agent = row.Agent
		if slices.ContainsFunc(agents, func(a protocol.AssistantAgent) bool { return a.Ready }) {
			status.Error = err.Error()
		} else {
			status.Agent = ""
		}
	} else if err != nil {
		return protocol.AssistantStatus{}, err
	}
	switch {
	case status.Agent == "":
		status.State = protocol.AssistantStateSetup
	case failure != "" || status.Error != "":
		status.State = protocol.AssistantStateFailed
	default:
		status.State = protocol.AssistantStateIdle
	}
	return status, nil
}

func (s *Service) Start(ctx context.Context, id domain.MemberID, p protocol.AssistantStartParams) (protocol.AssistantStatus, error) {
	_, err := s.ensure(ctx, id, p.Agent)
	var notReady *AgentNotReadyError
	if err != nil && !errors.Is(err, ErrNoAgent) && !errors.As(err, &notReady) {
		return protocol.AssistantStatus{}, err
	}
	return s.Status(ctx, id)
}

// ensure returns the member's live session, starting one first when needed.
// A requested agent other than the stored one begins a new conversation.
func (s *Service) ensure(ctx context.Context, id domain.MemberID, requested string) (*session, error) {
	if s.ctx.Err() != nil {
		return nil, ErrClosed
	}
	m := s.member(id)
	m.op.Lock()
	defer m.op.Unlock()
	return s.ensureLocked(ctx, m, requested)
}

// ensureLocked is ensure with m.op held.
func (s *Service) ensureLocked(ctx context.Context, m *member, requested string) (*session, error) {
	id := m.id
	if s.ctx.Err() != nil {
		return nil, ErrClosed
	}
	if m.removing {
		return nil, ErrRemoving
	}
	if err := s.refuseOff(ctx, id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	cur := m.sess
	m.mu.Unlock()
	if cur != nil {
		select {
		case <-cur.acp.Done():
			select {
			case <-cur.ended:
			case <-ctx.Done():
				return nil, fmt.Errorf("assistant: wait for the earlier session to end: %w", ctx.Err())
			}
		default:
			if requested == "" || requested == cur.agent {
				return cur, nil
			}
		}
	}
	agents, err := s.agents(ctx, id)
	if err != nil {
		return nil, err
	}
	row, err := s.stored(ctx, id)
	if err != nil {
		return nil, err
	}
	agent, err := resolve(agents, requested, row.Agent)
	if err != nil {
		return nil, err
	}
	if agent == "" {
		return nil, ErrNoAgent
	}
	if requested != "" && row.Agent != "" && row.Agent != agent {
		if err = s.resetLocked(ctx, m, ReplaceAgentSwitch); err != nil {
			return nil, err
		}
		// The hooks ran without the member's settings held. The old
		// conversation is gone, so the switch finishes for a caller that
		// stopped waiting.
		ctx = context.WithoutCancel(ctx)
		if err = s.refuseOff(ctx, id); err != nil {
			return nil, err
		}
		if row, err = s.stored(ctx, id); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.starting, m.err = true, ""
	m.mu.Unlock()
	m.notify()
	openCtx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()
	live, err := s.open(openCtx, m, agent, row)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.starting, m.installing = false, false
	if err != nil {
		m.err = err.Error()
		m.notify()
		return nil, err
	}
	m.sess = live
	m.signalLocked()
	return live, nil
}

func (s *Service) open(ctx context.Context, m *member, agent string, row *store.AssistantSession) (*session, error) {
	launch, err := s.cfg.Host.AssistantAdapter(agent)
	if err != nil {
		return nil, fmt.Errorf("assistant: %w", err)
	}
	memory, err := s.writeInstructions(ctx, m.id)
	if err != nil {
		return nil, err
	}
	sessCtx, cancel := context.WithCancel(s.ctx)
	ln, err := s.listen(m.id, scheduler.AssistantToolSocket)
	if err != nil {
		cancel()
		return nil, err
	}
	srv := s.toolServer(m)
	if err = s.openContext(ctx, srv, m.id, agent, row); err != nil {
		cancel()
		_ = ln.Close()
		return nil, err
	}
	s.wg.Go(func() {
		if serveErr := srv.Serve(sessCtx, ln); serveErr != nil {
			slog.Warn("assistant: tool socket stopped", "member", m.id, "error", serveErr)
		}
	})
	live, err := s.openSession(ctx, m, agent, launch, row)
	if err != nil {
		cancel()
		return nil, err
	}
	live.cancel, live.memory = cancel, memory
	// Each prompt applies the choice again, and refuses what must refuse.
	_ = s.applyModel(ctx, m, live)
	s.wg.Go(func() { s.watch(m, live) })
	// The next turn's end starts its adapter in this container.
	s.spawn(func() {
		ctx, cancel := context.WithTimeout(s.ctx, startTimeout)
		defer cancel()
		if err := s.prepare(ctx, m.id); err != nil && s.ctx.Err() == nil {
			slog.Warn("assistant: prepare a container for the next start; it creates its own", "member", m.id, "error", err)
		}
	})
	return live, nil
}

// toolServer is the member's tool socket server, which also runs the calls
// of cards approved after their call stopped waiting.
func (s *Service) toolServer(m *member) *tools.Server {
	level := &socketLevel{s: s}
	srv := &tools.Server{Caller: grantGate{Caller: auditedOwnWrites{Caller: s.memoryCaller(m, level, s.presentCaller(m, level, auditedPreferences{Caller: s.preferenceCaller(m, level, actionCaller{Caller: tools.Served(s.cfg.Caller(m.id)), s: s, m: m}), s: s, m: m})), s: s, m: m}, s: s, m: m}, Confirm: s.approver(m), Member: string(m.id),
		View:      func() protocol.AssistantViewContextResult { return s.turnView(m) },
		Delegates: func(ctx context.Context) (bool, error) { return s.cfg.Store.DelegateEngaged(ctx, m.id) },
		Access:    s.cfg.Access,
		Actions:   s.cfg.Actions,
		Marked:    func(ctx context.Context) bool { return s.outsideRead(ctx, m) },
		AdmitRead: func(ctx context.Context, method string) (func(), *protocol.Error) { return s.admitRead(ctx, m, method) },
		Pictures:  func() bool { return pictures(m) },
		Shown:     memberShown{m}}
	level.srv = srv
	if s.cfg.Sandbox && s.cfg.Memory {
		// The flush turn reaches only memory and the built-in guides.
		srv.Refused = func(method string) *protocol.Error {
			if method == protocol.MethodAssistantDocs || isMemoryTool(method) || m.replaceTo.Load() == 0 {
				return nil
			}
			return refuseFlushOther(method)
		}
	}
	if s.watches != nil {
		srv.Follow = func(ctx context.Context, run string) {
			if _, followErr := s.watches.Follow(ctx, m.id, domain.RunID(run)); followErr != nil {
				body := "Watching it failed: " + followErr.Error() + "\n\nYou will not be notified when it needs you or finishes."
				if noteErr := s.note(ctx, m, acphost.Notice{Severity: "warning", Title: "Session " + run + " is not watched", Description: body}); noteErr != nil {
					slog.Warn("assistant: watch the session", "run", run, "member", m.id, "error", errors.Join(followErr, noteErr))
				}
			}
		}
	}
	return srv
}

// pictures reports whether m's live agent passes a tool's picture to its
// model.
func pictures(m *member) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sess == nil {
		return false
	}
	profile, _ := harness.Lookup(m.sess.agent)
	return profile.Capabilities.Pictures
}

func (s *Service) openSession(ctx context.Context, m *member, agent string, launch scheduler.AssistantLaunch, row *store.AssistantSession) (*session, error) {
	argv, mode := launch.Argv, launch.Mode
	if err := s.stopStale(ctx, m, row); err != nil {
		return nil, err
	}
	resume, defaultModel := "", ""
	if row.Agent == agent {
		resume, defaultModel = row.HarnessSessionID, row.DefaultModel
	}
	if resume == "" {
		m.mu.Lock()
		if m.read != m.conv {
			m.fresh = m.conv
		}
		m.mu.Unlock()
	}
	// Only a sandboxed Codex adapter starts on the chosen model; for the
	// others applyModel reads the setting again and notes a failure.
	sandboxed := s.cfg.Sandbox && agent == "codex"
	pinned := ""
	settings, err := s.cfg.Store.AssistantSettings(ctx, m.id)
	switch {
	case err != nil && sandboxed:
		return nil, fmt.Errorf("assistant: read your model setting: %w", err)
	case err == nil && settings.ModelAgent == agent:
		pinned = settings.Model
	}
	exec, err := s.cfg.Host.StartAssistantExec(ctx, m.id, agent, pinned, runtime.ExecSpec{
		Argv: argv, CreationKey: "assistant-" + rand.Text(),
		Env: append([]string{"CLOUDFIELD_ASSISTANT=1", "NO_BROWSER=1"}, launch.Env...),
	}, func() {
		m.mu.Lock()
		m.installing = true
		m.mu.Unlock()
		m.notify()
	})
	if err != nil {
		return nil, fmt.Errorf("assistant: start %s: %w", argv[0], err)
	}
	identity, err := json.Marshal(exec.Identity())
	if err != nil {
		return nil, errors.Join(fmt.Errorf("assistant: encode the adapter's identity: %w", err), stopExec(exec))
	}
	record := &store.AssistantSession{MemberID: m.id, Agent: agent, HarnessSessionID: resume, ExecIdentity: string(identity), DefaultModel: defaultModel}
	if err = s.cfg.Store.PutAssistantSession(ctx, record); err != nil {
		return nil, errors.Join(fmt.Errorf("assistant: record the adapter: %w", err), stopExec(exec))
	}
	att := exec.Attachment()
	stderr := &tail{max: stderrTail}
	go func() { _, _ = io.Copy(stderr, att.Stderr()) }()
	// The callback runs before Start returns; it learns its session then.
	var own atomic.Pointer[acphost.Session]
	profile, _ := harness.Lookup(agent)
	if err = s.ensureLog(ctx, m.id); err != nil {
		return nil, errors.Join(err, stopExec(exec))
	}
	mcpArgs := []string{"mcp", "--assistant"}
	if s.cfg.Memory {
		mcpArgs = append(mcpArgs, "--memory")
	}
	if s.cfg.Memory && s.cfg.Screens {
		mcpArgs = append(mcpArgs, "--screens")
	}
	env := []acp.EnvVariable{}
	if s.cfg.Access {
		env = append(env, acp.EnvVariable{Name: coordtransport.AssistantAccessEnv, Value: "1"})
		if profile.Capabilities.Pictures {
			env = append(env, acp.EnvVariable{Name: coordtransport.AssistantImagesEnv, Value: "1"})
		}
	}
	if s.cfg.Actions {
		env = append(env, acp.EnvVariable{Name: coordtransport.AssistantActionsEnv, Value: "1"})
	}
	cfg := acphost.Config{
		LogPath: s.logPath(m.id),
		Cwd:     scheduler.AssistantCwd,
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{
			Name: "aether", Command: coordtransport.BinaryPath, Args: mcpArgs, Env: env,
		}}},
		SessionID:       resume,
		ReplaceLost:     true,
		Logger:          slog.Default().With("assistant", m.id),
		OnState:         s.onState(m, own.Load),
		HiddenSubagents: profile.Capabilities.HiddenSubagents,
		ClaudeOptions:   launch.ClaudeOptions,
		QuestionRefusal: launch.QuestionRefusal,
		Title:           launch.SessionTitle,
	}
	if agent == "claude" {
		cfg.DenyTools, cfg.DenyReason = scheduler.AssistantDeniedTools, "the Assistant has no timers of its own"
	}
	acpSess, err := scheduler.StartAssistantSession(ctx, s.cfg.Host, m.id, agent, att.Stdout(), att.Stdin(), cfg)
	own.Store(acpSess)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("assistant: open the %s session%s: %w", agent, stderr.suffix(), err), stopExec(exec))
	}
	if acpSess.State().Mode != mode {
		if err = acpSess.SetMode(ctx, mode); err != nil {
			_ = acpSess.Close()
			return nil, errors.Join(fmt.Errorf("assistant: set the %q mode: %w", mode, err), stopExec(exec))
		}
	}
	// A loaded session may report the model the assistant last set as its
	// current one, so the default is what a new session reported. A
	// conversation from before the server kept defaults has none; the
	// assistant set no model in it, so its first load reports the default.
	// An adapter started on a chosen model reports that choice instead.
	if record.HarnessSessionID != acpSess.SessionID() {
		record.HarnessSessionID, record.DefaultModel = acpSess.SessionID(), ""
	}
	if record.DefaultModel == "" && (!sandboxed || pinned == "") {
		record.DefaultModel = acpSess.Model()
	}
	if err = s.cfg.Store.PutAssistantSession(ctx, record); err != nil {
		_ = acpSess.Close()
		return nil, errors.Join(fmt.Errorf("assistant: record the session: %w", err), stopExec(exec))
	}
	return &session{agent: agent, generation: row.Generation, identity: record.ExecIdentity, acp: acpSess, exec: exec, ended: make(chan struct{}),
		defaultModel: record.DefaultModel, model: modelUnchecked, pinned: pinned}, nil
}

// stopStale stops the adapter row records, which an earlier session or server
// process started and may not have stopped.
func (s *Service) stopStale(ctx context.Context, m *member, row *store.AssistantSession) error {
	if row.ExecIdentity == "" {
		return nil
	}
	var identity runtime.ExecIdentity
	if err := json.Unmarshal([]byte(row.ExecIdentity), &identity); err != nil {
		return fmt.Errorf("assistant: decode the recorded adapter: %w", err)
	}
	if err := s.cfg.Host.StopAssistantExec(ctx, identity); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	if err := s.cfg.Store.ClearAssistantExec(ctx, m.id, row.Generation, row.ExecIdentity); err != nil {
		return err
	}
	m.mu.Lock()
	m.connectorShell = false
	m.mu.Unlock()
	return nil
}

// endExec stops the session's adapter once and forgets its recorded
// identity. A failure keeps the identity, so the next start stops it.
func (s *Service) endExec(live *session, m *member) error {
	live.stopOnce.Do(func() {
		if live.stopErr = stopExec(live.exec); live.stopErr != nil {
			m.mu.Lock()
			m.connectorShell = m.connectorShell || live.connector
			m.mu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), stopGrace+10*time.Second)
		defer cancel()
		if err := s.cfg.Store.ClearAssistantExec(ctx, m.id, live.generation, live.identity); err != nil {
			live.stopErr = fmt.Errorf("assistant: forget the stopped adapter: %w", err)
		}
	})
	return live.stopErr
}

func stopExec(exec runtime.ManagedExec) error {
	ctx, cancel := context.WithTimeout(context.Background(), stopGrace+10*time.Second)
	defer cancel()
	defer func() { _ = exec.Detach() }()
	if _, err := exec.Stop(ctx, stopGrace); err != nil {
		// ErrNotFound means its container is gone or stopped, so the
		// adapter in it has ended.
		if errors.Is(err, runtime.ErrNotFound) {
			return nil
		}
		state, statusErr := exec.Status(ctx)
		if errors.Is(statusErr, runtime.ErrNotFound) || statusErr == nil && !state.Running {
			return nil
		}
		return fmt.Errorf("assistant: stop the adapter: %w", err)
	}
	return nil
}

// writeOneOffInstructions writes text as the agent's CLAUDE.md and
// AGENTS.md, alone in the instructions directory: a one-off loads no
// MEMORY.md.
func (s *Service) writeOneOffInstructions(id domain.MemberID, text string) error {
	if s.memory != nil {
		defer s.memory.lock(id)()
	}
	dir := scheduler.AssistantInstructionsDir(s.cfg.Dir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("assistant: create the instructions directory: %w", err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return fmt.Errorf("assistant: write %s: %w", name, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "MEMORY.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("assistant: remove MEMORY.md: %w", err)
	}
	return nil
}

// listen opens the tool socket name in the member's socket directory. It
// binds beside the directory and renames the socket into it, so the path
// never goes missing while a container being made forwards it.
func (s *Service) listen(id domain.MemberID, name string) (*net.UnixListener, error) {
	dir := scheduler.AssistantSocketDir(s.cfg.Dir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("assistant: create the socket directory: %w", err)
	}
	// No longer than the final path, which must fit a socket address.
	staged := filepath.Join(filepath.Dir(dir), "."+strings.ToLower(rand.Text()[:8]))
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: staged, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("assistant: listen on the tool socket: %w", err)
	}
	// A closed listener must not unlink the path: the next session's socket
	// may already be there.
	ln.SetUnlinkOnClose(false)
	if err = os.Chmod(staged, 0o666); err == nil {
		err = os.Rename(staged, filepath.Join(dir, name))
	}
	if err != nil {
		_ = ln.Close()
		_ = os.Remove(staged)
		return nil, fmt.Errorf("assistant: open the tool socket to the member: %w", err)
	}
	return ln, nil
}

// watch ends the session's adapter and its bookkeeping once the ACP
// connection is gone: a dropped attachment does not mean the adapter exited.
func (s *Service) watch(m *member, live *session) {
	<-live.acp.Done()
	live.cancel()
	if err := s.endExec(live, m); err != nil {
		slog.Warn("assistant: the adapter may still run; the next start stops it", "member", m.id, "error", err)
	} else if err = s.cfg.Host.MeasureAssistantDisk(m.id); err != nil {
		slog.Warn("assistant: measure the Assistant's files after its adapter ended; the next start measures them", "member", m.id, "error", err)
	}
	m.mu.Lock()
	ended := m.sess == live
	if ended {
		m.sess = nil
		m.signalLocked()
	}
	m.mu.Unlock()
	close(live.ended)
	if ended {
		s.spawn(func() { s.sessionEnded(m, live) })
	}
}

func (s *Service) stop(ctx context.Context, m *member) error {
	m.mu.Lock()
	live := m.sess
	m.mu.Unlock()
	if live == nil {
		return nil
	}
	_ = live.acp.Close()
	if err := s.endExec(live, m); err != nil {
		return err
	}
	select {
	case <-live.ended:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("assistant: wait for the session to end: %w", ctx.Err())
	}
}

// AgentNotReadyError means the agent the conversation belongs to cannot run.
// The assistant never switches to another agent unasked, because that ends
// the conversation.
type AgentNotReadyError struct{ Agent protocol.AssistantAgent }

func (e *AgentNotReadyError) Error() string {
	name := e.Agent.DisplayName
	if name == "" {
		name = e.Agent.Name
	}
	return fmt.Sprintf("%s is not ready: %s; sign in again or start with another agent", name, e.Agent.Reason)
}

// resolve is choose, except that an unrequested stored agent that is not
// ready, or not listed, is an error instead of a switch to another agent.
func resolve(agents []protocol.AssistantAgent, requested, stored string) (string, error) {
	if requested == "" && stored != "" {
		i := slices.IndexFunc(agents, func(a protocol.AssistantAgent) bool { return a.Name == stored })
		switch {
		case i < 0:
			return stored, &AgentNotReadyError{Agent: protocol.AssistantAgent{Name: stored, Reason: "it is not available on this server"}}
		case !agents[i].Ready:
			return stored, &AgentNotReadyError{Agent: agents[i]}
		}
	}
	return choose(agents, requested, stored)
}

// resetLocked discards the conversation and starts the next generation,
// whose items continue the seqs of the one before and whose conversation
// opens with the lines of the daily cards it withdrew. The caller holds
// m.op. When the replacement may run a memory flush, a prompt sent
// meanwhile waits for the next generation: it runs there once the
// replacement ends, or fails unsent when no next generation began.
func (s *Service) resetLocked(ctx context.Context, m *member, reason ContextReplaceReason) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.cfg.Sandbox || !s.cfg.Memory {
		return s.replaceLocked(ctx, m, reason)
	}
	row, err := s.stored(ctx, m.id)
	if err != nil {
		return err
	}
	m.replaceTo.Store(row.Generation + 1)
	err = s.replaceLocked(ctx, m, reason)
	// Cleared before the unborn prompts are failed: a prompt stored after
	// that sees no replacement and fails in advance.
	m.replaceTo.Store(0)
	if err != nil {
		if failErr := s.failUnborn(context.WithoutCancel(ctx), m); failErr != nil {
			err = errors.Join(err, failErr)
		}
	}
	// A failure after the next generation was stored leaves its prompts to
	// send too.
	s.spawn(func() {
		if sendErr := s.advance(s.ctx, m, ""); sendErr != nil && s.ctx.Err() == nil {
			slog.Warn("assistant: send the prompts sent during New conversation", "member", m.id, "error", sendErr)
		}
	})
	return err
}

// replaceLocked is resetLocked without the prompts that wait for it.
func (s *Service) replaceLocked(ctx context.Context, m *member, reason ContextReplaceReason) error {
	// The hooks run while the turn still holds its origin, so a connector
	// turn reads no view context during them.
	notices := s.contextReplaced(ctx, m.id, reason)
	// Once its hooks ran, the replacement finishes even when its caller
	// stopped waiting; only the service's end stops it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stopAfter := context.AfterFunc(s.ctx, cancel)
	defer stopAfter()
	m.reset.Lock()
	defer m.reset.Unlock()
	// What fails over a log that cannot be read goes to the server log
	// alone: its errors name the log's path and what it holds. A failure
	// before the log is read reads it to tell.
	var unreadable error
	hide := func(failed error) error {
		if failed == nil || unreadable == nil {
			return failed
		}
		slog.Warn("assistant: New conversation over an unreadable item log", "member", m.id, "error", failed)
		return errUnreadableReset
	}
	early := func(failed error) error {
		_, unreadable, _ = s.seqFloor(m.id, 0)
		return hide(failed)
	}
	if err := s.dropQueue(ctx, m); err != nil {
		return early(err)
	}
	if err := s.stop(ctx, m); err != nil {
		return early(err)
	}
	row, err := s.stored(ctx, m.id)
	if err != nil {
		return early(err)
	}
	var floor int64
	floor, unreadable, err = s.seqFloor(m.id, row.LastSeq)
	if unreadable != nil {
		slog.Warn("assistant: the ended item log is unreadable; it is discarded and the next conversation's items start above every seq it can hold",
			"member", m.id, "error", unreadable)
	}
	if err != nil {
		return hide(err)
	}
	if err = s.cfg.Store.RaiseAssistantSeqFloor(ctx, m.id, floor); err != nil {
		return hide(fmt.Errorf("assistant: %w", err))
	}
	// The ended log keeps a second name until the generation changes, so a
	// failure, or a start after a stop, puts it back.
	kept, err := s.keepLog(m.id, row.Generation)
	if err != nil {
		return hide(err)
	}
	lines, err := s.replaceConversation(ctx, m, row)
	if err != nil {
		return hide(errors.Join(err, s.restoreLog(m.id, kept), s.recordLinesLocked(context.WithoutCancel(ctx), m, lines)))
	}
	s.retireConversation(m)
	lines = append(notices, lines...)
	if unreadable == nil {
		if err = removeKept(kept); err != nil {
			slog.Warn("assistant: remove the ended item log; the next start removes it", "member", m.id, "error", err)
		}
		return s.recordLinesLocked(context.WithoutCancel(ctx), m, lines)
	}
	// The new generation is committed, so the reset has finished: what
	// fails from here is the server's to log, not the person's to retry.
	if err = errors.Join(s.discardedLocked(context.WithoutCancel(ctx), m, kept), s.recordLinesLocked(context.WithoutCancel(ctx), m, lines)); err != nil {
		slog.Warn("assistant: finish New conversation over an unreadable item log", "member", m.id, "error", err)
	}
	return nil
}

// replaceConversation removes the ended conversation's item log, then
// discards what else it left and starts the next generation. The next log
// starts above the stored floor when it is created. It returns the lines
// of the daily cards it withdrew, also with an error after withdrawing.
func (s *Service) replaceConversation(ctx context.Context, m *member, row *store.AssistantSession) ([]acphost.Notice, error) {
	if err := removeLog(s.logPath(m.id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("assistant: remove the item log: %w", err)
	}
	if err := s.stopStale(ctx, m, row); err != nil {
		return nil, err
	}
	lines, err := s.withdrawAll(ctx, m, errSessionEnded)
	if err != nil {
		return lines, err
	}
	if err := s.cfg.Host.DiscardAssistantState(ctx, m.id); err != nil {
		return lines, fmt.Errorf("assistant: %w", err)
	}
	if _, err := s.cfg.Store.ResetAssistantSession(ctx, m.id); err != nil {
		return lines, fmt.Errorf("assistant: %w", err)
	}
	return lines, nil
}

// retireConversation discards the member's in-memory conversation once the
// store has ended it, so nothing of it is written into the next. The
// caller holds m.op.
func (s *Service) retireConversation(m *member) {
	m.mu.Lock()
	m.endConv()
	m.conv, m.endConv = context.WithCancel(context.Background())
	m.err = ""
	m.attempts, m.done = make(map[string]*attempt), nil
	m.notesSettled = nil
	m.signalLocked()
	m.mu.Unlock()
	m.modelNoted = ""
}

// Fence stops the member's session and refuses new ones until Unfence or
// Remove, so a member being removed cannot recreate it.
func (s *Service) Fence(ctx context.Context, id domain.MemberID) error {
	m := s.member(id)
	defer m.blockSideQuestions(ErrRemoving)()
	m.op.Lock()
	defer m.op.Unlock()
	m.fence(true)
	if err := s.stop(ctx, m); err != nil {
		m.fence(false)
		return err
	}
	return nil
}

func (m *member) fence(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removing = on
	m.forgetViewLocked()
}

// Unfence lets a member whose removal failed use the assistant again.
func (s *Service) Unfence(id domain.MemberID) {
	m := s.member(id)
	m.op.Lock()
	defer m.op.Unlock()
	m.fence(false)
}

func (s *Service) Remove(ctx context.Context, id domain.MemberID) error {
	m := s.member(id)
	m.op.Lock()
	defer m.op.Unlock()
	if err := s.stop(ctx, m); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.members, id)
	s.mu.Unlock()
	if err := s.cfg.Host.RemoveAssistant(ctx, id); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	return nil
}

func (s *Service) Reset(ctx context.Context, id domain.MemberID) (protocol.AssistantStatus, error) {
	status, _, err := s.reset(ctx, id, false)
	return status, err
}

// ResetUnreadable is Reset while the member's item log cannot be read.
// Over a readable or missing log it changes nothing and kept is true.
func (s *Service) ResetUnreadable(ctx context.Context, id domain.MemberID) (status protocol.AssistantStatus, kept bool, err error) {
	return s.reset(ctx, id, true)
}

func (s *Service) reset(ctx context.Context, id domain.MemberID, unreadableOnly bool) (protocol.AssistantStatus, bool, error) {
	// A readable log is kept before side questions are stopped; the check
	// that decides is the one under m.op.
	if unreadableOnly && s.logReadable(id) {
		status, err := s.Status(ctx, id)
		return status, true, err
	}
	m := s.member(id)
	defer m.blockSideQuestions(ErrNotRunning)()
	m.op.Lock()
	if unreadableOnly && s.logReadable(id) {
		m.op.Unlock()
		status, err := s.Status(ctx, id)
		return status, true, err
	}
	err := s.resetLocked(ctx, m, ReplaceNewConversation)
	m.op.Unlock()
	if err != nil {
		return protocol.AssistantStatus{}, false, err
	}
	// The new conversation is committed: what fails from here is the
	// server's to log, not the person's to retry.
	if err = s.cfg.Host.MeasureAssistantDisk(id); err != nil {
		slog.Warn("assistant: measure the Assistant's files after New conversation; the next start measures them", "member", id, "error", err)
	}
	status, err := s.Status(ctx, id)
	if err != nil {
		// Not wrapped: a client reads the first protocol error in the chain,
		// which would drop that the conversation started.
		return protocol.AssistantStatus{}, false, fmt.Errorf("assistant: the new conversation started, but reading the Assistant's status failed: %s", err.Error())
	}
	return status, false, nil
}

type attempt struct {
	done  chan struct{}
	entry Entry
	err   error
}

// send dispatches text under m.op, so a reset cannot fall between the key
// check, the dispatch and saving the key under the generation it ran in.
// dispatched is true once the agent may have the prompt; its key then stays
// reserved even if the caller left or saving it failed.
func (s *Service) send(ctx context.Context, m *member, conv context.Context, generation int64, text, key string, view *protocol.AssistantViewContext,
	origin Origin) (dispatched bool, err error) {
	m.op.Lock()
	defer m.op.Unlock()
	if conv.Err() != nil {
		return false, fmt.Errorf("assistant: %w while the prompt waited; send it again in the new conversation", errConversationEnded)
	}
	row, err := s.stored(ctx, m.id)
	if err != nil {
		return false, err
	}
	if row.Generation != generation {
		return false, errQueueReset
	}
	seen, err := s.cfg.Store.HasAssistantPromptKey(ctx, m.id, row.Generation, key)
	if err != nil {
		return false, fmt.Errorf("assistant: %w", err)
	}
	if seen {
		return true, errAlreadySent
	}
	if view, err = s.sharedView(ctx, m, view); err != nil {
		return false, err
	}
	live, err := s.ready(ctx, m)
	if err != nil {
		return false, err
	}
	if err = s.connectorPrompt(ctx, m.id, row.Generation, origin); err != nil {
		return false, err
	}
	if err = s.viewPrompt(ctx, m.id, row.Generation, view); err != nil {
		return false, err
	}
	m.mu.Lock()
	wait := m.notesSettled
	m.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		default:
			return false, ErrTurnRunning
		}
	}
	notes, restore, err := s.preferenceNotes(ctx, m.id)
	if err != nil {
		return false, err
	}
	memNotes, restoreMemory, err := s.memoryNotes(ctx, m.id, live)
	if err != nil {
		restore()
		return false, err
	}
	notes = append(notes, memNotes...)
	restorePreferences := restore
	restore = func() { restorePreferences(); restoreMemory() }
	// A caller that left before the agent answered took the prompt as
	// dispatched; the agent may still refuse it.
	settled := make(chan struct{})
	if len(notes) > 0 {
		m.mu.Lock()
		m.notesSettled = settled
		m.mu.Unlock()
	}
	settle := sync.OnceFunc(func() { close(settled) })
	restore = sync.OnceFunc(restore)
	refused := func(err error) {
		if err != nil {
			restore()
		}
		settle()
	}
	// The turn's calls raise cards from origin. A prompt refused because
	// a turn runs gives the running turn its origin back.
	m.mu.Lock()
	previous := m.origin
	m.origin = origin
	m.mu.Unlock()
	defer func() {
		if !dispatched {
			restore()
			settle()
			m.mu.Lock()
			m.origin, m.sentOn = previous, nil
			m.mu.Unlock()
		}
	}()
	m.sending(live)
	started, err := promptLive(ctx, live, text, view, notes, refused)
	if errors.Is(err, acphost.ErrPromptUnsent) {
		// The adapter died after ensure saw it alive and before the prompt
		// left: once its session has ended, start a new one and send there.
		select {
		case <-live.ended:
		case <-ctx.Done():
			return false, fmt.Errorf("assistant: wait for the ended session: %w", ctx.Err())
		}
		if live, err = s.ready(ctx, m); err != nil {
			return false, err
		}
		m.sending(live)
		started, err = promptLive(ctx, live, text, view, notes, refused)
	}
	switch {
	case err == nil && !started:
		return false, ErrTurnRunning
	case err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded):
		return false, err
	}
	// Only a prompt dispatched now holds its view: one refused, or a retry
	// of one sent earlier, must not replace a newer view. A caller that left
	// while waiting for the agent's acceptance may have started the turn, so
	// its view and key are kept all the same.
	m.holdView(view, viewFromPrompt, time.Now())
	if saveErr := s.cfg.Store.AddAssistantPromptKey(context.WithoutCancel(ctx), m.id, row.Generation, key); saveErr != nil {
		return true, errors.Join(err, fmt.Errorf("assistant: %w", saveErr))
	}
	if s.cfg.WakeReads != nil {
		if markErr := s.cfg.WakeReads.MarkAssistantFirstPrompt(context.WithoutCancel(ctx), m.id, time.Now()); markErr != nil {
			markErr = fmt.Errorf("assistant: record the first prompt: %w", markErr)
			if s.cfg.Sandbox || s.cfg.Wake {
				return true, errors.Join(err, markErr)
			}
			slog.Warn("assistant: prompt sent", "member", m.id, "error", markErr)
		}
	}
	return true, err
}

// ready returns m's adapter with the member's model applied, starting a new
// one when the choice needs it. The caller holds m.op.
func (s *Service) ready(ctx context.Context, m *member) (*session, error) {
	live, err := s.ensureLocked(ctx, m, "")
	if err != nil {
		return nil, err
	}
	if err = s.applyModel(ctx, m, live); errors.Is(err, errModelReopen) {
		if err = s.stop(ctx, m); err != nil {
			return nil, err
		}
		if live, err = s.ensureLocked(ctx, m, ""); err != nil {
			return nil, err
		}
		err = s.applyModel(ctx, m, live)
	}
	if err != nil {
		return nil, err
	}
	return live, nil
}

func promptLive(ctx context.Context, live *session, text string, view *protocol.AssistantViewContext, notes []acp.ContentBlock,
	delivered func(error)) (bool, error) {
	blocks, err := promptBlocks(text, view, live.acp.Info().PromptEmbedded)
	if err != nil {
		return false, err
	}
	return live.acp.PromptIdle(ctx, append(blocks, notes...), delivered)
}

// waitForNotes waits, outside the member's lock so a reset is not held up by
// a silent agent, for the last prompt's preference notes to settle, or for the
// conversation to be discarded.
func (m *member) waitForNotes(ctx, conv context.Context) error {
	m.mu.Lock()
	wait := m.notesSettled
	m.mu.Unlock()
	if wait == nil {
		return nil
	}
	select {
	case <-wait:
	case <-conv.Done():
	case <-ctx.Done():
		return fmt.Errorf("assistant: wait for the last prompt's answer: %w", ctx.Err())
	}
	return nil
}

func (m *member) begin(key string) (*attempt, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.attempts[key]; a != nil {
		return a, false
	}
	a := &attempt{done: make(chan struct{})}
	m.attempts[key] = a
	return a, true
}

// finish records a's result. A failed key is forgotten, so the caller can
// retry it. A reset in between has already dropped a.
func (m *member) finish(key string, a *attempt, entry Entry, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.entry, a.err = entry, err
	close(a.done)
	if m.attempts[key] != a {
		return
	}
	if err != nil {
		delete(m.attempts, key)
		return
	}
	if m.done = append(m.done, key); len(m.done) > maxKeys {
		delete(m.attempts, m.done[0])
		m.done = m.done[1:]
	}
}

// forget drops a as key's attempt, so the key starts a new one.
func (m *member) forget(key string, a *attempt) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attempts[key] == a {
		delete(m.attempts, key)
	}
}

// turn is the origin and queue entry of the turn running. A call made while
// no turn's origin is set is unattended: the origin is empty and grants
// nothing.
func (m *member) turn() (Origin, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running == "" || m.origin.Door == "" {
		return Origin{}, ""
	}
	return m.origin, m.running
}

func (s *Service) liveSession(id domain.MemberID) (*acphost.Session, error) {
	live := s.member(id).live()
	if live == nil {
		return nil, ErrNotRunning
	}
	return live.acp, nil
}

// Cancel stops the member's running turn, or the one-off that runs.
func (s *Service) Cancel(ctx context.Context, id domain.MemberID) error {
	m := s.member(id)
	m.mu.Lock()
	oneOff := m.oneOff
	m.mu.Unlock()
	if oneOff != nil {
		oneOff.stop(errOneOffStopped)
		return nil
	}
	sess, err := s.liveSession(id)
	if err != nil {
		return err
	}
	// Only the stopped turn's waits end: the next queued turn may start
	// before Cancel returns.
	turn := m.turnNow()
	err = sess.Cancel(ctx)
	m.confirms.release(turn)
	return err
}

func (s *Service) Answer(id domain.MemberID, requestID, optionID string, values map[string]any) error {
	sess, err := s.liveSession(id)
	if err != nil {
		return err
	}
	return sess.Answer(requestID, optionID, values)
}

type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tail) suffix() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := strings.TrimSpace(string(t.b)); s != "" {
		return "; stderr: " + s
	}
	return ""
}
