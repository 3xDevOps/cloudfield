package sshd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// maxSubsystemHeaderBytes bounds the single JSON header line the
	// events, attach, and setup subsystems read before their stream
	// begins. Those requests are a handful of short fields; the shared
	// protocol.MaxLineBytes cap is sized for control-channel configuration
	// imports and would let one channel buffer 96 MiB here.
	maxSubsystemHeaderBytes = 4 << 10
	// maxPendingLineBytes bounds one control-channel request line while
	// the caller is still pending: server.info, all a pending member may
	// call, is a ~100 byte line.
	maxPendingLineBytes = 64 << 10
)

// serveControl runs the NDJSON JSON-RPC loop on an aether-control
// subsystem channel: requests in, responses out, strictly in order.
//
// The 96 MiB line budget belongs to approved members (config.import sends
// base64 blobs up to its request cap). handleRequest can only refuse a
// pending member after the line has been read, so until the store says
// the caller is approved each line is capped at a request-sized limit.
// Pending state is re-read before each line, so approval unblocks the
// connection the member already holds.
func (s *Server) serveControl(ctx context.Context, member domain.MemberID, ch ssh.Channel, abortConn func()) {
	defer func() {
		sendExitStatus(ch, 0)
		_ = ch.Close()
	}()
	input := &controlFrameReader{
		server: s, member: member, ctx: ctx, abort: abortConn,
		capped: capReader{r: ch},
	}
	r := bufio.NewReaderSize(input, maxPendingLineBytes)
	for ctx.Err() == nil {
		if !s.serveControlFrame(ctx, member, ch, r, input) {
			return
		}
	}
}

// Each call owns the line, decoded request, handler result and admission.
// Nothing large is retained by the persistent channel between calls.
func (s *Server) serveControlFrame(ctx context.Context, member domain.MemberID, ch ssh.Channel, r *bufio.Reader, input *controlFrameReader) bool {
	input.capped.left = int64(maxPendingLineBytes - r.Buffered())
	if !input.approved {
		m, err := s.memberFor(ctx, member)
		input.approved = err == nil && !m.Pending
	}
	input.begin(r.Buffered() > 0)
	defer input.finish()
	line, err := readControlLine(r)
	if errors.Is(err, errControlFrameBusy) && ctx.Err() == nil {
		return refuseControlFrame(ch, r, input, line, err)
	}
	if err != nil || ctx.Err() != nil {
		return false
	}
	input.readDone()
	if len(bytes.TrimSpace(line)) == 0 {
		return true
	}
	slot := &afterResponse{}
	ctx = context.WithValue(ctx, frameReleaseKey{}, func(maxLine int) {
		if len(line) <= maxLine {
			input.releaseSlot()
		}
	})
	resp := s.handleRequest(context.WithValue(ctx, afterResponseKey{}, slot), member, line)
	// Do not answer after channel/server teardown. An update that committed
	// for a caller who has gone still restarts: it has replaced the binaries
	// and closed the server to launches. A server that is stopping does not.
	if ctx.Err() != nil {
		if slot.fn != nil && s.authCtx().Err() == nil {
			slot.fn()
		}
		return false
	}
	return respond(ch, resp, slot) == nil
}

// maxControlFrames is how many expanded control frames the server reads at
// once, one per member.
const maxControlFrames = 2

var (
	errControlFrameBusy = errors.New("server is busy")
	errMemberFrameBusy  = fmt.Errorf("%w: you already have a large request in progress; try again", errControlFrameBusy)
	errServerFrameBusy  = fmt.Errorf("%w: %d large requests are in progress; try again", errControlFrameBusy, maxControlFrames)
)

// readControlLine is protocol.ReadLine, but on a read error it returns the
// part of the line read before it: a refused expanded frame is answered
// with the id at its start.
func readControlLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > protocol.MaxLineBytes {
			return nil, fmt.Errorf("protocol: line exceeds %d bytes", protocol.MaxLineBytes)
		}
		switch err {
		case nil:
			return line[:len(line)-1], nil
		case bufio.ErrBufferFull:
			continue
		default:
			return line, err
		}
	}
}

// refuseControlFrame answers a frame that found no expanded slot with
// busy, then reads and drops the rest of its line under the frame's own
// deadlines, keeping none of it, so the channel stays open for the next
// call. It reports whether the channel is still usable.
func refuseControlFrame(ch ssh.Channel, r *bufio.Reader, input *controlFrameReader, prefix []byte, busy error) bool {
	input.capped.left = -1
	// Only the id outlives the part already read; the drain holds no more than the reader's buffer.
	id := requestID(prefix)
	// The probe byte admission dropped counts toward the line.
	read := len(prefix) + 1
	for !input.ended {
		chunk, err := r.ReadSlice('\n')
		read += len(chunk)
		if read > protocol.MaxLineBytes {
			return false
		}
		if err == nil {
			break
		}
		if err != bufio.ErrBufferFull {
			return false
		}
	}
	input.ended = false
	input.replying()
	return writeJSONLine(ch, protocol.Response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &protocol.Error{Code: protocol.CodeUnavailable, Message: busy.Error()},
	}) == nil
}

// requestID is the id of the request whose line starts with prefix, null
// when the prefix does not hold it.
func requestID(prefix []byte) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(prefix))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		// A number cut by the prefix's end decodes as a shorter one: only a
		// value with a byte after it inside the prefix is whole.
		if key == "id" {
			if dec.InputOffset() < int64(len(prefix)) {
				return value
			}
			return nil
		}
	}
	return nil
}

// capReader stops at the small budget even for approved members. Probe one
// additional byte before admission, so an idle channel (including one parked
// exactly at the small budget) never reserves a large-frame slot. The probe
// cannot cause ReadLine to grow its buffer until admission succeeds.
type controlFrameReader struct {
	server   *Server
	member   domain.MemberID
	ctx      context.Context
	abort    func()
	capped   capReader
	approved bool
	expanded bool
	// ended: the byte a refused frame's admission read was its newline.
	ended bool

	mu       sync.Mutex
	timer    *time.Timer
	started  time.Time
	progress time.Time
	reading  bool
	active   bool
}

func (r *controlFrameReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	var n int
	var err error
	if r.capped.left == 0 && r.approved {
		n, err = r.capped.r.Read(p[:1])
		if n > 0 {
			r.recordProgress()
			if busy := r.server.claimControlFrame(r.member); busy != nil {
				// The probe byte is dropped; when it ended the line, nothing is left to drain.
				r.ended = p[0] == '\n'
				return 0, busy
			}
			r.expanded = true
			r.capped.left = -1
		}
	} else {
		n, err = r.capped.Read(p)
		if n > 0 {
			r.recordProgress()
		}
	}
	return n, err
}

func (s *Server) claimControlFrame(member domain.MemberID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.controlFrames[member]; held {
		return errMemberFrameBusy
	}
	if len(s.controlFrames) >= maxControlFrames {
		return errServerFrameBusy
	}
	s.controlFrames[member] = struct{}{}
	return nil
}

func (r *controlFrameReader) begin(buffered bool) {
	r.mu.Lock()
	r.reading = true
	r.mu.Unlock()
	if buffered {
		r.recordProgress()
	}
}

func (r *controlFrameReader) recordProgress() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = time.Now()
	if !r.active {
		r.active = true
		r.started = r.progress
		r.timer = time.AfterFunc(min(r.server.cfg.controlReadIdleTimeout, r.server.cfg.controlFrameTimeout), r.expire)
	}
}

// A single timer checks the latest progress under the mutex rather than
// racing Reset against a callback on every channel read. Expanded frames keep
// the absolute timer through dispatch and response, including a blocked peer.
func (r *controlFrameReader) expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return
	}
	deadline := r.started.Add(r.server.cfg.controlFrameTimeout)
	if idle := r.progress.Add(r.server.cfg.controlReadIdleTimeout); r.reading && idle.Before(deadline) {
		deadline = idle
	}
	if remaining := time.Until(deadline); remaining > 0 {
		r.timer.Reset(remaining)
		return
	}
	r.abort()
}

func (r *controlFrameReader) readDone() {
	r.mu.Lock()
	r.reading = false
	if !r.expanded {
		r.active = false
		if r.timer != nil {
			r.timer.Stop()
		}
	}
	r.mu.Unlock()
}

// replying ends a refused frame's read but keeps its absolute deadline, as
// an expanded frame's, over the busy answer a peer can block.
func (r *controlFrameReader) replying() {
	r.mu.Lock()
	r.reading = false
	r.mu.Unlock()
}

type frameReleaseKey struct{}

// releaseSlot gives up an expanded frame's slot before the frame is done,
// for a handler that has checked its params and then waits long, so it
// does not hold one of the server's two slots while it waits.
func (r *controlFrameReader) releaseSlot() {
	r.mu.Lock()
	expanded := r.expanded
	r.expanded = false
	r.mu.Unlock()
	if expanded {
		r.server.mu.Lock()
		delete(r.server.controlFrames, r.member)
		r.server.mu.Unlock()
	}
}

func (r *controlFrameReader) finish() {
	r.mu.Lock()
	r.active = false
	if r.timer != nil {
		r.timer.Stop()
	}
	r.mu.Unlock()
	r.releaseSlot()
}

// respond writes one response and then runs whatever the handler deferred,
// in that order.
//
// The deferred work runs even when the write failed. Its only user is the
// server self-update, which has already replaced the binaries by the time
// it gets here: a client that vanished mid-call would otherwise leave the
// server running the old image, reporting the update as applied, and
// holding its one update slot for the rest of the process's life. The
// client can reconnect; a swap with no restart cannot fix itself.
func respond(w io.Writer, resp protocol.Response, slot *afterResponse) error {
	err := writeJSONLine(w, resp)
	if slot.fn != nil {
		slot.fn()
	}
	return err
}

// afterResponse is one request's slot for work that must not run until the
// server has tried to write its response. The server self-update uses it
// because it re-executes the binary, and a member merge because it closes
// the caller's connection: a client that never saw the result could not
// tell either from a dropped connection.
type afterResponse struct{ fn func() }

type afterResponseKey struct{}

// deferUntilResponded registers fn to run once this request's response has
// been written, reporting whether there was a slot to register it in. A
// handler reached from anywhere but the control loop gets false and
// decides for itself.
func deferUntilResponded(ctx context.Context, fn func()) bool {
	slot, ok := ctx.Value(afterResponseKey{}).(*afterResponse)
	if !ok {
		return false
	}
	slot.fn = fn
	return true
}

func writeJSONLine(w io.Writer, v any) error {
	out, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(out, '\n'))
	return err
}

func (s *Server) handleRequest(ctx context.Context, member domain.MemberID, line []byte) protocol.Response {
	req, resp, valid := protocol.ParseRequest(line)
	if !valid {
		return resp
	}
	result, rpcErr := s.dispatch(ctx, member, req.Method, req.Params)
	if rpcErr != nil {
		resp.Error = rpcErr
		return resp
	}
	resp.Result = result
	return resp
}

// dispatch runs one control-channel method for member: the SSH control
// loop and the in-process client (Local) both call it, so the version and
// pending gates and the per-call capability checks have one
// implementation. The version gate runs before the method lookup: a
// method an older client names may no longer exist.
func (s *Server) dispatch(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if !ungatedMethods[method] {
		if perr := s.upgradeRequired(ctx); perr != nil {
			return nil, perr
		}
	}
	handler, ok := methodHandlers[method]
	if !ok || s.cfg.ConnectionSignIn == nil && strings.HasPrefix(method, "connection.") {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	// Re-validate the caller per request. Pending members may call only
	// server.info; everything else is denied until a super admin links
	// their GitHub account.
	m, err := s.memberFor(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if m.Pending && method != protocol.MethodServerInfo {
		return nil, &protocol.Error{
			Code:    protocol.CodeDenied,
			Message: "this member is pending, and nobody admitted it; ask a super admin to link your GitHub account to it: cloudfield member link --github <login> --member " + string(member),
		}
	}
	if perr := connectorScopeRefusal(ctx, method); perr != nil {
		s.auditCall(ctx, member, method, params, nil, perr, false)
		return nil, perr
	}
	if perr := s.grantBackstop(ctx, member, method, params); perr != nil {
		s.auditCall(ctx, member, method, params, nil, perr, false)
		return nil, perr
	}
	note := new(auditNote)
	ctx = context.WithValue(ctx, auditNoteKey{}, note)
	if strings.HasPrefix(method, "connection.") {
		via, _, _ := auditVia(ctx)
		ctx = store.WithConnectionAuditVia(ctx, via)
	}
	result, rpcErr := handler(s, ctx, member, params)
	if rpcErr != nil {
		rpcErr = s.freeableHolding(ctx, member, rpcErr)
		s.auditCall(ctx, member, method, params, nil, rpcErr, note.changed)
		return nil, rpcErr
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "marshal result: " + err.Error()}
	}
	s.auditCall(ctx, member, method, params, raw, nil, note.changed)
	return raw, nil
}

type methodHandler func(s *Server, ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error)

var methodHandlers = map[string]methodHandler{}

// registerMethod adds a control-channel handler. Call from init() so later
// waves can add methods without editing a central map.
func registerMethod(name string, h methodHandler) {
	if name == "" || h == nil {
		panic("sshd: registerMethod requires a name and handler")
	}
	if _, dup := methodHandlers[name]; dup {
		panic("sshd: duplicate method handler: " + name)
	}
	methodHandlers[name] = h
}

func init() {
	registerMethod(protocol.MethodServerInfo, (*Server).serverInfo)
	registerMethod(protocol.MethodWorkspaceList, (*Server).workspaceList)
	registerMethod(protocol.MethodWorkspaceGet, (*Server).workspaceGet)
	registerMethod(protocol.MethodMemberList, (*Server).memberList)
	registerMethod(protocol.MethodRunList, (*Server).runList)
	registerMethod(protocol.MethodRunGet, (*Server).runGet)
	registerMethod(protocol.MethodRunPull, (*Server).runPull)
}

// decodeParams is the control channel's spelling of protocol.DecodeParams:
// the handlers report a bad body as "invalid params: ...".
func decodeParams[T any](raw json.RawMessage) (T, *protocol.Error) {
	p, err := protocol.DecodeParams[T](raw)
	if err != nil {
		return p, invalidParams("invalid params: " + err.Error())
	}
	return p, nil
}

// decodeLaunchParams is decodeParams refusing fields T does not have: a
// launch that dropped a misspelled or unsupported option would start
// without it.
func decodeLaunchParams[T any](raw json.RawMessage) (T, *protocol.Error) {
	var p T
	if len(raw) == 0 {
		return p, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return p, invalidParams("unknown param " + field + "; this server does not support it")
		}
		return p, invalidParams("invalid params: " + err.Error())
	}
	if _, err := dec.Token(); err != io.EOF {
		return p, invalidParams("invalid params: data after the params object")
	}
	return p, nil
}

func invalidParams(msg string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: msg}
}
