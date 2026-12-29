package tools

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// TestEveryAccessMethodHasAFieldList: every method behind the option names
// the fields of its reply the assistant receives; a write whose reply is
// empty names its params.
func TestEveryAccessMethodHasAFieldList(t *testing.T) {
	for method, tier := range accessTiers {
		if shape, ok := fields[method]; !ok || len(shape.Fields) == 0 && (tier == tierRead || shape.Params == nil) {
			t.Errorf("%s has no field list in fields", method)
		}
	}
}

// TestEveryFilesRuleNamesWhatItCanMatch: no method's files rule names a
// params or reply field that cannot match, which would filter nothing.
func TestEveryFilesRuleNamesWhatItCanMatch(t *testing.T) {
	for method, shape := range fields {
		if err := secretscreen.Check(shape); err != nil {
			t.Errorf("%s: %v", method, err)
		}
	}
}

// screenToken is shaped like a GitHub token; it is not one.
const screenToken = "ghp_TESTONLYnotarealtoken0123456789abcd"

// cannedReplies hold, per method of accessTiers, a reply with screenToken
// in every string value and key of its listed fields.
var cannedReplies = map[string]string{
	testRead: `{"title":"T ` + screenToken + `","items":[{"name":"` + screenToken + `.txt"}],"notes":{"` + screenToken + `":"x ` + screenToken + `"}}`,

	protocol.MethodFilesTree: `{"entries":[{"name":"` + screenToken + `.txt","kind":"` + screenToken + `","size":1}]}`,
	protocol.MethodFilesRead: `{"content":"x ` + screenToken + `","revision":"` + screenToken + `","size":1}`,
	protocol.MethodFilesFind: `{"paths":["` + screenToken + `/a.go"],"truncated":false}`,
	protocol.MethodRunGitStatus: `{"branch":"` + screenToken + `","head":"` + screenToken + `","changes":[{"path":"` + screenToken + `","original_path":"` + screenToken +
		`","index":"` + screenToken + `","worktree":"` + screenToken + `"}],"upstream":{"remote":"` + screenToken + `","branch":"` + screenToken + `"},"error":"` + screenToken + `"}`,
	protocol.MethodRunEvidenceGet: `{"packet":{"id":"` + screenToken + `","run_id":"` + screenToken + `","trigger":"` + screenToken + `","objective":"` + screenToken +
		`","captured_at":"` + screenToken + `","expires_at":"` + screenToken + `","availability":"` + screenToken + `","expired_at":"` + screenToken +
		`","changed_files":[{"path":"` + screenToken + `","status":"` + screenToken + `"}],"sources":[{"name":"` + screenToken + `","reason":"` + screenToken +
		`"}],"captures":[{"id":"` + screenToken + `","source":"` + screenToken + `","captured_at":"` + screenToken + `","content_type":"` + screenToken +
		`"}],"verification_notes":"` + screenToken + `","unresolved_facts":["` + screenToken + `"],"next_action":"` + screenToken + `"}}`,

	protocol.MethodPresenceRoster: `{"members":[{"member_id":"m-` + screenToken + `","state":"watching ` + screenToken + `","watching":["run-` + screenToken + `"],"last_seen":"` + screenToken + `"}]}`,
	protocol.MethodQuestionHistory: `{"items":[{"run_id":"run-` + screenToken + `","workspace_id":"` + screenToken + `","title":"Fix ` + screenToken + `","harness":"` + screenToken + `",` +
		`"asked_at":"` + screenToken + `","closed_at":"` + screenToken + `","question":{"id":"` + screenToken + `","text":"Which database? ` + screenToken + `",` +
		`"options":[{"id":"` + screenToken + `","label":"` + screenToken + `"}],"reason":"` + screenToken + `","state":"` + screenToken + `"},` +
		`"answer_option":"` + screenToken + `","answer_text":"Which database? ` + screenToken + `","answered_by":"` + screenToken + `","answered_through":"` + screenToken + `"}],"next":"` + screenToken + `"}`,
	protocol.MethodRunSideList: `{"side_questions":[{"id":"` + screenToken + `","run_id":"` + screenToken + `","asker_member_id":"` + screenToken + `","question":"Why this fix? ` + screenToken + `",` +
		`"answer":"Why this fix? ` + screenToken + `","state":"` + screenToken + `","error":"` + screenToken + `","created_at":"` + screenToken + `","answered_at":"` + screenToken + `"}]}`,
	protocol.MethodRunRoomStatus: `{"workspace_id":"` + screenToken + `","run_id":"` + screenToken + `","protected":true,"controller":{"member_id":"` + screenToken + `","connected":true,` +
		`"acquired_at":"` + screenToken + `","expires_at":"` + screenToken + `"},"watchers":["` + screenToken + `"],"queued_steers":1}`,
	protocol.MethodLaunchWaitingList: `{"waiting":[{"id":"` + screenToken + `","workspace_id":"` + screenToken + `","harness":"` + screenToken + `","task":"deploy with ` + screenToken + `",` +
		`"state":"` + screenToken + `","refusal":"` + screenToken + `","attempts":1,"passed":0,"created_at":"` + screenToken + `","expires_at":"` + screenToken + `","ended_at":"` + screenToken + `"}]}`,
	protocol.MethodScheduleList: `{"schedules":[{"id":"` + screenToken + `","workspace_id":"` + screenToken + `","template":"` + screenToken + `","cron":"` + screenToken + `",` +
		`"member_id":"` + screenToken + `","created_at":"` + screenToken + `","last_fire_at":"` + screenToken + `","next_fire_at":"` + screenToken + `"}]}`,
	protocol.MethodServerUpdateStatus: `{"server_version":"v1 ` + screenToken + `","check_error":"` + screenToken + `","error":"` + screenToken + `",` +
		`"incapable":"` + screenToken + `","schedule_error":"` + screenToken + `","last":{"version":"v1","outcome":"failed","detail":"` + screenToken + `"},` +
		`"latest_commit":"` + screenToken + `","notes":{"tag":"v1","text":"Fixes ` + screenToken + `","error":"` + screenToken + `"}}`,
	protocol.MethodServerDisk:          `{"used_bytes":1,"warnings":["` + screenToken + `"],"containers_error":"` + screenToken + `","docker":{"error":"` + screenToken + `"}}`,
	protocol.MethodServerCapacity:      `{"memory_error":"` + screenToken + `","last_launch_refusal":{"at":"t","op":"launch","cause":"memory","text":"` + screenToken + `"}}`,
	protocol.MethodSystemStats:         `{"host_error":"` + screenToken + `","containers":[{"owner_kind":"run","owner_id":"run-1","title":"` + screenToken + `"}]}`,
	protocol.MethodRunHeld:             `{"lines":["held by ` + screenToken + `"]}`,
	protocol.MethodHostList:            `{"hosts":[{"id":"h1","name":"` + screenToken + `","refusal":"` + screenToken + `","report":{"vm_host_error":"` + screenToken + `"}}]}`,
	protocol.MethodServerEdge:          `{"edge_url":"https://edge.example/` + screenToken + `","owner":{"provider":"github","login":"` + screenToken + `"},"notice":{"replacement":"` + screenToken + `"}}`,
	protocol.MethodServerSysboxStatus:  `{"state":"failed","reason":"` + screenToken + `"}`,
	protocol.MethodCostReport:          `{"workspace_id":"` + screenToken + `","runs":[{"run_id":"` + screenToken + `","member_id":"m1"}]}`,
	protocol.MethodBudgetGet:           `{"workspace_id":"ws-1","state":"` + screenToken + `","budget":{"updated_by":"` + screenToken + `"}}`,
	protocol.MethodAuditList:           `{"entries":[{"seq":1,"method":"run.launch","target":"` + screenToken + `","outcome":"` + screenToken + `"}]}`,
	protocol.MethodWorkspaceAccessList: `{"workspace_id":"` + screenToken + `","owner_member_id":"` + screenToken + `","grants":[{"member_id":"` + screenToken + `","granted_by":"` + screenToken + `","created_at":"` + screenToken + `"}]}`,
	protocol.MethodGrantGet: `{"grant":{"id":"` + screenToken + `","capabilities":["` + screenToken + `"],"written_via":"` + screenToken + `"},` +
		`"ceiling":{"workspace_id":"` + screenToken + `","written_by":"` + screenToken + `"},"pause":{"via":"` + screenToken + `"}}`,
	protocol.MethodCeilingGet:     `{"ceiling":{"workspace_id":"` + screenToken + `","capabilities":["` + screenToken + `"],"written_by":"` + screenToken + `"}}`,
	protocol.MethodNotifyPrefsGet: `{"level":"` + screenToken + `","digest":{"at":"` + screenToken + `","tz":"` + screenToken + `"},"quiet_hours":{"` + screenToken + `":"` + screenToken + `"},"destinations":{"` + screenToken + `":1}}`,
	protocol.MethodSlackStatus: `{"bot":"` + screenToken + `","team":"` + screenToken + `","error":"` + screenToken + `",` +
		`"link":{"user_id":"` + screenToken + `","team_id":"` + screenToken + `","linked_at":"` + screenToken + `"}}`,
	protocol.MethodConnectorList: `{"connectors":[{"id":"` + screenToken + `","client_name":"` + screenToken + `","redirect_host":"` + screenToken + `","resource":"https://edge.example/mcp?t=` + screenToken + `",` +
		`"scopes":["` + screenToken + `"],"created_at":"` + screenToken + `","last_used_at":"` + screenToken + `","notice":{"state":"` + screenToken + `","url":"` + screenToken + `"}}],` +
		`"url":"https://edge.example/mcp/` + screenToken + `"}`,
	protocol.MethodAgentLoginList: `{"agent":"` + screenToken + `","logins":[{"id":"` + screenToken + `","name":"` + screenToken + `","email":"` + screenToken + `","problem":"` + screenToken + `"}],` +
		`"sign_in":{"login_id":"` + screenToken + `","name":"` + screenToken + `"},"added_refused":"` + screenToken + `"}`,
	protocol.MethodMemberDeviceList: `{"devices":[{"id":"` + screenToken + `","member_id":"` + screenToken + `","provider":"` + screenToken + `","account":"` + screenToken + `","label":"` + screenToken + `",` +
		`"status":"` + screenToken + `","created_at":"` + screenToken + `","last_seen_at":"` + screenToken + `","approved_by":"` + screenToken + `"}]}`,
	protocol.MethodMemoryBrief: `{"text":"` + screenToken + `","context":{"pins":[{"id":"` + screenToken + `","title":"` + screenToken + `"}],"recent":["` + screenToken + `"]}}`,
	protocol.MethodWorkspaceMirrorStatus: `{"source_url":"https://x:` + screenToken + `@github.com/acme/api.git","branch":"` + screenToken + `","auth":"` + screenToken + `","status":"` + screenToken + `",` +
		`"observed_commit":"` + screenToken + `","accepted_commit":"` + screenToken + `","last_error":"` + screenToken + `","updated_at":"` + screenToken + `",` +
		`"last_attempt_at":"` + screenToken + `","last_success_at":"` + screenToken + `","warning":"` + screenToken + `"}`,

	protocol.MethodLinearStatus: `{"name":"` + screenToken + `","organization":"` + screenToken + `","url_key":"` + screenToken + `"}`,
	protocol.MethodLinearTeams:  `{"teams":[{"key":"` + screenToken + `","name":"` + screenToken + `"}]}`,
	protocol.MethodLinearIssues: `{"issues":[{"identifier":"` + screenToken + `","title":"` + screenToken + `","url":"https://linear.app/` + screenToken + `","state":{"name":"` + screenToken + `"},` +
		`"team":{"key":"` + screenToken + `"},"assignee":{"name":"` + screenToken + `"},"updated_at":"` + screenToken + `"}]}`,
	protocol.MethodLinearIssue: `{"identifier":"` + screenToken + `","title":"` + screenToken + `","url":"https://linear.app/` + screenToken + `","state":{"name":"` + screenToken + `"},` +
		`"team":{"name":"` + screenToken + `"},"assignee":{"name":"` + screenToken + `"},"updated_at":"` + screenToken + `"}`,

	protocol.MethodDevTerminalList: `{"terminals":[` + cannedTerminal + `]}`,
	protocol.MethodDevTerminalOutput: `{"terminal":` + cannedTerminal + `,"start":` + cannedCursor + `,"next":` + cannedCursor + `,"position":` + cannedCursor +
		`,"text":"` + screenToken + `"}`,
	protocol.MethodDevTerminalScreen: `{"terminal":` + cannedTerminal + `,"position":` + cannedCursor + `,"text":"` + screenToken +
		`","unsupported_graphics":["` + screenToken + `"],"protocol_error":"` + screenToken + `"}`,
	protocol.MethodDevTerminalWait:  `{"terminal":` + cannedTerminal + `,"position":` + cannedCursor + `,"protocol_error":"` + screenToken + `"}`,
	protocol.MethodDevBrowserStatus: `{"reason":"` + screenToken + `","state":"` + screenToken + `","session_id":"` + screenToken + `","selected_page_id":"` + screenToken + `"}`,
	protocol.MethodDevBrowserPages: `{"pages":[{"session_id":"` + screenToken + `","page_id":"` + screenToken + `","url":"https://x.test/?t=` + screenToken +
		`","title":"` + screenToken + `"}],"selected_page_id":"` + screenToken + `"}`,
	protocol.MethodDevBrowserConsole: `{"entries":[{"time":"` + screenToken + `","level":"` + screenToken + `","text":"` + screenToken + `","url":"` + screenToken + `"}]}`,
	protocol.MethodDevBrowserNetwork: `{"entries":[{"time":"` + screenToken + `","url":"` + screenToken + `","method":"` + screenToken + `","failure":"` + screenToken + `"}]}`,
	protocol.MethodDevControlStatus: `{"surface":{"kind":"` + screenToken + `","id":"` + screenToken + `","incarnation":"` + screenToken + `"},"controller":{"kind":"` + screenToken +
		`","member_id":"` + screenToken + `","run_id":"` + screenToken + `","acquired_at":"` + screenToken + `","expires_at":"` + screenToken + `"}}`,
	protocol.MethodDevPortList: `{"ports":[{"address":"` + screenToken + `","process":"` + screenToken + `"}]}`,

	protocol.MethodPRDetails: `{"repository":"acme/` + screenToken + `","state":"open ` + screenToken + `","title":"T ` + screenToken + `","head":"` + screenToken + `",` +
		`"checks":[{"id":11,"check_name":"test ` + screenToken + `","status":"` + screenToken + `","conclusion":"` + screenToken + `","app":"` + screenToken + `"}],` +
		`"files":[{"path":"src/` + screenToken + `.go","status":"` + screenToken + `"}],"read_as":"` + screenToken + `","account":"` + screenToken + `"}`,

	protocol.MethodAttentionRequest: `{"run_id":"` + screenToken + `","answer_id":"` + screenToken + `","kind":"` + screenToken + `","title":"Run ` + screenToken + `","options":1}`,

	protocol.MethodServerLogTail: `{"lines":[{"t":"` + screenToken + `","level":"` + screenToken + `","msg":"m ` + screenToken + `","attrs":{"` + screenToken + `":"e ` + screenToken + `"}}],"started_at":"` + screenToken + `","dropped_before":0}`,

	protocol.MethodRunReview: `{"run":{"id":"` + screenToken + `","status":"` + screenToken + `","review":"` + screenToken + `"}}`,

	protocol.MethodPRCheckLog: `{"repository":"acme/` + screenToken + `","check_run_id":11,"check_name":"test ` + screenToken + `","status":"` + screenToken + `",` +
		`"conclusion":"` + screenToken + `","app":"` + screenToken + `","details_url":"https://ci.example/` + screenToken + `","title":"` + screenToken + `",` +
		`"summary":"` + screenToken + `","annotations":[{"path":"src/` + screenToken + `.go","start_line":1,"message":"` + screenToken + `"}],` +
		`"log_tail":"export TOKEN=` + screenToken + `\n","no_log":"` + screenToken + `","read_as":"` + screenToken + `","account":"` + screenToken + `"}`,
	protocol.MethodPRQueue: `{"repository":"acme/` + screenToken + `","head":"` + screenToken + `","removal":{"at":"` + screenToken + `","reason":"` + screenToken + `"},` +
		`"entries":[{"position":1,"number":7,"state":"` + screenToken + `","enqueued_at":"` + screenToken + `","title":"Fix ` + screenToken + `"}],` +
		`"read_as":"` + screenToken + `","account":"` + screenToken + `"}`,

	protocol.MethodDevArtifactList: `{"artifacts":[{"id":"` + screenToken + `","source":"` + screenToken + `","terminal_id":"` + screenToken + `","page_id":"` + screenToken + `",` +
		`"url":"https://app.example/` + screenToken + `","captured_at":"` + screenToken + `","content_type":"` + screenToken + `","bytes":1}],"next":"` + screenToken + `","truncated":true}`,
	protocol.MethodCaptureImage: `{"artifact":{"id":"` + screenToken + `","source":"` + screenToken + `","terminal_id":"` + screenToken + `","page_id":"` + screenToken + `",` +
		`"url":"https://app.example/` + screenToken + `","captured_at":"` + screenToken + `","content_type":"` + screenToken + `","bytes":1},` +
		`"sha256":"` + screenToken + `","refusal":"` + screenToken + `","data":"` + capturePNG + `"}`,
}

// cannedParams are the params a method of cannedReplies is called with
// when the screen refuses {}.
var cannedParams = map[string]string{
	protocol.MethodFilesRead: `{"workspace_id":"ws-1","path":"a.txt"}`,
	protocol.MethodRunReview: `{"run_id":"run-1","action":"complete"}`,
}

const (
	cannedTerminal = `{"terminal_id":"` + screenToken + `","incarnation":"` + screenToken + `","name":"` + screenToken + `","started_by":"` + screenToken +
		`","process":{"state":"` + screenToken + `","reason":"` + screenToken + `"}}`
	cannedCursor = `{"epoch":"` + screenToken + `"}`
)

// cannedCaller is fakeCaller, answering a method of cannedReplies with
// its reply.
type cannedCaller struct{ fakeCaller }

func (c *cannedCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	result, rpcErr := c.fakeCaller.Call(ctx, method, params)
	if reply, ok := cannedReplies[method]; ok {
		return json.RawMessage(reply), nil
	}
	return result, rpcErr
}

// TestEveryStringOfANewReadIsScreened: every method of accessTiers, given
// a reply with a token in every string and key of its listed fields,
// returns none of it through dispatch. A write behind assistant-actions is
// TestEveryDailyWriteIsScreened's.
func TestEveryStringOfANewReadIsScreened(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads,
		Confirm: func(context.Context, protocol.AssistantConfirmation) error { return nil }}
	for method := range accessTiers {
		if dailyMethods[method] {
			continue
		}
		reply, ok := cannedReplies[method]
		if !ok || !strings.Contains(reply, screenToken) {
			t.Errorf("%s has no canned reply holding the token", method)
			continue
		}
		params, ok := cannedParams[method]
		if !ok {
			params = `{}`
		}
		out, perr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(params)})
		if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "[secret]") {
			t.Errorf("%s = %s, %v; want every token screened", method, out, perr)
		}
	}
}

// TestEveryDailyWriteIsScreened: a method behind assistant-actions is not
// served with the option off; with it on, its params pass the params
// screen before any card, and the reply of its write, every field its
// shape keeps holding a token, reaches the assistant screened.
func TestEveryDailyWriteIsScreened(t *testing.T) {
	off := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	on := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	for method := range dailyMethods {
		if _, perr := off.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{}`)}); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s with actions off = %v, want method not found", method, perr)
		}
		if _, perr := on.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{"not_a_param":"x"}`)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("%s with a field its params lack = %v, want refused by the params screen", method, perr)
		}
		shape := fields[method]
		if len(shape.Fields) == 0 {
			continue
		}
		reply := map[string]any{}
		for _, path := range shape.Fields {
			tokenAt(reply, strings.Split(path, "."))
		}
		raw, _ := json.Marshal(reply)
		out, perr, _ := screenReply(method, shape, json.RawMessage(`{}`), raw, nil)
		if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "[secret]") {
			t.Errorf("%s reply %s = %s, %v; want every token screened", method, raw, out, perr)
		}
	}
}

// tokenAt sets the field at path of m to screenToken, inside the first
// item of a list for each part ending in [].
func tokenAt(m map[string]any, path []string) {
	name, list := strings.CutSuffix(path[0], "[]")
	if len(path) == 1 {
		m[name] = any(screenToken)
		if list {
			m[name] = []any{screenToken}
		}
		return
	}
	next := map[string]any{}
	if items, ok := m[name].([]any); ok && list {
		next = items[0].(map[string]any)
	} else if have, ok := m[name].(map[string]any); ok {
		next = have
	}
	m[name] = next
	if list {
		m[name] = []any{next}
	}
	tokenAt(next, path[1:])
}

// TestRawSocketCallIsScreened: a raw socket call, with no bridge, gets the
// screen: files.read of .env is refused before it reaches the server, and
// run.git.status returns no remote URL and no credential file.
func TestRawSocketCallIsScreened(t *testing.T) {
	remote := "https://x-access-token:" + screenToken + "@github.com/acme/api.git"
	withCanned(t, protocol.MethodRunGitStatus, `{"branch":"main","head":"abc","changes":[{"path":".env","status":"M"},{"path":"a.go","status":"M"}],`+
		`"remotes":[{"name":"origin","url":"`+remote+`"}],"output":{"stdout":"`+remote+`"},"upstream":{"remote":"origin","branch":"main"}}`)
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: "ws-1", RunID: "run-1", Path: ".env"}, nil)
	if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), "credential file: not read") {
		t.Fatalf("files.read .env = %v, want it refused as a credential file", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("files.read .env reached the server: %v", got)
	}
	var status map[string]any
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunGitStatus, protocol.RunIDParams{RunID: "run-1"}, &status); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(status)
	if _, ok := status["remotes"]; ok || strings.Contains(string(raw), "x-access-token") || strings.Contains(string(raw), "ghp_") ||
		strings.Contains(string(raw), ".env") || !strings.Contains(string(raw), "a.go") {
		t.Fatalf("run.git.status = %s, want no remote, no .env and a.go", raw)
	}
}

// TestScreenJudgesTheParamsTheHandlerDecodes: a key that differs from the
// files rule's only in case is the one the handler decodes, so the rule
// judges that one: files.read of .env named by PATH is refused before it
// reaches the server, and files.tree of .ssh named by Path drops config.
func TestScreenJudgesTheParamsTheHandlerDecodes(t *testing.T) {
	withCanned(t, protocol.MethodFilesTree, `{"entries":[{"name":"config"},{"name":"id_ed25519.pub"}]}`)
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	read := json.RawMessage(`{"workspace_id":"ws-1","run_id":"run-1","path":"README.md","PATH":".env"}`)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, read, nil)
	if err == nil || !strings.Contains(err.Error(), "credential file: not read") {
		t.Fatalf("files.read naming .env by PATH = %v, want it refused as a credential file", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("files.read naming .env by PATH reached the server: %v", got)
	}
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, json.RawMessage(`{"workspace_id":"ws-1","path":"a.go","dir":".ssh"}`), nil); rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("files.read with a field it does not take = %v, want invalid params", err)
	}
	var tree map[string]any
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodFilesTree, json.RawMessage(`{"workspace_id":"ws-1","Path":".ssh"}`), &tree); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(tree); strings.Contains(string(raw), `"config"`) || !strings.Contains(string(raw), "id_ed25519.pub") {
		t.Fatalf("files.tree of .ssh named by Path = %s, want only the public key", raw)
	}
}

// errorCaller answers every call with err.
type errorCaller struct{ err *protocol.Error }

func (c errorCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return nil, c.err
}

// countMarks counts the conversation marks s's reads make.
func countMarks(s *Server) *atomic.Int32 {
	var n atomic.Int32
	s.AdmitRead = func(context.Context, string) (func(), *protocol.Error) { return func() { n.Add(1) }, nil }
	return &n
}

// TestAReadsErrorIsScreenedAndMarks: an error a read returns, which can
// carry outside text such as git's, passes the text rule, and marks the
// conversation, since the assistant receives it.
func TestAReadsErrorIsScreenedAndMarks(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: errorCaller{&protocol.Error{Code: protocol.CodeInternal, Message: "git: fatal: https://x:" + screenToken + "@h/r " + screenToken,
		Data: json.RawMessage(`{"stderr":"` + screenToken + `"}`)}}, Member: "m1", Access: true, AdmitRead: allowReads}
	marks := countMarks(s)
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: testRead, Params: json.RawMessage(`{}`)})
	if perr == nil || strings.Contains(perr.Message, "ghp_") || strings.Contains(string(perr.Data), "ghp_") {
		t.Fatalf("error of a read = %+v, want it screened", perr)
	}
	if marks.Load() != 1 {
		t.Fatalf("marks after a read's error = %d, want 1", marks.Load())
	}
}

// TestAReadsErrorWithABeginLineIsRefusedWhole: an error a read returns
// that holds a BEGIN line anywhere is refused whole, as a reply holding one
// is, and does not mark the conversation.
func TestAReadsErrorWithABeginLineIsRefusedWhole(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: errorCaller{&protocol.Error{Code: protocol.CodeInternal,
		Message: "Qp4before\r\n-----BEGIN TESTONLY KEY-----\r\nQp4body\n-----END TESTONLY KEY-----\nQp4after"}}, Member: "m1", Access: true}
	marks := countMarks(s)
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: testRead, Params: json.RawMessage(`{}`)})
	if perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, "Qp4") || !strings.Contains(perr.Message, "credential file: not read") {
		t.Fatalf("error of a read holding a BEGIN line = %+v, want it refused whole", perr)
	}
	if marks.Load() != 0 {
		t.Fatalf("marks after a refused error = %d, want 0", marks.Load())
	}
}

// TestAReadsErrorDataWithABeginLineIsRefusedWhole: an error whose data
// holds a BEGIN line anywhere is refused whole, though data never leaves.
func TestAReadsErrorDataWithABeginLineIsRefusedWhole(t *testing.T) {
	withTestRead(t)
	for _, data := range []string{
		`{"stderr":"Qp4before\n-----BEGIN TESTONLY KEY-----\nQp4body"}`,
		`{"x":{"-----BEGIN TESTONLY KEY-----":1},"x":0}`,
		`["Qp4", ["-----BEGIN TESTONLY KEY-----"]]`,
	} {
		s := &Server{Caller: errorCaller{&protocol.Error{Code: protocol.CodeInternal, Message: "Qp4 git failed", Data: json.RawMessage(data)}},
			Member: "m1", Access: true, AdmitRead: allowReads}
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: testRead, Params: json.RawMessage(`{}`)})
		if perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, "Qp4") || perr.Data != nil ||
			!strings.Contains(perr.Message, "credential file: not read") {
			t.Errorf("error with data %s = %+v, want it refused whole", data, perr)
		}
	}
}

// TestAReadTheScreenRefusesDoesNotMark: a read whose reply the screen
// refuses whole gives the assistant no text the read returned, so it does
// not mark the conversation.
func TestAReadTheScreenRefusesDoesNotMark(t *testing.T) {
	withCanned(t, protocol.MethodFilesRead, `{"content":"plain","truncated":true}`)
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	marks := countMarks(s)
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodFilesRead, Params: json.RawMessage(`{"workspace_id":"ws-1","path":"big.log"}`)})
	if perr == nil || marks.Load() != 0 {
		t.Fatalf("truncated read = %v with %d marks, want it refused and no mark", perr, marks.Load())
	}
}

// TestAMethodWithNoFieldListReturnsNothing: a method of accessTiers with
// no field list fails closed.
func TestAMethodWithNoFieldListReturnsNothing(t *testing.T) {
	t.Cleanup(AccessMethodForTest("test.bare", false, secretscreen.Shape{}))
	cannedReplies["test.bare"] = `{"content":"x","extra":"y"}`
	t.Cleanup(func() { delete(cannedReplies, "test.bare") })
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	if out, perr := s.dispatch(t.Context(), protocol.Request{Method: "test.bare", Params: json.RawMessage(`{}`)}); perr == nil {
		t.Fatalf("a method with no field list = %s, want it refused", out)
	}
}

// heldCaller answers testRead once release closes, after it sends on
// entered, whatever became of the call meanwhile.
type heldCaller struct{ entered, release chan struct{} }

func (c heldCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.entered <- struct{}{}
	<-c.release
	return json.RawMessage(`{"title":"outside text"}`), nil
}

// TestAReadWhoseCallerLeftStillMarks: a read that returned text marks the
// conversation even when its caller hung up first and the reply cannot be
// written.
func TestAReadWhoseCallerLeftStillMarks(t *testing.T) {
	withTestRead(t)
	held := heldCaller{entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := &Server{Caller: held, Member: "m1", Access: true}
	marks := countMarks(s)
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "a.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := s.Serve(ctx, ln); serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() { close(held.release) })
		cancel()
		<-done
	}
	t.Cleanup(stop)

	conn, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"` + testRead + `","params":{}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	<-held.entered
	_ = conn.Close()
	stop()
	if n := marks.Load(); n != 1 {
		t.Fatalf("marks after a read whose caller left = %d, want 1", n)
	}
}

// markingConn sends on seen, as its first write is entered, the marks
// made by then.
type markingConn struct {
	net.Conn
	marks *atomic.Int32
	seen  chan int32
	once  sync.Once
}

func (c *markingConn) Write(b []byte) (int, error) {
	c.once.Do(func() { c.seen <- c.marks.Load() })
	return c.Conn.Write(b)
}

type markingListener struct {
	net.Listener
	marks *atomic.Int32
	seen  chan int32
}

func (l markingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &markingConn{Conn: conn, marks: l.marks, seen: l.seen}, nil
}

// TestAReadMarksBeforeItsReplyIsWritten: the conversation is marked before
// the first byte of a read's reply is written, so no caller holds the text
// while the conversation is unmarked.
func TestAReadMarksBeforeItsReplyIsWritten(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true}
	marks := countMarks(s)
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "a.sock"))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan int32, 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := s.Serve(ctx, markingListener{Listener: ln, marks: marks, seen: seen}); serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	if err = coordtransport.Call(t.Context(), ln.Addr().String(), testRead, struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if n := <-seen; n != 1 {
		t.Fatalf("marks as the reply's write was entered = %d, want 1", n)
	}
}
