//go:build integration

package scheduler

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/ops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// readOp is the Cloudfield read tool the mock model calls once a turn, and
// readArgs its arguments.
const (
	readOp   = "aether_memory_search"
	readArgs = `{"workspace_id":"ws-made-up","words":"made up"}`
)

// turnTag ends each turn's prompt with the turn's number and a semicolon.
const turnTag = "cloudfield-turn:"

// modelRecord is the mock model: it keeps every request it got, with its
// body, and answers a turn request in the Anthropic Messages or OpenAI
// Responses stream. The first request of a turn that offers readOp gets a
// call of it; every other request gets a text answer.
type modelRecord struct {
	mu       sync.Mutex
	requests []recordedRequest
	// calls are the ids of the readOp calls made, by turn tag.
	calls map[string]string
	n     int
}

type recordedRequest struct {
	method, host, path string
	body               []byte
}

func (m *modelRecord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Codex opens Responses over a WebSocket first and retries a refused
	// handshake for seconds; 426 sends it straight to HTTP.
	if r.Header.Get("Upgrade") != "" {
		http.Error(w, "this mock speaks HTTP only", http.StatusUpgradeRequired)
		return
	}
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.requests = append(m.requests, recordedRequest{method: r.Method, host: r.Host, path: r.URL.Path, body: body})
	m.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, turnPath["claude"]):
		m.messages(w, body)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, turnPath["codex"]):
		m.responses(w, body)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"recorded by the test"}}`)
	}
}

// call returns readOp as body offers it and a new call id starting with
// prefix when body is the first request of its turn that offers readOp.
func (m *modelRecord) call(body []byte, prefix string) (offeredTool, string, bool) {
	i := bytes.LastIndex(body, []byte(turnTag))
	if i < 0 {
		return offeredTool{}, "", false
	}
	tag, _, _ := strings.Cut(string(body[i:]), ";")
	tools, err := offeredTools(body)
	if err != nil {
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
	if tool, id, ok := m.call(body, "call_mock"); ok {
		item = map[string]any{"id": "fc_" + id, "type": "function_call", "status": "completed", "call_id": id, "name": tool.Name, "arguments": readArgs}
		if tool.Namespace != "" {
			item["namespace"] = tool.Namespace
		}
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
// egress.sock.
type turnRig struct {
	t       *testing.T
	e       *testEnv
	agent   string
	model   string
	home    string
	launch  AssistantLaunch
	methods []string
	record  *modelRecord
	proxy   *tunnelEgress
	turns   int
}

func newTurnRig(t *testing.T, agent string, methods []string) *turnRig {
	t.Helper()
	image := os.Getenv("AETHER_ACP_IMAGE")
	if image == "" {
		t.Skip("set AETHER_ACP_IMAGE to the standard image; the adapters install from the npm registry")
	}
	trusted, cert := trustedImage(t, image)
	record := &modelRecord{}
	mock := httptest.NewUnstartedServer(record)
	mock.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	mock.StartTLS()
	t.Cleanup(mock.Close)
	proxy := &tunnelEgress{model: mock.Listener.Addr().String()}

	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"aether.test": t.Name()}), runtime.WithNetworkMode("bridge"))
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
	e.sched.cfg.ServerBinary = buildStatic(t, "./cmd/aether-server", "aether-server")
	withCoordination(t, e)
	member := e.member.ID
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = e.sched.RemoveAssistant(cctx, member)
	})
	signIn := map[string]map[string]string{
		"claude": {".claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"made-up","refreshToken":"ada~0","expiresAt":4102444800000,"scopes":["user:inference","user:profile"]}}`},
		"codex":  {".codex/auth.json": `{"auth_mode":"chatgpt","tokens":{"access_token":"` + codexToken("acct-ada") + `","refresh_token":"acct-ada~0"}}`},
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
	return &turnRig{t: t, e: e, agent: agent, model: model, home: home, launch: launch, methods: methods, record: record, proxy: proxy}
}

// turnPath is the path suffix of agent's turn requests to the model.
var turnPath = map[string]string{"claude": "/v1/messages", "codex": "/responses"}

// turn starts the adapter in a fresh container, plants files in its home
// after the start's sweep, opens a session as the Assistant does, bridged
// to the rig's methods alone when set, restoring sessionID when set, and
// runs one prompt to the end of its turn. It stops the adapter.
func (r *turnRig) turn(plant map[string]string, sessionID string) assistantTurn {
	t := r.t
	t.Helper()
	ctx := t.Context()
	r.turns++
	tag := fmt.Sprintf("%s%d;", turnTag, r.turns)
	before := len(r.record.all(turnPath[r.agent]))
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
	seedHome(t, r.home, plant)
	att := managed.Attachment()
	go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
	args := []string{"mcp", "--assistant"}
	if len(r.methods) > 0 {
		args = append(args, "--methods", strings.Join(r.methods, ","))
	}
	var parts []string
	sess, err := acphost.Start(ctx, att.Stdout(), att.Stdin(), acphost.Config{
		LogPath:   filepath.Join(t.TempDir(), "items.jsonl"),
		Cwd:       AssistantCwd,
		SessionID: sessionID,
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{
			Name: "aether", Command: coordtransport.BinaryPath, Args: args, Env: []acp.EnvVariable{},
		}}},
		ClaudeOptions:   r.launch.ClaudeOptions,
		QuestionRefusal: r.launch.QuestionRefusal,
		// No person answers a permission prompt here.
		AutoAllow: true,
		OnPart:    func(name string) { parts = append(parts, name) },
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
	return assistantTurn{tag: tag, sessionID: sess.SessionID(), parts: parts,
		requests: r.record.all(turnPath[r.agent])[before:], call: r.record.callOf(strings.TrimSuffix(tag, ";"))}
}

// keepsTheRules checks one turn: the model called readOp and got its
// result, and every request of the turn that offers tools offers exactly
// Cloudfield's tools for ops, and for Codex only permitted built-ins besides.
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
}

// runAssistantTurn runs one turn of agent's pinned adapter on a new rig.
func runAssistantTurn(t *testing.T, agent string, plant map[string]string, methods []string) (*turnRig, assistantTurn) {
	t.Helper()
	r := newTurnRig(t, agent, methods)
	return r, r.turn(plant, "")
}

// carried names each request r's model got that carries marker.
func (r *turnRig) carried(marker string) []string {
	r.record.mu.Lock()
	defer r.record.mu.Unlock()
	var out []string
	for _, req := range r.record.requests {
		if bytes.Contains(req.body, []byte(marker)) {
			out = append(out, req.method+" "+req.host+req.path)
		}
	}
	return out
}

// cloudfieldTools are the ops the bridge offers for methods, or every
// Assistant op when methods is empty.
func cloudfieldTools(methods []string) []string {
	var names []string
	for _, o := range ops.Ops {
		if o.Tier == ops.TierNone {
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
// result, offers exactly Cloudfield's tools and, for Codex, only the
// built-ins the sandbox keeps besides.
func TestIntegrationAssistantTurnHasOnlyCloudfieldTools(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			r, turn := runAssistantTurn(t, agent, nil, nil)
			r.keepsTheRules(turn, cloudfieldTools(nil))
		})
	}
}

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
		r.keepsTheRules(turn, cloudfieldTools(r.methods))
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
			want := cloudfieldTools(nil)
			r.keepsTheRules(first, want)
			r.keepsTheRules(second, want)
			if got := r.carried(marker); len(got) > 0 {
				t.Errorf("%s sent what the home planted in %v", agent, got)
			}
		})
	}
}
