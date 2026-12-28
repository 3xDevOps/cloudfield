package webgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"github.com/cloudfield-ai/cloudfield/internal/version"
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
	// A member.signins.import request carries a sign-ins file of up to
	// signinfile.MaxFile in base64, plus its passphrase and plan.
	maxSignInsImportRequestBody = 4*(signinfile.MaxFile+2)/3 + MaxRequestBody
	// One TLS record, so a reader taking a record per idle limit keeps an
	// import's reply going on every protocol.
	importReplyPiece = 16 << 10
)

// importMethods are the imports that share the gateway's two admission
// slots and its transfer deadlines, each with the noun its busy refusal uses.
var importMethods = map[string]string{
	protocol.MethodConfigImport:        "configuration",
	protocol.MethodMemberImport:        "member",
	protocol.MethodMemberSignInsImport: "sign-ins",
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
	case protocol.MethodMemberImport, protocol.MethodMemoryPush:
		return maxMemberImportRequestBody
	case protocol.MethodMemberSignInsImport:
		return maxSignInsImportRequestBody
	default:
		return MaxRequestBody
	}
}

// handleAPI serves POST /api/v1/{method}: the path segment is the
// control-channel method name and the body is its params. There is no
// method allowlist but the knowledge one: the backend carries the caller's
// own authority, and every call still passes the server's capability
// checks.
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
		conn, ok := r.Context().Value(connKey{}).(*importConn)
		if !ok {
			WriteError(w, http.StatusInternalServerError, &protocol.Error{
				Code: protocol.CodeInternal, Message: "this connection cannot bound an import's writes", Data: refusalData,
			})
			return
		}
		select {
		case g.configImports <- struct{}{}:
			if err = conn.begin(); err != nil {
				<-g.configImports
				WriteError(w, http.StatusInternalServerError, &protocol.Error{
					Code: protocol.CodeInternal, Message: "bound an import's writes: " + err.Error(), Data: refusalData,
				})
				return
			}
			defer func() {
				conn.end()
				<-g.configImports
			}()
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
	// knowledge.delivery names a session, not a workspace, and answers
	// nothing but the switch where it is off.
	if strings.HasPrefix(method, "knowledge.") && method != protocol.MethodKnowledgeDelivery {
		if perr := refuseKnowledge(r.Context(), backend, method, params); perr != nil {
			writeError(w, StatusFor(perr.Code), perr)
			return
		}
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

// rulesTabKnowledge is the knowledge methods the dashboard's Rules tab
// calls; the gateway serves no other.
var rulesTabKnowledge = map[string]bool{
	protocol.MethodKnowledgeList:       true,
	protocol.MethodKnowledgeShow:       true,
	protocol.MethodKnowledgeWrite:      true,
	protocol.MethodKnowledgePropose:    true,
	protocol.MethodKnowledgeActivate:   true,
	protocol.MethodKnowledgeSupersede:  true,
	protocol.MethodKnowledgeInvalidate: true,
}

// refuseKnowledge refuses a knowledge method the Rules tab does not call,
// and any call on a workspace whose knowledge switch the server, asked
// now, reports off. A member's SSH calls are not gated by the switch; the
// dashboard's are, so nothing unfinished is reachable from it.
func refuseKnowledge(ctx context.Context, backend Backend, method string, params json.RawMessage) *protocol.Error {
	if !rulesTabKnowledge[method] {
		return &protocol.Error{Code: protocol.CodeMethodNotFound,
			Message: "method not found: " + method + "; the dashboard serves only the knowledge methods of its Rules tab (docs/knowledge.md)"}
	}
	var p protocol.WorkspaceGetParams
	if params != nil {
		if err := json.Unmarshal(params, &p); err != nil {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + err.Error()}
		}
	}
	if p.WorkspaceID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": workspace_id is required"}
	}
	query, _ := json.Marshal(p)
	raw, perr := backend.Call(ctx, protocol.MethodWorkspaceGet, query)
	if perr != nil {
		return perr
	}
	var got protocol.WorkspaceGetResult
	if err := json.Unmarshal(raw, &got); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read workspace " + p.WorkspaceID + ": " + err.Error()}
	}
	if !got.Workspace.Knowledge {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": knowledge is not switched on in this workspace"}
	}
	return nil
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
	}
	if err := controller.SetReadDeadline(reader.deadline()); err != nil {
		// Wrappers must expose Unwrap or SetReadDeadline. An unsupported
		// writer is not permission to accept an unbounded-lifetime upload.
		return nil, http.StatusInternalServerError, err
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
// written, and not past the import's total limit. importConn bounds each
// socket write; over HTTP/2 a piece can also wait for the client's
// flow-control credit with no socket write pending, which only the
// stream's write deadline bounds, refreshed for each piece.
func (g *Gateway) writeImportReply(w http.ResponseWriter, r *http.Request, status int, result []byte) {
	t := importTransfer{controller: http.NewResponseController(w), idle: g.configImportIdle, end: time.Now().Add(g.configImportDuration)}
	arm := func() error {
		if !time.Now().Before(t.end) {
			return os.ErrDeadlineExceeded
		}
		if r.ProtoMajor != 2 {
			return nil
		}
		return t.controller.SetWriteDeadline(t.deadline())
	}
	w.Header().Set("Content-Type", "application/json")
	if len(result) == 0 {
		result = []byte("{}")
	}
	// A reply cut short at the total limit must not end cleanly.
	w.Header().Set("Content-Length", strconv.Itoa(len(result)))
	w.WriteHeader(status)
	for len(result) > 0 {
		n := min(len(result), importReplyPiece)
		if arm() != nil {
			return
		}
		if _, err := w.Write(result[:n]); err != nil {
			return
		}
		result = result[n:]
	}
	if arm() == nil && t.controller.Flush() == nil && r.ProtoMajor == 2 {
		_ = t.controller.SetWriteDeadline(time.Time{})
	}
}

type importTransfer struct {
	reader     io.Reader
	controller *http.ResponseController
	ctx        context.Context
	idle       time.Duration
	end        time.Time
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
	if err := r.controller.SetReadDeadline(r.deadline()); err != nil {
		return 0, err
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
	// A server that cannot answer advertises no features; the descriptor must still load.
	var info protocol.ServerInfoResult
	if raw, perr := backend.Call(r.Context(), protocol.MethodServerInfo, json.RawMessage(`{}`)); perr == nil {
		_ = json.Unmarshal(raw, &info)
	}
	caps := g.cfg.Capabilities
	caps.Methods = []string{"*"}
	if slices.Contains(info.Features, protocol.FeatureMultiRepo) {
		caps.Methods = append(caps.Methods, protocol.CapabilityRunRepos)
	}
	if slices.Contains(info.Features, protocol.FeatureFileOps) {
		caps.Methods = append(caps.Methods, protocol.CapabilityFileOps)
	}
	if slices.Contains(info.Features, protocol.FeatureFileSearch) {
		caps.Methods = append(caps.Methods, protocol.CapabilityFileSearch)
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
