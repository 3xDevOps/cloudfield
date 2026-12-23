// Package acpmock is a scripted ACP agent for tests that replays conversations
// recorded from the real adapters (fixtures/) and answers prompts by their text.
package acpmock

import (
	"bufio"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
)

//go:embed fixtures/*.json
var fixtures embed.FS

const (
	// PromptAskPermission makes the agent ask permission for a tool call
	// and reply with the outcome: "permission: <option id>" or
	// "permission: cancelled".
	PromptAskPermission = "ask permission"
	// PromptAskPermissionTwice is PromptAskPermission twice in one turn:
	// the second request opens once the first is answered.
	PromptAskPermissionTwice = "ask permission twice"
	// PromptAskBesideTool is PromptAskPermission while another tool call
	// runs, which completes once the request is answered.
	PromptAskBesideTool = "ask permission beside a tool"
	// PromptWait makes the turn run until session/cancel arrives, also
	// with run instructions appended after a blank line.
	PromptWait = "wait"
	// PromptChatter runs the turn until session/cancel arrives, sending
	// only usage and command updates, every ChatterInterval: no progress.
	PromptChatter = "chatter"
	// PromptThink runs the turn until session/cancel arrives, streaming a
	// thought chunk every ChatterInterval.
	PromptThink = "think"
	// PromptGoQuiet sends one thought chunk, then waits, silent, until
	// session/cancel arrives.
	PromptGoQuiet = "go quiet"
	// PromptLongTool starts a tool call and keeps it running, silent,
	// until session/cancel arrives.
	PromptLongTool = "run a long tool"
	// ChatterInterval paces PromptChatter and PromptThink.
	ChatterInterval = 20 * time.Millisecond
	// PromptRunPrefix makes the agent run the command line after it with
	// sh -c and stream each line it prints as an assistant message chunk.
	// The turn ends when the command exits, or at session/cancel.
	PromptRunPrefix = "run "
	// PromptRateLimitPrefix makes the agent report the rate_limit_info JSON
	// after it on a usage_update, as Claude's adapter does.
	PromptRateLimitPrefix = "report rate limit "
	// PromptAskForm makes the agent ask a form question and reply with the
	// answer: "form: <action> <content as JSON>".
	PromptAskForm = "ask form"
	// PromptAskAsync asks two questions the way codex-acp 2.13.0 sends
	// Codex's async questions, a form marked _meta.codex.delivery "async",
	// and replies with the answer: "async: <action>".
	PromptAskAsync = "ask an async question"
	// PromptRefuse makes the agent refuse the prompt with authRequired.
	PromptRefuse = "refuse"
	// PromptMissingProfile reproduces Claude's streamed Console login error.
	PromptMissingProfile = "missing Anthropic profile"
	// PromptUsageLimit makes the agent fail the prompt as Claude's adapter
	// does when the account's usage limit is reached
	// (acphost/testdata/claude_usage_limit.jsonl).
	PromptUsageLimit = "hit the usage limit"
	// PromptProviderRefusal ends the turn with an explanation and the stop
	// reason refusal, as Claude's adapter does when the provider refuses.
	PromptProviderRefusal = "provider refuses the turn"
	// PromptProviderRefusalMessage replies CodexRefusal and ends the turn
	// with end_turn, as codex-acp 2.13.0 does for a provider policy error.
	// Only the codex fixture's agent name marks it as Codex's.
	PromptProviderRefusalMessage = "provider refuses as a message"
	// CodexRefusal is the provider's cyberPolicy message as codex-acp sends
	// it, a row of acphost's policyRefusals.
	CodexRefusal = "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. If you’re doing authorized security work that requires more cyber permissive safeguards, apply for Daybreak access via https://platform.openai.com/settings/organization/status-and-access before retrying.\n\n"
	// PromptLoseSession makes the agent fail the prompt as Claude's adapter
	// does for a session it dropped when its Claude Code process died.
	PromptLoseSession = "lose the session"
	// PromptBackground starts workflow BackgroundTaskID in the background as
	// Claude's adapter reports one and ends the turn. BackgroundDelay later
	// the workflow ends and the agent runs the follow-up turn Claude Code
	// runs for it, with no prompt open. Task frames go only to a session
	// whose meta asked for them in claudeCode.emitRawSDKMessages.
	PromptBackground = "work in background"
	// PromptBackgroundPair is PromptBackground with a second workflow,
	// BackgroundTaskID+"-2", that ends and is followed up twice as late.
	PromptBackgroundPair = "work in background twice"
	// PromptDevServer starts shell DevServerTaskID in the background, which
	// never ends, and ends the turn.
	PromptDevServer = "start a dev server"
	// PromptHold starts workflow HeldTaskID in the background and ends the
	// turn; the workflow runs until PromptRelease.
	PromptHold = "hold in background"
	// PromptRelease ends the turn, and BackgroundDelay later ends HeldTaskID
	// and runs its follow-up turn.
	PromptRelease = "release background"
	PromptPalette = "Show the dusk palette and how to export it."
	// PromptDemo plays a paced turn with a thought, a plan, reads, a
	// command with output, an edit with a diff and a markdown answer.
	PromptDemo = "demo"
	// PromptDemoEdit plays PromptDemo and also writes its edit to
	// src/billing.js under the session's cwd.
	PromptDemoEdit = "demo edit"
	// PromptDemoAsk reads src/billing.js and its test, writes the edit to
	// src/billing.js, then asks permission to run npm test; a rejected or
	// cancelled request leaves the edit in place. A prompt
	// that starts with it matches, so it works as a session's launch task,
	// which reaches the agent wrapped in session instructions.
	PromptDemoAsk = "Round invoice totals to cents and keep the tests passing."
	// PromptSubagents plays a turn in which the main agent launches
	// subagents the way Claude's adapter reports them: nested, concurrent,
	// and with later updates that omit the parent link.
	PromptSubagents = "subagents"
	// PromptSpawn starts `sleep 600` as a child of the agent, as a shell
	// tool leaves a command running, and replies "spawned <pid>".
	PromptSpawn = "spawn a sleeper"
	// PromptWorkflow launches a dynamic workflow and a background Agent
	// the way Claude's adapter reports them: calls that complete once their
	// work runs in the background, and the Agent's work after that.
	PromptWorkflow = "workflow"
	// PromptBackgroundAgents launches BackgroundAgentIDs in parallel as
	// Claude's adapter reports Claude Code's Agent calls: each call
	// completes once its subagent runs in the background. The main agent
	// then runs BusyCalls commands, more items than a subscribe replays,
	// and ends the turn; the subagents run until PromptFinishAgents.
	PromptBackgroundAgents = "background subagents"
	// PromptFinishAgents makes each subagent PromptBackgroundAgents started
	// report and end.
	PromptFinishAgents = "finish subagents"
	// ReminderReply is the reply to Aether's report reminder, which the
	// mock cannot act on.
	ReminderReply = "nothing to report"
	// PromptRun followed by a shell command on the same line runs it in
	// the agent's container, as an agent's tool call would, replies with
	// its output and ends the turn. Lines after it, such as the run's
	// instructions, are ignored.
	PromptRun = "run: "
	// PromptStraySubagent ends the turn after output of a subagent no live
	// task was reported for.
	PromptStraySubagent = "stray subagent"
	// PromptSetTimers calls Claude Code's ScheduleWakeup and then CronCreate
	// as Claude's adapter 0.86.0 reports a call that asks first: the tool
	// call stamped with its tool name, then a permission request without
	// it. Each call then completes whatever the answer, and the agent
	// replies "<tool>: <option id>" or "<tool>: cancelled" for each.
	PromptSetTimers = "set timers"
)

// BackgroundDelay is how long after PromptBackground's turn ends its
// follow-up turn starts.
var BackgroundDelay = 2 * time.Second

const (
	// BackgroundTaskID is the id of the workflow PromptBackground starts.
	BackgroundTaskID = "mock-background-task"
	// DevServerTaskID is the id of the shell PromptDevServer starts.
	DevServerTaskID = "mock-dev-server"
	// HeldTaskID is the id of the workflow PromptHold starts.
	HeldTaskID = "mock-held-task"
	// BusyCalls is how many commands PromptBackgroundAgents runs after its
	// launches.
	BusyCalls = 120
)

// BackgroundAgentIDs are the tasks PromptBackgroundAgents starts; each
// one's Agent call id is the task id with a "-call" suffix.
var BackgroundAgentIDs = []string{"mock-agent-billing", "mock-agent-tests"}

type Fixture struct {
	Initialize json.RawMessage `json:"initialize"`
	SessionNew json.RawMessage `json:"session_new"`
	Prompt     struct {
		Updates []json.RawMessage `json:"updates"`
		Result  json.RawMessage   `json:"result"`
	} `json:"prompt"`
	Load struct {
		Updates []json.RawMessage `json:"updates"`
		Result  json.RawMessage   `json:"result"`
	} `json:"load"`
	// List holds successive session/list results; the last one repeats.
	List []json.RawMessage `json:"list"`
	// RefusePrompts makes the agent refuse every prompt with authRequired,
	// and RefuseSessions every conversation open.
	RefusePrompts  bool `json:"-"`
	RefuseSessions bool `json:"-"`
	// RefuseModes makes the agent refuse every session/set_mode, as
	// Claude Code's adapter refuses bypassPermissions when bypass is off.
	RefuseModes bool `json:"-"`
	// RefuseNext, shared by every agent given the fixture, makes them
	// refuse that many prompts with authRequired, then accept.
	RefuseNext *atomic.Int32 `json:"-"`
	// ProviderRefuses, shared as RefuseNext is, ends every turn with the
	// stop reason refusal while it is set.
	ProviderRefuses *atomic.Bool `json:"-"`
	// RefuseSessionsNext, shared as RefuseNext is, makes them refuse that
	// many session/new, then accept.
	RefuseSessionsNext *atomic.Int32 `json:"-"`
	// LoseSessions, shared as RefuseNext is, makes them fail every
	// session/resume and session/load while it is set, as an agent does
	// for a conversation it no longer has.
	LoseSessions *atomic.Bool `json:"-"`
	// SessionNewDelay is how long the agent takes to answer session/new.
	SessionNewDelay time.Duration `json:"-"`
	// FailPromptsAfter, when set, makes the agent fail every prompt with
	// an internal error that long after it arrives.
	FailPromptsAfter time.Duration `json:"-"`
	// Timing, when set, gets a timing line at every session/new, as
	// Claude Code's adapter writes them to its stderr.
	Timing io.Writer `json:"-"`
	// LastModel, shared as RefuseNext is, holds the model option's value
	// last set on any agent given the fixture, and session/load and
	// session/resume report it as current, as an adapter that keeps the
	// model with the conversation does.
	LastModel *atomic.Pointer[string] `json:"-"`
	// HoldSetOption, when set, keeps every session/set_config_option
	// unanswered until it is closed.
	HoldSetOption chan struct{} `json:"-"`
	// OnInitialize, when set, runs as the agent answers initialize, as
	// late as a booting adapter would.
	OnInitialize func() `json:"-"`
	// OnRequest, when set, gets each request's method and params as the
	// agent receives it.
	OnRequest func(method string, params json.RawMessage) `json:"-"`
	// Assistant plays the scripted assistant: it starts the stdio MCP
	// servers each session/new, session/resume and session/load names, and
	// runs a prompt's call and raw lines (see assistant.go).
	Assistant bool `json:"-"`
	// Script holds the scripted assistant's lines for prompts it did not
	// type itself, such as a server-written wake prompt (see LoadScript).
	Script []ScriptEntry `json:"-"`
	// CodexCalls makes the scripted assistant report its MCP calls as
	// codex-acp 2.13.0 does: titled "<server>: <tool>", with no tool name,
	// the input as {server, tool, arguments} and the result as {result, error}.
	CodexCalls bool `json:"-"`
}

func Load(name string) (Fixture, error) {
	var f Fixture
	b, err := fixtures.ReadFile("fixtures/" + name + ".json")
	if err != nil {
		return f, fmt.Errorf("acpmock: %w", err)
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("acpmock: fixture %s: %w", name, err)
	}
	return f, nil
}

func (f Fixture) SessionID() string {
	var r struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(f.SessionNew, &r)
	return r.SessionID
}

// replyIDPrefix starts the message ids of the agent's replies, as in the recordings.
const replyIDPrefix = "msg_"

type Agent struct {
	fix   Fixture
	conn  *acp.Connection
	ready chan struct{}

	mu      sync.Mutex
	session string
	cwd     string
	// frames says the session asked for Claude Code's task frames; live
	// maps each live background task to its type.
	frames  bool
	live    map[string]string
	methods []string
	prompts []json.RawMessage
	listed  int
	options []map[string]any
	// reply is the message id of what the latest prompt is answered with.
	reply string
	// turn ends at a session/cancel that follows the latest session/prompt
	// on the wire.
	turn       context.Context
	cancelTurn context.CancelFunc
	// bridges and socket serve the scripted assistant (Fixture.Assistant).
	bridges []bridge
	socket  string
	meta    json.RawMessage
}

func New(fix Fixture) *Agent {
	return &Agent{fix: fix, ready: make(chan struct{})}
}

// gatedReader holds back reads until open is closed: the SDK's receive loop
// starts inside NewConnection and reads the logger SetLogger writes.
type gatedReader struct {
	open <-chan struct{}
	r    io.Reader
}

func (g gatedReader) Read(p []byte) (int, error) {
	<-g.open
	return g.r.Read(p)
}

func (a *Agent) Serve(r io.Reader, w io.Writer) {
	in, out := io.Pipe()
	go a.route(r, out)
	open := make(chan struct{})
	a.conn = acp.NewConnection(a.handle, w, gatedReader{open, in})
	a.conn.SetLogger(slog.New(slog.DiscardHandler))
	close(open)
	close(a.ready)
	<-a.conn.Done()
	a.closeBridges()
	_ = in.Close()
}

// route ties each session/cancel to the prompt before it in wire order: the
// SDK runs every request handler on its own goroutine, so a cancel sent right
// after a prompt can be handled before that prompt's handler starts.
func (a *Agent) route(r io.Reader, out *io.PipeWriter) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var m struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(line, &m)
			a.mu.Lock()
			switch m.Method {
			case acp.AgentMethodSessionPrompt:
				a.turn, a.cancelTurn = context.WithCancel(context.Background())
			case acp.AgentMethodSessionCancel:
				if a.cancelTurn != nil {
					a.cancelTurn()
				}
			}
			a.mu.Unlock()
			if _, werr := out.Write(line); werr != nil {
				return
			}
		}
		if err != nil {
			_ = out.CloseWithError(err)
			return
		}
	}
}

func (a *Agent) Methods() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.methods...)
}

// Prompts are the content blocks of each session/prompt, in order.
func (a *Agent) Prompts() []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]json.RawMessage(nil), a.prompts...)
}

func (a *Agent) update(ctx context.Context, u json.RawMessage) {
	a.mu.Lock()
	session := a.session
	a.mu.Unlock()
	_ = a.conn.SendNotification(ctx, acp.ClientMethodSessionUpdate, map[string]any{"sessionId": session, "update": u})
	var c struct {
		Kind      string `json:"sessionUpdate"`
		MessageID string `json:"messageId"`
		Content   struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(u, &c) == nil && c.Kind == "agent_thought_chunk" {
		a.sdk(ctx, map[string]any{"type": "assistant", "message": map[string]any{"id": c.MessageID, "content": []any{map[string]any{"type": "thinking", "thinking": c.Content.Text}}}})
	}
}

func (a *Agent) text(ctx context.Context, s string) {
	a.mu.Lock()
	reply := a.reply
	a.mu.Unlock()
	b, _ := json.Marshal(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"messageId":     reply,
		"content":       map[string]any{"type": "text", "text": s},
	})
	a.update(ctx, b)
}

// Say sends reply text whether or not a prompt is open. With none open the
// host takes it for the start of an autonomous turn.
func (a *Agent) Say(text string) { a.text(context.Background(), text) }

func (a *Agent) handle(ctx context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	<-a.ready
	a.mu.Lock()
	a.methods = append(a.methods, method)
	a.mu.Unlock()
	if a.fix.OnRequest != nil {
		a.fix.OnRequest(method, params)
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
		Meta struct {
			ClaudeCode struct {
				EmitRawSDKMessages json.RawMessage `json:"emitRawSDKMessages"`
			} `json:"claudeCode"`
			Jetbrains struct {
				Air struct {
					Fork struct {
						MessageID string `json:"messageId"`
					} `json:"fork"`
				} `json:"air"`
			} `json:"jetbrains"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	frames := len(p.Meta.ClaudeCode.EmitRawSDKMessages) > 0 && string(p.Meta.ClaudeCode.EmitRawSDKMessages) != "false"
	switch method {
	case acp.AgentMethodInitialize:
		if a.fix.OnInitialize != nil {
			a.fix.OnInitialize()
		}
		return a.fix.Initialize, nil
	case acp.AgentMethodSessionNew:
		if a.fix.RefuseSessions || a.fix.RefuseSessionsNext != nil && a.fix.RefuseSessionsNext.Add(-1) >= 0 {
			return nil, acp.NewAuthRequired(nil)
		}
		time.Sleep(a.fix.SessionNewDelay)
		if rerr := a.assistantSession(ctx, params); rerr != nil {
			return nil, rerr
		}
		a.mu.Lock()
		a.session, a.cwd, a.frames = a.fix.SessionID(), p.Cwd, frames
		a.mu.Unlock()
		if a.fix.Timing != nil {
			_, _ = fmt.Fprintf(a.fix.Timing, "[session/create] sessionId=%s phase=register durationMs=0 totalMs=0\n", a.fix.SessionID())
		}
		return a.fix.SessionNew, nil
	case acp.AgentMethodSessionResume, acp.AgentMethodSessionLoad:
		if a.fix.RefuseSessions {
			return nil, acp.NewAuthRequired(nil)
		}
		if a.fix.LoseSessions != nil && a.fix.LoseSessions.Load() {
			return nil, acp.NewInternalError(map[string]any{"details": "Session not found"})
		}
		if rerr := a.assistantSession(ctx, params); rerr != nil {
			return nil, rerr
		}
		a.mu.Lock()
		a.session, a.cwd, a.frames = p.SessionID, p.Cwd, frames
		a.mu.Unlock()
		if method == acp.AgentMethodSessionLoad {
			for _, u := range a.fix.Load.Updates {
				a.update(ctx, u)
			}
		}
		if a.fix.LastModel != nil {
			if model := a.fix.LastModel.Load(); model != nil {
				return withModel(a.fix.Load.Result, *model), nil
			}
		}
		return a.fix.Load.Result, nil
	case acp.AgentMethodSessionPrompt:
		var raw struct {
			Prompt json.RawMessage `json:"prompt"`
		}
		_ = json.Unmarshal(params, &raw)
		a.mu.Lock()
		a.prompts, a.reply = append(a.prompts, raw.Prompt), replyIDPrefix+rand.Text()
		a.mu.Unlock()
		var text strings.Builder
		for _, b := range p.Prompt {
			text.WriteString(b.Text)
		}
		result, rerr := a.prompt(ctx, text.String())
		if rerr == nil && a.fix.ProviderRefuses != nil && a.fix.ProviderRefuses.Load() {
			return map[string]any{"stopReason": "refusal"}, nil
		}
		return result, rerr
	case "_session/steering":
		a.mu.Lock()
		running := a.turn != nil && a.turn.Err() == nil
		a.mu.Unlock()
		if !running {
			return map[string]any{"outcome": "promptRequired"}, nil
		}
		return map[string]any{"outcome": "injected"}, nil
	case acp.AgentMethodSessionFork:
		// As Claude's and Codex's adapters do, which know every message of
		// the conversation, also one an earlier process of theirs held.
		if at := p.Meta.Jetbrains.Air.Fork.MessageID; !strings.HasPrefix(at, replyIDPrefix) {
			return nil, acp.NewInvalidParams(map[string]any{"messageId": at})
		}
		return map[string]any{"sessionId": "fork-" + rand.Text()}, nil
	case acp.AgentMethodSessionCancel:
		return nil, nil
	case acp.AgentMethodSessionList:
		if len(a.fix.List) == 0 {
			break
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		result := a.fix.List[min(a.listed, len(a.fix.List)-1)]
		a.listed++
		return result, nil
	case acp.AgentMethodSessionSetMode:
		if a.fix.RefuseModes {
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(params, &p)
			return nil, acp.NewInternalError(map[string]any{"details": "Mode " + p.ModeID + " is not available in this session"})
		}
		return map[string]any{}, nil
	case "session/set_model":
		var p struct {
			ModelID string `json:"modelId"`
		}
		var r struct {
			Models struct {
				AvailableModels []struct {
					ModelID string `json:"modelId"`
				} `json:"availableModels"`
			} `json:"models"`
		}
		_ = json.Unmarshal(params, &p)
		_ = json.Unmarshal(a.fix.SessionNew, &r)
		for _, m := range r.Models.AvailableModels {
			if m.ModelID == p.ModelID {
				return map[string]any{}, nil
			}
		}
		return nil, acp.NewInvalidParams(map[string]any{"modelId": p.ModelID})
	case acp.AgentMethodSessionSetConfigOption:
		if a.fix.HoldSetOption != nil {
			select {
			case <-a.fix.HoldSetOption:
			case <-ctx.Done():
				return nil, acp.NewInternalError(map[string]any{"details": ctx.Err().Error()})
			}
		}
		var o struct {
			ConfigID string `json:"configId"`
			Value    any    `json:"value"`
		}
		_ = json.Unmarshal(params, &o)
		return map[string]any{"configOptions": a.setOption(o.ConfigID, o.Value)}, nil
	}
	return nil, acp.NewMethodNotFound(method)
}

// setOption returns the session's full option catalog with the change
// applied, as a real agent does, starting from the fixture's session/new.
func (a *Agent) setOption(id string, value any) []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.options == nil {
		var r struct {
			ConfigOptions []map[string]any `json:"configOptions"`
		}
		_ = json.Unmarshal(a.fix.SessionNew, &r)
		a.options = r.ConfigOptions
	}
	for _, option := range a.options {
		if option["id"] != id {
			continue
		}
		// Claude Code's adapter takes a model under another name and every
		// other option by its exact value: this one takes a model it offers
		// in any letter case.
		var choices []any
		if option["category"] == "model" {
			choices, _ = option["options"].([]any)
		}
		for _, choice := range choices {
			fields, _ := choice.(map[string]any)
			offered, _ := fields["value"].(string)
			if sent, isString := value.(string); isString && strings.EqualFold(offered, sent) {
				value = offered
			}
		}
		option["currentValue"] = value
		if sent, isString := value.(string); isString && option["category"] == "model" && a.fix.LastModel != nil {
			a.fix.LastModel.Store(&sent)
		}
		return a.options
	}
	a.options = append(a.options, map[string]any{"id": id, "currentValue": value})
	return a.options
}

// withModel is result with its model option's current value set to model.
func withModel(result json.RawMessage, model string) json.RawMessage {
	var r map[string]any
	if json.Unmarshal(result, &r) != nil {
		return result
	}
	options, _ := r["configOptions"].([]any)
	for _, raw := range options {
		if option, ok := raw.(map[string]any); ok && option["category"] == "model" {
			option["currentValue"] = model
		}
	}
	out, err := json.Marshal(r)
	if err != nil {
		return result
	}
	return out
}

// requestPermission asks permission to run the command title as tool call
// toolID and returns the answer: an option id, or "cancelled".
func (a *Agent) requestPermission(ctx context.Context, toolID, title, kind string) (string, *acp.RequestError) {
	a.mu.Lock()
	session := a.session
	a.mu.Unlock()
	res, err := acp.SendRequest[struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}](a.conn, ctx, acp.ClientMethodSessionRequestPermission, map[string]any{
		"sessionId": session,
		"toolCall":  map[string]any{"toolCallId": toolID, "title": title, "kind": kind, "status": "pending"},
		"options": []any{
			map[string]any{"optionId": "allow-always", "name": "Always Allow", "kind": "allow_always"},
			map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
		},
	})
	if err != nil {
		return "", acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	if res.Outcome.Outcome == "cancelled" {
		return "cancelled", nil
	}
	return res.Outcome.OptionID, nil
}

// askPermission asks permission to run rm -rf build and replies with the outcome.
func (a *Agent) askPermission(ctx context.Context) *acp.RequestError {
	answer, rerr := a.requestPermission(ctx, "mock-tool", "rm -rf build", "execute")
	if rerr != nil {
		return rerr
	}
	a.text(ctx, "permission: "+answer)
	return nil
}

// setTimers plays PromptSetTimers.
func (a *Agent) setTimers(ctx context.Context) *acp.RequestError {
	var replies []string
	for _, call := range []struct {
		id, tool string
		input    map[string]any
	}{
		{"timer-wakeup", "ScheduleWakeup", map[string]any{"delaySeconds": 1200, "prompt": "check the build"}},
		{"timer-cron", "CronCreate", map[string]any{"cron": "*/5 * * * *", "prompt": "check the build", "recurring": true}},
	} {
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": call.id, "kind": "other", "title": call.tool,
			"status": "pending", "rawInput": call.input}, "", call.tool))
		answer, rerr := a.requestPermission(ctx, call.id, call.tool, "other")
		if rerr != nil {
			return rerr
		}
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call.id, "status": "completed",
			"rawOutput": "Scheduled job " + call.id}, "", call.tool))
		replies = append(replies, call.tool+": "+answer)
	}
	a.text(ctx, strings.Join(replies, "\n"))
	return nil
}

func (a *Agent) prompt(ctx context.Context, text string) (any, *acp.RequestError) {
	a.mu.Lock()
	turn := a.turn
	cancelTurn := a.cancelTurn
	a.mu.Unlock()
	cancelled := turn.Done()
	defer cancelTurn()
	if a.fix.RefusePrompts || (a.fix.RefuseNext != nil && a.fix.RefuseNext.Add(-1) >= 0) {
		return nil, acp.NewAuthRequired(nil)
	}
	if a.fix.Assistant {
		if a.assistantTurn(ctx, turn, text) {
			if turn.Err() != nil {
				return map[string]any{"stopReason": "cancelled"}, nil
			}
			return map[string]any{"stopReason": "end_turn"}, nil
		}
	}
	if a.fix.FailPromptsAfter > 0 {
		select {
		case <-time.After(a.fix.FailPromptsAfter):
			return nil, acp.NewInternalError(map[string]any{"details": "the model is overloaded"})
		case <-cancelled:
			return map[string]any{"stopReason": "cancelled"}, nil
		}
	}
	if strings.HasPrefix(text, PromptDemoAsk) {
		return a.demo(ctx, cancelled, true, true), nil
	}
	if strings.HasPrefix(text, PromptWait+"\n\n") {
		text = PromptWait
	}
	switch text {
	case PromptAskPermission, PromptAskPermissionTwice:
		asks := 1
		if text == PromptAskPermissionTwice {
			asks = 2
		}
		for range asks {
			if rerr := a.askPermission(ctx); rerr != nil {
				return nil, rerr
			}
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptAskBesideTool:
		a.update(ctx, demoTool("long-tool", "execute", "make build", "in_progress", nil))
		if rerr := a.askPermission(ctx); rerr != nil {
			return nil, rerr
		}
		a.update(ctx, demoTool("long-tool", "execute", "make build", "completed", nil))
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptSetTimers:
		if rerr := a.setTimers(ctx); rerr != nil {
			return nil, rerr
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptRefuse:
		return nil, acp.NewAuthRequired(nil)
	case PromptMissingProfile:
		const file = "/root/.config/anthropic/credentials/default.json"
		const message = "API Error: Credentials file not found at " + file + ": Error: ENOENT: no such file or directory, open '" + file + "'"
		a.text(ctx, message)
		return nil, &acp.RequestError{Code: -32603, Message: "Internal error: " + message, Data: map[string]any{"errorKind": "unknown"}}
	case PromptUsageLimit:
		return nil, &acp.RequestError{Code: -32603, Message: "Internal error: You've hit your weekly limit · resets Oct 14, 9am (UTC)",
			Data: map[string]any{"errorKind": "rate_limit"}}
	case PromptProviderRefusal:
		a.text(ctx, "The model provider refused this request.")
		return map[string]any{"stopReason": "refusal"}, nil
	case PromptProviderRefusalMessage:
		a.text(ctx, CodexRefusal)
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptLoseSession:
		return nil, acp.NewInternalError(map[string]any{"details": "Session not found"})
	case PromptAskForm:
		res, err := acp.SendRequest[struct {
			Action  string         `json:"action"`
			Content map[string]any `json:"content"`
		}](a.conn, ctx, acp.ClientMethodElicitationCreate, map[string]any{
			"requestId": 1, "mode": "form", "message": "Which database?",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"db": map[string]any{"type": "string"}}},
		})
		if err != nil {
			return nil, acp.NewInternalError(map[string]any{"error": err.Error()})
		}
		content, _ := json.Marshal(res.Content)
		a.text(ctx, "form: "+res.Action+" "+string(content))
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptAskAsync:
		a.mu.Lock()
		session := a.session
		a.mu.Unlock()
		question := func(title string) map[string]any { return map[string]any{"type": "string", "title": title} }
		res, err := acp.SendRequest[struct {
			Action string `json:"action"`
		}](a.conn, ctx, acp.ClientMethodElicitationCreate, map[string]any{
			"sessionId": session, "mode": "form", "message": "Codex keeps working while you answer. Your answer continues the conversation.",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
				"question_0": question("Which environment should I deploy this release to: staging, which mirrors production data from last night, or the preview environment that the design team reviews?"),
				"question_1": question("Should I run the pending database migrations before deploying, given that two of them rewrite large tables and may lock writes for several minutes?"),
			}},
			"_meta": map[string]any{"codex": map[string]any{"delivery": "async"}},
		})
		if err != nil {
			return nil, acp.NewInternalError(map[string]any{"error": err.Error()})
		}
		a.text(ctx, "async: "+res.Action)
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptPalette:
		if err := a.palette(ctx); err != nil {
			return nil, acp.NewInternalError(map[string]any{"error": err.Error()})
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptDemo, PromptDemoEdit:
		return a.demo(ctx, cancelled, text == PromptDemoEdit, false), nil
	case PromptSubagents:
		a.subagents(ctx)
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptBackground, PromptBackgroundPair:
		a.launch(ctx, BackgroundTaskID, "local_workflow")
		time.AfterFunc(BackgroundDelay, func() { a.finish(BackgroundTaskID) })
		if text == PromptBackgroundPair {
			a.launch(ctx, BackgroundTaskID+"-2", "local_workflow")
			time.AfterFunc(2*BackgroundDelay, func() { a.finish(BackgroundTaskID + "-2") })
		}
		a.text(ctx, "started")
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptDevServer:
		a.launch(ctx, DevServerTaskID, "local_bash")
		a.text(ctx, "started")
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptBackgroundAgents:
		a.backgroundAgents(ctx)
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptFinishAgents:
		for _, id := range BackgroundAgentIDs {
			a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id + "-read", "status": "completed"}, id+"-call", "Read"))
			a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Report from " + id + "."}}, id+"-call", ""))
			a.finish(id)
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptStraySubagent:
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "still at it"}}, "stray-call", ""))
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptHold:
		a.launch(ctx, HeldTaskID, "local_workflow")
		a.text(ctx, "started")
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptRelease:
		time.AfterFunc(BackgroundDelay, func() { a.finish(HeldTaskID) })
		a.text(ctx, "releasing")
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptWorkflow:
		a.workflow(ctx)
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptSpawn:
		sleeper := exec.Command("sleep", "600")
		if err := sleeper.Start(); err != nil {
			return nil, acp.NewInternalError(map[string]any{"error": err.Error()})
		}
		a.text(ctx, "spawned "+strconv.Itoa(sleeper.Process.Pid))
		return map[string]any{"stopReason": "end_turn"}, nil
	case PromptWait:
		select {
		case <-cancelled:
		case <-ctx.Done():
		}
		return map[string]any{"stopReason": "cancelled"}, nil
	case PromptChatter, PromptThink:
		usage, _ := json.Marshal(map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 100})
		commands, _ := json.Marshal(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
		thought, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "msg_think", "content": map[string]any{"type": "text", "text": "."}})
		tick := time.NewTicker(ChatterInterval)
		defer tick.Stop()
		for {
			select {
			case <-cancelled:
				return map[string]any{"stopReason": "cancelled"}, nil
			case <-ctx.Done():
				return map[string]any{"stopReason": "cancelled"}, nil
			case <-tick.C:
			}
			if text == PromptThink {
				a.update(ctx, thought)
				continue
			}
			a.update(ctx, usage)
			a.update(ctx, commands)
		}
	case PromptLongTool, PromptGoQuiet:
		if text == PromptGoQuiet {
			thought, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "msg_quiet", "content": map[string]any{"type": "text", "text": "hm"}})
			a.update(ctx, thought)
		} else {
			a.update(ctx, demoTool("long-tool", "execute", "make build", "in_progress", nil))
		}
		select {
		case <-cancelled:
		case <-ctx.Done():
		}
		return map[string]any{"stopReason": "cancelled"}, nil
	}
	if command, ok := strings.CutPrefix(text, PromptRun); ok {
		command, _, _ = strings.Cut(command, "\n")
		out, err := exec.CommandContext(ctx, "sh", "-c", command).CombinedOutput()
		if err != nil {
			out = append(out, []byte("\n"+err.Error())...)
		}
		a.text(ctx, string(out))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	if command, ok := strings.CutPrefix(text, PromptRunPrefix); ok {
		return a.run(ctx, cancelled, command), nil
	}
	if info, ok := strings.CutPrefix(text, PromptRateLimitPrefix); ok {
		usage, _ := json.Marshal(map[string]any{"sessionUpdate": "usage_update", "used": 1000, "size": 200000,
			"_meta": map[string]any{"_claude/rateLimit": json.RawMessage(info)}})
		a.update(ctx, usage)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	if strings.HasPrefix(text, coordhooks.ReportReminderLead) {
		// The mock cannot run aether-internal.
		a.text(ctx, ReminderReply)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	for _, u := range a.fix.Prompt.Updates {
		a.update(ctx, u)
	}
	return a.fix.Prompt.Result, nil
}

func (a *Agent) run(ctx context.Context, cancelled <-chan struct{}, command string) any {
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-cancelled:
			stop()
		case <-runCtx.Done():
		}
	}()
	cmd := exec.CommandContext(runCtx, "sh", "-c", command)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		a.text(ctx, "run: "+err.Error())
		return map[string]any{"stopReason": "end_turn"}
	}
	if err = cmd.Start(); err != nil {
		a.text(ctx, "run: "+err.Error())
		return map[string]any{"stopReason": "end_turn"}
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		a.text(ctx, sc.Text()+"\n")
	}
	if err = cmd.Wait(); err != nil && runCtx.Err() != nil {
		return map[string]any{"stopReason": "cancelled"}
	}
	return map[string]any{"stopReason": "end_turn"}
}

const demoAnswer = "The totals now round to cents before they are returned.\n\n" +
	"- `total` rounds with `Math.round` on the cent value\n" +
	"- the existing tests pass\n\n" +
	"```js\nexport function total(a, b) {\n  return Math.round((a + b) * 100) / 100\n}\n```\n\n" +
	"Run `npm test` again after you change the rounding rule."

// demoAskAnswer replaces demoAnswer in the turn that edits first and asks
// before running the tests, so the tests it reports ran on the edited code.
const demoAskAnswer = "The totals now round to cents before they are returned.\n\n" +
	"- `total` rounds with `Math.round` on the cent value\n" +
	"- `npm test` passes\n\n" +
	"```js\nexport function total(a, b) {\n  return Math.round((a + b) * 100) / 100\n}\n```"

const demoNewBilling = "export function total(a, b) {\n  return Math.round((a + b) * 100) / 100\n}\n"

func demoPlan(done int, steps []string) json.RawMessage {
	entries := make([]map[string]any, len(steps))
	for i, step := range steps {
		status := "pending"
		if i < done {
			status = "completed"
		} else if i == done {
			status = "in_progress"
		}
		entries[i] = map[string]any{"content": step, "priority": "medium", "status": status}
	}
	b, _ := json.Marshal(map[string]any{"sessionUpdate": "plan", "entries": entries})
	return b
}

func demoTool(id, kind, title, status string, extra map[string]any) json.RawMessage {
	u := map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": kind, "title": title, "status": status}
	if status != "pending" && status != "in_progress" {
		u["sessionUpdate"] = "tool_call_update"
	}
	for k, v := range extra {
		u[k] = v
	}
	b, _ := json.Marshal(u)
	return b
}

func (a *Agent) demo(ctx context.Context, cancelled <-chan struct{}, write, ask bool) any {
	thoughtChunk := func(id, text string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"messageId":     id,
			"content":       map[string]any{"type": "text", "text": text},
		})
		return b
	}
	thought := thoughtChunk("msg_demo", "The billing total should round to cents; read the module and its tests first.")
	read := func(id, path string) []json.RawMessage {
		loc := map[string]any{"locations": []any{map[string]any{"path": path}}}
		return []json.RawMessage{demoTool(id, "read", "Read "+path, "in_progress", loc), demoTool(id, "read", "Read "+path, "completed", loc)}
	}
	planOrder, secondRead, answer := []string{"Read the billing module", "Run the tests", "Round totals to cents"}, "src/logging.js", demoAnswer
	if ask {
		planOrder, secondRead, answer = []string{"Read the billing module", "Round totals to cents", "Run the tests"}, "test/billing.test.js", demoAskAnswer
	}
	plan := func(done int) json.RawMessage { return demoPlan(done, planOrder) }
	testStart := demoTool("demo-test", "execute", "npm test", "in_progress", nil)
	testDone := demoTool("demo-test", "execute", "npm test", "completed", map[string]any{"_meta": map[string]any{
		"terminal_output": map[string]any{"data": "> project@1.0.0 test\n> node --test\n\nok 1 - total adds two amounts\nok 2 - total keeps cents\n# pass 2\n"},
		"terminal_exit":   map[string]any{"exit_code": 0},
	}})
	editStart := demoTool("demo-edit", "edit", "Edit src/billing.js", "in_progress", map[string]any{"locations": []any{map[string]any{"path": "src/billing.js"}}})
	editDone := demoTool("demo-edit", "edit", "Edit src/billing.js", "completed", map[string]any{"content": []any{map[string]any{
		"type": "diff", "path": "src/billing.js",
		"oldText": "export function total(a, b) {\n  return a + b\n}\n",
		"newText": demoNewBilling,
	}}})
	// pause is the wait before the step; ask sends the permission request for
	// npm test before the step's updates; write puts src/billing.js on disk.
	type step struct {
		updates    []json.RawMessage
		pause      time.Duration
		ask, write bool
	}
	steps := []step{
		{updates: []json.RawMessage{thought}},
		{updates: []json.RawMessage{plan(0)}},
		{updates: read("demo-read-1", "src/billing.js")},
		{updates: read("demo-read-2", secondRead)},
	}
	if ask {
		// The dashboard header names the latest tool call until something newer
		// arrives, so a closing thought moves it off "Running npm test" before the
		// answer. The pauses keep each state on screen long enough to see.
		steps = append(steps,
			step{updates: []json.RawMessage{plan(1), editStart}, pause: 1500 * time.Millisecond},
			step{updates: []json.RawMessage{editDone}, pause: time.Second, write: true},
			step{updates: []json.RawMessage{plan(2)}},
			step{updates: []json.RawMessage{testStart}, ask: true},
			step{updates: []json.RawMessage{testDone, plan(3)}, pause: 1500 * time.Millisecond},
			step{updates: []json.RawMessage{thoughtChunk("msg_demo_done", "The tests pass; summarising the change.")}},
		)
	} else {
		steps = append(steps,
			step{updates: []json.RawMessage{plan(1), testStart}},
			step{updates: []json.RawMessage{testDone}},
			step{updates: []json.RawMessage{plan(2), editStart}},
			step{updates: []json.RawMessage{editDone}, write: write},
			step{updates: []json.RawMessage{plan(3)}},
		)
	}
	wait := func(d time.Duration) bool {
		select {
		case <-cancelled:
			return false
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for _, st := range steps {
		if st.pause == 0 {
			st.pause = 400 * time.Millisecond
		}
		if !wait(st.pause) {
			return map[string]any{"stopReason": "cancelled"}
		}
		if st.ask {
			reply, rerr := a.requestPermission(ctx, "demo-test", "npm test", "execute")
			if rerr != nil || reply == "cancelled" {
				return map[string]any{"stopReason": "cancelled"}
			}
			if !strings.HasPrefix(reply, "allow") {
				a.update(ctx, demoTool("demo-test", "execute", "npm test", "failed", nil))
				a.text(ctx, "The edit is in, but the tests were not run.")
				return map[string]any{"stopReason": "end_turn"}
			}
		}
		for _, u := range st.updates {
			a.update(ctx, u)
		}
		if st.write {
			a.mu.Lock()
			cwd := a.cwd
			a.mu.Unlock()
			err := errors.New("the session has no cwd")
			if cwd != "" {
				err = os.MkdirAll(filepath.Join(cwd, "src"), 0o755)
			}
			if err == nil {
				err = os.WriteFile(filepath.Join(cwd, "src", "billing.js"), []byte(demoNewBilling), 0o644)
			}
			if err != nil {
				a.text(ctx, "write failed: "+err.Error())
			}
		}
	}
	if ask && !wait(time.Second) {
		return map[string]any{"stopReason": "cancelled"}
	}
	for _, word := range strings.SplitAfter(answer, " ") {
		a.text(ctx, word)
		time.Sleep(15 * time.Millisecond)
	}
	return map[string]any{"stopReason": "end_turn"}
}

func claudeUpdate(u map[string]any, parent, toolName string) json.RawMessage {
	cc := map[string]any{}
	if parent != "" {
		cc["parentToolUseId"] = parent
	}
	if toolName != "" {
		cc["toolName"] = toolName
	}
	if len(cc) > 0 {
		u["_meta"] = map[string]any{"claudeCode": cc}
	}
	b, _ := json.Marshal(u)
	return b
}

func (a *Agent) subagents(ctx context.Context) {
	prose := func(parent, s string) json.RawMessage {
		return claudeUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": s}}, parent, "")
	}
	call := func(id, kind, title, parent, toolName string, rawInput any) json.RawMessage {
		u := map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": kind, "title": title, "status": "in_progress"}
		if rawInput != nil {
			u["rawInput"] = rawInput
		}
		return claudeUpdate(u, parent, toolName)
	}
	done := func(id, parent, toolName string) json.RawMessage {
		return claudeUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed"}, parent, toolName)
	}
	launch := func(description, subagentType, prompt string) map[string]any {
		in := map[string]any{"description": description, "prompt": prompt}
		if subagentType != "" {
			in["subagent_type"] = subagentType
		}
		return in
	}
	plan := claudeUpdate(map[string]any{"sessionUpdate": "plan", "entries": []any{
		map[string]any{"content": "List the functions", "priority": "medium", "status": "completed"},
		map[string]any{"content": "Find what calls them", "priority": "medium", "status": "in_progress"},
	}}, "task-1", "")
	for _, u := range []json.RawMessage{
		prose("", "Splitting the work across subagents."),
		call("task-1", "think", "Map the billing module", "", "Agent",
			launch("Map the billing module", "Explore", "List every function in src/billing.js and what calls it.")),
		prose("task-1", "Reading the billing module."),
		plan,
		call("task-1-read", "read", "Read src/billing.js", "task-1", "Read", nil),
		call("task-1-1", "think", "Find the callers", "task-1", "Task",
			launch("Find the callers", "general-purpose", "Search for callers of total().")),
		call("task-1-1-grep", "search", "grep total(", "task-1-1", "Grep", nil),
		prose("task-1-1", "Two callers found."),
		done("task-1-1-grep", "", "Grep"),
		done("task-1-1", "task-1", ""),
		done("task-1-read", "", ""),
		done("task-1", "", "Agent"),
		call("task-2", "think", "Run the tests", "", "Agent", launch("Run the tests", "general-purpose", "Run npm test and report the result.")),
		call("task-3", "think", "Round totals to cents", "", "Agent", launch("Round totals to cents", "", "Make total() round to cents.")),
		call("task-2-bash", "execute", "npm test", "task-2", "Bash", nil),
		call("task-3-edit", "edit", "Edit src/billing.js", "task-3", "Edit", nil),
		prose("task-2", "Running the tests."),
		prose("task-3", "Rounding the total."),
		prose("task-2", "Both tests pass."),
		done("task-2-bash", "", ""),
		claudeUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "task-3-edit", "status": "completed", "content": []any{map[string]any{
			"type": "diff", "path": "src/billing.js", "oldText": "  return a + b\n", "newText": "  return Math.round((a + b) * 100) / 100\n",
		}}}, "", "Edit"),
		done("task-2", "", "Agent"),
		done("task-3", "", "Agent"),
		prose("", "All three subagents finished."),
	} {
		a.update(ctx, u)
	}
}

// launch starts background task id of type typ the way Claude's adapter
// reports it: the tool call, the live set, and the tool result.
func (a *Agent) launch(ctx context.Context, id, typ string) {
	call, tool, response := id+"-call", "Workflow", map[string]any{"status": "async_launched", "taskId": id}
	if typ == "local_bash" {
		tool, response = "Bash", map[string]any{"stdout": "", "stderr": "", "interrupted": false, "backgroundTaskId": id}
	}
	a.update(ctx, demoTool(call, "execute", tool+" "+id, "in_progress", nil))
	a.mu.Lock()
	if a.live == nil {
		a.live = map[string]string{}
	}
	a.live[id] = typ
	a.mu.Unlock()
	a.liveSet(ctx)
	a.update(ctx, demoTool(call, "execute", tool+" "+id, "completed", map[string]any{"_meta": map[string]any{
		"claudeCode": map[string]any{"toolName": tool, "toolResponse": response},
	}}))
}

// finish ends background task id and runs the follow-up turn for it.
func (a *Agent) finish(id string) {
	ctx := context.Background()
	a.mu.Lock()
	delete(a.live, id)
	a.mu.Unlock()
	a.liveSet(ctx)
	a.sdk(ctx, map[string]any{"type": "system", "subtype": "task_updated", "task_id": id, "patch": map[string]any{"status": "completed"}})
	a.sdk(ctx, map[string]any{"type": "system", "subtype": "task_notification", "task_id": id, "status": "completed", "summary": "done"})
	a.text(ctx, "background done: "+id)
	usage, _ := json.Marshal(map[string]any{
		"sessionUpdate": "usage_update", "used": 1000, "size": 200000,
		"cost":  map[string]any{"amount": 0.01, "currency": "USD"},
		"_meta": map[string]any{"_claude/origin": map[string]any{"kind": "task-notification"}},
	})
	a.update(ctx, usage)
}

func (a *Agent) liveSet(ctx context.Context) {
	a.mu.Lock()
	tasks := []map[string]any{}
	for id, typ := range a.live {
		tasks = append(tasks, map[string]any{"task_id": id, "task_type": typ, "description": id})
	}
	a.mu.Unlock()
	a.sdk(ctx, map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": tasks})
}

// sdk forwards a raw Claude Code SDK message as Claude's adapter does, to a
// session that asked for them.
func (a *Agent) sdk(ctx context.Context, message map[string]any) {
	a.mu.Lock()
	session, frames := a.session, a.frames
	a.mu.Unlock()
	if frames {
		_ = a.conn.SendNotification(ctx, "_claude/sdkMessage", map[string]any{"sessionId": session, "message": message})
	}
}

func (a *Agent) backgroundAgents(ctx context.Context) {
	descriptions := []string{"Audit the billing module", "Run the test suite"}
	for i, id := range BackgroundAgentIDs {
		call := id + "-call"
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": call, "kind": "think", "title": "Task", "status": "pending", "rawInput": map[string]any{}}, "", "Agent"))
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "title": descriptions[i],
			"rawInput": map[string]any{"description": descriptions[i], "prompt": descriptions[i] + ".", "subagent_type": "general-purpose"}}, "", "Agent"))
		a.mu.Lock()
		if a.live == nil {
			a.live = map[string]string{}
		}
		a.live[id] = "local_agent"
		a.mu.Unlock()
		a.liveSet(ctx)
	}
	for _, id := range BackgroundAgentIDs {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id + "-call", "status": "completed",
			"rawOutput": []any{map[string]any{"type": "text", "text": "Async agent launched successfully.\nagentId: " + id}},
			"_meta":     map[string]any{"claudeCode": map[string]any{"toolName": "Agent", "toolResponse": map[string]any{"isAsync": true, "status": "async_launched", "agentId": id}}}})
		a.update(ctx, u)
	}
	for _, id := range BackgroundAgentIDs {
		a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id + "-read", "kind": "read", "title": "Read src/billing.js", "status": "pending"}, id+"-call", "Read"))
	}
	for i := range BusyCalls {
		call := "busy-" + strconv.Itoa(i)
		a.update(ctx, demoTool(call, "execute", "echo "+strconv.Itoa(i), "pending", nil))
		a.update(ctx, demoTool(call, "execute", "echo "+strconv.Itoa(i), "completed", nil))
	}
	a.text(ctx, "The subagents are working.")
}

func (a *Agent) workflow(ctx context.Context) {
	input := map[string]any{"name": "audit-billing", "description": "Audit the billing module", "script": "agent('List every function in src/billing.js')"}
	a.update(ctx, claudeUpdate(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "workflow-1", "kind": "other", "title": "Workflow", "status": "in_progress", "rawInput": input,
	}, "", "Workflow"))
	done, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "workflow-1", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Workflow audit-billing is running in the background."}}},
		"_meta": map[string]any{"claudeCode": map[string]any{"toolName": "Workflow", "toolResponse": map[string]any{
			"status": "async_launched", "taskId": "mock-workflow-task", "taskType": "local_workflow", "workflowName": "audit-billing",
		}}},
	})
	a.update(ctx, done)
	in := map[string]any{"description": "Watch the build", "subagent_type": "general-purpose", "prompt": "Watch the build log.", "run_in_background": true}
	a.update(ctx, claudeUpdate(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "background-1", "kind": "think", "title": "Watch the build", "status": "in_progress", "rawInput": in,
	}, "", "Agent"))
	a.update(ctx, claudeUpdate(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "background-1", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Async agent launched successfully."}}},
		"_meta": map[string]any{"claudeCode": map[string]any{"toolName": "Agent", "toolResponse": map[string]any{
			"status": "async_launched", "agentId": "mock-background-agent",
		}}},
	}, "", ""))
	time.Sleep(20 * time.Millisecond)
	a.update(ctx, claudeUpdate(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "background-1-read", "kind": "read", "title": "Read build.log", "status": "in_progress",
	}, "background-1", "Read"))
	a.text(ctx, "The workflow is running.")
}
