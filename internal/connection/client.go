// Package connection runs one tool operation over a caller-supplied MCP transport.
package connection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	wirejson "github.com/segmentio/encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/version"
)

var (
	ErrLimit         = errors.New("MCP response exceeds the limit")
	ErrInvalidList   = errors.New("invalid MCP tool list")
	ErrInputRequired = errors.New("MCP server requested additional input")
	ErrInvalidCall   = errors.New("expected one listed tool and a JSON object")
	ErrTransport     = errors.New("MCP transport or protocol error")
)

type Error struct {
	Stage      string
	StatusCode int
	Dispatched bool
	Cause      error
	Outside    string
}

func (e *Error) Error() string {
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s (HTTP %d): %v", e.Stage, e.StatusCode, e.Cause)
	}
	return fmt.Sprintf("%s: %v", e.Stage, e.Cause)
}

func (e *Error) Unwrap() error { return e.Cause }

type Result struct {
	Text       []string
	Structured json.RawMessage
	Outcome    string
}

type operationKey struct{}
type operation struct {
	status     atomic.Int32
	dispatched atomic.Bool
}

// RecordStatus passes the response status from the supplied transport to the caller.
func RecordStatus(ctx context.Context, code int) {
	if op, ok := ctx.Value(operationKey{}).(*operation); ok {
		op.status.Store(int32(code))
	}
}

func (op *operation) failure(stage string, err error) error {
	e := &Error{Stage: stage, StatusCode: int(op.status.Load()), Dispatched: op.dispatched.Load(), Cause: ErrTransport}
	var auth *AuthError
	if errors.As(err, &auth) {
		e.Cause = auth
		return e
	}
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled, ErrLimit, ErrInputRequired, ErrInvalidList, ErrInvalidCall} {
		if errors.Is(err, cause) {
			e.Cause = cause
			return e
		}
	}
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) {
		if rpc.Code == mcp.CodeURLElicitationRequired {
			e.Cause = ErrInputRequired
		}
		e.Outside = rpc.Message[:min(len(rpc.Message), 1024)]
	}
	return e
}

// A session spans a single list and at most one call. The caller closes it
// after that operation, including when List or Call returns an error.
type Session struct {
	client *mcp.ClientSession
	wire   *wire
	mu     sync.Mutex
	listed bool
	names  map[string]bool
}

func Open(ctx context.Context, transport mcp.Transport) (*Session, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "cloudfield", Version: version.Version}, &mcp.ClientOptions{
		Logger:         slog.New(slog.DiscardHandler),
		Capabilities:   &mcp.ClientCapabilities{},
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	op := new(operation)
	w := &wire{transport: transport}
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		var stop error
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if stop != nil {
				return nil, stop
			}
			if _, ok := req.GetParams().(*mcp.InitializedParams); ok {
				version := req.GetSession().(*mcp.ClientSession).InitializeResult().ProtocolVersion
				w.legacy.Store(&version)
			}
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			res, err := next(ctx, method, req)
			// Only protocol negotiation may continue from discovery to initialize.
			if method == "server/discover" && err != nil && !w.discoveryFallback(int(op.status.Load()), err) {
				stop = err
			}
			if page, ok := res.(*mcp.ListToolsResult); ok && slices.Contains(page.Tools, nil) {
				return nil, ErrInvalidList
			}
			return res, err
		}
	})
	cs, err := client.Connect(context.WithValue(ctx, operationKey{}, op), w, nil)
	if err != nil {
		if w.Connection != nil {
			_ = w.Close()
		}
		return nil, op.failure("open", err)
	}
	return &Session{client: cs, wire: w}, nil
}

func (s *Session) Close() error {
	if err := s.client.Close(); err != nil {
		return new(operation).failure("close", err)
	}
	return nil
}

func (s *Session) List(ctx context.Context) ([]Tool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listed {
		return nil, &Error{Stage: "list", Cause: ErrInvalidList}
	}
	s.listed = true
	names := map[string]bool{}
	cursors := map[string]bool{}
	var tools []Tool
	var cursor string
	var total int
	for range 32 {
		op := new(operation)
		if err := ctx.Err(); err != nil {
			return nil, op.failure("list", err)
		}
		page, err := s.client.ListTools(context.WithValue(ctx, operationKey{}, op), &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, op.failure("list", err)
		}
		raw := s.wire.reply.Load()
		if raw == nil || raw.Tools == nil || len(raw.Tools) != len(page.Tools) {
			return nil, op.failure("list", ErrInvalidList)
		}
		if len(tools)+len(page.Tools) > 1024 {
			return nil, op.failure("list", ErrLimit)
		}
		for i, tool := range raw.Tools {
			if names[tool.Name] || tool.Name != page.Tools[i].Name || page.Tools[i].InputSchema == nil {
				return nil, op.failure("list", ErrInvalidList)
			}
			size, err := tool.pin()
			if err != nil {
				return nil, op.failure("list", err)
			}
			total += size
			if total > 4<<20 {
				return nil, op.failure("list", ErrLimit)
			}
			names[tool.Name] = true
			tools = append(tools, tool)
		}
		if err := ctx.Err(); err != nil {
			return nil, op.failure("list", err)
		}
		cursor = page.NextCursor
		if cursor == "" {
			s.names = names
			return tools, nil
		}
		if cursors[cursor] {
			return nil, op.failure("list", ErrInvalidList)
		}
		cursors[cursor] = true
	}
	return nil, &Error{Stage: "list", Cause: ErrLimit}
}

func (s *Session) Call(ctx context.Context, name string, arguments json.RawMessage) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op := new(operation)
	stop := func(err error) (Result, error) { return Result{Outcome: "stopped"}, op.failure("call", err) }
	allowed := s.names[name]
	s.names = nil
	if !allowed || !json.Valid(arguments) || bytes.TrimSpace(arguments)[0] != '{' {
		return stop(ErrInvalidCall)
	}
	if err := ctx.Err(); err != nil {
		return stop(err)
	}
	res, err := s.client.CallTool(context.WithValue(ctx, operationKey{}, op), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return stop(err)
	}
	if res.NeedsInput() || res.InputRequests != nil {
		return stop(ErrInputRequired)
	}
	raw := s.wire.reply.Load()
	if raw == nil || raw.Content == nil {
		return stop(ErrTransport)
	}
	out := Result{Outcome: "success", Structured: raw.Structured}
	if res.IsError {
		out.Outcome = "tool_error"
	}
	for _, block := range res.Content {
		if text, ok := block.(*mcp.TextContent); ok {
			out.Text = append(out.Text, text.Text)
		}
	}
	return out, nil
}

func (w *wire) discoveryFallback(status int, err error) bool {
	if status == http.StatusNotFound {
		return w.methodNotFound.Load()
	}
	legacy := status == http.StatusBadRequest || status == http.StatusMethodNotAllowed
	if !legacy && status != 0 && (status < 200 || status >= 300) {
		return false
	}
	if errors.Is(err, ErrLimit) || errors.Is(err, ErrInputRequired) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rpc *jsonrpc.Error
	if !errors.As(err, &rpc) {
		return legacy
	}
	switch rpc.Code {
	case jsonrpc.CodeMethodNotFound, jsonrpc.CodeInvalidRequest, jsonrpc.CodeInvalidParams, mcp.CodeUnsupportedProtocolVersion:
		return true
	case -32005: // The SDK wraps plain HTTP discovery errors in ErrRejected.
		return legacy
	}
	return false
}

// Retain exact schema numbers, annotations and structured output before SDK
// decoding. Compare list lengths after the SDK applies its tool filter.
type reply struct {
	Tools         []Tool            `json:"tools"`
	Content       []json.RawMessage `json:"content"`
	Structured    json.RawMessage   `json:"structuredContent"`
	ResultType    string            `json:"resultType"`
	InputRequests json.RawMessage   `json:"inputRequests"`
}

type wireCallKey struct{}

type wireCall struct {
	streamErr atomic.Pointer[error]
	pingReply chan error
	id        jsonrpc.ID
	ctx       context.Context
}

type wire struct {
	mcp.Connection
	transport      mcp.Transport
	httpBase       http.RoundTripper
	legacy         atomic.Pointer[string]
	methodNotFound atomic.Bool
	pending        atomic.Pointer[wireCall]
	reply          atomic.Pointer[reply]
}

func (w *wire) Connect(ctx context.Context) (mcp.Connection, error) {
	transport := w.transport
	if stream, ok := transport.(*mcp.StreamableClientTransport); ok {
		t := *stream
		client := http.DefaultClient
		if t.HTTPClient != nil {
			client = t.HTTPClient
		}
		c := *client
		w.httpBase = c.Transport
		if w.httpBase == nil {
			w.httpBase = http.DefaultTransport
		}
		c.Transport = w
		t.HTTPClient = &c
		transport = &t
	}
	conn, err := transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	w.Connection = conn
	return w, nil
}

// Legacy sessions carry the negotiated version in the HTTP header alone.
// Keep it local to this session, including the final DELETE.
func (w *wire) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost {
		req = req.WithContext(context.WithValue(req.Context(), operationKey{}, nil))
	}
	if version := w.legacy.Load(); version != nil {
		req = req.Clone(req.Context())
		req.Header.Set("Mcp-Protocol-Version", *version)
	}
	res, err := w.httpBase.RoundTrip(req)
	if err == nil && req.Method == http.MethodPost {
		RecordStatus(req.Context(), res.StatusCode)
		// An initial discovery 404 can be a protocol reply. Only the
		// matching method-not-found error permits legacy initialization.
		if res.StatusCode == http.StatusNotFound && req.Header.Get("Mcp-Method") == "server/discover" {
			call := w.pending.Load()
			data, readErr := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
			if call != nil && readErr == nil && len(data) <= 1<<20 && json.Valid(data) {
				msg, decodeErr := jsonrpc.DecodeMessage(data)
				response, ok := msg.(*jsonrpc.Response)
				var rpc *jsonrpc.Error
				w.methodNotFound.Store(decodeErr == nil && ok && response.ID == call.id && len(response.Result) == 0 &&
					errors.As(response.Error, &rpc) && rpc.Code == jsonrpc.CodeMethodNotFound)
			}
		}
	}
	return res, err
}

func (w *wire) Write(ctx context.Context, msg jsonrpc.Message) error {
	if r, ok := msg.(*jsonrpc.Request); ok {
		// A canceled operation ends its single-use session. Keep every
		// network write within that operation's lifetime.
		if r.Method == "notifications/cancelled" {
			return nil
		}
		RecordStatus(ctx, 0)
		if r.IsCall() {
			w.reply.Store(nil)
			call := &wireCall{id: r.ID, ctx: ctx}
			w.pending.Store(call)
			ctx = context.WithValue(ctx, wireCallKey{}, call)
			if r.Method == "tools/call" {
				ctx.Value(operationKey{}).(*operation).dispatched.Store(true)
			}
		}
	} else if _, ok := msg.(*jsonrpc.Response); ok {
		// Ping replies share the live call's deadline and have no status
		// of their own to report to the caller.
		call := w.pending.Load()
		if call == nil {
			return nil
		}
		ctx = context.WithValue(call.ctx, operationKey{}, nil)
		err := w.Connection.Write(ctx, msg)
		if call.pingReply != nil {
			call.pingReply <- err
		}
		return err
	}
	return w.Connection.Write(ctx, msg)
}

func (w *wire) Read(ctx context.Context) (jsonrpc.Message, error) {
	// The SDK replies asynchronously. Finish the ping POST before
	// accepting another event from the same HTTP call.
	if call := w.pending.Load(); call != nil && call.pingReply != nil {
		select {
		case err := <-call.pingReply:
			if err != nil {
				return nil, err
			}
			call.pingReply = nil
		case <-call.ctx.Done():
			return nil, call.ctx.Err()
		}
	}
	msg, err := w.Connection.Read(ctx)
	req := w.pending.Load()
	if err != nil {
		if req != nil {
			if cause := req.streamErr.Load(); cause != nil {
				return nil, *cause
			}
		}
		return nil, err
	}
	if incoming, ok := msg.(*jsonrpc.Request); ok && incoming.IsCall() {
		if incoming.Method != "ping" {
			return nil, ErrInputRequired
		}
		if w.httpBase != nil && req != nil {
			req.pingReply = make(chan error, 1)
		}
	}
	r, ok := msg.(*jsonrpc.Response)
	if !ok {
		return msg, nil
	}
	if req == nil || r.ID != req.id || !w.pending.CompareAndSwap(req, nil) {
		return nil, ErrTransport
	}
	if r.Error != nil {
		// Keep the guarded stream's typed reason when the SDK reports an
		// interrupted response. A completed RPC retains its own error.
		var rpc *jsonrpc.Error
		if cause := req.streamErr.Load(); cause != nil && !errors.As(r.Error, &rpc) {
			r.Error = *cause
		}
		return msg, nil
	}
	var data reply
	rest, err := wirejson.Parse(r.Result, &data, wirejson.DontMatchCaseInsensitiveStructFields)
	switch {
	case err != nil || len(rest) != 0:
		r.Error = ErrTransport
	case data.ResultType == "input_required" || data.InputRequests != nil:
		r.Error = ErrInputRequired
	default:
		w.reply.Store(&data)
	}
	return msg, nil
}
