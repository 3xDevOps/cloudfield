package acphost

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

var (
	// ErrAlreadyAnswered is returned when a request was already answered or
	// cancelled. The first answer wins.
	ErrAlreadyAnswered = errors.New("acphost: request already answered")
	// ErrUnknownRequest is returned for a request id this connection never
	// issued.
	ErrUnknownRequest = errors.New("acphost: unknown request")
	// ErrUnknownOption is returned for an option the request does not offer.
	ErrUnknownOption = errors.New("acphost: option not offered by the request")
)

const methodSteering = "_session/steering"

// methodSessionSetTitle sets a session's title. codex-acp starts no title
// turn of its own for a session titled this way before its first prompt.
const methodSessionSetTitle = "session/set_title"

// deliveryMarker is fed to the SDK ahead of the agent's output and never
// sent on the wire. The SDK hands every notification to the handler with one
// context, which it cancels only once the notifications read before the
// connection ended have been handled; the marker's call captures it.
const deliveryMarker = "_cloudfield/delivery"

// answeredMarker is fed to the SDK right behind the agent's answer to a
// session/prompt. The SDK hands a response to its caller once the
// notifications read before it are handled, but handles later ones
// meanwhile; the marker's call holds them until the turn's end is recorded.
const answeredMarker = "_cloudfield/prompt-answered"

var answeredLine = []byte(`{"jsonrpc":"2.0","method":"` + answeredMarker + `"}` + "\n")

// maxChildren bounds the subagent sessions one connection tracks.
const maxChildren = 1024

// childAnnounceWait bounds how long a request naming an unknown session
// waits for the update that announces it as a subagent session.
var childAnnounceWait = 5 * time.Second

// AgentInfo is what the agent advertised in initialize that the host acts on.
type AgentInfo struct {
	Name            string
	Version         string
	ProtocolVersion int
	LoadSession     bool
	Resume          bool
	List            bool
	Fork            bool
	SystemPrompt    bool
	Steering        bool
	PromptImages    bool
	PromptEmbedded  bool
	AuthMethods     json.RawMessage
}

type initializeResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession        bool `json:"loadSession"`
		PromptCapabilities struct {
			Image           bool `json:"image"`
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		SessionCapabilities struct {
			Resume       json.RawMessage `json:"resume"`
			List         json.RawMessage `json:"list"`
			Fork         json.RawMessage `json:"fork"`
			SystemPrompt json.RawMessage `json:"systemPrompt"`
		} `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AgentInfo *struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	AuthMethods json.RawMessage `json:"authMethods"`
	Meta        struct {
		Steering struct {
			Supported bool `json:"supported"`
		} `json:"steering"`
	} `json:"_meta"`
}

// The SDK's session setup requests don't yet include systemPrompt.
type sessionRequest struct {
	acp.NewSessionRequest
	SessionID    string         `json:"sessionId,omitempty"`
	SystemPrompt map[string]any `json:"systemPrompt,omitempty"`
}

// sessionResult is the part of a session/new, session/resume or
// session/load response the host keeps. Models, modes and config options stay
// raw so a variant this SDK version does not know cannot fail the call.
type sessionResult struct {
	SessionID     string          `json:"sessionId"`
	Modes         json.RawMessage `json:"modes"`
	Models        json.RawMessage `json:"models"`
	ConfigOptions json.RawMessage `json:"configOptions"`
}

// connEvents receives what the agent sends. Calls for session/update,
// _auth/status_update, _claude/sdkMessage and promptAnswered arrive in wire
// order; request calls may interleave. update's parent is empty for the
// agent's session and the launch id for a subagent session's.
// replayedSubagent gets the subagent updates session/load replays.
type connEvents interface {
	update(parent string, raw json.RawMessage)
	replayedSubagent(c subagentChild)
	authStatus(raw json.RawMessage)
	sdkMessage(raw json.RawMessage)
	childUpdate(u childUpdate)
	promptAnswered()
	// flushText reports whether the keeper may discard the buffered output.
	flushText() bool
	// deniedTool returns why the session refuses tool call toolCallID,
	// empty when it does not, or errRequestCancelled once cancelled is
	// closed.
	deniedTool(ctx context.Context, toolCallID string, cancelled <-chan struct{}) (string, error)
	requestOpened(r Request)
	requestClosed(r Request)
	// notice writes the notice of dismissed Codex questions into the
	// session. When it cannot, the session's TurnState.Warning says so, with
	// the error.
	notice(n Notice) error
}

type answer struct {
	optionID string
	content  map[string]any
}

type pendingRequest struct {
	req    Request
	order  uint64
	answer chan answer
}

// Conn is one ACP client connection to one agent process. It never offers
// fs or terminal methods; the agent uses its own tools inside the container.
type Conn struct {
	steerWrite ctxlock.Mutex
	rpc        *acp.Connection
	w          *agentInput
	logger     *slog.Logger
	events     connEvents

	// A private notification hands off an update larger than the SDK's
	// scanner permits without bypassing its ordering and response barriers.
	largeMarker string
	largeUpdate chan json.RawMessage

	info         AgentInfo
	inbound      context.Context
	inboundSet   chan struct{}
	sessionID    atomic.Value
	replaying    atomic.Bool
	lastActivity atomic.Int64
	// answers counts session/prompt answers read from the agent, in wire
	// order with requests.
	answers atomic.Int64
	// permissions counts the permission requests in hand: one is not in
	// pending yet when its own tool call update arrives.
	permissions atomic.Int64
	autoAllow   bool
	autoAnswer  func(Request, <-chan struct{}) (AutoAnswer, bool)
	// childSessions declares the ACP subagents client capability.
	childSessions bool
	// childUpdates asks opencode acp for childUpdateMethod.
	childUpdates bool
	// questionRefusal answers Codex's request_user_input when set.
	questionRefusal string

	mu       sync.Mutex
	idle     *sync.Cond
	waiting  int
	opened   uint64
	pending  map[string]*pendingRequest
	resolved map[string]bool
	// children holds the subagent sessions announced on this connection;
	// announced is closed and replaced at each new one.
	children  map[string]childLink
	announced chan struct{}
	// cancelled is closed and replaced each time pending requests are
	// cancelled.
	cancelled chan struct{}
	// logged holds the agent's ids of the requests an adopted session's log
	// already has; allLogged is set when the log could not be read, and
	// every request then counts as one of them.
	logged    map[string]bool
	allLogged bool
	// reuse holds the ids an adopted session's log gives requests still
	// pending, for the agent's requests the keeper sends again.
	reuse []Request
	// rpcIDs holds the JSON-RPC ids of the agent's requests, by params, from
	// when relay reads them until their handler takes them.
	rpcIDs map[string][]string
	// replayed is closed once the keeper has sent every one of them again,
	// the wait for that ran out, or the pending requests were cancelled.
	replayed     chan struct{}
	replayClosed bool
}

// childLink is a subagent session's launch id and the launch id of the
// session that announced it, empty for the agent's own.
type childLink struct{ launch, parent string }

func newConn(r io.Reader, w io.WriteCloser, events connEvents, logger *slog.Logger) *Conn {
	outR, outW := io.Pipe()
	c := &Conn{
		w:          &agentInput{WriteCloser: w, output: outW},
		logger:     logger,
		events:     events,
		inboundSet: make(chan struct{}),
		pending:    make(map[string]*pendingRequest),
		resolved:   make(map[string]bool),
		children:   make(map[string]childLink),
		rpcIDs:     make(map[string][]string),
		announced:  make(chan struct{}),
		cancelled:  make(chan struct{}),
		replayed:   make(chan struct{}),
	}
	c.endReplayLocked()
	c.idle = sync.NewCond(&c.mu)
	c.largeMarker = "_cloudfield/update/" + rand.Text()
	c.largeUpdate = make(chan json.RawMessage, 1)
	c.sessionID.Store("")
	c.touch()
	marker := strings.NewReader(`{"jsonrpc":"2.0","method":"` + deliveryMarker + `"}` + "\n")
	open := make(chan struct{})
	c.rpc = acp.NewConnection(c.handle, c.w, gatedReader{open, io.MultiReader(marker, outR)})
	c.rpc.SetLogger(logger)
	close(open)
	go c.relay(outW, r)
	return c
}

func (c *Conn) touch() { c.lastActivity.Store(time.Now().UnixNano()) }

// LastActivity is when the agent last sent anything.
func (c *Conn) LastActivity() time.Time { return time.Unix(0, c.lastActivity.Load()) }

// Done is closed when the agent's output ends or a write to its input fails.
func (c *Conn) Done() <-chan struct{} { return c.rpc.Done() }

// delivered returns once the connection has ended and every notification
// read before the end has been handled, or the SDK gave up waiting for them.
func (c *Conn) delivered() {
	<-c.inboundSet
	<-c.inbound.Done()
}

func (c *Conn) closed() bool {
	select {
	case <-c.rpc.Done():
		return true
	default:
		return false
	}
}

func (c *Conn) inputBroken() bool { return c.w.broken.Load() }

// Close closes the agent's stdin; adapters exit on EOF.
func (c *Conn) Close() error { return c.w.Close() }

func (c *Conn) SessionID() string { return c.sessionID.Load().(string) }

func (c *Conn) Info() AgentInfo { return c.info }

// agentAnswer is an error the agent answered with. The ACP SDK reports a
// lost connection or an ended context as a RequestError too, so only an
// error that arrives while both are live counts.
type agentAnswer struct{ error }

func (e agentAnswer) Unwrap() error { return e.error }

// NoAnswerError is a request the agent had not answered when its deadline
// passed.
type NoAnswerError struct {
	Method string
	After  time.Duration
}

func (e *NoAnswerError) Error() string {
	return fmt.Sprintf("acphost: the agent did not answer %s within %s", e.Method, e.After)
}

func (e *NoAnswerError) Unwrap() error { return context.DeadlineExceeded }

func call[T any](c *Conn, ctx context.Context, method string, params any) (T, error) {
	sent := time.Now()
	res, err := acp.SendRequest[T](c.rpc, ctx, method, params)
	c.touch()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return res, &NoAnswerError{Method: method, After: time.Since(sent).Round(time.Second)}
		}
		select {
		case <-c.rpc.Done():
		default:
			if ctx.Err() == nil {
				err = agentAnswer{err}
			}
		}
		return res, fmt.Errorf("acphost: %s: %w", method, err)
	}
	return res, nil
}

func (c *Conn) initialize(ctx context.Context) error {
	meta := map[string]any{"terminal_output": true}
	clientCaps := map[string]any{
		"auth":        acp.AuthCapabilities{Terminal: true},
		"elicitation": acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}, Url: &acp.ElicitationUrlCapabilities{}},
		"_meta":       meta,
	}
	if c.childSessions {
		clientCaps["subagents"] = map[string]any{}
		// Cursor's ACP SDK drops the field above and reads this one.
		meta["subagents"] = map[string]any{}
	}
	if c.childUpdates {
		meta["opencode/child-session-updates"] = true
	}
	res, err := call[initializeResult](c, ctx, acp.AgentMethodInitialize, map[string]any{
		"protocolVersion":    acp.ProtocolVersionNumber,
		"clientCapabilities": clientCaps,
		"clientInfo":         acp.Implementation{Name: "cloudfield", Version: version.Version},
	})
	if err != nil {
		return err
	}
	return c.setInfo(res)
}

// setInfo takes what the agent advertised in its initialize result.
func (c *Conn) setInfo(res initializeResult) error {
	if res.ProtocolVersion != acp.ProtocolVersionNumber {
		return fmt.Errorf("acphost: agent speaks ACP protocol version %d, the host speaks %d", res.ProtocolVersion, acp.ProtocolVersionNumber)
	}
	caps := res.AgentCapabilities
	systemPrompt := caps.SessionCapabilities.SystemPrompt
	c.info = AgentInfo{
		ProtocolVersion: res.ProtocolVersion,
		LoadSession:     caps.LoadSession,
		Resume:          present(caps.SessionCapabilities.Resume),
		List:            present(caps.SessionCapabilities.List),
		Fork:            present(caps.SessionCapabilities.Fork),
		SystemPrompt:    len(systemPrompt) > 0 && systemPrompt[0] == '{',
		Steering:        res.Meta.Steering.Supported,
		PromptImages:    caps.PromptCapabilities.Image,
		PromptEmbedded:  caps.PromptCapabilities.EmbeddedContext,
		AuthMethods:     res.AuthMethods,
	}
	if res.AgentInfo != nil {
		c.info.Name, c.info.Version = res.AgentInfo.Name, res.AgentInfo.Version
	}
	return nil
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

func (c *Conn) newSession(ctx context.Context, req sessionRequest) (sessionResult, error) {
	res, err := call[sessionResult](c, ctx, acp.AgentMethodSessionNew, req)
	if err != nil {
		return res, err
	}
	if res.SessionID == "" {
		return res, fmt.Errorf("acphost: session/new returned no sessionId")
	}
	c.sessionID.Store(res.SessionID)
	return res, nil
}

func (c *Conn) resumeSession(ctx context.Context, req sessionRequest) (sessionResult, error) {
	c.sessionID.Store(req.SessionID)
	res, err := call[sessionResult](c, ctx, acp.AgentMethodSessionResume, req)
	if err != nil {
		c.sessionID.Store("")
		return res, err
	}
	res.SessionID = req.SessionID
	return res, nil
}

// loadSession drops the history the agent replays before it answers. The
// SDK hands every notification received before a response to the handler
// before the request returns, so clearing the flag afterwards is exact.
func (c *Conn) loadSession(ctx context.Context, req sessionRequest) (sessionResult, error) {
	c.sessionID.Store(req.SessionID)
	c.replaying.Store(true)
	defer c.replaying.Store(false)
	res, err := call[sessionResult](c, ctx, acp.AgentMethodSessionLoad, req)
	if err != nil {
		c.sessionID.Store("")
		return res, err
	}
	res.SessionID = req.SessionID
	return res, nil
}

func nonNil(mcp []acp.McpServer) []acp.McpServer {
	if mcp == nil {
		return []acp.McpServer{}
	}
	return mcp
}

// errNothingToAdopt is the keeper's answer to an adopted turn whose prompt
// never reached it.
var errNothingToAdopt = errors.New("acphost: the keeper has no prompt in flight")

// prompt runs one turn and returns its stop reason and the tokens the agent
// reports for it, cache reads and writes as input and thought tokens as
// output. A malformed usage counts no tokens rather than failing the turn. It
// returns only when the turn ends. With no blocks it takes over the turn
// whose prompt an earlier server process sent through the agent's keeper.
func (c *Conn) prompt(ctx context.Context, blocks []acp.ContentBlock) (string, Spend, error) {
	method, params := acp.AgentMethodSessionPrompt, any(acp.PromptRequest{SessionId: acp.SessionId(c.SessionID()), Prompt: blocks})
	if blocks == nil {
		method, params = acpkeeper.AdoptMethod, map[string]any{}
	}
	res, err := call[struct {
		StopReason string          `json:"stopReason"`
		Usage      json.RawMessage `json:"usage"`
	}](c, ctx, method, params)
	var re *acp.RequestError
	if blocks == nil && errors.As(err, &re) && re.Message == acpkeeper.ErrNothingToAdopt.Error() {
		err = errNothingToAdopt
	}
	var u acp.Usage
	if len(res.Usage) == 0 || json.Unmarshal(res.Usage, &u) != nil {
		return res.StopReason, Spend{}, err
	}
	return res.StopReason, Spend{
		InputTokens:  int64(u.InputTokens + deref(u.CachedReadTokens) + deref(u.CachedWriteTokens)),
		OutputTokens: int64(u.OutputTokens + deref(u.ThoughtTokens)),
	}, err
}

// Refused reports an error the agent answered, or an option value it does
// not offer, rather than a failure to reach it.
func Refused(err error) bool {
	var answer agentAnswer
	return errors.As(err, &answer) || errors.Is(err, ErrUnknownOption)
}

// Claude Code keeps the Console profile it opened, even after another
// sign-in replaces it. claude-agent-acp 0.86 reports these as internal
// errors, not auth_required. Keep the actual response on the turn.
type claudeProfileFailure struct{ error }

func (e claudeProfileFailure) Unwrap() error { return e.error }

func claudeProfileError(err error) bool {
	var re *acp.RequestError
	if !errors.As(err, &re) || re.Code != acp.NewInternalError(nil).Code {
		return false
	}
	if re.Message == "Internal error: Login expired · Run /login to sign in again, or re-authenticate your Anthropic profile" {
		return true
	}
	file, ok := strings.CutPrefix(re.Message, "Internal error: API Error: Credentials file not found at ")
	if !ok {
		return false
	}
	file, _, missing := strings.Cut(file, ": Error: ENOENT:")
	return missing && strings.Contains(file, "/credentials/") && strings.HasSuffix(file, ".json")
}

// AuthRequired reports a request the agent refused for lack of a usable sign-in.
func AuthRequired(err error) bool {
	var re *acp.RequestError
	var profile claudeProfileFailure
	return errors.As(err, &re) && (re.Code == acp.NewAuthRequired(nil).Code || errors.As(err, &profile))
}

// SessionLost reports whether err, as returned for a failed session/prompt,
// says the agent no longer has the session. Claude's adapter drops a session
// whose Claude Code process died but keeps running, and answers every later
// prompt to it so.
func SessionLost(err error) bool {
	var re *acp.RequestError
	if !errors.As(err, &re) || re.Data == nil {
		return false
	}
	raw, err := json.Marshal(re.Data)
	if err != nil {
		return false
	}
	var data struct {
		Details string `json:"details"`
	}
	return json.Unmarshal(raw, &data) == nil && data.Details == "Session not found"
}

// steer adds input to the running turn. idleBehavior promptRequired makes
// the agent refuse rather than start a turn the host did not open.
func (c *Conn) steer(ctx context.Context, blocks []acp.ContentBlock, tag string) (string, error) {
	// The SDK serializes writes after we assign their tags. Keep the tag
	// and deadline paired until this steer has passed through Write.
	if err := c.steerWrite.LockContext(ctx); err != nil {
		return "", err
	}
	return c.steerReserved(ctx, blocks, tag)
}

// steerReserved releases steerWrite when the write finishes or the call fails.
func (c *Conn) steerReserved(ctx context.Context, blocks []acp.ContentBlock, tag string) (string, error) {
	var stop func() bool
	if kept, ok := c.w.WriteCloser.(keeperWriter); ok {
		stop = context.AfterFunc(ctx, kept.AbortWrite)
	}
	finish := sync.OnceFunc(func() {
		if stop != nil {
			stop()
		}
		c.steerWrite.Unlock()
	})
	defer finish()
	c.w.mu.Lock()
	c.w.steerTag, c.w.finishSteerWrite = tag, finish
	c.w.mu.Unlock()
	res, err := call[struct {
		Outcome string `json:"outcome"`
	}](c, ctx, methodSteering, map[string]any{
		"sessionId": c.SessionID(),
		"prompt":    blocks,
		"_meta":     map[string]any{"steering": map[string]any{"idleBehavior": "promptRequired"}},
	})
	return res.Outcome, err
}

// cancel asks the agent to stop the turn and answers every pending request
// cancelled, as the protocol requires.
func (c *Conn) cancel(ctx context.Context) error {
	// A turn's prompt is written from its own goroutine; a cancel that
	// reached the agent first would be ignored and the turn would run on.
	if unsent := c.w.promptUnsent(); unsent != nil {
		select {
		case <-unsent:
		case <-c.rpc.Done():
		case <-ctx.Done():
			return fmt.Errorf("acphost: session/cancel: %w", ctx.Err())
		}
	}
	err := c.rpc.SendNotification(ctx, acp.AgentMethodSessionCancel, acp.CancelNotification{SessionId: acp.SessionId(c.SessionID())})
	c.cancelPending()
	if err != nil {
		return fmt.Errorf("acphost: session/cancel: %w", err)
	}
	return nil
}

func (c *Conn) setMode(ctx context.Context, modeID string) error {
	_, err := call[json.RawMessage](c, ctx, acp.AgentMethodSessionSetMode, acp.SetSessionModeRequest{SessionId: acp.SessionId(c.SessionID()), ModeId: acp.SessionModeId(modeID)})
	return err
}

// The legacy model API is no longer generated by this SDK version.
func (c *Conn) setModel(ctx context.Context, modelID string) error {
	_, err := call[json.RawMessage](c, ctx, "session/set_model", struct {
		SessionID string `json:"sessionId"`
		ModelID   string `json:"modelId"`
	}{c.SessionID(), modelID})
	return err
}

// setOption sets a select option to a value id, or a boolean option to a
// bool, and returns the agent's complete option list.
func (c *Conn) setOption(ctx context.Context, configID string, value any) (json.RawMessage, error) {
	var req acp.SetSessionConfigOptionRequest
	switch v := value.(type) {
	case bool:
		req.Boolean = &acp.SetSessionConfigOptionBoolean{SessionId: acp.SessionId(c.SessionID()), ConfigId: acp.SessionConfigId(configID), Type: "boolean", Value: v}
	case string:
		req.ValueId = &acp.SetSessionConfigOptionValueId{SessionId: acp.SessionId(c.SessionID()), ConfigId: acp.SessionConfigId(configID), Value: acp.SessionConfigValueId(v)}
	default:
		return nil, fmt.Errorf("acphost: config option value must be a string or a bool, got %T", value)
	}
	res, err := call[struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}](c, ctx, acp.AgentMethodSessionSetConfigOption, req)
	return res.ConfigOptions, err
}

// SessionSummary is one entry of the agent's session list.
type SessionSummary struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// listSessions returns one page of the agent's sessions. The list is global
// to the agent's user, not scoped to this connection.
func (c *Conn) listSessions(ctx context.Context, cwd, cursor string) ([]SessionSummary, string, error) {
	req := acp.ListSessionsRequest{}
	if cwd != "" {
		req.Cwd = &cwd
	}
	if cursor != "" {
		req.Cursor = &cursor
	}
	res, err := call[struct {
		Sessions   []SessionSummary `json:"sessions"`
		NextCursor string           `json:"nextCursor"`
	}](c, ctx, acp.AgentMethodSessionList, req)
	return res.Sessions, res.NextCursor, err
}

func (c *Conn) handle(ctx context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case c.largeMarker:
		method, params = acp.ClientMethodSessionUpdate, <-c.largeUpdate
	case deliveryMarker:
		c.inbound = ctx
		close(c.inboundSet)
		return nil, nil
	case acpkeeper.HandledMethod:
		var n struct {
			Seq uint64 `json:"seq"`
		}
		if kept, ok := c.w.WriteCloser.(keeperWriter); ok && json.Unmarshal(params, &n) == nil {
			// The keeper drops what is acked: it must be in the log.
			if c.events.flushText() {
				kept.Handled(n.Seq)
			}
		}
		return nil, nil
	}
	c.touch()
	switch method {
	case acp.ClientMethodSessionUpdate:
		var n struct {
			SessionID string          `json:"sessionId"`
			Update    json.RawMessage `json:"update"`
		}
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		parent, ok := c.parentOf(n.SessionID)
		if !ok {
			c.logger.Debug("acphost: update for another session", "session", n.SessionID)
			return nil, nil
		}
		child, isChild := parseSubagent(n.Update)
		if isChild && !c.adopt(n.SessionID, parent, child) {
			return nil, nil
		}
		if c.replaying.Load() && replayedKind(n.Update) {
			if isChild {
				c.events.replayedSubagent(child)
			}
			return nil, nil
		}
		c.events.update(parent, n.Update)
		return nil, nil
	case "_claude/sdkMessage":
		var n struct {
			SessionID string          `json:"sessionId"`
			Message   json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		if n.SessionID == c.SessionID() {
			c.events.sdkMessage(n.Message)
		}
		return nil, nil
	case childUpdateMethod:
		var u childUpdate
		if err := json.Unmarshal(params, &u); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		if c.childUpdates && u.RootSessionID == c.SessionID() {
			c.events.childUpdate(u)
		}
		return nil, nil
	case answeredMarker:
		c.events.promptAnswered()
		return nil, nil
	case "auth/status_update":
		// codex-acp 2.13 sends the same status via _auth/status_update. Emit it once.
		return nil, nil
	case "_auth/status_update":
		var n struct {
			AuthStatus json.RawMessage `json:"authStatus"`
		}
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		c.events.authStatus(n.AuthStatus)
		return nil, nil
	case acp.ClientMethodSessionRequestPermission:
		return c.permission(ctx, params, c.takeRPCID(params))
	case acp.ClientMethodElicitationCreate:
		return c.elicitation(ctx, params, c.takeRPCID(params))
	case acp.ClientMethodElicitationComplete:
		return nil, nil
	}
	if strings.HasPrefix(method, "_") {
		c.logger.Debug("acphost: ignoring extension method", "method", method)
	}
	return nil, acp.NewMethodNotFound(method)
}

// replayedKind reports whether an update is conversation history, which
// session/load replays and the item log already holds.
func replayedKind(raw json.RawMessage) bool {
	var u struct {
		Kind string `json:"sessionUpdate"`
	}
	_ = json.Unmarshal(raw, &u)
	switch u.Kind {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan",
		"subagent_spawned", "subagent_state_update", "subagent_update":
		return true
	}
	return false
}

// parentOf returns the launch id of a session's updates: empty for the
// agent's session, and for any session before session/new answers, when the
// agent may already announce commands. ok is false for an unknown session.
func (c *Conn) parentOf(sid string) (string, bool) {
	if root := c.SessionID(); root == "" || sid == root {
		return "", true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.children[sid]
	return l.launch, ok
}

// adopt registers the subagent session an update from session from
// announces, and reports whether to record the update: a new child, or one
// announced from the same session under the same launch id. A known child
// keeps its parent and no session becomes its own ancestor.
func (c *Conn) adopt(from, parent string, child subagentChild) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.children[child.ID]; ok {
		return l == childLink{child.Launch, parent}
	}
	if !child.Announces || child.ID == from || child.ID == c.SessionID() {
		return false
	}
	for _, l := range c.children {
		if l.launch == child.Launch {
			return false
		}
	}
	if len(c.children) >= maxChildren {
		c.logger.Warn("acphost: too many subagent sessions; dropping the announcement", "session", child.ID, "limit", maxChildren)
		return false
	}
	c.children[child.ID] = childLink{child.Launch, parent}
	close(c.announced)
	c.announced = make(chan struct{})
	return true
}

var errRequestCancelled = errors.New("acphost: the turn was cancelled")

// nextCancel returns a channel closed when pending requests are next
// cancelled, which a request that arrives now must count as.
func (c *Conn) nextCancel() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cancelled
}

// awaitSession returns the launch id of the session a request names, empty
// for the agent's own. The SDK runs each request on its own goroutine while
// notifications queue in order, so a subagent's request can arrive before
// the update announcing its session has been handled. It returns
// errRequestCancelled once cancelled is closed.
func (c *Conn) awaitSession(ctx context.Context, sid string, cancelled <-chan struct{}) (string, error) {
	if sid == c.SessionID() {
		return "", nil
	}
	deadline := time.NewTimer(childAnnounceWait)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		l, ok := c.children[sid]
		announced := c.announced
		c.mu.Unlock()
		if ok {
			return l.launch, nil
		}
		select {
		case <-announced:
		case <-cancelled:
			return "", errRequestCancelled
		case <-deadline.C:
			return "", fmt.Errorf("unknown agent conversation %q", sid)
		case <-ctx.Done():
			return "", fmt.Errorf("unknown agent conversation %q", sid)
		}
	}
}

func (c *Conn) permission(ctx context.Context, params json.RawMessage, rpcID string) (any, *acp.RequestError) {
	var p struct {
		SessionID string                 `json:"sessionId"`
		ToolCall  json.RawMessage        `json:"toolCall"`
		Options   []acp.PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	c.permissions.Add(1)
	defer c.permissions.Add(-1)
	cancelled := c.nextCancel()
	parent, err := c.awaitSession(ctx, p.SessionID, cancelled)
	switch {
	case errors.Is(err, errRequestCancelled):
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	case err != nil:
		return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	var tc struct {
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title"`
		Kind       string `json:"kind"`
		Name       string `json:"name"`
	}
	err = json.Unmarshal(p.ToolCall, &tc)
	// Pi extension questions and Claude's EnterPlanMode both arrive as
	// "other". Tool arguments alone cannot identify a question.
	if err != nil || strings.TrimSpace(tc.ToolCallID) == "" || strings.HasPrefix(tc.ToolCallID, "pi-ui-") || tc.Name == "EnterPlanMode" {
		tc.Kind = ""
	}
	if u := toolCallUpdateFrom(p.ToolCall); u != nil {
		c.events.update(parent, u)
	}
	req := Request{Kind: RequestPermission, Title: tc.Title, ToolCallID: tc.ToolCallID, ToolKind: tc.Kind, RPCID: rpcID}
	if req.Title == "" {
		req.Title = "Permission requested"
	}
	for _, o := range p.Options {
		req.Options = append(req.Options, Option{ID: string(o.OptionId), Name: o.Name, Kind: string(o.Kind)})
	}
	refused, err := c.events.deniedTool(ctx, tc.ToolCallID, cancelled)
	if err != nil {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	var allow string
	if refused != "" {
		if err := c.events.notice(Notice{Severity: "info", Title: refused}); err != nil {
			c.logger.Warn("acphost: the refusal's notice was not recorded", "tool_call", tc.ToolCallID, "err", err)
		}
	} else if !c.fromBeforeRestart(rpcID) {
		allow = req.allowOnce()
	}
	if refused != "" || c.autoAllow {
		answer := allow
		if answer == "" {
			answer = req.uniqueOption("reject_once")
		}
		if answer == "" {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		req.ID, req.Status, req.Answer = rand.Text(), RequestAnswered, answer
		c.events.requestClosed(req)
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": req.Answer}}, nil
	}
	if allow != "" && c.autoAnswer != nil {
		if auto, ok := c.autoAnswer(req, cancelled); ok {
			select {
			case <-cancelled:
				return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
			default:
			}
			req.ID, req.Status, req.Answer, req.Auto = rand.Text(), RequestAnswered, allow, &auto
			c.events.requestClosed(req)
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": req.Answer}}, nil
		}
	}
	a, ok := c.wait(ctx, req, cancelled)
	if !ok {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": a.optionID}}, nil
}

// fromBeforeRestart reports whether the agent sent rpcID before this
// connection and the item log has it: a request a person was shown, or one
// they answered just as the last server process ended, which the keeper
// sends again. It stays a person's to answer.
func (c *Conn) fromBeforeRestart(rpcID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allLogged || c.logged[rpcID] || c.logged != nil && rpcID == ""
}

// loggedRequests records what fromBeforeRestart answers for an adopted
// session.
func (c *Conn) loggedRequests(ids map[string]bool, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logged, c.allLogged = ids, !ok
}

// toolCallUpdateFrom turns a permission request's tool call into a
// tool_call_update so the tool call shows what is being asked about.
func toolCallUpdateFrom(toolCall json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(toolCall, &m) != nil || m == nil {
		return nil
	}
	m["sessionUpdate"] = "tool_call_update"
	b, _ := json.Marshal(m)
	return b
}

var elicitationOptions = []Option{{ID: "accept", Name: "Accept"}, {ID: "decline", Name: "Decline"}}

func (c *Conn) elicitation(ctx context.Context, params json.RawMessage, rpcID string) (any, *acp.RequestError) {
	var p struct {
		SessionID       *string         `json:"sessionId"`
		Mode            string          `json:"mode"`
		Message         string          `json:"message"`
		URL             string          `json:"url"`
		ToolCallID      string          `json:"toolCallId"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	cancelled := c.nextCancel()
	// A request-scoped elicitation carries no sessionId; a session-scoped
	// one must name this connection's session or a subagent session.
	if p.SessionID != nil {
		_, err := c.awaitSession(ctx, *p.SessionID, cancelled)
		switch {
		case errors.Is(err, errRequestCancelled):
			return map[string]any{"action": "cancel"}, nil
		case err != nil:
			return nil, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
	}
	// codex-acp asks Codex's async questions this way (#1928): an answer can
	// start a turn Codex owns, which the session does not track for Codex,
	// so one is never offered to a person.
	if p.Mode == "form" && asyncQuestion(params) {
		n := dismissalNotice(questionTitles(p.RequestedSchema))
		if err := c.events.notice(n); err != nil {
			c.logger.Error("acphost: dismissed a Codex question the session could not show", "questions", n.Description, "error", err)
		}
		return map[string]any{"action": "cancel"}, nil
	}
	if p.Mode == "form" && c.questionRefusal != "" && userInputQuestion(params) {
		content := map[string]any{}
		for name := range schemaProperties(p.RequestedSchema) {
			content[name] = c.questionRefusal
		}
		return map[string]any{"action": "accept", "content": content}, nil
	}
	req := Request{Title: p.Message, ToolCallID: p.ToolCallID, Options: elicitationOptions, RPCID: rpcID}
	switch p.Mode {
	case "form":
		req.Kind, req.Schema = RequestQuestion, p.RequestedSchema
	case "url":
		req.Kind, req.URL = RequestLink, p.URL
	default:
		return map[string]any{"action": "decline"}, nil
	}
	a, ok := c.wait(ctx, req, cancelled)
	if !ok {
		return map[string]any{"action": "cancel"}, nil
	}
	res := map[string]any{"action": a.optionID}
	if a.optionID == "accept" && a.content != nil {
		res["content"] = a.content
	}
	return res, nil
}

// asyncQuestion reports whether an elicitation's _meta.codex.delivery is
// the string "async", read by exact keys.
func asyncQuestion(params json.RawMessage) bool {
	field := func(raw json.RawMessage, key string) json.RawMessage {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(raw, &m)
		return m[key]
	}
	var delivery string
	return json.Unmarshal(field(field(field(params, "_meta"), "codex"), "delivery"), &delivery) == nil && delivery == "async"
}

// userInputQuestion reports whether an elicitation is codex-acp's form for
// Codex's request_user_input, which carries _meta.codex.autoResolutionMs.
func userInputQuestion(params json.RawMessage) bool {
	var p struct {
		Meta struct {
			Codex map[string]json.RawMessage `json:"codex"`
		} `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	_, ok := p.Meta.Codex["autoResolutionMs"]
	return ok
}

func schemaProperties(schema json.RawMessage) map[string]json.RawMessage {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	return s.Properties
}

// questionTitles quotes the titles of the questions in codex-acp's form,
// question_0, question_1 and on, leaving out its note fields.
func questionTitles(schema json.RawMessage) []string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	var quoted []string
	for i := 0; ; i++ {
		raw, ok := s.Properties["question_"+strconv.Itoa(i)]
		if !ok {
			return quoted
		}
		var q map[string]json.RawMessage
		var title string
		if json.Unmarshal(raw, &q) != nil || json.Unmarshal(q["title"], &title) != nil || title == "" {
			title = "question_" + strconv.Itoa(i)
		}
		quoted = append(quoted, strconv.Quote(title))
	}
}

// dismissalNotice says why Codex's questions were dismissed and what to do,
// then quotes them as long as the notice fits one streamed item, saying how
// many it leaves out.
func dismissalNotice(titles []string) Notice {
	n := Notice{Severity: "warning", Title: "Codex question dismissed", Description: "Cloudfield cannot yet answer questions" +
		" Codex asks while it keeps working, so it dismissed them. To answer, send your answer as a message.\nCodex asked:"}
	if len(titles) > 1 {
		n.Title = "Codex questions dismissed"
	}
	// Room for the item around the notice and for the line naming the rest.
	budget := protocol.ACPWireItemBytes - 1<<10
	for i, title := range titles {
		next := n.Description + "\n" + title
		if b, _ := json.Marshal(Notice{Severity: n.Severity, Title: n.Title, Description: next}); len(b) > budget {
			n.Description += fmt.Sprintf("\n…and %d more", len(titles)-i)
			break
		}
		n.Description = next
	}
	return n
}

// wait registers a pending request and blocks until it is answered, the
// turn is cancelled, or the agent withdraws it. ok is false when cancelled,
// also when cancelled closed before the request was registered.
func (c *Conn) wait(ctx context.Context, req Request, cancelled <-chan struct{}) (answer, bool) {
	req.ID = rand.Text()
	req.Status = RequestPending
	c.mu.Lock()
	if i := slices.IndexFunc(c.reuse, func(r Request) bool {
		return r.RPCID != "" && r.RPCID == req.RPCID
	}); i >= 0 {
		req.ID = c.reuse[i].ID
		c.reuse = slices.Delete(c.reuse, i, i+1)
		if len(c.reuse) == 0 {
			// Answers waiting on the replay take c.mu after this call has
			// registered the request.
			c.endReplayLocked()
		}
	}
	p := &pendingRequest{req: req, answer: make(chan answer, 1)}
	select {
	case <-cancelled:
		c.mu.Unlock()
		return answer{}, false
	default:
	}
	c.opened++
	c.waiting++
	p.order = c.opened
	c.pending[req.ID] = p
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.waiting--
		c.idle.Broadcast()
		c.mu.Unlock()
	}()
	c.events.requestOpened(req)

	var a answer
	var ok bool
	select {
	case a, ok = <-p.answer:
	case <-ctx.Done():
		c.mu.Lock()
		if c.pending[req.ID] == p {
			delete(c.pending, req.ID)
			c.resolved[req.ID] = true
		} else {
			// Answered concurrently; the answer is already buffered.
			a, ok = <-p.answer
		}
		c.mu.Unlock()
	}
	closed := req
	if ok {
		closed.Status, closed.Answer = RequestAnswered, a.optionID
	} else {
		closed.Status = RequestCancelled
	}
	c.events.requestClosed(closed)
	return a, ok
}

// answer resolves a pending request. The option id is forwarded verbatim.
func (c *Conn) answer(requestID, optionID string, content map[string]any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending[requestID]
	if p == nil {
		if c.resolved[requestID] {
			return ErrAlreadyAnswered
		}
		return ErrUnknownRequest
	}
	if !slices.ContainsFunc(p.req.Options, func(o Option) bool { return o.ID == optionID }) {
		return fmt.Errorf("%w: %q", ErrUnknownOption, optionID)
	}
	if content != nil && (p.req.Kind != RequestQuestion || optionID != "accept") {
		return fmt.Errorf("acphost: only an accepted question carries content")
	}
	delete(c.pending, requestID)
	c.resolved[requestID] = true
	p.answer <- answer{optionID: optionID, content: content}
	return nil
}

// reuseRequests gives the agent's requests the keeper sends again the ids
// the item log shows them pending under.
// Answers to them wait until the keeper has sent them all, or for at most
// wait.
func (c *Conn) reuseRequests(pending []Request, wait time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reuse = pending
	if len(pending) == 0 {
		return
	}
	c.replayed, c.replayClosed = make(chan struct{}), false
	replayed := c.replayed
	time.AfterFunc(wait, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.replayed == replayed {
			c.endReplayLocked()
		}
	})
}

func (c *Conn) endReplayLocked() {
	if !c.replayClosed {
		c.replayClosed = true
		close(c.replayed)
	}
}

// replayDone is closed once an adopted session's unanswered requests are
// pending again, or will not be.
func (c *Conn) replayDone() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.replayed
}

func (c *Conn) cancelPending() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endReplayLocked()
	for id, p := range c.pending {
		delete(c.pending, id)
		c.resolved[id] = true
		close(p.answer)
	}
	close(c.cancelled)
	c.cancelled = make(chan struct{})
}

// drain cancels every pending request and returns once each one has been
// reported closed.
func (c *Conn) drain() {
	c.cancelPending()
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.waiting > 0 {
		c.idle.Wait()
	}
}

// requestOpen reports whether the agent waits for an answer to a request.
func (c *Conn) requestOpen() bool {
	return c.permissions.Load() > 0 || len(c.pendingRequests()) > 0
}

func (c *Conn) pendingRequests() []Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	ps := slices.SortedFunc(maps.Values(c.pending), func(a, b *pendingRequest) int { return cmp.Compare(a.order, b.order) })
	out := make([]Request, len(ps))
	for i, p := range ps {
		out[i] = p.req
	}
	return out
}
