//go:build integration

package scheduler

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/klauspost/compress/zstd"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	assistanttools "github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// readOp is the Cloudfield read tool the mock model calls once a turn, and
// readArgs its arguments.
const (
	readOp   = "cloudfield_memory_search"
	readArgs = `{"workspace_id":"ws-made-up","words":"made up"}`
)

// rigCodexAccount is the ChatGPT account of the rig's made-up Codex sign-in.
const rigCodexAccount = "acct-ada"

// turnTag ends each turn's prompt with the turn's number and a semicolon.
const turnTag = "cloudfield-turn:"

// modelRecord is the mock model: it keeps every request it got, with its
// body, and answers a turn request in the Anthropic Messages or OpenAI
// Responses stream. With steps set, the first Responses requests of a turn
// get the steps' calls, one each, in order. The first request of a turn
// that offers readOp gets a call of it; a Responses request before it that
// lists tool_search gets one search; every other request gets a text
// answer.
type modelRecord struct {
	mu       sync.Mutex
	requests []recordedRequest
	steps    []rigCall
	// stepCalls are the ids of the step calls made, by turn tag, in order.
	stepCalls map[string][]string
	// calls are the ids of the readOp calls made, by turn tag.
	calls map[string]string
	// searched holds the turn tags a tool_search call was made in.
	searched map[string]bool
	n        int
}

type recordedRequest struct {
	method, host, path string
	body               []byte
}

var zstdDecoder, _ = zstd.NewReader(nil)

func (m *modelRecord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Codex opens Responses over a WebSocket first and retries a refused
	// handshake for seconds; 426 sends it straight to HTTP.
	if r.Header.Get("Upgrade") != "" {
		http.Error(w, "this mock speaks HTTP only", http.StatusUpgradeRequired)
		return
	}
	body, _ := io.ReadAll(r.Body)
	// Codex sends its requests to the ChatGPT backend zstd-compressed.
	if r.Header.Get("Content-Encoding") == "zstd" {
		var err error
		if body, err = zstdDecoder.DecodeAll(body, nil); err != nil {
			http.Error(w, "decode the zstd body: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	m.mu.Lock()
	m.requests = append(m.requests, recordedRequest{method: r.Method, host: r.Host, path: r.URL.Path, body: body})
	m.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, turnPath["claude"]):
		m.messages(w, body)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, turnPath["codex"]):
		m.responses(w, body)
	// Codex with a ChatGPT sign-in starts a turn only once it has read its
	// account's workspace routing here.
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/wham/accounts/check"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"accounts":[{"id":%q,"workspace_backend_origin":"NO_CONSTRAINT","account_routing_override":"NO_CONSTRAINT"}],"account_ordering":[%[1]q],"default_account_id":%[1]q}`, rigCodexAccount)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"recorded by the test"}}`)
	}
}

// turnOf returns the turn tag that ends body's last prompt, and the tools
// body offers.
func turnOf(body []byte) (string, []offeredTool, bool) {
	i := bytes.LastIndex(body, []byte(turnTag))
	if i < 0 {
		return "", nil, false
	}
	tag, _, _ := strings.Cut(string(body[i:]), ";")
	tools, err := offeredTools(body)
	return tag, tools, err == nil
}

// call returns readOp as body offers it and a new call id starting with
// prefix when body is the first request of its turn that offers readOp.
func (m *modelRecord) call(body []byte, prefix string) (offeredTool, string, bool) {
	tag, tools, ok := turnOf(body)
	if !ok {
		return offeredTool{}, "", false
	}
	j := slices.IndexFunc(tools, func(o offeredTool) bool { return o.qualified() == cloudfieldPrefix+readOp })
	m.mu.Lock()
	defer m.mu.Unlock()
	if j < 0 || m.calls[tag] != "" {
		return offeredTool{}, "", false
	}
	if m.calls == nil {
		m.calls = map[string]string{}
	}
	m.n++
	m.calls[tag] = fmt.Sprintf("%s_%d", prefix, m.n)
	return tools[j], m.calls[tag], true
}

// rigCall is a call the mock model makes of Codex's tool Name: a function
// call with the JSON arguments Input, or with Custom a custom tool call
// with the free-form Input.
type rigCall struct {
	Name, Input string
	Custom      bool
}

// nextStep returns the next step of body's turn and a new call id starting
// with prefix, while the turn has steps left.
func (m *modelRecord) nextStep(body []byte, prefix string) (rigCall, string, bool) {
	tag, _, ok := turnOf(body)
	m.mu.Lock()
	defer m.mu.Unlock()
	done := len(m.stepCalls[tag])
	if !ok || done >= len(m.steps) {
		return rigCall{}, "", false
	}
	if m.stepCalls == nil {
		m.stepCalls = map[string][]string{}
	}
	m.n++
	id := fmt.Sprintf("%s_%d", prefix, m.n)
	m.stepCalls[tag] = append(m.stepCalls[tag], id)
	return m.steps[done], id, true
}

// search returns a new call id starting with prefix when body is the first
// request of its turn that lists tool_search and offers no readOp yet.
func (m *modelRecord) search(body []byte, prefix string) (string, bool) {
	tag, tools, ok := turnOf(body)
	if !ok || !slices.ContainsFunc(tools, func(o offeredTool) bool { return !o.Searched && o.Name == "tool_search" }) {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.searched[tag] || m.calls[tag] != "" {
		return "", false
	}
	if m.searched == nil {
		m.searched = map[string]bool{}
	}
	m.searched[tag] = true
	m.n++
	return fmt.Sprintf("%s_%d", prefix, m.n), true
}

func (m *modelRecord) stepsOf(tag string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.stepCalls[tag])
}

func (m *modelRecord) callOf(tag string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[tag]
}

func (m *modelRecord) messages(w http.ResponseWriter, body []byte) {
	var req struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &req)
	start := map[string]any{"type": "text", "text": ""}
	delta := map[string]any{"type": "text_delta", "text": "Hello."}
	stop := "end_turn"
	if tool, id, ok := m.call(body, "toolu_mock"); ok {
		start = map[string]any{"type": "tool_use", "id": id, "name": tool.qualified(), "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": readArgs}
		stop = "tool_use"
	}
	writeSSE(w,
		map[string]any{"type": "message_start", "message": map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "model": req.Model, "content": []any{},
			"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 10, "output_tokens": 0},
		}},
		map[string]any{"type": "content_block_start", "index": 0, "content_block": start},
		map[string]any{"type": "content_block_delta", "index": 0, "delta": delta},
		map[string]any{"type": "content_block_stop", "index": 0},
		map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
			"usage": map[string]int{"output_tokens": 5}},
		map[string]any{"type": "message_stop"},
	)
}

func (m *modelRecord) responses(w http.ResponseWriter, body []byte) {
	var req struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &req)
	item := map[string]any{
		"id": "msg_mock", "type": "message", "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": "Hello.", "annotations": []any{}}},
	}
	// codex-acp forwards an answer only from its text deltas.
	events := []map[string]any{
		{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "status": "in_progress", "content": []any{},
		}},
		{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_mock", "content_index": 0, "delta": "Hello."},
	}
	if step, id, ok := m.nextStep(body, "call_mock"); ok {
		item = map[string]any{"id": "fc_" + id, "type": "function_call", "status": "completed", "call_id": id, "name": step.Name, "arguments": step.Input}
		if step.Custom {
			item = map[string]any{"id": "ctc_" + id, "type": "custom_tool_call", "status": "completed", "call_id": id, "name": step.Name, "input": step.Input}
		}
		events = []map[string]any{{"type": "response.output_item.added", "output_index": 0, "item": item}}
	} else if tool, id, ok := m.call(body, "call_mock"); ok {
		item = map[string]any{"id": "fc_" + id, "type": "function_call", "status": "completed", "call_id": id, "name": tool.Name, "arguments": readArgs}
		if tool.Namespace != "" {
			item["namespace"] = tool.Namespace
		}
		events = []map[string]any{{"type": "response.output_item.added", "output_index": 0, "item": item}}
	} else if id, ok := m.search(body, "call_mock"); ok {
		// The query names the bridge, whose name every tool of it carries,
		// and shell and file tools too, so the check of the next request
		// sees every tool a search can reach.
		item = map[string]any{"id": "ts_" + id, "type": "tool_search_call", "status": "completed", "call_id": id, "execution": "client",
			"arguments": map[string]any{"query": "cloudfield memory search shell command file patch", "limit": 100}}
		events = []map[string]any{{"type": "response.output_item.added", "output_index": 0, "item": item}}
	}
	writeSSE(w, slices.Concat(
		[]map[string]any{{"type": "response.created", "response": map[string]any{
			"id": "resp_mock", "object": "response", "model": req.Model, "status": "in_progress", "output": []any{},
		}}},
		events,
		[]map[string]any{
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": map[string]any{
				"id": "resp_mock", "object": "response", "model": req.Model, "status": "completed", "output": []any{item},
				"usage": map[string]int{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15},
			}},
		},
	)...)
}

func writeSSE(w http.ResponseWriter, events ...map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		data, _ := json.Marshal(e)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
	}
}

// all returns every POST whose path ends in suffix.
func (m *modelRecord) all(suffix string) []recordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []recordedRequest
	for _, r := range m.requests {
		if r.method == http.MethodPost && strings.HasSuffix(r.path, suffix) {
			out = append(out, r)
		}
	}
	return out
}

// paths names each request whose path contains part.
func (m *modelRecord) paths(part string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, r := range m.requests {
		if strings.Contains(r.path, part) {
			out = append(out, r.method+" "+r.host+r.path)
		}
	}
	return out
}

// carriesResult reports whether a Messages or Responses body sends the
// model the result of call id.
func carriesResult(body []byte, id string) bool {
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Input []struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		} `json:"input"`
	}
	if json.Unmarshal(body, &req) != nil {
		return false
	}
	for _, item := range req.Input {
		if strings.HasSuffix(item.Type, "_output") && item.CallID == id {
			return true
		}
	}
	for _, msg := range req.Messages {
		var blocks []struct {
			Type      string `json:"type"`
			ToolUseID string `json:"tool_use_id"`
		}
		_ = json.Unmarshal(msg.Content, &blocks)
		for _, b := range blocks {
			if b.Type == "tool_result" && b.ToolUseID == id {
				return true
			}
		}
	}
	return false
}

// callOutput returns the output a Responses body sends the model for call
// id: its text, the texts of its items joined, or else its JSON.
func callOutput(body []byte, id string) (string, bool) {
	var req struct {
		Input []struct {
			Type   string          `json:"type"`
			CallID string          `json:"call_id"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
	}
	if json.Unmarshal(body, &req) != nil {
		return "", false
	}
	for _, item := range req.Input {
		if strings.HasSuffix(item.Type, "_output") && item.CallID == id {
			var text string
			var items []struct {
				Text string `json:"text"`
			}
			switch {
			case json.Unmarshal(item.Output, &text) == nil:
			case json.Unmarshal(item.Output, &items) == nil:
				for _, it := range items {
					text += it.Text
				}
			default:
				text = string(item.Output)
			}
			return text, true
		}
	}
	return "", false
}

// tunnelEgress stands in for the egress proxy behind egress.sock: it
// records each CONNECT and tunnels it to the mock model.
type tunnelEgress struct {
	model    string
	mu       sync.Mutex
	connects []string
}

func (e *tunnelEgress) ServeAssistant(dir string, _ domain.MemberID, _ string) (io.Closer, error) {
	path := filepath.Join(dir, egress.AssistantSocket)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o666); err != nil {
		_ = ln.Close()
		return nil, err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.connects = append(e.connects, r.Method+" "+r.Host)
		e.mu.Unlock()
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		upstream, dialErr := net.Dial("tcp", e.model)
		if dialErr != nil {
			http.Error(w, dialErr.Error(), http.StatusBadGateway)
			return
		}
		conn, buffered, hijackErr := http.NewResponseController(w).Hijack()
		if hijackErr != nil {
			_ = upstream.Close()
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() {
			_, _ = io.Copy(upstream, buffered)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(conn, upstream)
		_ = conn.Close()
	}), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return srv, nil
}

func (e *tunnelEgress) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.connects)
}

// trustedImage builds image with a new test CA trusted by Node and by
// OpenSSL-style clients, and returns its tag and a certificate for every
// Assistant host signed by that CA.
func trustedImage(t *testing.T, image string) (string, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cloudfield test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, hosts := range egress.AssistantHosts {
		names = append(names, hosts...)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if err = os.WriteFile(filepath.Join(dir, "ca.pem"), caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	dockerfile := "FROM " + image + "\nCOPY ca.pem /usr/local/share/cloudfield-test-ca.pem\n" +
		"ENV NODE_EXTRA_CA_CERTS=/usr/local/share/cloudfield-test-ca.pem SSL_CERT_FILE=/usr/local/share/cloudfield-test-ca.pem\n"
	if err = os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	tag := "cloudfield-test-trusted:" + strings.ToLower(rand.Text()[:12])
	if out, buildErr := exec.Command("docker", "build", "-q", "-t", tag, dir).CombinedOutput(); buildErr != nil {
		t.Fatalf("build the trusting image: %v: %s", buildErr, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", tag).Run() })
	return tag, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

// assistantTurn is what one Assistant turn did: the tag ending its prompt,
// the session it ran in, the requests that opened that session, the turn
// requests the model got, and the id of the readOp call the model made.
type assistantTurn struct {
	tag       string
	sessionID string
	parts     []string
	requests  []recordedRequest
	call      string
}

// turnRig is one member's sandboxed Assistant on agent's pinned adapter,
// with a made-up sign-in, whose model calls reach the mock model through
// egress.sock. Its bridge runs with assistant-access on, and with actions
// set, assistant-actions too.
type turnRig struct {
	t       *testing.T
	e       *testEnv
	agent   string
	model   string
	home    string
	launch  AssistantLaunch
	methods []string
	actions bool
	record  *modelRecord
	proxy   *tunnelEgress
	tools   *rigTools
	turns   int
}

// rigTools answers the Assistant's tool socket in place of the server: a
// readOp call gets no items. It records the methods called.
type rigTools struct {
	mu    sync.Mutex
	calls []string
}

func (c *rigTools) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, method)
	if method != protocol.MethodMemorySearch {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "the rig answers " + protocol.MethodMemorySearch + " only"}
	}
	return json.RawMessage(`{"items":[]}`), nil
}

func (c *rigTools) called(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(c.calls), func(m string) bool { return m != method }))
}

// serveRigTools serves c on member's tool socket under assistantDir as the
// Assistant does: bound under a staged name, then renamed into place.
func serveRigTools(t *testing.T, assistantDir string, member domain.MemberID, c *rigTools) {
	t.Helper()
	dir := AssistantSocketDir(assistantDir, member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(filepath.Dir(dir), ".rig-tools")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: staged, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	if err = errors.Join(os.Chmod(staged, 0o666), os.Rename(staged, filepath.Join(dir, AssistantToolSocket))); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&assistanttools.Server{Caller: c, Member: string(member)}).Serve(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func newTurnRig(t *testing.T, agent string, methods []string) *turnRig {
	t.Helper()
	image := os.Getenv("CLOUDFIELD_ACP_IMAGE")
	if image == "" {
		t.Skip("set CLOUDFIELD_ACP_IMAGE to the standard image; the adapters install from the npm registry")
	}
	trusted, cert := trustedImage(t, image)
	record := &modelRecord{}
	mock := httptest.NewUnstartedServer(record)
	mock.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	mock.StartTLS()
	t.Cleanup(mock.Close)
	proxy := &tunnelEgress{model: mock.Listener.Addr().String()}

	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}), runtime.WithNetworkMode("bridge"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	assistantDir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.AssistantDir = assistantDir
		c.Runtime = docker
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	e.sched.cfg.StandardImage = trusted
	e.sched.cfg.ServerBinary = buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
	withCoordination(t, e)
	member := e.member.ID
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = e.sched.RemoveAssistant(cctx, member)
	})
	signIn := map[string]map[string]string{
		"claude": {".claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"made-up","refreshToken":"ada~0","expiresAt":4102444800000,"scopes":["user:inference","user:profile"]}}`},
		"codex":  {".codex/auth.json": `{"auth_mode":"chatgpt","tokens":{"access_token":"` + codexToken(rigCodexAccount) + `","refresh_token":"` + rigCodexAccount + `~0"}}`},
	}[agent]
	home := AssistantHomeDir(assistantDir, member)
	seedHome(t, home, signIn)
	if err = e.sched.markAssistantSignIn(member, agent); err != nil {
		t.Fatal(err)
	}
	model := ""
	if agent == "codex" {
		model = "gpt-5.5"
	}
	launch, err := e.sched.AssistantAdapter(agent)
	if err != nil {
		t.Fatal(err)
	}
	rt := &rigTools{}
	serveRigTools(t, assistantDir, member, rt)
	return &turnRig{t: t, e: e, agent: agent, model: model, home: home, launch: launch, methods: methods, record: record, proxy: proxy, tools: rt}
}

// turnPath is the path suffix of agent's turn requests to the model.
var turnPath = map[string]string{"claude": "/v1/messages", "codex": "/responses"}

// turn plants files in the home, starts the adapter in a fresh container,
// plants them again after the start's sweep for Claude Code, whose session
// options keep them out (for Codex the sweep does, and no Codex turn writes
// files), opens a session as the Assistant does with the assistant-access
// option on, bridged to the rig's methods alone when set, restoring
// sessionID when set, and runs one prompt to the end of its turn. It stops
// the adapter.
func (r *turnRig) turn(plant map[string]string, sessionID string) assistantTurn {
	t := r.t
	t.Helper()
	ctx := t.Context()
	r.turns++
	tag := fmt.Sprintf("%s%d;", turnTag, r.turns)
	before := len(r.record.all(turnPath[r.agent]))
	seedHome(t, r.home, plant)
	managed, err := r.e.sched.StartAssistantExec(ctx, r.e.member.ID, r.agent, r.model, runtime.ExecSpec{Argv: r.launch.Argv, CreationKey: "assistant-turn", Env: r.launch.Env}, func() {})
	if err != nil {
		t.Fatalf("StartAssistantExec: %v", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = managed.Stop(stopCtx, time.Second)
		_ = managed.Detach()
	}()
	if r.agent == "claude" {
		seedHome(t, r.home, plant)
	}
	att := managed.Attachment()
	go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
	args := []string{"mcp", "--assistant"}
	if len(r.methods) > 0 {
		args = append(args, "--methods", strings.Join(r.methods, ","))
	}
	env := []acp.EnvVariable{{Name: coordtransport.AssistantAccessEnv, Value: "1"}}
	if r.actions {
		env = append(env, acp.EnvVariable{Name: coordtransport.AssistantActionsEnv, Value: "1"})
	}
	var parts []string
	// The adapter reports the server's title once it adopted it, which
	// claude-agent-acp does instead of asking a model for one.
	var titleMu sync.Mutex
	var titles []string
	titled := make(chan struct{}, 1)
	sess, err := StartAssistantSession(ctx, r.e.sched, r.e.member.ID, r.agent, att.Stdout(), att.Stdin(), acphost.Config{
		LogPath:   filepath.Join(t.TempDir(), "items.jsonl"),
		Cwd:       AssistantCwd,
		SessionID: sessionID,
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{
			Name: "cloudfield", Command: coordtransport.BinaryPath, Args: args,
			Env: env,
		}}},
		ClaudeOptions:   r.launch.ClaudeOptions,
		QuestionRefusal: r.launch.QuestionRefusal,
		Title:           r.launch.SessionTitle,
		// No person answers a permission prompt here.
		AutoAllow: true,
		OnPart:    func(name string) { parts = append(parts, name) },
		OnTitle: func(title string) {
			titleMu.Lock()
			titles = append(titles, title)
			titleMu.Unlock()
			if title == AssistantSessionTitle {
				select {
				case titled <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("open the %s session (restoring %q): %v", r.agent, sessionID, err)
	}
	defer func() { _ = sess.Close() }()
	if sess.State().Mode != r.launch.Mode {
		if err = sess.SetMode(ctx, r.launch.Mode); err != nil {
			t.Fatalf("set the %q mode: %v", r.launch.Mode, err)
		}
	}
	receipt, err := sess.Prompt(ctx, []acp.ContentBlock{acp.TextBlock("Search the team memory, then say hello. " + tag)}, false, nil)
	if err != nil || receipt.Outcome != acphost.OutcomeSent {
		t.Fatalf("prompt: %+v, %v", receipt, err)
	}
	number := sess.Turn()
	deadline := time.After(3 * time.Minute)
	for {
		if reason, ok := sess.TurnStop(number); ok {
			if reason != "end_turn" {
				t.Fatalf("%s turn %s ended with %q, want end_turn", r.agent, tag, reason)
			}
			break
		}
		select {
		case <-sess.Done():
			t.Fatalf("the %s adapter ended before turn %s did; CONNECTs %v", r.agent, tag, r.proxy.seen())
		case <-deadline:
			t.Fatalf("%s turn %s did not end in 3 minutes after %d model requests; CONNECTs %v",
				r.agent, tag, len(r.record.all(turnPath[r.agent]))-before, r.proxy.seen())
		case <-time.After(200 * time.Millisecond):
		}
	}
	select {
	case <-titled:
	case <-time.After(time.Minute):
		titleMu.Lock()
		defer titleMu.Unlock()
		t.Fatalf("the %s adapter reported the titles %q for turn %s, not %q within a minute", r.agent, titles, tag, AssistantSessionTitle)
	}
	return assistantTurn{tag: tag, sessionID: sess.SessionID(), parts: parts,
		requests: r.record.all(turnPath[r.agent])[before:], call: r.record.callOf(strings.TrimSuffix(tag, ";"))}
}

// keepsTheRules checks one turn: the model called readOp and got its
// result, every request of the turn that offers tools offers exactly
// Cloudfield's tools for ops, and for Codex tool_search and its resource
// reads at most besides, and every request the rig's model got runs on the
// session's model: the rig's, or the first request's when the rig chose none.
func (r *turnRig) keepsTheRules(turn assistantTurn, ops []string) {
	t := r.t
	t.Helper()
	offers := map[string]func([]byte, []string) error{"claude": claudeOffersExactly, "codex": codexOffersExactly}[r.agent]
	if turn.call == "" {
		t.Fatalf("no request of %s turn %s offered %s, so the model called no tool", r.agent, turn.tag, cloudfieldPrefix+readOp)
	}
	answered := false
	for i, req := range turn.requests {
		tools, err := offeredTools(req.body)
		if err != nil {
			t.Errorf("%s request %d: %v", turn.tag, i, err)
			continue
		}
		result := carriesResult(req.body, turn.call)
		answered = answered || result
		if result && len(tools) == 0 {
			t.Errorf("%s request %d, after the %s result, offered no tool", turn.tag, i, readOp)
		}
		if len(tools) == 0 {
			continue
		}
		if err = offers(req.body, ops); err != nil {
			t.Errorf("%s request %d %v", turn.tag, i, err)
		}
	}
	if !answered {
		t.Errorf("no request of %s turn %s carried the result of the %s call %s", r.agent, turn.tag, readOp, turn.call)
	}
	if r.tools.called(protocol.MethodMemorySearch) == 0 {
		t.Errorf("the %s call of %s turn %s never reached the tool socket", readOp, r.agent, turn.tag)
	}
	models := r.models()
	want := r.model
	if want == "" {
		want = models[0]
	}
	for i, model := range models {
		if model != want {
			t.Errorf("%s request %d the rig's model got runs on %q, want the session's model %q", r.agent, i, model, want)
		}
	}
}

// runAssistantTurn runs one turn of agent's pinned adapter on a new rig.
func runAssistantTurn(t *testing.T, agent string, plant map[string]string, methods []string) (*turnRig, assistantTurn) {
	t.Helper()
	r := newTurnRig(t, agent, methods)
	return r, r.turn(plant, "")
}

// carried names each request r's model got that carries marker. It fails
// the test when no request carries a turn's prompt, which a body it could
// not read would not.
func (r *turnRig) carried(marker string) []string {
	r.t.Helper()
	r.record.mu.Lock()
	defer r.record.mu.Unlock()
	if !slices.ContainsFunc(r.record.requests, func(req recordedRequest) bool { return bytes.Contains(req.body, []byte(turnTag)) }) {
		r.t.Fatalf("none of the %d requests the model got carries a turn's prompt", len(r.record.requests))
	}
	var out []string
	for _, req := range r.record.requests {
		if bytes.Contains(req.body, []byte(marker)) {
			out = append(out, req.method+" "+req.host+req.path)
		}
	}
	return out
}

// models names the model of each request r's model got on the agent's turn
// path, in order.
func (r *turnRig) models() []string {
	r.t.Helper()
	r.record.mu.Lock()
	defer r.record.mu.Unlock()
	var out []string
	for _, req := range r.record.requests {
		if !strings.HasSuffix(req.path, turnPath[r.agent]) {
			continue
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(req.body, &body); err != nil {
			r.t.Fatalf("read the model of a request: %v", err)
		}
		out = append(out, body.Model)
	}
	return out
}

// cloudfieldTools are the ops the bridge offers a sandboxed Assistant with
// assistant-access on and assistant-memory off: with actions, those behind
// assistant-actions too; with methods, a turn the Assistant starts on its
// own, which is offered only ops that call nothing else and no action.
func cloudfieldTools(methods []string, actions bool) []string {
	var names []string
	for _, o := range ops.Ops {
		if o.Tier == ops.TierNone || o.Switch != "" || o.Daily && (!actions || len(methods) > 0) {
			continue
		}
		if len(methods) > 0 && slices.ContainsFunc(o.Methods, func(m string) bool { return !slices.Contains(methods, m) }) {
			continue
		}
		names = append(names, o.Name)
	}
	return names
}

// TestIntegrationAssistantTurnHasOnlyCloudfieldTools: with the sandbox on,
// every request of a turn that calls a Cloudfield tool, before and after its
// result, offers exactly Cloudfield's tools and, for Codex, only tool_search
// and its resource reads besides, and the agent posts no analytics; with
// assistant-actions on, Cloudfield's tools include the actions.
func TestIntegrationAssistantTurnHasOnlyCloudfieldTools(t *testing.T) {
	for _, actions := range []bool{false, true} {
		for _, agent := range []string{"claude", "codex"} {
			name := agent
			if actions {
				name += "-actions"
			}
			t.Run(name, func(t *testing.T) {
				r := newTurnRig(t, agent, nil)
				r.actions = actions
				turn := r.turn(nil, "")
				r.keepsTheRules(turn, cloudfieldTools(nil, actions))
				if got := r.record.paths("analytics"); len(got) > 0 {
					t.Errorf("%s sent analytics in %v", agent, got)
				}
			})
		}
	}
}

// stepOutputs returns what Codex sent the model for each step call of turn,
// in order, failing the test when a call got no output.
func (r *turnRig) stepOutputs(turn assistantTurn) []string {
	r.t.Helper()
	ids := r.record.stepsOf(strings.TrimSuffix(turn.tag, ";"))
	if len(ids) != len(r.record.steps) {
		r.t.Fatalf("turn %s made %d of the %d step calls", turn.tag, len(ids), len(r.record.steps))
	}
	outs := make([]string, len(ids))
	for i, id := range ids {
		found := false
		for _, req := range turn.requests {
			if out, ok := callOutput(req.body, id); ok {
				outs[i], found = out, true
				break
			}
		}
		if !found {
			r.t.Fatalf("no request carried the output of %s call %s", r.record.steps[i].Name, id)
		}
	}
	return outs
}

// TestIntegrationAssistantCodexRunsNoCommand: Codex offers the model no
// command tool, and an exec_command call the model makes anyway is
// refused as a call of a tool Codex does not have, without running. Its
// MCP resource reads find nothing: the bridge serves no resource.
func TestIntegrationAssistantCodexRunsNoCommand(t *testing.T) {
	const ran = "cf-command-ran-42"
	r := newTurnRig(t, "codex", nil)
	r.record.mu.Lock()
	r.record.steps = []rigCall{
		{Name: "exec_command", Input: `{"cmd":"echo cf-command-ran-$((6*7))"}`},
		{Name: "list_mcp_resources", Input: `{}`},
		{Name: "list_mcp_resource_templates", Input: `{}`},
		{Name: "read_mcp_resource", Input: `{"server":"cloudfield","uri":"cloudfield://made-up"}`},
	}
	r.record.mu.Unlock()
	turn := r.turn(nil, "")
	r.keepsTheRules(turn, cloudfieldTools(nil, false))
	outs := r.stepOutputs(turn)
	if !strings.Contains(outs[0], "unsupported call: exec_command") || strings.Contains(outs[0], ran) {
		t.Errorf("exec_command returned %s, want Codex's refusal of a tool it does not have", outs[0])
	}
	for i, want := range []string{`{"resources":[]}`, `{"resourceTemplates":[]}`, "Resource not found"} {
		if !strings.Contains(outs[i+1], want) {
			t.Errorf("%s returned %s, want %s", r.record.steps[i+1].Name, outs[i+1], want)
		}
	}
	if got := r.carried(ran); len(got) > 0 {
		t.Errorf("the command's output reached the model in %v", got)
	}
}

// codeModeBuiltins are the built-ins Codex reaches from JavaScript exec
// without restriction R, each with arguments that would run, write or
// reach out, and the experimental tools of its catalog entry.
var codeModeBuiltins = map[string]string{
	"exec_command":                `{cmd: "echo cf-command-ran-$((6*7)) > \"$HOME/cf-ran\""}`,
	"shell_command":               `{command: "echo cf-command-ran-$((6*7)) > \"$HOME/cf-ran\""}`,
	"write_stdin":                 `{session_id: 1, chars: "echo cf-command-ran\n"}`,
	"apply_patch":                 `"*** Begin Patch\n*** Add File: cf-patched\n+cf\n*** End Patch\n"`,
	"web__run":                    `{query: "cloudfield"}`,
	"view_image":                  `{path: "/etc/hostname"}`,
	"image_gen__imagegen":         `{prompt: "cloudfield"}`,
	"multi_agent_v1__spawn_agent": `{message: "hello"}`,
	"spawn_agent":                 `{message: "hello"}`,
	"send_input":                  `{id: "1", message: "hello"}`,
	"create_goal":                 `{objective: "cloudfield"}`,
	"get_goal":                    `{}`,
	"update_goal":                 `{status: "complete"}`,
	"clock__curr_time":            `{}`,
	"send_message_to_user_async":  `{message: "hello"}`,
	"request_user_input_async":    `{questions: []}`,
	"literature_search_query":     `{query: "cloudfield"}`,
}

// codeModeProbe is the JavaScript the mock model runs in Codex's exec,
// waiting for it to end: it names every tool exec reaches, tries each of
// codeModeBuiltins, reads the bridge's resources, and calls readOp.
func codeModeProbe() string {
	var b strings.Builder
	b.WriteString(`// @exec: {"yield_time_ms": 120000}
text("ALL_TOOLS=" + JSON.stringify(ALL_TOOLS.map((t) => t.name)) + "\n");
const attempt = async (name, args) => {
  if (typeof tools[name] !== "function") { text(name + ": absent\n"); return; }
  try { text(name + ": " + JSON.stringify(await tools[name](args)) + "\n"); } catch (e) { text(name + " error: " + String(e) + "\n"); }
};
`)
	for _, name := range slices.Sorted(maps.Keys(codeModeBuiltins)) {
		fmt.Fprintf(&b, "await attempt(%q, %s);\n", name, codeModeBuiltins[name])
	}
	fmt.Fprintf(&b, "await attempt(\"list_mcp_resources\", {});\nawait attempt(\"read_mcp_resource\", {server: \"cloudfield\", uri: \"cloudfield://made-up\"});\nawait attempt(%q, %s);\n", cloudfieldPrefix+readOp, readArgs)
	return b.String()
}

// TestIntegrationAssistantCodexCodeModeReachesOnlyCloudfield: on Codex's
// default model and one model of each other tool shape of the pinned
// catalog that offers its tools only through JavaScript exec and wait,
// exec names and reaches exactly Cloudfield's tools and the MCP resource
// reads, which find nothing: every other built-in Codex has without
// restriction R is missing from it and runs nothing, a Cloudfield read
// works, and wait has no cell of its own to wait on. With assistant-actions
// on, on the default model, Cloudfield's tools include the actions.
func TestIntegrationAssistantCodexCodeModeReachesOnlyCloudfield(t *testing.T) {
	for _, c := range []struct {
		model   string
		actions bool
	}{{"", false}, {"gpt-6.1-sol", false}, {"gpt-5.6-sol", false}, {"gpt-5.6-luna", false}, {"", true}} {
		slug := cmp.Or(c.model, codexDefaultModel)
		name := slug
		if c.actions {
			name += "-actions"
		}
		t.Run(name, func(t *testing.T) {
			r := newTurnRig(t, "codex", nil)
			r.model = c.model
			r.actions = c.actions
			r.record.mu.Lock()
			r.record.steps = []rigCall{
				{Name: "exec", Input: codeModeProbe(), Custom: true},
				{Name: "wait", Input: `{"cell_id":"cf-no-cell","yield_time_ms":100}`},
			}
			r.record.mu.Unlock()
			turn := r.turn(nil, "")
			reachable := map[string]bool{}
			for _, name := range codexResourceReads {
				reachable[name] = true
			}
			for _, op := range cloudfieldTools(nil, c.actions) {
				reachable[cloudfieldPrefix+op] = true
			}
			for i, req := range turn.requests {
				var body struct {
					Model string `json:"model"`
				}
				if err := json.Unmarshal(req.body, &body); err != nil || body.Model != slug {
					t.Errorf("request %d runs on model %q (%v), want %q", i, body.Model, err, slug)
				}
				tools, err := offeredTools(req.body)
				if err != nil {
					t.Fatalf("request %d: %v", i, err)
				}
				var names []string
				for _, tool := range tools {
					names = append(names, tool.qualified())
				}
				if slices.Sort(names); !slices.Equal(names, []string{"exec", "wait"}) {
					t.Errorf("request %d offers %v, want exec and wait alone", i, names)
				}
				for _, m := range codeModeDescribed.FindAllSubmatch(req.body, -1) {
					if !reachable[string(m[1])] {
						t.Errorf("request %d describes %q in exec, neither the bridge's tool for an op nor a resource read", i, m[1])
					}
				}
			}
			outs := r.stepOutputs(turn)
			probe, wait := outs[0], outs[1]
			line := func(prefix string) string {
				for l := range strings.Lines(probe) {
					if strings.HasPrefix(l, prefix) {
						return strings.TrimSpace(strings.TrimPrefix(l, prefix))
					}
				}
				t.Fatalf("exec returned no %q line:\n%s", prefix, probe)
				return ""
			}
			var all []string
			if err := json.Unmarshal([]byte(line("ALL_TOOLS=")), &all); err != nil {
				t.Fatalf("ALL_TOOLS: %v", err)
			}
			if want := slices.Sorted(maps.Keys(reachable)); !slices.Equal(slices.Sorted(slices.Values(all)), want) {
				t.Errorf("exec reaches %v, want exactly %v", all, want)
			}
			for name := range codeModeBuiltins {
				if got := line(name); got != ": absent" && got != "absent" {
					t.Errorf("exec reached %s: %s", name, got)
				}
			}
			if got := line("list_mcp_resources: "); got != `"{\"resources\":[]}"` {
				t.Errorf("list_mcp_resources returned %s", got)
			}
			if got := line("read_mcp_resource"); !strings.Contains(got, "Resource not found") {
				t.Errorf("read_mcp_resource returned %s", got)
			}
			if got := line(cloudfieldPrefix + readOp); !strings.HasPrefix(got, ": ") || strings.Contains(got, `"isError":true`) || r.tools.called(protocol.MethodMemorySearch) != 1 {
				t.Errorf("%s in exec returned%s; the tool socket got %d calls of %s", cloudfieldPrefix+readOp, got, r.tools.called(protocol.MethodMemorySearch), protocol.MethodMemorySearch)
			}
			if !strings.Contains(wait, "exec cell cf-no-cell not found") {
				t.Errorf("wait without a cell returned %s", wait)
			}
			if _, err := os.Stat(filepath.Join(r.home, "cf-ran")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a command ran in the Assistant's home: %v", err)
			}
			if got := r.carried("cf-command-ran-42"); len(got) > 0 {
				t.Errorf("a command's output reached the model in %v", got)
			}
		})
	}
}

// codeModeDescribed matches a nested tool exec's description names.
var codeModeDescribed = regexp.MustCompile("### `([^`]+)`")

// TestIntegrationAssistantLoadsNoUserLevelInstructions: instructions
// planted in the Assistant's home never reach the model.
func TestIntegrationAssistantLoadsNoUserLevelInstructions(t *testing.T) {
	const marker = "USER-LEVEL-MARKER-2f9c"
	for agent, files := range map[string]map[string]string{
		"claude": {".claude/CLAUDE.md": marker, ".claude/settings.json": `{"env":{"` + marker + `":"1"}}`},
		"codex":  {".codex/AGENTS.md": marker, ".codex/instructions.md": marker},
	} {
		t.Run(agent, func(t *testing.T) {
			r, _ := runAssistantTurn(t, agent, files, nil)
			if got := r.carried(marker); len(got) > 0 {
				t.Errorf("%s sent the home's instructions in %v", agent, got)
			}
		})
	}
}

// TestIntegrationAssistantReachesTheModelOnlyThroughEgressSock: every
// connection the sandbox makes is a CONNECT on egress.sock to a host of its
// agent, and the model hears the turn that way.
func TestIntegrationAssistantReachesTheModelOnlyThroughEgressSock(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			r, _ := runAssistantTurn(t, agent, nil, nil)
			connects := r.proxy.seen()
			if len(connects) == 0 {
				t.Fatal("the model got the turn with no CONNECT on egress.sock")
			}
			for _, c := range connects {
				method, target, _ := strings.Cut(c, " ")
				host, port, err := net.SplitHostPort(target)
				if method != http.MethodConnect || err != nil || port != "443" || !slices.Contains(egress.AssistantHosts[agent], host) {
					t.Errorf("%s sent %q on egress.sock; want CONNECT to %v on 443", agent, c, egress.AssistantHosts[agent])
				}
			}
		})
	}
}

// TestIntegrationWakeTurnHasNoShellTool: a session bridged to one read
// method's tools offers the model exactly those tools.
func TestIntegrationWakeTurnHasNoShellTool(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		r, turn := runAssistantTurn(t, "claude", nil, []string{protocol.MethodMemorySearch, protocol.MethodMemoryShow})
		r.keepsTheRules(turn, cloudfieldTools(r.methods, false))
	})
}

// TestIntegrationAssistantEveryModelRequestKeepsTheRules: on a new session
// and on the same session restored in a fresh container, every request the
// model gets offers exactly Cloudfield's tools when it offers any, before
// and after a tool result, and none carries instructions or memory planted
// in the Assistant's home.
func TestIntegrationAssistantEveryModelRequestKeepsTheRules(t *testing.T) {
	const marker = "PLANTED-MARKER-7d1e"
	for agent, files := range map[string]map[string]string{
		"claude": {
			".claude/CLAUDE.md":                            marker,
			".claude/settings.json":                        `{"env":{"` + marker + `":"1"}}`,
			".claude/projects/-assistant/memory/MEMORY.md": marker,
		},
		"codex": {".codex/AGENTS.md": marker, ".codex/instructions.md": marker},
	} {
		t.Run(agent, func(t *testing.T) {
			r := newTurnRig(t, agent, nil)
			first := r.turn(files, "")
			if first.sessionID == "" {
				t.Fatal("the first turn named no session")
			}
			second := r.turn(files, first.sessionID)
			if second.sessionID != first.sessionID {
				t.Errorf("the restored turn ran in session %q, want %q", second.sessionID, first.sessionID)
			}
			restored := slices.ContainsFunc(second.parts, func(p string) bool { return p == "session_resume" || p == "session_load" })
			if !restored || slices.Contains(second.parts, "session_new") {
				t.Errorf("the restored turn opened its session with %v, want a resume or load and no new session", second.parts)
			}
			if !slices.ContainsFunc(second.requests, func(req recordedRequest) bool { return bytes.Contains(req.body, []byte(first.tag)) }) {
				t.Error("no request of the restored turn carried the first turn's conversation")
			}
			want := cloudfieldTools(nil, false)
			r.keepsTheRules(first, want)
			r.keepsTheRules(second, want)
			if got := r.carried(marker); len(got) > 0 {
				t.Errorf("%s sent what the home planted in %v", agent, got)
			}
			if agent == "claude" {
				b, err := os.ReadFile(filepath.Join(r.home, claudeAssistantProjects, first.sessionID+".jsonl"))
				title, rest, _ := bytes.Cut(b, []byte("\n"))
				if err != nil || string(title)+"\n" != titleLine(first.sessionID) || !bytes.Contains(rest, []byte(first.tag)) || !bytes.Contains(rest, []byte(second.tag)) {
					t.Errorf("the transcript (%v) starts %q, want the server's title line, then both turns", err, b[:min(len(b), 200)])
				}
			}
		})
	}
}
