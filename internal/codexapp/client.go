// Package codexapp runs a Standard Codex terminal attached to Codex's
// app-server, and is the server's JSON-RPC client of that app-server.
package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// sendTimeout bounds a turn request once it is sent.
var sendTimeout = 15 * time.Second

// ErrNoConversation refuses a message when the app-server does not have
// exactly one main conversation loaded to take it.
var ErrNoConversation = fmt.Errorf("%w: Cloudfield could not identify one main Codex conversation in this session, because Codex has none or more than one loaded; keep one conversation open in the terminal, wait a minute after leaving another, then send the message again", domain.ErrPromptNotSent)

// ErrNoneLoaded is ErrNoConversation, with the same text, when the
// app-server answered that it has no main conversation loaded.
var ErrNoneLoaded = fmt.Errorf("%w", ErrNoConversation)

// Status is what the app-server reports of the terminal's thread.
type Status int

const (
	Idle Status = iota + 1
	Working
	// Asking: the turn waits for an answer the person gives in the terminal.
	Asking
	// Failed: the app-server reports a system error on the thread.
	Failed
)

// Config is optional; a zero Config follows the terminal's thread without
// reporting it.
type Config struct {
	// Session is the thread to follow if the app-server has it loaded, the
	// run's recorded session.
	Session string
	// OnStatus receives the followed thread on every change of its status.
	// It runs on the connection's notification loop and must not block.
	OnStatus func(thread string, status Status)
}

// Client follows the main thread of the terminal attached to the same
// app-server: not an ephemeral thread, such as a title generation, and not
// a subagent's. It never subscribes to the thread, so it receives only the
// status changes the app-server broadcasts.
type Client struct {
	conn  *acp.Connection
	input io.Closer
	cfg   Config

	mu sync.Mutex
	// main is the followed thread; threads classifies every other thread
	// seen, true for a terminal thread.
	main    string
	status  Status
	threads map[string]bool
	// selections counts follows, so a read that returns after a newer one
	// does not undo it.
	selections uint64
	// unloaded marks threads the app-server unloaded, whose next load is the
	// terminal resuming them.
	unloaded map[string]bool
	// unread holds the last status of a thread being classified.
	unread map[string]threadStatus
}

type thread struct {
	ID             string        `json:"id"`
	Ephemeral      bool          `json:"ephemeral"`
	ParentThreadID *string       `json:"parentThreadId"`
	UpdatedAt      int64         `json:"updatedAt"`
	Status         *threadStatus `json:"status"`
	// Codex before parentThreadId marks a subagent's thread by these only.
	AttachedToThreadID *string `json:"attachedToThreadId"`
	AgentNickname      *string `json:"agentNickname"`
	AgentRole          *string `json:"agentRole"`
	// Source is a name, such as "cli", or an object, {"subAgent": ...}.
	Source json.RawMessage `json:"source"`
}

func (t thread) terminal() bool {
	var source struct {
		SubAgent json.RawMessage `json:"subAgent"`
	}
	_ = json.Unmarshal(t.Source, &source)
	return !t.Ephemeral && t.ParentThreadID == nil && t.AttachedToThreadID == nil && t.AgentNickname == nil && t.AgentRole == nil && source.SubAgent == nil
}

type threadStatus struct {
	Type        string   `json:"type"`
	ActiveFlags []string `json:"activeFlags"`
}

func (s threadStatus) status() Status {
	switch s.Type {
	case "idle":
		return Idle
	case "systemError":
		return Failed
	case "active":
		if slices.Contains(s.ActiveFlags, "waitingOnUserInput") || slices.Contains(s.ActiveFlags, "waitingOnApproval") {
			return Asking
		}
		return Working
	}
	return 0
}

type textInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Dial initializes a JSON-RPC session with the app-server behind r and w and
// finds the terminal's thread among those already loaded. Closing the
// client closes w.
func Dial(ctx context.Context, r io.Reader, w io.WriteCloser, cfg Config) (*Client, error) {
	c := &Client{input: w, cfg: cfg, threads: make(map[string]bool), unread: make(map[string]threadStatus), unloaded: make(map[string]bool)}
	c.conn = acp.NewConnection(c.handle, w, r)
	info := map[string]any{
		"clientInfo": map[string]string{"name": "cloudfield", "title": "Cloudfield", "version": version.String()},
		// Codex 0.131.0 lists a thread's turns only for a client that opts in.
		"capabilities": map[string]bool{"experimentalApi": true},
	}
	if _, err := acp.SendRequest[json.RawMessage](c.conn, ctx, "initialize", info); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("codex app-server: initialize: %w", err)
	}
	if err := c.conn.SendNotification(ctx, "initialized", nil); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("codex app-server: initialized: %w", err)
	}
	loaded, err := acp.SendRequest[struct {
		Data []string `json:"data"`
	}](c.conn, ctx, "thread/loaded/list", struct{}{})
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("codex app-server: list loaded threads: %w", err)
	}
	// The recorded session wins; else the most recently updated thread.
	var found *thread
	for _, id := range loaded.Data {
		t, err := c.read(ctx, id)
		if err != nil {
			_ = w.Close()
			return nil, err
		}
		c.mu.Lock()
		c.threads[id] = t.terminal()
		c.mu.Unlock()
		if t.terminal() && (found == nil || t.ID == cfg.Session || found.ID != cfg.Session && t.UpdatedAt > found.UpdatedAt) {
			found = &t
		}
	}
	c.mu.Lock()
	if found != nil && c.main == "" {
		c.follow(found.ID)
		if found.Status != nil {
			c.setStatus(*found.Status)
		}
	}
	c.mu.Unlock()
	return c, nil
}

func (c *Client) Done() <-chan struct{} { return c.conn.Done() }

func (c *Client) Close() error { return c.input.Close() }

// Thread is the followed thread, empty until the terminal opens one.
func (c *Client) Thread() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.main
}

// Busy reports the followed thread in a turn.
func (c *Client) Busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status == Working || c.status == Asking
}

// Send hands text to the terminal's thread: it steers the running turn, or
// starts a turn when none runs. Either shows in the terminal.
func (c *Client) Send(ctx context.Context, text string) error {
	return c.send(ctx, "", text, steerOrStart)
}

// SendTo is Send to thread, the main conversation a read just found.
func (c *Client) SendTo(ctx context.Context, thread, text string) error {
	return c.send(ctx, thread, text, steerOrStart)
}

// StartTurn hands text to the terminal's thread as a new turn, and fails
// while the app-server lists one in progress: it takes a turn/start then as
// input to that turn.
// shortcut: a turn that starts between the list and the turn/start still
// takes text, until the app-server offers a start that refuses a running turn.
func (c *Client) StartTurn(ctx context.Context, text string) error {
	return c.send(ctx, "", text, startOnly)
}

// SteerOnly never turns a late advisory into a new turn.
func (c *Client) SteerOnly(ctx context.Context, text string) error {
	return c.send(ctx, "", text, steerOnly)
}

type sendMode int

const (
	steerOrStart sendMode = iota
	startOnly
	steerOnly
)

func (c *Client) send(ctx context.Context, thread, text string, mode sendMode) error {
	// A frozen app-server answers no read either.
	readCtx, cancelRead := context.WithTimeout(ctx, sendTimeout)
	defer cancelRead()
	var err error
	if thread == "" {
		if thread, err = c.Conversation(readCtx); err != nil {
			return err
		}
	}
	turn, _ := c.runningTurn(readCtx, thread)
	if err = readCtx.Err(); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	if turn == "" && mode == steerOnly {
		return domain.ErrPromptNotSent
	}
	if turn != "" && mode == startOnly {
		return errors.New("codex app-server: a turn is running")
	}
	// The app-server may act on a request whose answer the caller does not
	// wait for, and a delivered message must not read as failed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	input := []textInput{{Type: "text", Text: text}}
	if turn != "" {
		_, err = acp.SendRequest[json.RawMessage](c.conn, ctx, "turn/steer", map[string]any{"threadId": thread, "expectedTurnId": turn, "input": input})
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || c.closed() {
			// Unanswered, the steer may still be applied, and a start
			// would then submit the text a second time.
			return fmt.Errorf("codex app-server: steer the running turn: %s", c.logged(ctx, "steer the running turn", err))
		}
		// The turn ended before the steer reached it.
		if mode == steerOnly {
			return fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
		}
		if thread, err = c.Conversation(ctx); err != nil {
			return err
		}
	}
	if _, err = acp.SendRequest[json.RawMessage](c.conn, ctx, "turn/start", map[string]any{"threadId": thread, "input": input}); err != nil {
		failure := c.logged(ctx, "start a turn", err)
		// Codex answered, refusing the turn.
		if ctx.Err() == nil && !c.closed() {
			return fmt.Errorf("%w: %s", ErrNoConversation, failure)
		}
		return fmt.Errorf("codex app-server: start a turn: %s", failure)
	}
	return nil
}

// Interrupt asks the app-server to stop the running turn of the terminal's
// thread, and does nothing when none runs. stopped waits for the answer,
// which Codex gives only once the turn has stopped.
func (c *Client) Interrupt(ctx context.Context) (stopped func() error, err error) {
	// A frozen app-server answers nothing, and a running one never answers
	// an interrupt that reaches its turn after the turn ended.
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	thread := c.Thread()
	turn, err := c.runningTurn(ctx, thread)
	if turn == "" {
		defer cancel()
		if err != nil && (c.Busy() || ctx.Err() != nil) {
			return nil, fmt.Errorf("codex app-server: find the turn to interrupt: %w", err)
		}
		return func() error { return nil }, nil
	}
	answer := make(chan error, 1)
	go func() {
		defer cancel()
		_, sendErr := acp.SendRequest[json.RawMessage](c.conn, ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn})
		answer <- sendErr
	}()
	return func() error {
		if sendErr := <-answer; sendErr != nil && c.Busy() {
			return fmt.Errorf("codex app-server: interrupt the turn: %w", sendErr)
		}
		return nil
	}, nil
}

// runningTurn is empty when the thread has no turn in progress, or none yet:
// the app-server lists no turns before the first message.
func (c *Client) runningTurn(ctx context.Context, thread string) (string, error) {
	turns, err := acp.SendRequest[struct {
		Data []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}](c.conn, ctx, "thread/turns/list", map[string]any{"threadId": thread, "limit": 1, "itemsView": "notLoaded"})
	if err != nil || len(turns.Data) == 0 || turns.Data[0].Status != "inProgress" {
		return "", err
	}
	return turns.Data[0].ID, nil
}

// LastMessage is the last agent message of thread's last turn, empty unless
// that turn completed. interrupted says the turn was cut off, as with Esc,
// which leaves the thread idle too.
func (c *Client) LastMessage(ctx context.Context, thread string) (message string, interrupted bool, err error) {
	turns, err := acp.SendRequest[struct {
		Data []struct {
			Status string `json:"status"`
			Items  []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"items"`
		} `json:"data"`
	}](c.conn, ctx, "thread/turns/list", map[string]any{"threadId": thread, "limit": 1, "itemsView": "summary"})
	if err != nil {
		return "", false, fmt.Errorf("codex app-server: list the last turn of thread %s: %w", thread, err)
	}
	if len(turns.Data) == 0 {
		return "", false, nil
	}
	last := turns.Data[0]
	if last.Status != "completed" {
		return "", last.Status == "interrupted", nil
	}
	for _, item := range slices.Backward(last.Items) {
		if item.Type == "agentMessage" {
			return item.Text, false, nil
		}
	}
	return "", false, nil
}

func (c *Client) read(ctx context.Context, id string) (thread, error) {
	res, err := acp.SendRequest[struct {
		Thread thread `json:"thread"`
	}](c.conn, ctx, "thread/read", map[string]any{"threadId": id})
	if err != nil {
		return thread{}, fmt.Errorf("codex app-server: read thread %s: %w", id, err)
	}
	return res.Thread, nil
}

// Conversation is the one main conversation the app-server has loaded,
// whatever its status, read afresh: the app-server cannot say which
// conversation the terminal shows, so with none or more than one there is
// none to send to.
func (c *Client) Conversation(ctx context.Context) (string, error) {
	loaded, err := acp.SendRequest[struct {
		Data []string `json:"data"`
	}](c.conn, ctx, "thread/loaded/list", struct{}{})
	var found []string
	for _, id := range loaded.Data {
		if err != nil {
			break
		}
		var t thread
		if t, err = c.read(ctx, id); err == nil && t.ID == id && t.terminal() && (t.Status == nil || t.Status.Type != "notLoaded") {
			found = append(found, id)
		}
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, ctx.Err())
	case err != nil:
		return "", fmt.Errorf("%w: %s", ErrNoConversation, c.logged(ctx, "find the main conversation", err))
	case len(found) == 0:
		return "", ErrNoneLoaded
	case len(found) > 1:
		return "", ErrNoConversation
	}
	return found[0], nil
}

// logged logs a failure to do what and returns only its kind: a message's
// row is shown to everyone in the workspace, and Codex's message and data
// can name threads, paths and people.
func (c *Client) logged(ctx context.Context, what string, err error) string {
	slog.Warn("codex app-server: "+what, "error", err)
	return c.failure(ctx, err)
}

// failure names the kind of a request's failure, and nothing Codex wrote.
func (c *Client) failure(ctx context.Context, err error) string {
	var reply *acp.RequestError
	switch {
	case c.closed():
		return "the connection to Codex closed"
	case ctx.Err() != nil:
		return "timed out"
	case errors.As(err, &reply):
		return fmt.Sprintf("Codex answered error %d", reply.Code)
	}
	return "unexpected reply from Codex"
}

func (c *Client) closed() bool {
	select {
	case <-c.conn.Done():
		return true
	default:
		return false
	}
}

// handle runs on the SDK's notification loop, which a request issued from it
// would wait on, so classification reads run beside it.
// A failure closes the client, as a connection the app-server lost.
func (c *Client) handle(_ context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
	contain.Run("handle a Codex app-server's message", c.cfg.Session, func() { c.dispatch(method, params) }, c.failed)
	// Notifications take no answer. The app-server asks only the client that
	// started a turn, and Aether's turns run without approvals or questions,
	// so no request needs one either.
	return nil, nil
}

func (c *Client) failed(error) { _ = c.Close() }

func (c *Client) dispatch(method string, params json.RawMessage) {
	switch method {
	case "thread/started":
		var p struct {
			Thread thread `json:"thread"`
		}
		if json.Unmarshal(params, &p) == nil && p.Thread.ID != "" {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.threads[p.Thread.ID] = p.Thread.terminal()
			if p.Thread.terminal() {
				c.follow(p.Thread.ID)
			}
		}
	case "thread/status/changed":
		var p struct {
			ThreadID string       `json:"threadId"`
			Status   threadStatus `json:"status"`
		}
		if json.Unmarshal(params, &p) == nil && p.ThreadID != "" {
			c.changed(p.ThreadID, p.Status)
		}
	}
}

// changed follows a thread the client has not seen start, such as one the
// terminal resumed, once a read shows it is a terminal thread. A known one
// is followed when work starts there or it loads again: the thread the
// terminal left goes idle and unloads.
func (c *Client) changed(id string, s threadStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	terminal, known := c.threads[id]
	resumed := c.unloaded[id] && s.Type != "notLoaded"
	if s.Type == "notLoaded" {
		c.unloaded[id] = true
	} else {
		delete(c.unloaded, id)
	}
	switch {
	case id == c.main:
		c.setStatus(s)
	case known:
		if terminal && (s.Type == "active" || resumed) {
			c.follow(id)
			c.setStatus(s)
		}
	default:
		_, reading := c.unread[id]
		c.unread[id] = s
		if !reading {
			contain.Go("read a Codex thread", c.cfg.Session, func() { c.classify(id) }, c.failed)
		}
	}
}

func (c *Client) classify(id string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.conn.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	c.mu.Lock()
	selections := c.selections
	c.mu.Unlock()
	t, err := c.read(ctx, id)
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.unread[id]
	delete(c.unread, id)
	if err != nil {
		return
	}
	c.threads[id] = t.terminal()
	if t.terminal() && c.selections == selections {
		c.follow(id)
		c.setStatus(s)
	}
}

// follow and setStatus run under c.mu.
func (c *Client) follow(id string) {
	if id == c.main {
		return
	}
	c.main, c.status = id, 0
	c.threads[id] = true
	c.selections++
}

func (c *Client) setStatus(s threadStatus) {
	status := s.status()
	if status == 0 || status == c.status {
		return
	}
	c.status = status
	if c.cfg.OnStatus != nil {
		c.cfg.OnStatus(c.main, status)
	}
}
