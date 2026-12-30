// Package acphost hosts one Agent Client Protocol (ACP) session per run. The
// server is the agent process's only ACP client; viewers read its item log.
package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ErrClosed is returned once the agent connection has ended.
var ErrClosed = errors.New("acphost: agent connection closed")

// ErrPromptUnsent is ErrClosed for a prompt refused before any of it reached
// the agent, so sending it on a new session cannot repeat it.
var ErrPromptUnsent = fmt.Errorf("%w; the prompt was not sent", ErrClosed)

// ErrPromptUnaccepted is ErrClosed for a prompt whose turn started, so it
// was written or being written, before the agent accepted it.
var ErrPromptUnaccepted = fmt.Errorf("%w before the agent accepted the prompt; the agent may have it", ErrClosed)

// ErrUnsupportedImage means the agent does not accept image prompts; no input
// was sent or queued.
var ErrUnsupportedImage = errors.New("acphost: agent does not support image prompts")

// ErrNotQueued means no prompt with the tag waits for a turn to end: the
// agent already took it, or it was settled otherwise. Nothing was sent.
var ErrNotQueued = errors.New("acphost: the message is no longer queued behind the turn")

// ErrNotTaken is a tagged prompt that Config.Take or Config.GiveBack did not
// let through: none of it was written to the agent.
var ErrNotTaken = fmt.Errorf("acphost: %w: the server did not hand the message to the agent", domain.ErrPromptNotSent)

// RestoreError is why the agent did not restore the session Start was given.
// No other session was started in its place.
type RestoreError struct {
	SessionID string
	Err       error
}

func (e *RestoreError) Error() string {
	return fmt.Sprintf("restore conversation %s: %v", e.SessionID, e.Err)
}

func (e *RestoreError) Unwrap() error { return e.Err }

// ErrNoSteering means the agent cannot add input to a running turn; the
// prompt stays queued.
var ErrNoSteering = errors.New("acphost: the agent does not support adding a message to its running turn; the message stays queued until the turn ends")

// ErrRequestOpen means the agent waits for an answer to its request: Claude's
// adapter would hold a steer past the answer, and oh-my-pi cancel the request
// for it. The prompt joins the turn once the request is answered.
var ErrRequestOpen = errors.New("acphost: the agent is waiting for an answer to its request; the message joins the turn once that is answered")

var ErrReplyImageWrite = errors.New("store reply image")

const subscriberBuffer = 1024

// titleLookupPages bounds how far one title lookup follows session/list: every
// run of a member keeps its sessions under the same working directory.
const titleLookupPages = 10

// Config describes the session to host.
type Config struct {
	DurableHistory bool
	LogPath        string
	// SaveImage stores a base64 image from an agent reply outside the log.
	SaveImage func(string) (Content, error)
	// Cwd is the agent's working directory inside its container.
	Cwd string
	// MCPServers is sent on session/new, session/resume and session/load.
	MCPServers []acp.McpServer
	// SessionID is the agent session to restore; empty starts a new one.
	// Start fails with a RestoreError when the agent does not restore it.
	// An agent that declared neither session/resume nor session/load at
	// initialize restores none: it is not asked, and a new session starts.
	SessionID string
	// AgentChange starts a new epoch even if the previous agent took no turns.
	AgentChange *AgentChange
	// ReplaceLost starts a new session where Start would fail with a
	// RestoreError.
	ReplaceLost bool
	Logger      *slog.Logger
	// AutoAllow answers unattended tool requests with a unique allow_once.
	// Other tool permission requests are rejected or cancelled.
	AutoAllow bool
	// AutoAnswer is asked about each new AutoAnswerable request when
	// AutoAllow is off. With ok, the request is answered allow_once and
	// recorded with the answer it returns. It must not say ok once
	// cancelled is closed: the turn was cancelled.
	AutoAnswer func(r Request, cancelled <-chan struct{}) (AutoAnswer, bool)
	// DenyTools names tools the session refuses: a permission request for
	// one is rejected, before AutoAllow and AutoAnswer, and a completed call
	// of one sets no wakeup. With it set, a request whose tool call names no
	// tool within childAnnounceWait is rejected too, so it suits only an
	// agent that names every tool call, as Claude's adapter does.
	DenyTools []string
	// DenyReason completes "<tool> is refused: ", the notice a refusal of
	// a DenyTools tool writes into the conversation.
	DenyReason string
	// SystemPrompt appends instructions on creation and restore, using
	// _meta.systemPrompt.append if the agent lacks ACP systemPrompt support.
	SystemPrompt string
	// ClaudeCode marks Claude's adapter: the session asks it for Claude
	// Code's background task frames, and takes agent output that arrives
	// with no prompt open for a turn the agent runs on its own.
	ClaudeCode bool
	// ClaudeOptions are sent as _meta.claudeCode.options when the session
	// is created or restored, for Claude's adapter to start Claude Code
	// with.
	ClaudeOptions map[string]any
	// QuestionRefusal, when set, answers each of Codex's request_user_input
	// questions with this text instead of asking a person.
	QuestionRefusal string
	// Title, when set, names each session, new or restored, with
	// session/set_title before its first prompt, so codex-acp runs no model
	// turn to title it.
	Title string
	// ChildUpdates marks opencode acp: the session asks it for its child
	// sessions' updates, holds the run while a child runs, and takes agent
	// output that arrives with no prompt open while it waits on one for a
	// turn the agent runs on its own.
	ChildUpdates bool
	// HiddenSubagents keeps the session from declaring subagent sessions,
	// for an agent whose child sessions Cloudfield does not read.
	HiddenSubagents bool
	// AgentCommand is the ACP server's executable. A terminal auth method's
	// args belong to it.
	AgentCommand string

	// Lost is asked once when the connection ends or stops taking input
	// without Close or Detach, before that end is recorded. True says the
	// agent may still run out of reach: the end is as silent as after
	// Detach, and the session that adopts the agent goes on with its turn.
	Lost func() bool

	// OnFirstProgress reports the first live agent work in this connection.
	OnFirstProgress func(time.Time)
	OnState         func(TurnState)
	// OnInputs reports the complete set of pending requests whenever it
	// changes and once a restored session opens; an empty set clears them.
	OnInputs func(pending []domain.RunInputRequest)
	// OnActivity reports the ACP tool kind the agent is using, "think" while
	// it thinks, at most once a second.
	OnActivity func(kind, target string)
	OnTitle    func(title string)
	// OnSpend reports the agent's running cost at each turn's end, and at
	// once for a report with no turn open or a new session.
	OnSpend func(Spend)
	// OnUsageCredits, when set, reports whether Claude Code spends the
	// account's usage credits, at each rate limit report it sends live.
	OnUsageCredits func(using bool)
	// OnPromptWritten, when set, is called once for each session/prompt
	// written to the agent, as soon as the write returns, with the turn the
	// prompt starts and the write's error.
	OnPromptWritten func(turn int64, err error)
	// OnMailWakeEnd reports a mail prompt's success or sign-in refusal,
	// even when the agent streamed an update before refusing.
	OnMailWakeEnd func(refused bool)
	// OnCleared reports a prompt that asks the agent to start a new
	// conversation under the same session ID, once it is sent, and after
	// one was steered into a running turn, at every later turn's end.
	OnCleared func()
	// Files, when set, records the checkout's files as a turn starts and
	// returns their git tree, empty for none. The agent is already at work:
	// ctx ends with its first tool call, which can change them, or the next
	// turn.
	Files func(ctx context.Context) string
	// OnTurnEnd reports the stop reason of every prompt turn, one cut off by
	// the connection's end included, before the state that follows it. A turn a queued prompt follows at once has no
	// state of its own.
	OnTurnEnd func(stop string)
	// Take, when set, records that the prompt sent with WithTag(tag) is
	// handed to the agent, right before each write of it to the agent; its
	// error, which wraps ErrNotTaken, stops the write. GiveBack has one the
	// agent did not get after all wait again, with the same error when it
	// may not. Both are called under the session's lock and must not wait
	// on the session. Confirm, called without that lock, records that the
	// agent accepted a prompt Take let through: it started a turn with it
	// or added it to the running one.
	Take, GiveBack func(tag string) error
	Confirm        func(tag string)
	// OnPart, when set, is called as each request that opens the session
	// returns, answered or not: initialize, then session_resume,
	// session_load or session_new as Start sends them.
	OnPart func(name string)
	// Cost is the running cost of session SessionID that the run was last
	// charged up to. A restored total below it counts from zero.
	Cost float64
	// TitleLookup, when positive, asks session/list for the session's title
	// that long after a turn starts while the agent has reported none. Claude
	// Code titles a session at its first prompt, but its adapter sends
	// session_info_update only when the turn ends.
	TitleLookup time.Duration
	// Adopt takes over the session an earlier server process opened through
	// the agent's keeper instead of initializing the agent and opening one.
	Adopt *Adoption
	// Hold makes Start return once the agent is initialized, with no
	// conversation: Open opens it.
	Hold bool
	// Initialized is what the agent answered the initialize of an earlier
	// server process, as its keeper reported it. The agent is not
	// initialized again.
	Initialized json.RawMessage
}

// TurnState is the session's execution state: working with reason "prompt"
// at every prompt start and "background" when the agent works with no prompt
// open, and idle with the stop reason once a turn ended and no background
// work is left. A restored session reports idle once it opens, with
// "interrupted" when the previous connection left work unfinished.
type TurnState struct {
	// RestoredStop describes an adopted idle turn without announcing its end again.
	RestoredStop string
	Working      bool
	Reason       string
	// Tasks counts the background tasks a background state waits for, and
	// Agents those of them that are subagents or workflows.
	Tasks  int
	Agents int
	// Autonomous says a background state's agent runs a turn of its own.
	Autonomous bool
	// Failed is the error a turn's prompt failed with while the agent stayed
	// connected.
	Failed error
	// Warning says what the session could not record for the member to see
	// since the last Prompt or autonomous turn started; a PromptIdle turn,
	// and the turn of a prompt queued before a state carried it, keeps it.
	Warning string
	// TurnStartedAt is when the turn the state belongs to started, before
	// its prompt reached the agent: the state's callback can run after the
	// agent already acted on the prompt.
	TurnStartedAt time.Time
	// Turn is the number of the last turn started when the state was set.
	Turn int64
	// Unrecorded is the first error recording an item of that turn.
	Unrecorded error
}

// Receipt says what happened to a prompt.
type Receipt struct {
	Outcome string `json:"outcome"`
	// Grace marks a prompt reported sent because the agent neither took
	// nor refused it within the grace a prompt that starts a turn waits.
	Grace bool `json:"-"`
}

const (
	// OutcomeSent: the prompt started a turn.
	OutcomeSent = "sent"
	// OutcomeQueued: a turn is running; the prompt starts the next one.
	OutcomeQueued = "queued"
	// OutcomeInjected: the agent added the prompt to the running turn.
	OutcomeInjected = "injected"
)

// State is a snapshot of the session for a viewer that just connected.
type State struct {
	// TurnInFlight is true while a prompt or an autonomous turn runs.
	TurnInFlight bool `json:"turn_in_flight"`
	// Background is true while the agent works with no prompt open: an
	// autonomous turn runs or tasks the run waits for are live.
	Background bool `json:"background,omitempty"`
	// Tasks are the live background tasks, as the latest background item
	// records them.
	Tasks []Task `json:"tasks,omitempty"`
	// Plan is the main agent's latest plan since the conversation began, as
	// the log records it.
	Plan          []PlanEntry     `json:"plan,omitempty"`
	Queued        int             `json:"queued"`
	Pending       []Request       `json:"pending"`
	LastActivity  time.Time       `json:"last_activity"`
	Mode          string          `json:"mode,omitempty"`
	ConfigOptions json.RawMessage `json:"config_options,omitempty"`
	Commands      json.RawMessage `json:"commands,omitempty"`
	Auth          json.RawMessage `json:"auth,omitempty"`
	Steering      bool            `json:"steering,omitempty"`
	PromptImages  bool            `json:"prompt_images"`
	AuthMethods   json.RawMessage `json:"auth_methods,omitempty"`
	AgentCommand  string          `json:"agent_command,omitempty"`
	Usage         *Usage          `json:"usage,omitempty"`
	// LastProgress is when the agent last did work in this connection, zero
	// before it did: a message, thought, tool call, plan, subagent,
	// compaction, background task progress or request. Cloudfield's own calls,
	// a session/load replay and mode, command and usage updates are not
	// work.
	LastProgress time.Time `json:"last_progress,omitzero"`
	OpenedAt     time.Time `json:"opened_at"`
	// TurnStartedAt is when the latest prompt or autonomous turn started.
	TurnStartedAt time.Time `json:"turn_started_at,omitzero"`
	// ToolsOpen is true while a tool call of the turn is pending or running,
	// Compacting while the agent compacts its context.
	ToolsOpen  bool `json:"tools_open,omitempty"`
	Compacting bool `json:"compacting,omitempty"`
	// Closed is true once the agent connection ended or its input broke.
	Closed bool `json:"-"`
	// Turn is the number of the last turn started.
	Turn int64 `json:"-"`
	// SubagentWorking is true while a subagent's latest output is younger
	// than the quiet time that ends an autonomous turn, or than the time a
	// silent open tool call is given while one of a subagent's is open.
	SubagentWorking bool `json:"-"`
	// WakeupPending is true while a wakeup the agent set with ScheduleWakeup
	// or CronCreate has yet to fire.
	WakeupPending bool `json:"-"`
}

// promptAcceptGrace is how long a prompt that starts a turn waits for the
// agent to refuse it before it counts as sent. An agent that is working
// streams an update well within it.
const promptAcceptGrace = 1500 * time.Millisecond

func (s *Session) closingLocked() bool {
	return s.closed || s.hostClosed || s.detached || s.conn.closed() || s.conn.inputBroken()
}

// Session ties an agent connection to its item log and viewers.
type Session struct {
	cfg    Config
	conn   *Conn
	log    *Log
	logger *slog.Logger
	notify *serialQueue
	ctx    context.Context
	stop   context.CancelFunc
	done   chan struct{}

	mu sync.Mutex
	// Serialize option RPCs without holding mu, which inbound updates need
	// before the SDK can finish the corresponding response.
	optionMu   sync.Mutex
	options    optionCatalog
	proj       *projector
	turn       int64
	turnActive bool
	// stopFiles ends the latest Config.Files.
	stopFiles context.CancelFunc
	starting  *turnAck
	queue     []queuedPrompt
	// steeringWaiting says steerWaitingLocked's goroutine runs: a later steer
	// joins its line rather than pass it.
	steeringWaiting bool
	subs            map[chan Item]struct{}
	closed          bool
	hostClosed      bool
	// detached ends the session without recording its end: the agent keeps
	// the turn, and the next server process adopts it. silent is set once
	// a detached connection ended and what it delivered is recorded, and
	// stops every item and callback after.
	detached, silent bool
	// lost is set when Config.Lost said so, which lostOnce asks.
	lost     bool
	lostOnce sync.Once
	state    State
	actAt    time.Time
	actNext  *[2]string
	actTimer *time.Timer
	// prompted is the latest prompt's text as the agent got it, with
	// whitespace collapsed; message is that prompt as the member wrote it.
	prompted string
	message  UserMessage
	spend    Spend
	spendDue bool
	// openSeq is the log's last item when the session opened.
	openSeq int64
	// steeredReset reports a new conversation at every later turn's end of
	// this opening: the agent may apply a steered reset once the running
	// turn's tool calls return, or put it into the turn after.
	steeredReset bool

	// autonomous is a turn the agent runs with no prompt from the host;
	// resulted says the agent reported its result, origin what started it.
	autonomous  bool
	resulted    bool
	origin      string
	tasks       map[string]*liveTask
	loggedTasks []Task
	loggedOwed  bool
	// taskCalls holds the last snapshot of each tool call whose task runs;
	// endedTasks the status of tasks that ended before their tool call
	// arrived, oldest first in endedOrder. workflows holds the progress of
	// workflow tasks that run, or ended before their tool call arrived.
	taskCalls  map[string]ToolCall
	workflows  map[string]*workflowState
	wakeups    agentWakeups
	denied     map[string]bool
	updated    chan struct{} // closed and replaced at each update while denied is set
	endedTasks map[string]string
	endedOrder []string
	lastUpdate time.Time
	progressAt time.Time
	subagentAt time.Time
	// adoptedTurn marks an autonomous turn adopted while open: the tool
	// calls it waits on are not known, so every update counts as its own.
	adoptedTurn bool
	openedAt    time.Time
	turnAt      time.Time
	compacting  bool
	// quietAt is when the armed check of the autonomous turn's quiet fires.
	quietAt time.Time
	// owedUntil bounds the wait for the turn reporting back on a task the
	// run waited for; endedInTurn says such a task ended during a turn.
	owedUntil   time.Time
	endedInTurn bool
	// reported is the latest state OnState got; idleStop is the stop reason
	// idle reports once background work drains. holdIdle keeps a failed
	// turn's idle until the agent works again.
	reported TurnState
	idleStop string
	holdIdle bool
	// warning is what each state reports as TurnState.Warning; warnings
	// counts the warnings set, and shown the count a state last carried,
	// which a queued prompt is told apart by.
	warning         string
	warnings, shown int
	// unrecorded is TurnState.Unrecorded for the turn running.
	unrecorded error
	// Keeper acknowledgements are cumulative across turns. Once an append
	// fails, no later marker may discard the missing frame.
	historyErr error
	// answers counts session/prompt answers the answer barrier passed,
	// ended the turns whose end is recorded; turnEnded signals ended
	// changing.
	answers, ended int64
	turnEnded      *sync.Cond
}

// Start initializes the agent over r and w, restores or creates its session
// and returns once the session is ready. On error it closes w.
func Start(ctx context.Context, r io.Reader, w io.WriteCloser, cfg Config) (*Session, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	log, err := OpenLogWithDurability(cfg.LogPath, cfg.DurableHistory)
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	denied := make(map[string]bool, len(cfg.DenyTools))
	for _, name := range cfg.DenyTools {
		denied[name] = true
	}
	s := &Session{
		cfg:        cfg,
		log:        log,
		logger:     cfg.Logger,
		notify:     newSerialQueue(),
		done:       make(chan struct{}),
		subs:       make(map[chan Item]struct{}),
		tasks:      make(map[string]*liveTask),
		taskCalls:  make(map[string]ToolCall),
		workflows:  make(map[string]*workflowState),
		endedTasks: make(map[string]string),
		wakeups:    newAgentWakeups(denied),
		denied:     denied,
		updated:    make(chan struct{}),
		spend:      Spend{Total: cfg.Cost},
		openedAt:   time.Now(),
	}
	s.turnEnded = sync.NewCond(&s.mu)
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.proj = newProjector(s.projectLocked, s.armFlush, s.activityLocked)
	if cfg.SaveImage != nil {
		s.proj.saveImage = func(data string) Content {
			ref, err := cfg.SaveImage(data)
			if err != nil {
				s.logger.Warn("could not save agent image", "error", err)
				// Report the reason without a server-side storage path.
				var pathErr *fs.PathError
				if cfg.DurableHistory && (errors.As(err, &pathErr) || errors.Is(err, ErrReplyImageWrite)) {
					if s.historyErr == nil {
						s.historyErr = ErrReplyImageWrite
					}
					if s.unrecorded == nil {
						s.unrecorded = ErrReplyImageWrite
					}
				}
				if errors.As(err, &pathErr) {
					err = pathErr.Err
				}
				return Content{Type: "image", Text: err.Error()}
			}
			return ref
		}
	}
	// An adapter an earlier server opened may not send assistant frames.
	s.proj.framed = cfg.ClaudeCode && cfg.Adopt == nil
	go s.notify.run()

	last, _, openTurn := log.state()
	s.turn, s.openSeq = last.Turn, last.Seq
	s.state.Plan = lastPlan(log)
	// The agent's next update is compared with the plan the state shows.
	s.proj.plans[""] = s.state.Plan
	adopt := cfg.Adopt
	if openTurn && adopt == nil {
		s.mu.Lock()
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: "The agent connection ended before the turn finished."}})
		if LastItem(log, KindTurnStart).Autonomous {
			s.emitLocked(Item{Kind: KindTurnEnd, StopReason: "interrupted"})
		} else {
			s.promptTurnEndedLocked("interrupted")
		}
		s.mu.Unlock()
	}
	if cfg.ClaudeCode {
		running, err := RunningTaskCalls(log)
		if err != nil {
			_ = w.Close()
			s.stop()
			s.notify.close(nil)
			return nil, errors.Join(fmt.Errorf("acphost: scan running tasks: %w", err), log.Close())
		}
		wakeups, err := scanAgentWakeups(log, denied)
		if err != nil {
			_ = w.Close()
			s.stop()
			s.notify.close(nil)
			return nil, errors.Join(fmt.Errorf("acphost: scan the agent's wakeups: %w", err), log.Close())
		}
		s.mu.Lock()
		s.wakeups = wakeups
		for _, it := range running {
			s.taskCalls[it.ToolCall.Task.ID] = *it.ToolCall
			if adopt == nil {
				s.taskEndedLocked(it.ToolCall.Task.ID, "stopped")
			}
		}
		s.mu.Unlock()
	}
	if cfg.ClaudeCode || cfg.ChildUpdates {
		s.mu.Lock()
		if adopt != nil {
			s.adoptTasksLocked(LastItem(log, KindBackground))
		} else {
			s.interruptTasksLocked(LastItem(log, KindBackground))
		}
		s.mu.Unlock()
	}

	var adopted chan struct{}
	if adopt != nil {
		// The keeper replays the agent's output at once; it waits for the
		// adopted session's id, the agent's info and the pending request ids.
		adopted = make(chan struct{})
		r = gatedReader{open: adopted, r: r}
	}
	s.conn = newConn(r, w, s, cfg.Logger)
	s.conn.autoAllow = cfg.AutoAllow
	s.conn.autoAnswer = cfg.AutoAnswer
	// With subagent sessions, Claude's adapter withholds the Agent and Task
	// tool calls whose results background task tracking reads.
	s.conn.childSessions = !cfg.ClaudeCode && !cfg.HiddenSubagents
	s.conn.childUpdates = cfg.ChildUpdates
	s.conn.questionRefusal = cfg.QuestionRefusal
	s.conn.w.written = cfg.OnPromptWritten
	open := s.open
	if adopt != nil {
		open = func(context.Context) error {
			defer close(adopted)
			return s.adopt(openTurn)
		}
	}
	if err := open(ctx); err != nil {
		_ = w.Close()
		s.stop()
		s.notify.close(nil)
		return nil, errors.Join(err, log.Close())
	}
	if cfg.SessionID != "" && adopt == nil {
		// The connection that held the restored session's turn and
		// requests may have ended without reporting their end.
		s.mu.Lock()
		s.inputsLocked()
		reason := ""
		if last.Kind != KindUnwind && Interrupted(log) {
			reason = "interrupted"
		}
		s.stateLocked(TurnState{Reason: reason})
		s.mu.Unlock()
	}
	go s.watch()
	return s, nil
}

func (s *Session) open(ctx context.Context) error {
	var err error
	if len(s.cfg.Initialized) > 0 {
		var init initializeResult
		if err = json.Unmarshal(s.cfg.Initialized, &init); err == nil {
			err = s.conn.setInfo(init)
		}
		if err != nil {
			err = fmt.Errorf("acphost: take up the agent's initialize result: %w", err)
		}
	} else {
		err = s.conn.initialize(ctx)
		s.part("initialize")
	}
	if err != nil || s.cfg.Hold {
		return err
	}
	return s.openConversation(ctx)
}

func (s *Session) sessionRequest() sessionRequest {
	req := sessionRequest{NewSessionRequest: acp.NewSessionRequest{Cwd: s.cfg.Cwd, McpServers: nonNil(s.cfg.MCPServers)}}
	if prompt := s.cfg.SystemPrompt; prompt != "" {
		if s.conn.info.SystemPrompt {
			req.SystemPrompt = map[string]any{"mode": "append", "content": []acp.ContentBlock{acp.TextBlock(prompt)}}
		} else {
			req.Meta = map[string]any{"systemPrompt": map[string]any{"append": prompt}}
		}
	}
	if !s.cfg.ClaudeCode && s.cfg.ClaudeOptions == nil {
		return req
	}
	claude := map[string]any{}
	options := maps.Clone(s.cfg.ClaudeOptions)
	if s.cfg.ClaudeCode {
		// Claude's adapter forwards a subagent's text and thinking only when
		// asked; they arrive stamped with the subagent's parent link.
		claude["emitRawSDKMessages"] = claudeFrames
		if options == nil {
			options = map[string]any{}
		}
		options["forwardSubagentText"] = true
	}
	if options != nil {
		claude["options"] = options
	}
	if req.Meta == nil {
		req.Meta = map[string]any{}
	}
	req.Meta["claudeCode"] = claude
	return req
}

// Open opens the conversation of a session Start held back with Config.Hold,
// as Start opens any other, with the system prompt and MCP servers of now.
// The agent was told of no conversation before it. Nothing else uses the
// session meanwhile.
func (s *Session) Open(ctx context.Context, systemPrompt string, mcp []acp.McpServer, onPart func(name string)) error {
	s.cfg.SystemPrompt, s.cfg.MCPServers, s.cfg.OnPart = systemPrompt, mcp, onPart
	s.mu.Lock()
	s.openedAt = time.Now()
	s.mu.Unlock()
	return s.openConversation(ctx)
}

func (s *Session) openConversation(ctx context.Context) error {
	var err error
	info := s.conn.Info()
	req := s.sessionRequest()
	var res sessionResult
	var restoreErr error
	if id := s.cfg.SessionID; id != "" {
		req.SessionID = id
		restoreErr = errors.New("acphost: the agent supports neither session/resume nor session/load")
		if info.Resume {
			res, restoreErr = s.conn.resumeSession(ctx, req)
			s.part("session_resume")
		}
		if restoreErr != nil && info.LoadSession {
			res, restoreErr = s.conn.loadSession(ctx, req)
			s.part("session_load")
		}
		if restoreErr != nil && (info.Resume || info.LoadSession) && !s.cfg.ReplaceLost {
			return &RestoreError{SessionID: id, Err: restoreErr}
		}
	}
	if s.cfg.SessionID == "" || restoreErr != nil {
		req.SessionID = ""
		res, err = s.conn.newSession(ctx, req)
		s.part("session_new")
		if err != nil {
			return errors.Join(restoreErr, err)
		}
	}
	if s.cfg.Title != "" {
		if _, err = call[json.RawMessage](s.conn, ctx, methodSessionSetTitle, map[string]string{"sessionId": res.SessionID, "title": s.cfg.Title}); err != nil {
			return errors.Join(restoreErr, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.AgentChange != nil {
		// The switch commits its zero baseline with the new conversation.
		// A failed switch must not zero the previous agent's running cost.
		s.spend, s.spendDue = Spend{}, false
	} else if s.cfg.SessionID == "" || restoreErr != nil {
		s.spend, s.spendDue = Spend{FromZero: true}, true
		s.reportSpendLocked()
	}
	// A session that follows another's turns opens a new epoch: what the
	// log records before it is not the new conversation's.
	if s.cfg.AgentChange != nil || restoreErr != nil || s.cfg.SessionID == "" && s.log.TurnStartSeq() != 0 {
		s.emitLocked(Item{Kind: KindReset, AgentChange: s.cfg.AgentChange})
		if s.cfg.AgentChange != nil && s.unrecorded != nil {
			return fmt.Errorf("record the agent change: %w", s.unrecorded)
		}
	}
	if restoreErr != nil {
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{
			Severity:    "warning",
			Title:       "Started a new agent conversation",
			Description: fmt.Sprintf("Conversation %s could not be restored: %v", s.cfg.SessionID, restoreErr),
		}})
	}
	s.proj.omp = info.Name == "omp"
	s.sessionOptionsLocked(res)
	return nil
}

func (s *Session) part(name string) {
	if s.cfg.OnPart != nil {
		s.cfg.OnPart(name)
	}
}

// sessionOptionsLocked takes the agent's models, modes and options from its
// session/new, session/resume or session/load result.
func (s *Session) sessionOptionsLocked(res sessionResult) {
	s.seedOptionsLocked(res)
	s.publishOptionsLocked()
}

// seedOptionsLocked takes the option catalog from a session result without
// recording it.
func (s *Session) seedOptionsLocked(res sessionResult) {
	s.options.model = legacyOptions(res.Models, "availableModels", "modelId", "currentModelId")
	s.options.mode = legacyOptions(res.Modes, "availableModes", "id", "currentModeId")
	// Resume/load may have already delivered config updates. If the response
	// omits configOptions, retain those rather than resetting their selections
	// to the legacy current IDs.
	options := res.ConfigOptions
	if !present(options) {
		options = s.options.native
	}
	if s.options.mode.current == "" {
		s.options.mode.current = s.state.Mode
	}
	s.options.replace(options)
}

// SessionID is the agent session id to store for a later restore.
func (s *Session) SessionID() string { return s.conn.SessionID() }

func (s *Session) Info() AgentInfo { return s.conn.Info() }

func (s *Session) Log() *Log { return s.log }

// TurnStop is the stop reason the prompt turn numbered turn of this opening
// of the session ended with; see turnStop.
func (s *Session) TurnStop(turn int64) (reason string, ok bool) {
	return turnStop(s.log, s.openSeq, turn)
}

// Done is closed once the agent connection ended, everything the agent sent
// and the interruption (if any) are recorded, and every callback has run.
func (s *Session) Done() <-chan struct{} { return s.done }

// Close closes the agent's stdin. The adapter exits on EOF; Done follows
// once its output ends.
func (s *Session) Close() error {
	s.mu.Lock()
	s.hostClosed = true
	s.mu.Unlock()
	return s.conn.Close()
}

// CloseIdle has an idle session take no more prompts and reports whether it
// did: not while a turn runs or a prompt waits for one. Close follows.
func (s *Session) CloseIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnActive || s.autonomous || len(s.queue) > 0 || s.closingLocked() {
		return false
	}
	s.hostClosed = true
	return true
}

// Cancel stops the running turn and answers every pending request
// cancelled. Queued prompts still run afterwards. With no prompt open it ends
// the autonomous turn and stops waiting for background tasks' follow-up.
func (s *Session) Cancel(ctx context.Context) error {
	s.mu.Lock()
	for i := range s.queue {
		s.queue[i].steer = false
	}
	s.mu.Unlock()
	err := s.conn.cancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelBackgroundLocked()
	return err
}

// Answer resolves a pending request with one of its option ids. Content is
// the form answer for an accepted question and nil otherwise.
// Replayed is closed once an adopted session's unanswered requests can be
// answered again: the keeper has sent each one again, Adoption.ReplayWait
// ran out, or they were cancelled. It is closed from the start for a
// session that was not adopted.
func (s *Session) Replayed() <-chan struct{} { return s.conn.replayDone() }

// WaitsOnRequests reports a turn whose every pending or running tool call
// waits on a person's answer to its own request.
func (s *Session) WaitsOnRequests() bool {
	asked := map[string]bool{}
	for _, r := range s.conn.pendingRequests() {
		asked[r.ToolCallID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(asked) > 0 && !s.proj.toolsOpen(asked)
}

func (s *Session) Answer(requestID, optionID string, content map[string]any) error {
	return s.conn.answer(requestID, optionID, content)
}

// Notice records a notice item. It returns ErrClosed once the session is
// closed, and the log's error when the item was not recorded.
func (s *Session) Notice(severity, title, description string) error {
	return s.Record(Notice{Severity: severity, Title: title, Description: description})
}

func (s *Session) notice(n Notice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.recordLocked(n)
	if err != nil {
		// Members read the warning; a path names the server's directories.
		shown := err.Error()
		if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
			shown = pathErr.Err.Error()
		}
		s.warning = "Codex dismissed questions that could not be recorded for you to see: " + shown
		s.warnings++
	}
	return err
}

// Record writes n as a notice item of the current turn.
func (s *Session) Record(n Notice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recordLocked(n)
}

// NoticeQueued records n, once, for the prompt queued under tag, and reports
// whether it did: not for a prompt no longer queued or already noticed.
func (s *Session) NoticeQueued(tag string, n Notice) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.queue, func(q queuedPrompt) bool { return q.tag == tag })
	if tag == "" || i < 0 || s.queue[i].noticed || s.closingLocked() {
		return false, nil
	}
	if err := s.recordLocked(n); err != nil {
		return false, err
	}
	s.queue[i].noticed = true
	return true, nil
}

// RecordScreen writes sc as a screen item of the current turn and returns
// its sequence number.
func (s *Session) RecordScreen(sc protocol.Screen) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.silent {
		return 0, ErrClosed
	}
	it := Item{Kind: KindScreen, Screen: &sc, Turn: s.turn}
	if err := s.appendHistoryLocked(&it); err != nil {
		return 0, fmt.Errorf("acphost: record screen: %w", err)
	}
	s.fanoutLocked(it)
	return it.Seq, nil
}

func (s *Session) recordLocked(n Notice) error {
	if s.closed || s.silent {
		return ErrClosed
	}
	it := Item{Kind: KindNotice, Notice: &n, Turn: s.turn}
	if err := s.appendHistoryLocked(&it); err != nil {
		return fmt.Errorf("acphost: record notice: %w", err)
	}
	s.fanoutLocked(it)
	return nil
}

func (s *Session) ListSessions(ctx context.Context, cwd, cursor string) ([]SessionSummary, string, error) {
	return s.conn.listSessions(ctx, cwd, cursor)
}

// Turn is the number of the last turn started; the next prompt or
// autonomous turn takes a higher one.
func (s *Session) Turn() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.TurnInFlight = s.turnActive || s.autonomous
	st.Background = s.backgroundLocked()
	st.Tasks = s.loggedTasks
	st.Queued = len(s.queue)
	st.Pending = s.conn.pendingRequests()
	st.LastActivity = s.conn.LastActivity()
	st.LastProgress, st.OpenedAt, st.TurnStartedAt = s.progressAt, s.openedAt, s.turnAt
	st.ToolsOpen, st.Compacting = s.proj.toolsOpen(nil), s.compacting
	st.Closed = s.closingLocked()
	st.Turn = s.turn
	quiet := time.Since(s.subagentAt)
	st.SubagentWorking = quiet < autonomousQuiet || quiet < autonomousStale && s.proj.subagentToolOpen()
	st.WakeupPending = s.wakeups.pending(time.Now())
	info := s.conn.Info()
	st.Steering, st.AuthMethods = info.Steering, info.AuthMethods
	st.PromptImages = info.PromptImages
	st.AgentCommand = s.cfg.AgentCommand
	return st
}

// ReplayWindow is the most items a subscribe replays; older items are paged
// with run.acp.history.
const ReplayWindow = 200

// ReplayStart is the cursor a subscribe replays from: afterSeq, or the start
// of the newest ReplayWindow items when afterSeq is older than that.
func ReplayStart(afterSeq, last int64) int64 { return max(afterSeq, last-ReplayWindow) }

// Subscribe returns the items after ReplayStart(afterSeq) and a channel of
// every item appended from then on, with no gap between the two. A subscriber that
// falls more than subscriberBuffer items behind has its channel closed and
// resubscribes from its last seq. The channel is closed when the session
// ends or cancel is called.
func (s *Session) Subscribe(afterSeq int64) (SubscriptionReplay, <-chan Item, func(), error) {
	// Capture the replay before releasing mu, so appends cannot leave a gap
	// between the history boundary and registration for live delivery.
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return SubscriptionReplay{}, nil, nil, ErrClosed
	}
	replay, read := s.log.beginReplay(afterSeq)
	ch := make(chan Item, subscriberBuffer)
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	cancel := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
	}
	var err error
	replay.Items, err = read.items()
	if err != nil {
		cancel()
		return SubscriptionReplay{}, nil, nil, err
	}
	return replay, ch, cancel, nil
}

func (s *Session) emitLocked(it Item) {
	if s.closed || s.silent {
		return
	}
	switch it.Kind {
	case KindModeChange:
		s.state.Mode = it.Mode
		s.options.setCurrent("mode", it.Mode)
		s.emitOptionsLocked()
	case KindConfigOptions:
		s.state.ConfigOptions = it.ConfigOptions
	case KindCommands:
		s.state.Commands = it.Commands
	case KindAuthStatus:
		s.state.Auth = it.Auth
	case KindUsage:
		s.state.Usage = it.Usage
		// Claude Code reports a zero total for a crashed turn and then
		// continues from the total its transcript saved. A lower total counts
		// from zero after a reset the session did not see, so the total before
		// it is reported first.
		if u := it.Usage; u.Cost != nil && *u.Cost > 0 && u.Currency == "USD" {
			if *u.Cost < s.spend.Total {
				s.reportSpendLocked()
				s.spend.FromZero = true
			}
			s.spend.Total, s.spendDue = *u.Cost, true
			if !s.turnActive && !s.autonomous {
				s.reportSpendLocked()
			}
		}
	case KindTurnStart:
		s.stopFilesLocked()
	case KindTurnEnd:
		s.reportSpendLocked()
	case KindSessionInfo:
		if s.cfg.OnTitle != nil {
			s.callback(func() { s.cfg.OnTitle(it.Title) })
		}
	case KindToolCall:
		s.stopFilesLocked()
		s.trackTaskCallLocked(&it)
		s.wakeups.note(it.ToolCall, time.Now())
	}
	it.Turn = s.turn
	s.appendLocked(it)
}

func (s *Session) appendHistoryLocked(it *Item) error {
	err := s.log.Append(it)
	// Replaying an unencodable frame cannot make it fit. Record the gap
	// itself so the keeper can advance past it after a successful sync.
	if s.cfg.DurableHistory && errors.Is(err, errItemPayload) {
		s.logger.Warn("acphost: truncated conversation item", "kind", it.Kind, "error", err)
		*it = Item{Turn: it.Turn, Kind: KindNotice, Truncated: true, Notice: &Notice{
			Severity: "warning", Title: "A conversation item could not be recorded in full",
		}}
		err = s.log.Append(it)
	}
	if err != nil && s.cfg.DurableHistory && s.historyErr == nil {
		s.historyErr = err
	}
	return err
}

func (s *Session) appendLocked(it Item) {
	if err := s.appendHistoryLocked(&it); err != nil {
		s.logger.Error("acphost: item not recorded", "kind", it.Kind, "err", err)
		if s.unrecorded == nil {
			s.unrecorded = err
		}
		return
	}
	switch {
	case it.Kind == KindReset:
		s.state.Plan = nil
		delete(s.proj.plans, "")
	case it.Kind == KindPlan && it.PlanParentID == "":
		s.state.Plan = it.Plan
	}
	s.fanoutLocked(it)
}

func (s *Session) fanoutLocked(it Item) {
	for ch := range s.subs {
		select {
		case ch <- it:
		default:
			delete(s.subs, ch)
			close(ch)
		}
	}
}

func (s *Session) armFlush() { time.AfterFunc(textFlushInterval, func() { s.flushText() }) }

func (s *Session) flushText() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proj.flushText()
	return s.historyErr == nil
}

func (s *Session) activityLocked(kind, target string) {
	if s.cfg.OnActivity == nil {
		return
	}
	now := time.Now()
	if wait := s.actAt.Add(time.Second).Sub(now); wait > 0 {
		s.actNext = &[2]string{kind, target}
		if s.actTimer == nil {
			s.actTimer = time.AfterFunc(wait, s.flushActivity)
		}
		return
	}
	s.actAt = now
	s.callback(func() { s.cfg.OnActivity(kind, target) })
}

func (s *Session) flushActivity() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actTimer = nil
	if next := s.actNext; next != nil && !s.closed {
		s.actNext = nil
		s.actAt = time.Now()
		s.callback(func() { s.cfg.OnActivity(next[0], next[1]) })
	}
}

// callback runs f after every earlier callback, outside the session lock.
func (s *Session) callback(f func()) {
	if !s.silent {
		s.notify.push(f)
	}
}

func (s *Session) inputsLocked() {
	if s.closed || s.cfg.OnInputs == nil {
		return
	}
	pending := s.conn.pendingRequests()
	inputs := make([]domain.RunInputRequest, len(pending))
	for i, r := range pending {
		in := domain.RunInputRequest{ID: r.ID, SessionID: s.conn.SessionID(), Kind: "question"}
		if r.Kind == RequestPermission {
			in.Kind = "permission"
		}
		inputs[i] = in
	}
	s.callback(func() { s.cfg.OnInputs(inputs) })
}

func (s *Session) update(parent string, raw json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updateLocked(parent, raw)
}

func (s *Session) progressLocked() {
	at := time.Now()
	if first := s.cfg.OnFirstProgress; first != nil && s.progressAt.IsZero() {
		s.callback(func() { first(at) })
	}
	s.progressAt = at
}

func (s *Session) updateLocked(parent string, raw json.RawMessage) {
	var head updateHead
	_ = json.Unmarshal(raw, &head)
	// A background subagent streams while the main agent has not yet taken
	// the prompt.
	launch := head.Meta.ClaudeCode.ParentToolUseID
	// A later update of a subagent's tool call can omit the link. A new
	// call that reuses the ID is the main agent's.
	if launch == "" && head.Kind == "tool_call_update" {
		launch = s.proj.parentOf(head.ToolCallID)
	}
	main := parent == "" && launch == ""
	if main {
		s.acceptedLocked()
	}
	if main && head.opensTurn() {
		s.openAutonomousLocked()
	}
	if !s.conn.replaying.Load() {
		if head.progress() {
			s.progressLocked()
			if main {
				s.steerWaitingLocked()
			} else {
				s.subagentAt = s.progressAt
			}
		}
		if head.Kind == "compaction_update" {
			s.compacting = head.Status == "in_progress"
		}
		if limit := head.Meta.RateLimit; limit != nil && s.cfg.OnUsageCredits != nil {
			s.callback(func() { s.cfg.OnUsageCredits(limit.IsUsingOverage) })
		}
	}
	s.proj.update(parent, raw)
	if len(s.denied) > 0 {
		close(s.updated)
		s.updated = make(chan struct{})
	}
	// A background subagent's output is not the main agent working: it does
	// not keep an autonomous turn open.
	if main || s.adoptedTurn || s.proj.awaited(launch) {
		s.trackLocked(head)
	}
	s.settleLocked()
}

func (s *Session) authStatus(raw json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(Item{Kind: KindAuthStatus, Auth: raw})
}

// deniedTool returns why tool call toolCallID is refused, empty for a tool
// call of a tool not denied. The SDK runs each request on its own goroutine
// while notifications queue in order, so the tool call that names the tool
// may not be handled yet: it waits for the name, and refuses a call still
// unnamed after childAnnounceWait. It returns errRequestCancelled once
// cancelled is closed.
func (s *Session) deniedTool(ctx context.Context, toolCallID string, cancelled <-chan struct{}) (string, error) {
	if len(s.denied) == 0 {
		return "", nil
	}
	deadline := time.NewTimer(childAnnounceWait)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		name, updated := s.proj.toolName(toolCallID), s.updated
		s.mu.Unlock()
		if name != "" && !s.denied[name] {
			return "", nil
		}
		if name != "" {
			return name + " is refused: " + s.cfg.DenyReason, nil
		}
		select {
		case <-updated:
		case <-deadline.C:
			return fmt.Sprintf("A permission request is refused: its tool call %s named no tool within %s", toolCallID, childAnnounceWait), nil
		case <-cancelled:
			return "", errRequestCancelled
		case <-ctx.Done():
			return "", errRequestCancelled
		}
	}
}

func (s *Session) requestOpened(r Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Requests are not ordered with the answer barrier's notification.
	s.awaitTurnEndsLocked(s.conn.answers.Load())
	s.acceptedLocked()
	s.openAutonomousLocked()
	s.lastUpdate = time.Now()
	s.progressLocked()
	s.proj.flushText()
	s.emitLocked(Item{Kind: KindRequest, Request: &r})
	s.inputsLocked()
	s.settleLocked()
}

func (s *Session) requestClosed(r Request) {
	if r.Status == RequestCancelled {
		s.askLost()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.detached && r.Status == RequestCancelled {
		// The connection ended under it; the agent still waits for the
		// answer, which the next server process asks for.
		return
	}
	s.emitLocked(Item{Kind: KindRequest, Request: &r})
	s.inputsLocked()
	// The agent resumes only after this returns; its quiet wait starts now.
	s.lastUpdate = time.Now()
	s.progressLocked()
	s.settleLocked()
}

// askLost has the end of the connection taken as Detach's when Config.Lost
// says that the agent was only lost from sight.
func (s *Session) askLost() {
	if s.cfg.Lost == nil || !s.conn.closed() && !s.conn.inputBroken() {
		return
	}
	s.mu.Lock()
	known := s.hostClosed || s.detached || s.closed
	s.mu.Unlock()
	if known {
		return
	}
	s.lostOnce.Do(func() {
		if !s.cfg.Lost() {
			return
		}
		s.mu.Lock()
		s.detached, s.lost = true, true
		s.mu.Unlock()
	})
}

// Lost reports, once Done is closed, whether Config.Lost took the end of the
// connection for the loss of an agent that may still run.
func (s *Session) Lost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}

// WaitLost is Lost for a session whose connection may be ending: it waits
// for that end, or for ctx's, and is false at once for one that is not.
func (s *Session) WaitLost(ctx context.Context) bool {
	s.mu.Lock()
	closing := s.closingLocked()
	s.mu.Unlock()
	if !closing {
		return false
	}
	select {
	case <-s.done:
	case <-ctx.Done():
	}
	return s.Lost()
}

// watch records the end of the connection: an interrupted turn, cancelled
// requests, undelivered queued prompts, cleared inputs and an idle state.
func (s *Session) watch() {
	<-s.conn.Done()
	s.askLost()
	s.conn.delivered()
	s.mu.Lock()
	s.silent = s.detached
	s.mu.Unlock()
	s.stop()
	s.conn.drain()
	s.mu.Lock()
	if s.starting != nil {
		s.resolveLocked(s.starting, ErrPromptUnaccepted)
		s.starting = nil
	}
	for id := range s.taskCalls {
		s.taskEndedLocked(id, "stopped")
	}
	if held := s.heldTasksLocked(); len(held) > 0 {
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Background work interrupted", Description: "The agent connection closed while these background tasks ran: " + strings.Join(held, ", ")}})
	}
	s.interruptTasksLocked(Item{Tasks: s.loggedTasks, FollowUp: s.loggedOwed})
	if s.turnActive || s.autonomous {
		s.proj.endTurn()
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: "The agent connection closed before the turn finished."}})
		if s.turnActive {
			s.promptTurnEndedLocked("interrupted")
		} else {
			s.emitLocked(Item{Kind: KindTurnEnd, StopReason: "interrupted", Autonomous: true})
		}
	}
	if s.turnActive || s.backgroundLocked() {
		s.stateLocked(TurnState{Reason: "interrupted"})
	}
	s.turnActive, s.autonomous, s.compacting = false, false, false
	var unsent []queuedPrompt
	if !s.lost {
		// A lost session's are Detach's to return.
		unsent, s.queue = s.queue, nil
	}
	for _, queued := range unsent {
		if queued.delivered != nil {
			s.callback(func() { queued.delivered(ErrClosed) })
		}
		body, _ := cutTail(blocksText(queued.blocks), maxTextSegment)
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Message not delivered: agent connection closed", Description: body}})
	}
	if s.cfg.OnInputs != nil {
		s.callback(func() { s.cfg.OnInputs(nil) })
	}
	s.closed = true
	s.turnEnded.Broadcast()
	for ch := range s.subs {
		delete(s.subs, ch)
		close(ch)
	}
	if s.actTimer != nil {
		s.actTimer.Stop()
	}
	if err := s.log.Close(); err != nil {
		s.logger.Error("acphost: close item log", "err", err)
	}
	s.mu.Unlock()
	s.notify.close(s.done)
}
