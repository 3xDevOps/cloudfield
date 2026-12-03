package webgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// MaxRequestBody bounds ordinary API request bodies.
const MaxRequestBody = 1 << 20

const (
	maxTerminalImageRequestBody = 12 << 20
	// A config import request, home upload or attached file carries up to
	// 64 MiB decoded in base64 JSON; leave room for encoding and framing
	// without limiting directory size.
	maxConfigImportRequestBody = 96 << 20
	// JSON escaping can expand a supported 64 MiB editor document sixfold;
	// leave room for the remaining request fields while bounding memory.
	maxEditorWriteRequestBody = 6*(64<<20) + MaxRequestBody
	// 120 s of 16 kHz PCM16 WAV is 5 MiB in base64, plus hints.
	maxDictationRequestBody = 6 << 20
	// A member.import request carries an export file of up to 4 MiB
	// (portable.MaxBytes) in base64, plus its options.
	maxMemberImportRequestBody = 4*(4<<20)/3 + MaxRequestBody
)

// importMethods are the imports that share the gateway's two admission
// slots and its transfer deadlines, each with the noun its busy refusal uses.
var importMethods = map[string]string{
	protocol.MethodConfigImport: "configuration",
	protocol.MethodMemberImport: "member",
}

func requestBodyLimit(method string) int64 {
	switch method {
	case protocol.MethodTerminalImage:
		return maxTerminalImageRequestBody
	case protocol.MethodConfigImport, protocol.MethodHomeUpload, protocol.MethodTerminalFile, protocol.MethodFilesUpload:
		return maxConfigImportRequestBody
	case protocol.MethodFilesWrite, protocol.MethodConfigWrite, protocol.MethodHomeWrite:
		return maxEditorWriteRequestBody
	case protocol.MethodDictationTranscribe:
		return maxDictationRequestBody
	case protocol.MethodMemberImport:
		return maxMemberImportRequestBody
	default:
		return MaxRequestBody
	}
}

// handleAPI serves POST /api/v1/{method}: the path segment is the
// control-channel method name and the body is its params. There is no
// method allowlist: the backend carries the caller's own authority, and
// every call still passes the server's capability checks.
//
// The body must be declared application/json. A cross-site page can post
// a text/plain body without a CORS preflight, and on the server gateway
// nothing else stands between it and the member's authority; a JSON
// content type forces the preflight, which the gateway never answers.
func (g *Gateway) handleAPI(w http.ResponseWriter, r *http.Request) {
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	var refusalData json.RawMessage
	if r.PathValue("method") == protocol.MethodConfigImport {
		refusalData = json.RawMessage(`{"config_import_not_started":true}`)
	}
	if mediaType, _, cerr := mime.ParseMediaType(r.Header.Get("Content-Type")); cerr != nil || mediaType != "application/json" {
		WriteError(w, http.StatusUnsupportedMediaType, &protocol.Error{
			Code:    protocol.CodeInvalidRequest,
			Message: "request body must be application/json",
			Data:    refusalData,
		})
		return
	}
	var body []byte
	var err error
	writeError := WriteError
	method := r.PathValue("method")
	what, admitted := importMethods[method]
	if admitted {
		select {
		case g.configImports <- struct{}{}:
			defer func() { <-g.configImports }()
		default:
			// Do not let net/http drain an unread rejected HTTP/1 body.
			w.Header().Set("Connection", "close")
			WriteError(w, http.StatusServiceUnavailable, &protocol.Error{
				Code: protocol.CodeUnavailable, Message: what + " import capacity is busy; retry later",
				Data: refusalData,
			})
			return
		}
		// A read error can quote a whole trailer line, escaped to several
		// times net/http's buffers, so every reply under the slot is bounded.
		writeError = func(w http.ResponseWriter, status int, e *protocol.Error) {
			var envelope bytes.Buffer
			_ = json.NewEncoder(&envelope).Encode(ErrorBody{Error: e})
			g.writeImportReply(w, r, status, envelope.Bytes())
		}
		var status int
		body, status, err = g.readImportBody(w, r, requestBodyLimit(method))
		if err != nil {
			w.Header().Set("Connection", "close")
			code := protocol.CodeParse
			if status == http.StatusInternalServerError {
				code = protocol.CodeInternal
			}
			writeError(w, status, &protocol.Error{Code: code, Message: "read body: " + err.Error(), Data: refusalData})
			return
		}
	} else {
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, requestBodyLimit(method)))
		if err != nil {
			WriteError(w, http.StatusBadRequest, &protocol.Error{Code: protocol.CodeParse, Message: "read body: " + err.Error()})
			return
		}
	}
	params := json.RawMessage(bytes.TrimSpace(body))
	if len(params) == 0 {
		params = nil
	} else if !json.Valid(params) {
		writeError(w, http.StatusBadRequest, &protocol.Error{Code: protocol.CodeParse, Message: "request body is not valid JSON", Data: refusalData})
		return
	}
	result, perr := backend.Call(r.Context(), method, params)
	if perr != nil {
		writeError(w, StatusFor(perr.Code), perr)
		return
	}
	if admitted {
		g.writeImportReply(w, r, http.StatusOK, result)
		return
	}
	writeResult(w, result)
}

// readImportBody uses socket/stream deadlines, not a detached body
// reader: a timeout must unblock the read and release its buffer and slot.
func (g *Gateway) readImportBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, int, error) {
	controller := http.NewResponseController(w)
	reader := &importTransfer{
		reader:     http.MaxBytesReader(w, r.Body, limit),
		controller: controller,
		ctx:        r.Context(),
		idle:       g.configImportIdle,
		end:        time.Now().Add(g.configImportDuration),
		writes:     r.ProtoMajor == 1,
	}
	if err := controller.SetReadDeadline(reader.deadline()); err != nil {
		// Wrappers must expose Unwrap or SetReadDeadline. An unsupported
		// writer is not permission to accept an unbounded-lifetime upload.
		return nil, http.StatusInternalServerError, err
	}
	if reader.writes {
		defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	}
	canceled := make(chan struct{})
	stop := context.AfterFunc(r.Context(), func() {
		_ = controller.SetReadDeadline(time.Now())
		close(canceled)
	})
	body, err := io.ReadAll(reader)
	if !stop() {
		<-canceled
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrDeadlineExceeded) || r.Context().Err() != nil {
			status = http.StatusRequestTimeout
		}
		return nil, status, err
	}
	// Stop/join cancellation before resetting: a late callback must not
	// poison a keepalive connection's next request.
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return body, http.StatusOK, nil
}

type connKey struct{}

// writeImportReply holds an import's slot only while its reply is being
// written: each chunk gets the body's idle limit, the whole reply its total.
func (g *Gateway) writeImportReply(w http.ResponseWriter, r *http.Request, status int, result []byte) {
	t := importTransfer{controller: http.NewResponseController(w), idle: g.configImportIdle, end: time.Now().Add(g.configImportDuration)}
	overdue := newOverdueCloser(r)
	defer overdue.disarm()
	arm := func() error {
		deadline := t.deadline()
		overdue.arm(deadline)
		return t.controller.SetWriteDeadline(deadline)
	}
	w.Header().Set("Content-Type", "application/json")
	if len(result) == 0 {
		result = []byte("{}")
	}
	if arm() != nil {
		// A writer without deadlines gets no body it could block on.
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	for len(result) > 0 {
		n := min(len(result), 64<<10)
		if arm() != nil {
			return
		}
		if _, err := w.Write(result[:n]); err != nil {
			return
		}
		result = result[n:]
	}
	if arm() == nil && t.controller.Flush() == nil {
		overdue.disarm()
		_ = t.controller.SetWriteDeadline(time.Time{})
	}
}

// overdueCloser closes an HTTP/2 connection whose import reply write is
// past its deadline: a stream write deadline cannot free a handler whose
// frames wait behind a full socket. HTTP/1 needs none; its write deadline
// is the socket's. The callback re-checks under the lock, so one that
// started late does nothing once the write was re-armed or finished, and
// disarm waits out a close in progress.
type overdueCloser struct {
	mu       sync.Mutex
	conn     net.Conn
	timer    *time.Timer
	deadline time.Time
}

func newOverdueCloser(r *http.Request) *overdueCloser {
	conn, ok := r.Context().Value(connKey{}).(net.Conn)
	if r.ProtoMajor != 2 || !ok {
		return nil
	}
	c := &overdueCloser{conn: conn}
	c.timer = time.AfterFunc(time.Hour, c.fire)
	c.timer.Stop()
	return c
}

func (c *overdueCloser) arm(deadline time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = deadline
	c.timer.Reset(time.Until(deadline))
}

func (c *overdueCloser) disarm() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = time.Time{}
	c.timer.Stop()
}

func (c *overdueCloser) fire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
		_ = c.conn.Close()
	}
}

type importTransfer struct {
	reader     io.Reader
	controller *http.ResponseController
	ctx        context.Context
	idle       time.Duration
	end        time.Time
	// writes is set over HTTP/1, where a body read can write: 100 Continue
	// on the first, a TLS 1.3 KeyUpdate acknowledgement on any. A client
	// that stopped reading blocks that write where no read deadline reaches
	// it, and an expired TLS write fails every later one, so the write
	// deadline moves with the read's. Over HTTP/2 those writes are the
	// connection's, and a stream write deadline would reset a live upload.
	writes bool
}

func (r *importTransfer) deadline() time.Time {
	deadline := time.Now().Add(r.idle)
	if r.end.Before(deadline) {
		return r.end
	}
	return deadline
}

func (r *importTransfer) Read(p []byte) (int, error) {
	if !time.Now().Before(r.end) {
		return 0, os.ErrDeadlineExceeded
	}
	deadline := r.deadline()
	if err := r.controller.SetReadDeadline(deadline); err != nil {
		return 0, err
	}
	if r.writes {
		if err := r.controller.SetWriteDeadline(deadline); err != nil {
			return 0, err
		}
	}
	// Check after refreshing so cancellation cannot set an expired
	// deadline that this reader then overwrites before blocking again.
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// handlePatch serves GET /api/v1/run/{run}/patch by calling run.patch;
// protocol.RunPatchResult's JSON tags match what the SPA decodes, so the
// result bytes pass through verbatim. The optional from and to query
// parameters name diff-snapshot trees: from alone renders what changed since
// that snapshot, both render that interval, instead of the run's whole diff.
func (g *Gateway) handlePatch(w http.ResponseWriter, r *http.Request) {
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	query := r.URL.Query()
	params, err := json.Marshal(protocol.RunPatchParams{
		RunID: r.PathValue("run"),
		From:  query.Get("from"),
		To:    query.Get("to"),
		Repo:  query.Get("repo"),
	})
	if err != nil {
		WriteError(w, http.StatusBadRequest, &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()})
		return
	}
	result, perr := backend.Call(r.Context(), protocol.MethodRunPatch, params)
	if perr != nil {
		WriteError(w, StatusFor(perr.Code), perr)
		return
	}
	writeResult(w, result)
}

// handleDisk serves GET /api/v1/disk by calling server.disk verbatim.
func (g *Gateway) handleDisk(w http.ResponseWriter, r *http.Request) {
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	result, perr := backend.Call(r.Context(), protocol.MethodServerDisk, nil)
	if perr != nil {
		WriteError(w, StatusFor(perr.Code), perr)
		return
	}
	writeResult(w, result)
}

// handleCapabilities serves GET /api/v1/capabilities: the composer's
// descriptor, with the parts every gateway shares filled in.
func (g *Gateway) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	// A server that cannot answer advertises no multi-repo support; the descriptor must still load.
	var info protocol.ServerInfoResult
	if raw, perr := backend.Call(r.Context(), protocol.MethodServerInfo, json.RawMessage(`{}`)); perr == nil {
		_ = json.Unmarshal(raw, &info)
	}
	caps := g.cfg.Capabilities
	caps.Methods = []string{"*"}
	if slices.Contains(info.Features, protocol.FeatureMultiRepo) {
		caps.Methods = append(caps.Methods, protocol.CapabilityRunRepos)
	}
	caps.Version = version.Version
	caps.Commit = version.Commit
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(caps)
}

// writeResult answers 200 with the raw result object; a call that
// returned nothing still answers a JSON object so clients always decode.
func writeResult(w http.ResponseWriter, result json.RawMessage) {
	w.Header().Set("Content-Type", "application/json")
	if len(result) == 0 {
		_, _ = w.Write([]byte("{}"))
		return
	}
	_, _ = w.Write(result)
}
