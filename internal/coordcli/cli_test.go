package coordcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type cliSocket struct {
	t       *testing.T
	path    string
	ln      net.Listener
	handler func(protocol.Request) protocol.Response

	mu   sync.Mutex
	seen []protocol.Request
}

func newCLISocket(t *testing.T, handler func(protocol.Request) protocol.Response) *cliSocket {
	t.Helper()
	path := filepath.Join(t.TempDir(), "coord3.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &cliSocket{t: t, path: path, ln: ln, handler: handler}
	t.Cleanup(func() { _ = ln.Close() })
	go s.accept()
	return s
}

func (s *cliSocket) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func (s *cliSocket) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	line, err := protocol.ReadLine(bufio.NewReader(conn))
	if err != nil {
		return
	}
	var req protocol.Request
	if err = json.Unmarshal(line, &req); err != nil {
		return
	}
	s.mu.Lock()
	s.seen = append(s.seen, req)
	s.mu.Unlock()
	resp := s.handler(req)
	resp.JSONRPC, resp.ID = "2.0", req.ID
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(data, '\n'))
}

func (s *cliSocket) requests() []protocol.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.Request(nil), s.seen...)
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func runCLI(t *testing.T, socket string, args []string, in string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code, err := Run(context.Background(), args, Config{Socket: socket, In: strings.NewReader(in), Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	return code, out.String()
}

func decodeEnvelope(t *testing.T, raw string) Envelope {
	t.Helper()
	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("decode envelope %q: %v", raw, err)
	}
	return env
}

func TestCLIJSONEnvelopeAndStableExit(t *testing.T) {
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if req.Method != protocol.MethodCoordStatus {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "unexpected"}}
		}
		return protocol.Response{Result: json.RawMessage(`{"wire_version":"v3","run_id":"run-1","workspace_id":"ws-1","member_id":"member-1","task":"ship","peers":[],"unread":0,"capabilities":[]}`)}
	})
	code, raw := runCLI(t, s.path, []string{"status", "--json"}, "")
	if code != ExitOK {
		t.Fatalf("status exit = %d, want %d", code, ExitOK)
	}
	env := decodeEnvelope(t, raw)
	if !env.OK || env.SchemaVersion != SchemaVersion {
		t.Fatalf("status envelope = %+v", env)
	}
	bareCode, bareRaw := runCLI(t, s.path, []string{"status"}, "")
	if bareCode != code || bareRaw != raw {
		t.Fatalf("bare status = (%d, %s), --json = (%d, %s)", bareCode, bareRaw, code, raw)
	}
	unknown, raw := runCLI(t, s.path, []string{"wat"}, "")
	if unknown != ExitUsage {
		t.Fatalf("unknown command exit = %d, want %d", unknown, ExitUsage)
	}
	env = decodeEnvelope(t, raw)
	if env.OK || env.Error == nil || env.Error.Code != protocol.CodeMethodNotFound {
		t.Fatalf("unknown command envelope = %+v", env)
	}
}

// The skill prints the role card for the live status, so its outcome
// guidance follows the launch mode and capabilities, and nothing else.
func TestCLISkillPrintsTheCardForTheLiveStatus(t *testing.T) {
	reports := []string{protocol.MethodCoordInbox, protocol.MethodCoordReport}
	backgroundRule := "never report needs-input, waiting or answered"
	for _, tc := range []struct {
		name, background, enhanced string
		capabilities               []string
		want, refuse               []string
	}{
		{name: "ordinary", capabilities: reports,
			want: []string{"the session stays open for follow-up", "- answered: ", "- needs-input: only", "never report waiting"}, refuse: []string{"- waiting:"}},
		{name: "enhanced", enhanced: "1", capabilities: reports,
			want:   []string{"the session stays open for follow-up", "- answered: ", "- needs-input: only", "- waiting: ", "Inbox hooks: not used in Enhanced sessions"},
			refuse: []string{"never report waiting", "): missing"}},
		{name: "background", background: "1", capabilities: reports,
			want: []string{"the session finishes with it", backgroundRule}, refuse: []string{"- needs-input", "- waiting", "- answered"}},
		{name: "no reports", capabilities: []string{protocol.MethodCoordInbox},
			want: []string{"`cloudfield-internal inbox --help`"}, refuse: []string{"- waiting", "REPORT ONCE A TURN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(coordtransport.BackgroundEnv, tc.background)
			t.Setenv(coordtransport.EnhancedEnv, tc.enhanced)
			t.Setenv(coordtransport.WakeEnv, "")
			status := protocol.CoordStatusResult{RunID: "run-current", Task: "ship it", Capabilities: tc.capabilities}
			var out bytes.Buffer
			if code, err := writeSkill(&out, &status, coordhooks.OldCLI); err != nil || code != ExitOK {
				t.Fatalf("skill = %d, %v", code, err)
			}
			raw := out.String()
			if card := coordhooks.RoleCard(coordhooks.StatusGuide(status)); !strings.Contains(raw, "Task summary (bounded): ship it\n"+card+"\n") ||
				!strings.Contains(card, "You are Cloudfield session run-current") {
				t.Fatalf("skill does not print the task and the live card:\n%s", raw)
			}
			for _, removed := range []string{"Run: ", "Inspect current state and messages", "Coordination and completion", "Live development topics", "Team memory:"} {
				if strings.Contains(raw, removed) {
					t.Fatalf("skill still prints %q: %s", removed, raw)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(raw, want) {
					t.Fatalf("skill lacks %q: %s", want, raw)
				}
			}
			for _, refuse := range tc.refuse {
				if strings.Contains(raw, refuse) {
					t.Fatalf("skill carries %q: %s", refuse, raw)
				}
			}
			if tc.name != "no reports" && !strings.Contains(raw, coordhooks.SubagentRule) {
				t.Fatalf("skill lacks the subagent rule: %s", raw)
			}
		})
	}
}

func TestCLIGeneralSkillWithoutSocket(t *testing.T) {
	var out bytes.Buffer
	oldSocketPath := defaultSocketPath
	defaultSocketPath = filepath.Join(t.TempDir(), "missing.sock")
	t.Cleanup(func() { defaultSocketPath = oldSocketPath })
	code, err := Run(context.Background(), []string{"skill"}, Config{Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	if code != ExitOK {
		t.Fatalf("skill exit = %d, want %d", code, ExitOK)
	}
	raw := out.String()
	if strings.Contains(raw, "Run:") || strings.Contains(raw, "Mission:") {
		t.Fatalf("general skill claimed live assignment: %q", raw)
	}
	for _, command := range []string{"mission ", "integration ", "worker ", "task "} {
		if strings.Contains(raw, "cloudfield-internal "+command) {
			t.Fatalf("unassigned skill advertised mission command %q: %s", command, raw)
		}
	}
}

func TestCLIHelpIsSocketIndependent(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"send", "--help"}, {"subsession", "start", "--help"}, {"subsession", "start", "--harness", "codex", "-h"}, {"subsession", "fetch", "--help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var out bytes.Buffer
			code, err := Run(context.Background(), args, Config{Socket: filepath.Join(t.TempDir(), "missing.sock"), Out: &out})
			if err != nil {
				t.Fatal(err)
			}
			if code != ExitOK {
				t.Fatalf("help exit = %d, want %d; output=%q", code, ExitOK, out.String())
			}
			if !strings.Contains(out.String(), "usage: cloudfield-internal") {
				t.Fatalf("help output = %q", out.String())
			}
		})
	}
}

// The rules the role card names in one line, or no longer carries, stay in
// the help of the command they are about.
func TestRulesThatLeftTheCardStayInCommandHelp(t *testing.T) {
	for command, want := range map[string][]string{
		"status":     {"Status is a bounded summary, not the full task."},
		"send":       {coordhooks.PeerRule, coordhooks.ReceiptRule, coordhooks.UntrustedRule, "retry identical inputs with the same idempotency"},
		"ask":        {"retry identical inputs with the same idempotency"},
		"reply":      {"retry identical inputs with the same idempotency"},
		"subsession": {"retry identical inputs with the same idempotency"},
		"inbox":      {"where it does not, read the inbox yourself between steps", "A batch holds about 16 KiB: read until a read returns no messages.", "refused while you have mail you have not read", "cloudfield-internal ack <ack_token>", coordhooks.UntrustedRule},
		"ack":        {"usage: cloudfield-internal ack <ack_token>", "without reading the\nnext one"},
		"report":     {coordhooks.ReviewRule, coordhooks.WaitingUse, "A Background\nsession finishes at turn end"},
	} {
		code, out := runCLI(t, filepath.Join(t.TempDir(), "missing.sock"), []string{command, "--help"}, "")
		if code != ExitOK {
			t.Fatalf("%s --help = %d: %s", command, code, out)
		}
		for _, want := range want {
			if !strings.Contains(out, want) {
				t.Errorf("%s --help lacks %q:\n%s", command, want, out)
			}
		}
	}
}

// ask and report help is today's unless coord.status lists the capability
// for the opt-in part: report questions alone adds --questions-file and
// ask --withdraw, ask to owner adds --owner, and no status at all leaves
// today's text.
func TestCLIHelpOffersQuestionsOnlyWithTheirCapability(t *testing.T) {
	help := func(socket, command string) string {
		t.Helper()
		var out bytes.Buffer
		if code, err := Run(context.Background(), []string{command, "--help"}, Config{Socket: socket, Out: &out}); err != nil || code != ExitOK {
			t.Fatalf("%s --help = %d, %v", command, code, err)
		}
		return out.String()
	}
	missing := filepath.Join(t.TempDir(), "missing.sock")
	baseAsk, baseReport := help(missing, "ask"), help(missing, "report")
	if baseAsk != coordhooks.Named(commandUsages["ask"], coordhooks.OldCLI) || baseReport != coordhooks.Named(commandUsages["report"], coordhooks.OldCLI) ||
		strings.Contains(baseAsk+baseReport, "--owner") || strings.Contains(baseReport, "--questions-file") {
		t.Fatalf("help without status:\n%s\n%s", baseAsk, baseReport)
	}
	for _, tc := range []struct {
		capabilities          []string
		owner, file, pictures bool
	}{
		{nil, false, false, false},
		{[]string{protocol.CapabilityAskPictures}, false, false, false},
		{[]string{protocol.CapabilityReportQuestions}, false, true, false},
		{[]string{protocol.CapabilityReportQuestions, protocol.CapabilityAskOwner}, true, true, false},
		{[]string{protocol.CapabilityReportQuestions, protocol.CapabilityAskOwner, protocol.CapabilityAskPictures}, true, true, true},
	} {
		status, err := json.Marshal(protocol.CoordStatusResult{WireVersion: protocol.CoordWireVersion, RunID: "run-1", Capabilities: tc.capabilities})
		if err != nil {
			t.Fatal(err)
		}
		s := newCLISocket(t, func(protocol.Request) protocol.Response { return protocol.Response{Result: status} })
		ask, report := help(s.path, "ask"), help(s.path, "report")
		if !strings.HasPrefix(ask, baseAsk) || !strings.HasPrefix(report, baseReport) ||
			strings.Contains(ask, "ask --owner") != tc.owner || strings.Contains(report, "--questions-file") != tc.file ||
			strings.Contains(report, "ask --withdraw <question-id>") != tc.file ||
			strings.Contains(ask, "--question-file <path>") != tc.pictures || strings.Contains(report, `"pictures": [{"packet_id"`) != tc.pictures || strings.Contains(report, `"replaces"`) != tc.pictures {
			t.Fatalf("capabilities %v: ask help %q, report help %q", tc.capabilities, ask, report)
		}
	}
}

func TestCLIMutationsBodiesWaitAckAndReceipts(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	const ack = "ack-1"
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		switch req.Method {
		case protocol.MethodCoordSend:
			return protocol.Response{Result: json.RawMessage(`{"message_id":"msg-1"}`)}
		case protocol.MethodCoordInbox:
			return protocol.Response{Result: json.RawMessage(`{"messages":[],"ack_token":"` + ack + `"}`)}
		case protocol.MethodCoordAsk:
			return protocol.Response{Result: json.RawMessage(`{"question_id":"q-1"}`)}
		case protocol.MethodCoordReply:
			return protocol.Response{Result: json.RawMessage(`{"message_id":"msg-2"}`)}
		case protocol.MethodCoordReport:
			return protocol.Response{Result: json.RawMessage(`{"report_id":"report-1","evidence_ref":"ev-1"}`)}
		default:
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound}}
		}
	})
	code, raw := runCLI(t, s.path, []string{"send", "--to", "run-2", "--body-file", "-", "--idempotency-key", "send-fixed"}, "hello from stdin")
	if code != ExitOK || !decodeEnvelope(t, raw).OK {
		t.Fatalf("send = code %d, envelope %s", code, raw)
	}
	file := filepath.Join(t.TempDir(), "question.txt")
	if err := os.WriteFile(file, []byte("may I proceed?"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ = runCLI(t, s.path, []string{"inbox", "--wait", "7", "--ack", ack}, ""); code != ExitOK {
		t.Fatalf("inbox exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"ask", "--to", "run-2", "--body-file", file, "--idempotency-key", "ask-fixed"}, ""); code != ExitOK {
		t.Fatalf("ask exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"reply", "--question-id", "q-1", "--body", "yes", "--idempotency-key", "reply-fixed"}, ""); code != ExitOK {
		t.Fatalf("reply exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"report", "--outcome", "success", "--summary", "done", "--evidence-ref", "ev-existing", "--idempotency-key", "report-fixed"}, ""); code != ExitOK {
		t.Fatalf("report exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"report", "--outcome", "needs-input", "--summary", "which region?", "--idempotency-key", "ask-user"}, ""); code != ExitOK {
		t.Fatalf("needs-input report exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"report", "waiting", "--for", "ci", "--drop-waits", "--summary", "CI on PR 12", "--idempotency-key", "wait-ci"}, ""); code != ExitOK {
		t.Fatalf("waiting report exit = %d, want %d", code, ExitOK)
	}
	if code, _ = runCLI(t, s.path, []string{"send", "--to", "run-2", "--body", "retry", "--idempotency-key", "send-fixed"}, ""); code != ExitOK {
		t.Fatalf("idempotent send retry exit = %d, want %d", code, ExitOK)
	}
	seen := s.requests()
	var asked bool
	for _, req := range seen {
		var p protocol.CoordReportParams
		if req.Method == protocol.MethodCoordReport && json.Unmarshal(req.Params, &p) == nil && p.Outcome == protocol.CoordOutcomeNeedsInput {
			asked = p.Summary == "which region?" && p.IdempotencyKey == "ask-user"
		}
	}
	var waited bool
	for _, req := range seen {
		var p protocol.CoordReportParams
		if req.Method == protocol.MethodCoordReport && json.Unmarshal(req.Params, &p) == nil && p.Outcome == protocol.CoordOutcomeWaiting {
			waited = p.WaitingFor == protocol.CoordWaitingForCI && p.Summary == "CI on PR 12" && p.DropWaits
		}
	}
	if !asked || !waited {
		t.Fatalf("no needs-input or waiting report reached the socket: %+v", seen)
	}
	var sends []protocol.CoordSendParams
	for _, req := range seen {
		if req.Method != protocol.MethodCoordSend {
			continue
		}
		var p protocol.CoordSendParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			t.Fatal(err)
		}
		sends = append(sends, p)
	}
	if len(sends) != 2 || sends[0].Body != "hello from stdin" || sends[0].IdempotencyKey != "send-fixed" || sends[1].IdempotencyKey != sends[0].IdempotencyKey {
		t.Fatalf("send requests = %+v", sends)
	}
	for _, req := range seen {
		if req.Method != protocol.MethodCoordInbox {
			continue
		}
		var p protocol.CoordInboxParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			t.Fatal(err)
		}
		if p.WaitSeconds != 7 || p.AckToken != ack {
			t.Fatalf("inbox params = %+v", p)
		}
	}
}

func TestCLIDeniedExitAndGeneratedIdempotency(t *testing.T) {
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if req.Method != protocol.MethodCoordSend {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound}}
		}
		var p protocol.CoordSendParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			t.Fatalf("decode generated send: %v", err)
		}
		if p.IdempotencyKey == "" {
			t.Error("generated idempotency key is empty")
		}
		return protocol.Response{Error: &protocol.Error{Code: protocol.CodeDenied, Message: "peer denied"}}
	})
	code, raw := runCLI(t, s.path, []string{"send", "--to", "run-2", "--body", "hello"}, "")
	if code != ExitDenied {
		t.Fatalf("denied exit = %d, want %d", code, ExitDenied)
	}
	env := decodeEnvelope(t, raw)
	if env.OK || env.Error == nil || env.Error.Code != protocol.CodeDenied {
		t.Fatalf("denied envelope = %+v", env)
	}
}

func TestCLIInboxMaximumWaitReturnsEmptyResult(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if req.Method != protocol.MethodCoordInbox {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound}}
		}
		var params protocol.CoordInboxParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			t.Fatalf("decode inbox params: %v", err)
		}
		if params.WaitSeconds != protocol.CoordMaxInboxWaitSeconds {
			t.Fatalf("wait_seconds = %d, want %d", params.WaitSeconds, protocol.CoordMaxInboxWaitSeconds)
		}
		return protocol.Response{Result: json.RawMessage(`{"messages":[]}`)}
	})

	code, raw := runCLI(t, s.path, []string{"inbox", "--wait", "30"}, "")
	if code != ExitOK {
		t.Fatalf("maximum inbox wait exit = %d, want %d", code, ExitOK)
	}
	env := decodeEnvelope(t, raw)
	if !env.OK {
		t.Fatalf("maximum inbox wait envelope = %+v", env)
	}
	var result protocol.CoordInboxResult
	data, err := json.Marshal(env.Result)
	if err != nil {
		t.Fatalf("marshal inbox result: %v", err)
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode inbox result: %v", err)
	}
	if result.Messages == nil || len(result.Messages) != 0 {
		t.Fatalf("inbox result = %+v, want a valid empty result", result)
	}
}

func TestCLIFlagParseErrorsAreInvalidParams(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "status unknown", args: []string{"status", "--unknown"}},
		{name: "status malformed", args: []string{"status", "--json=not-bool"}},
		{name: "status positional", args: []string{"status", "extra"}},
		{name: "conflicting peer selectors", args: []string{"status", "--search", "login", "--file", "auth.go"}},
		{name: "conflicting roster selectors", args: []string{"status", "--full", "--peer", "run-a"}},
		{name: "empty peer lookup", args: []string{"status", "--peer="}},
		{name: "absolute file", args: []string{"status", "--file", "/workspace/src/auth.go"}},
		{name: "noncanonical file", args: []string{"status", "--file", "./src/auth.go"}},
		{name: "status json positional", args: []string{"status", "--json", "extra"}},
		{name: "skill unknown", args: []string{"skill", "--unknown"}},
		{name: "send unknown", args: []string{"send", "--unknown"}},
		{name: "inbox unknown", args: []string{"inbox", "--unknown"}},
		{name: "inbox malformed", args: []string{"inbox", "--wait", "not-a-number"}},
		{name: "ask unknown", args: []string{"ask", "--unknown"}},
		{name: "reply unknown", args: []string{"reply", "--unknown"}},
		{name: "report unknown", args: []string{"report", "--unknown"}},
		{name: "report malformed", args: []string{"report", "--evidence-ref", ""}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code, raw := runCLI(t, "", test.args, "")
			if code != ExitUsage {
				t.Fatalf("exit = %d, want %d; output = %s", code, ExitUsage, raw)
			}
			env := decodeEnvelope(t, raw)
			if env.OK || env.Error == nil || env.Error.Code != protocol.CodeInvalidParams {
				t.Fatalf("envelope = %+v, want invalid params", env)
			}
		})
	}
}

func TestCLIGeneratedKeyWriteFailurePreventsMutation(t *testing.T) {
	tests := []struct {
		name string
		args []string
		in   string
	}{
		{name: "send", args: []string{"send", "--to", "run-2", "--body", "hello"}},
		{name: "ask", args: []string{"ask", "--to", "run-2", "--body", "may I proceed?"}},
		{name: "reply", args: []string{"reply", "--question-id", "question-1", "--body", "yes"}},
		{name: "report", args: []string{"report", "--outcome", "success", "--summary", "done"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newCLISocket(t, func(req protocol.Request) protocol.Response {
				t.Errorf("mutation request %s issued after idempotency-key write failure", req.Method)
				return protocol.Response{Error: &protocol.Error{Code: protocol.CodeInternal, Message: "unexpected request"}}
			})
			var out bytes.Buffer
			code, runErr := Run(context.Background(), test.args, Config{
				Socket: s.path,
				In:     strings.NewReader(test.in),
				Out:    &out,
				ErrOut: failingWriter{err: errors.New("stderr is closed")},
			})
			if runErr != nil {
				t.Fatalf("run: %v", runErr)
			}
			if code != ExitFailure {
				t.Fatalf("exit = %d, want %d; output = %s", code, ExitFailure, out.String())
			}
			env := decodeEnvelope(t, out.String())
			if env.OK || env.Error == nil ||
				env.Error.Message != "write idempotency key: stderr is closed" {
				t.Fatalf("failure envelope = %+v, want contextual stderr error", env)
			}
			if got := s.requests(); len(got) != 0 {
				t.Fatalf("requests after idempotency-key write failure = %+v, want none", got)
			}
		})
	}
}

func TestCLIOutputFailuresReturnContext(t *testing.T) {
	s := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(`{"wire_version":"v3","run_id":"run-1","workspace_id":"ws-1","member_id":"member-1","peers":[],"unread":0,"capabilities":[]}`)}
	})
	writeErr := errors.New("stdout is closed")
	tests := []struct {
		name    string
		args    []string
		context string
	}{
		{name: "error envelope", args: []string{"unknown"}, context: "write error response"},
		{name: "success envelope", args: []string{"status", "--json"}, context: "write success response"},
		{name: "skill text", args: []string{"skill"}, context: "write skill header"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code, err := Run(context.Background(), test.args, Config{
				Socket: s.path,
				Out:    failingWriter{err: writeErr},
			})
			if code != ExitFailure || !errors.Is(err, writeErr) || !strings.Contains(err.Error(), test.context) {
				t.Fatalf("Run = (%d, %v), want (%d, %q wrapping %v)", code, err, ExitFailure, test.context, writeErr)
			}
		})
	}
}

func TestCLIAckSpendsOneInboxRead(t *testing.T) {
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if req.Method != protocol.MethodCoordInbox {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeMethodNotFound}}
		}
		return protocol.Response{Result: json.RawMessage(`{"messages":[],"acked":true}`)}
	})
	if code, raw := runCLI(t, s.path, []string{"ack", "ack-1"}, ""); code != ExitOK || !decodeEnvelope(t, raw).OK {
		t.Fatalf("ack = code %d, envelope %s", code, raw)
	}
	if reads := len(s.requests()); reads != 1 {
		t.Fatalf("ack made %d inbox reads, want 1", reads)
	}
}

// An agent's name need not equal its command, and CLOUDFIELD_HARNESS carries the
// name. The skill must still print a worker's commands and say plainly that
// no packaged hooks match the name.
func TestCLISkillForAnAgentNamedApartFromItsCommand(t *testing.T) {
	t.Setenv("CLOUDFIELD_HARNESS", "mycursor")
	t.Setenv("HOME", t.TempDir())
	status := protocol.CoordStatusResult{
		RunID:        "run-current",
		Capabilities: []string{protocol.MethodCoordInbox, protocol.MethodCoordReport},
	}
	var out bytes.Buffer
	if code, err := writeSkill(&out, &status, coordhooks.OldCLI); err != nil || code != ExitOK {
		t.Fatalf("skill = %d, %v", code, err)
	}
	raw := out.String()
	if !strings.Contains(raw, "REPORT ONCE A TURN") {
		t.Fatalf("skill lacks the outcome guidance: %s", raw)
	}
	if !strings.Contains(raw, "Inbox hooks: no packaged integration for harness mycursor; see cloudfield-internal skill --hooks.") {
		t.Fatalf("skill hook summary = %s", raw)
	}
}

// The shipped cursor agent runs as agent, but CLOUDFIELD_HARNESS carries its
// name, so the skill reports Cursor's packaged hooks.
func TestCLISkillForCursorReportsCursorHooks(t *testing.T) {
	t.Setenv("CLOUDFIELD_HARNESS", "cursor")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CURSOR_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	status := protocol.CoordStatusResult{
		RunID:        "run-current",
		Capabilities: []string{protocol.MethodCoordInbox},
	}
	var out bytes.Buffer
	if code, err := writeSkill(&out, &status, coordhooks.OldCLI); err != nil || code != ExitOK {
		t.Fatalf("skill = %d, %v", code, err)
	}
	if raw := out.String(); !strings.Contains(raw, "Inbox hooks (cursor): missing") || strings.Contains(raw, "no packaged integration") {
		t.Fatalf("skill hook summary = %s", raw)
	}
}

func TestCLISkillForAntigravityReportsNoPackagedHooks(t *testing.T) {
	t.Setenv("CLOUDFIELD_HARNESS", "antigravity")
	t.Setenv("HOME", t.TempDir())
	status := protocol.CoordStatusResult{
		RunID:        "run-current",
		Capabilities: []string{protocol.MethodCoordInbox},
	}
	var out bytes.Buffer
	if code, err := writeSkill(&out, &status, coordhooks.OldCLI); err != nil || code != ExitOK {
		t.Fatalf("skill = %d, %v", code, err)
	}
	if raw := out.String(); !strings.Contains(raw, "Inbox hooks: no packaged integration for harness antigravity;") {
		t.Fatalf("skill hook summary = %s", raw)
	}
}

// ask --withdraw sends coord.withdraw with the question id alone, and
// refuses any other flag, a body, a repeat or a missing id before the
// socket; a body that reads --withdraw=… is still a question.
func TestCLIAskWithdraw(t *testing.T) {
	var got []protocol.Request
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		got = append(got, req)
		return protocol.Response{Result: json.RawMessage(`{"question_id":"q-1","state":"withdrawn"}`)}
	})
	for _, args := range [][]string{{"ask", "--withdraw", "q-1"}, {"ask", "--withdraw=q-1"}} {
		code, raw := runCLI(t, s.path, args, "")
		if code != ExitOK || !strings.Contains(raw, `"state":"withdrawn"`) {
			t.Fatalf("%v = code %d, %s", args, code, raw)
		}
	}
	for _, args := range [][]string{{"ask", "--withdraw", ""}, {"ask", "--withdraw", "q-1", "extra"}, {"ask", "--owner", "--withdraw", "q-1"},
		{"ask", "--withdraw", "--owner"}, {"ask", "--withdraw", "q-1", "--withdraw", "q-2"}} {
		if code, raw := runCLI(t, s.path, args, ""); code == ExitOK {
			t.Fatalf("%v = ok, %s; want a usage error", args, raw)
		}
	}
	if code, raw := runCLI(t, s.path, []string{"ask", "--to", "run-2", "--body", "--withdraw=q-1", "--idempotency-key", "k"}, ""); code != ExitOK ||
		len(got) != 3 || got[2].Method != protocol.MethodCoordAsk {
		t.Fatalf("ask with a --withdraw= body = code %d, %s; want coord.ask", code, raw)
	}
	got = got[:2]
	for _, req := range got {
		var p protocol.CoordWithdrawParams
		if req.Method != protocol.MethodCoordWithdraw || json.Unmarshal(req.Params, &p) != nil || p.QuestionID != "q-1" {
			t.Fatalf("call = %s %s, want coord.withdraw for q-1", req.Method, req.Params)
		}
	}
}

// question sends coord.question with the id and version in either order,
// and refuses a missing id or version before the socket.
func TestCLIQuestionReadsOneVersion(t *testing.T) {
	var got []protocol.Request
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		got = append(got, req)
		return protocol.Response{Result: json.RawMessage(`{"question_id":"q-1","version":2,"current_version":2,"state":"answered","text":"Merge?","options":[],"kind":"words","words":"later"}`)}
	})
	for _, args := range [][]string{{"question", "q-1", "--version", "2"}, {"question", "--version=2", "q-1"}} {
		if code, raw := runCLI(t, s.path, args, ""); code != ExitOK || !strings.Contains(raw, `"words":"later"`) {
			t.Fatalf("%v = code %d, %s", args, code, raw)
		}
	}
	for _, args := range [][]string{{"question", "q-1"}, {"question", "--version", "2"}, {"question", "q-1", "q-2", "--version", "2"}, {"question", "q-1", "--version", "0"}} {
		if code, raw := runCLI(t, s.path, args, ""); code == ExitOK {
			t.Fatalf("%v = ok, %s; want a usage error", args, raw)
		}
	}
	for _, req := range got {
		var p protocol.CoordQuestionParams
		if req.Method != protocol.MethodCoordQuestion || json.Unmarshal(req.Params, &p) != nil || p.QuestionID != "q-1" || p.Version != 2 {
			t.Fatalf("call = %s %s, want coord.question for q-1 version 2", req.Method, req.Params)
		}
	}
	if len(got) != 2 {
		t.Fatalf("%d calls, want 2", len(got))
	}
}
