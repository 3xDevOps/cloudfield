package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func answerControl(t *testing.T, items []protocol.AttentionItem, respond *fakeReply) (*protocol.Client, *fakeReply) {
	t.Helper()
	post := &fakeReply{result: protocol.RunRoomPostResult{Message: protocol.RoomMessage{ID: "msg-1"}}}
	return fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Mode: "acp", ACP: true, Status: "needs-attention"}}},
		protocol.MethodAttentionList:   {result: protocol.AttentionListResult{Items: items}},
		protocol.MethodServerInfo:      {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}}},
		protocol.MethodRunInputRespond: respond,
		protocol.MethodRunRoomPost:     post,
	}), post
}

// aether answer allows a permission request once or rejects it once; it
// never sends an always option, which would change the agent's policy.
func TestAnswerAllowsAPermissionOnlyOnce(t *testing.T) {
	respond := &fakeReply{result: protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered}}
	c, _ := answerControl(t, []protocol.AttentionItem{permissionItem()}, respond)
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "req-1", "always-1", 0, nil, false); err == nil || err.Error() != named("option always-1 is not allow once or reject once, and cloudfield answer never answers for always: pick one of allow-1, reject-1, or decide it in the Cloudfield dashboard") {
		t.Fatalf("answer with an always option = %v, want a refusal naming the once options", err)
	}
	if respond.params() != nil {
		t.Fatalf("an always option reached run.input.respond: %s", respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, false); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"req-1","option_id":"allow-1"}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
	if got, want := out.String(), "session r1 permission req-1: answered allow-1 (Allow once)\n"; got != want {
		t.Fatalf("answer printed %q, want %q", got, want)
	}
	if err := answer(c, &out, nil, "r1", "req-9", "allow-1", 0, nil, false); err == nil || !strings.Contains(err.Error(), named("cloudfield sessions r1 lists what is pending")) {
		t.Fatalf("answer to nothing pending = %v", err)
	}
}

func TestAnswerShowsTheServersSudoRefusal(t *testing.T) {
	refusal := "run.input.respond: permission denied: allowing a command to run as root requires the session's owner or an admin"
	respond := &fakeReply{err: &protocol.Error{Code: protocol.CodeDenied, Message: refusal}}
	c, _ := answerControl(t, nil, respond)
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "sudo-abc", domain.SudoAllow, 0, nil, false); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("answer to a sudo request listed for someone else = %v", err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"sudo-abc","option_id":"allow-once"}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
}

func TestAnswerNamesAQueuedRequest(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet: {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "needs-attention",
			PendingInputs: []domain.RunInputRequest{{ID: "req-1", Kind: "permission"}, {ID: "req-2", Kind: "permission"}}}}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{permissionItem()}}},
	})
	err := answer(c, &bytes.Buffer{}, nil, "r1", "req-2", "allow-1", 0, nil, false)
	if err == nil || !strings.Contains(err.Error(), "request req-2 on session r1 is queued behind") || !strings.Contains(err.Error(), named("cloudfield sessions r1")) {
		t.Fatalf("answer to a queued request = %v", err)
	}
}

func TestAnswerNamesTheWayPastAControlHolder(t *testing.T) {
	data, err := json.Marshal(map[string]string{"reason": protocol.ErrorReasonControlHeld})
	if err != nil {
		t.Fatal(err)
	}
	respond := &fakeReply{err: &protocol.Error{Code: protocol.CodeConflict, Message: "run control is held by another member", Data: data}}
	item := protocol.AttentionItem{Kind: protocol.AttentionKindQuestion, RunID: "r1", WorkspaceID: "ws1",
		Request: &protocol.AttentionRequest{ID: "q-1", Kind: "question", Title: "Which database?", Options: []protocol.AttentionOption{{ID: "pg", Label: "Postgres"}}}}
	c, _ := answerControl(t, []protocol.AttentionItem{item}, respond)
	err = answer(c, &bytes.Buffer{}, nil, "r1", "q-1", "pg", 0, map[string]any{"name": "app"}, false)
	if err == nil || !strings.HasSuffix(err.Error(), named("send your answer to the agent with cloudfield message r1 -")) {
		t.Fatalf("answer while control is held = %v", err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"q-1","option_id":"pg","values":{"name":"app"}}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
}

// A teammate's question takes text, here from stdin, and is answered once
// however often the command runs.
func TestAnswerRepliesToATeammatesQuestion(t *testing.T) {
	item := protocol.AttentionItem{Kind: protocol.AttentionKindRoomQuestion, RunID: "r1", WorkspaceID: "ws1",
		Message: &protocol.AttentionMessage{ID: "msg-q", Body: "ship it today?"}}
	c, post := answerControl(t, []protocol.AttentionItem{item}, nil)
	var out bytes.Buffer
	if err := answer(c, &out, strings.NewReader("yes, after CI\n"), "r1", "msg-q", "-", 0, nil, false); err != nil {
		t.Fatal(err)
	}
	want := `{"workspace_id":"ws1","run_id":"r1","kind":"reply","body":"yes, after CI","correlation_id":"msg-q","idempotency_key":"cli-answer-msg-q"}`
	if got := string(post.params()); got != want {
		t.Fatalf("run.room.post params = %s, want %s", got, want)
	}
	if got := out.String(); got != "replied to question msg-q on session r1\n" {
		t.Fatalf("answer printed %q", got)
	}
}

// dated is a session from a server that dates the requests it waits on.
var dated = protocol.Run{Mode: "acp", ACP: true, Status: "needs-attention", NeedsYouSince: new("2026-11-26T10:00:00Z")}

func TestNeedLinesNameTheAnswer(t *testing.T) {
	standard := protocol.AttentionItem{Kind: protocol.AttentionKindQuestion, RunID: "r2", Reason: "Question: answer in the terminal",
		Request: &protocol.AttentionRequest{ID: "q-2", Kind: "question"}}
	waiting := protocol.AttentionItem{Kind: protocol.AttentionKindNeedsInput, RunID: "r4", Reason: "which database?"}
	stalled := protocol.AttentionItem{Kind: protocol.AttentionKindNeedsInput, RunID: "r5", Stalled: "owed-wake", Since: "2026-11-26T10:00:00Z",
		Reason: "Stalled: mail from another session arrived at 09:50 and started no turn · reply to continue"}
	refused := protocol.AttentionItem{Kind: protocol.AttentionKindNeedsInput, RunID: "r6", Reason: "The model provider refused 3 turns in a row"}
	var lines []string
	for _, it := range []protocol.AttentionItem{permissionItem(), standard, waiting, stalled, refused} {
		lines = append(lines, needLines(it, dated)...)
	}
	want := "r1 permission req-1: Run rm -rf build\n" +
		named("  cloudfield answer r1 req-1 allow-1    # Allow once\n") +
		named("  cloudfield answer r1 req-1 reject-1    # Reject\n") +
		"r2 question q-2: Question: answer in the terminal\n" +
		named("  answer it in the session's terminal: cloudfield attach r2\n") +
		"r4 needs-input: which database?\n" +
		named("  cloudfield message r4 \"<reply>\"\n") +
		"r5 needs-input: Stalled: mail from another session arrived at 09:50 and started no turn · reply to continue\n" +
		"  since 2026-11-26T10:00:00Z\n" +
		named("  cloudfield message r5 \"<reply>\"\n") +
		"r6 needs-input: The model provider refused 3 turns in a row\n" +
		named("  cloudfield session conversation r6 new    # starts another in its place\n") +
		named("  cloudfield session set r6 --model <model>")
	if got := strings.Join(lines, "\n"); got != want {
		t.Fatalf("need lines = %q\nwant %q", got, want)
	}

	released := dated
	released.Sandbox = &protocol.RunSandbox{State: protocol.SandboxNone}
	wantResume := []string{"r6 needs-input: The model provider refused 3 turns in a row", named("  cloudfield resume r6    # starts a new sandbox")}
	if got := needLines(refused, released); !slices.Equal(got, wantResume) {
		t.Fatalf("need lines with no sandbox = %q, want %q", got, wantResume)
	}
	awake := dated
	awake.Sandbox = &protocol.RunSandbox{State: protocol.SandboxAwake}
	if got, want := needLines(refused, awake), needLines(refused, dated); !slices.Equal(got, want) {
		t.Fatalf("need lines with a sandbox = %q, want %q", got, want)
	}

	asked := permissionItem()
	asked.Since = "2026-11-26T10:40:00Z"
	if got := needLines(asked, dated)[1]; got != "  since 2026-11-26T10:40:00Z" {
		t.Errorf("a request's second line = %q, want when it was asked", got)
	}
	if got := strings.Join(needLines(asked, protocol.Run{}), "\n"); strings.Contains(got, "since") {
		t.Errorf("need lines = %q, want no time for a request from a server that does not date requests", got)
	}
}

func TestAnswerBackgroundPermissionOnlyOnce(t *testing.T) {
	tool := permissionItem()
	tool.Request.ToolKind = "execute"
	run := protocol.Run{ID: "r1", WorkspaceID: "ws1", Mode: "headless", ACP: true, Status: "needs-attention"}
	lines := strings.Join(needLines(tool, run), "\n")
	if strings.Contains(lines, "--always") || !strings.Contains(lines, named("cloudfield answer r1 req-1 allow-1")) || !strings.Contains(lines, named("cloudfield answer r1 req-1 reject-1")) {
		t.Errorf("Background permission options = %s", lines)
	}
	respond := &fakeReply{result: protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: run}},
		protocol.MethodAttentionList:   {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{tool}}},
		protocol.MethodServerInfo:      {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}}},
		protocol.MethodRunInputRespond: respond,
	})
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "running Enhanced session") || respond.params() != nil {
		t.Fatalf("Background --always = %v, sent %s", err, respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := string(respond.params()); got != `{"run_id":"r1","request_id":"req-1","option_id":"allow-1"}` {
		t.Fatalf("Background answer sent %s", got)
	}
}

// --always goes only with a permission request's allow once option, and
// says how to turn it off.
func TestAnswerWithAlwaysTurnsAlwaysAllowOnForTheSession(t *testing.T) {
	respond := &fakeReply{result: protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered}}
	plan := permissionItem()
	plan.Request.ToolKind = "switch_mode"
	c, _ := answerControl(t, []protocol.AttentionItem{plan}, respond)
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with a request to use a tool") {
		t.Fatalf("--always with a plan approval = %v", err)
	}
	tool := permissionItem()
	tool.Request.ToolKind = "execute"
	c, _ = answerControl(t, []protocol.AttentionItem{tool}, respond)
	if lines := strings.Join(needLines(tool, dated), "\n"); !strings.Contains(lines, named("cloudfield answer r1 req-1 allow-1 --always    # Allow once, and every later request to use a tool in this session and every subsession under it")) {
		t.Fatalf("a tool request's lines do not offer --always: %s", lines)
	}
	ambiguous := permissionItem()
	ambiguous.Request.ToolKind = "execute"
	ambiguous.Request.Options = append(ambiguous.Request.Options, protocol.AttentionOption{ID: "allow-2", Kind: "allow_once"})
	if lines := strings.Join(needLines(ambiguous, dated), "\n"); strings.Contains(lines, "--always") {
		t.Fatalf("offered --always for ambiguous options: %s", lines)
	}
	ac, _ := answerControl(t, []protocol.AttentionItem{ambiguous}, respond)
	if err := answer(ac, &out, nil, "r1", "req-1", "allow-1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "single allow once") {
		t.Fatalf("--always with two allow options = %v", err)
	}
	multiline := permissionItem()
	multiline.Request.ToolKind = "execute"
	multiline.Request.Title = "Run rm -rf build\nand rm -rf ~"
	want := "r1 permission req-1: Run rm -rf build and rm -rf ~\n" +
		named("  cloudfield answer r1 req-1 allow-1    # Allow once\n") +
		"  the request has line breaks or control characters shown here as spaces; read it in the Cloudfield dashboard before allowing with --always\n" +
		named("  cloudfield answer r1 req-1 reject-1    # Reject")
	if got := strings.Join(needLines(multiline, dated), "\n"); got != want {
		t.Fatalf("a multi-line tool request's lines = %q\nwant %q", got, want)
	}
	if err := answer(c, &out, nil, "r1", "req-1", "reject-1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with the allow once option") {
		t.Fatalf("--always with a reject = %v", err)
	}
	bell := permissionItem()
	bell.Request.ToolKind = "execute"
	bell.Request.Options[2].ID = "reject\a1"
	bc, _ := answerControl(t, []protocol.AttentionItem{bell}, respond)
	if err := answer(bc, &out, nil, "r1", "req-1", "reject\a1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with the allow once option; reject 1 is Reject") {
		t.Fatalf("--always with a reject whose id has a control character = %q", err)
	}
	if err := answer(c, &out, nil, "r1", "sudo-abc", domain.SudoAllow, 0, nil, true); err == nil || !strings.Contains(err.Error(), "sudo request, which is asked every time") {
		t.Fatalf("--always with a sudo request = %v", err)
	}
	if respond.params() != nil {
		t.Fatalf("a refused --always reached run.input.respond: %s", respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, true); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"req-1","option_id":"allow-1","always":"session"}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
	if got := out.String(); !strings.Contains(got, "answered allow-1") || !strings.Contains(got, named("Cloudfield now allows requests to use a tool for you in this session and every subsession under it, replacing a subsession's own choice; sudo requests, plan approvals and questions still ask. cloudfield session set r1 --permission-prompts ask turns it off")) {
		t.Fatalf("answer printed %q", got)
	}
}

// session set --permission-prompts sends the choice the session has now as
// the one it replaces, and prints what the server then reports.
func TestSessionSetPermissionPrompts(t *testing.T) {
	on := &protocol.AutoAllow{From: domain.AutoAllowSession, SetBy: "mem-ada", SetAt: "2026-11-29T10:00:00Z", Source: "settings", Client: "cli"}
	set := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "r1", AutoAllowOff: domain.AutoAllowSession}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo:      {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}}},
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: protocol.Run{ID: "r1", AutoAllow: on}}},
		protocol.MethodRunAutoAllowSet: set,
	})
	var out bytes.Buffer
	if err := setPermissionPrompts(c, &out, "r1", promptStates["ask"]); err != nil {
		t.Fatal(err)
	}
	if got, want := string(set.params()), `{"run_id":"r1","state":"off","was":"on"}`; got != want {
		t.Fatalf("run.auto_allow.set params = %s, want %s", got, want)
	}
	if got, want := out.String(), "session r1 permission prompts: ask, set on this session\nOnly future Enhanced tool requests change. The agent keeps its launch flags.\n"; got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}

	old := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v0.9.0"}}})
	if err := setPermissionPrompts(old, &out, "r1", promptStates["allow"]); err == nil || !strings.Contains(err.Error(), "server v0.9.0 has no Always allow") {
		t.Fatalf("on a server without the feature = %v", err)
	}
	implicit := protocol.Run{ID: "r1", AutoAllow: &protocol.AutoAllow{From: domain.AutoAllowMember, Source: domain.AutoAllowSourceDefault, SetBy: "mem-ada", SetAt: "2026-11-29T10:00:00Z"}}
	if line := promptsLine(implicit); !strings.Contains(line, "always allow by default") || !strings.Contains(line, "shared accounts") || strings.Contains(line, "mem-ada") || !strings.Contains(line, named("cloudfield session set r1 --permission-prompts ask")) {
		t.Fatalf("implicit allow = %q", line)
	}
	if line := promptsLine(protocol.Run{ID: "r1", AutoAllow: &protocol.AutoAllow{From: domain.AutoAllowMember, Source: domain.AutoAllowSourceSettings, SetBy: "mem-ada", SetAt: "2026-11-29T10:00:00Z"}}); !strings.Contains(line, "in the dashboard under Settings > Launch") {
		t.Fatalf("the member setting's line does not say where it is changed: %q", line)
	}
	if line := promptsLine(protocol.Run{ID: "r1", AutoAllowOff: domain.AutoAllowSession, AutoAllowLostBy: "mem-bob"}); line != named("ask: always allow was turned off because mem-bob may no longer steer this session; cloudfield session set r1 --permission-prompts allow turns it on") {
		t.Fatalf("an ended choice = %q", line)
	}
}

// An answer is an option's id, so one two options share is not sent; and a
// server from before Always allow is named as the reason --always fails,
// whatever kind of request it is.
func TestAnswerRefusesASharedOptionIDAndNamesAnOlderServer(t *testing.T) {
	respond := &fakeReply{result: protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered}}
	shared := permissionItem()
	shared.Request.Options = []protocol.AttentionOption{{ID: "same", Label: "Allow once", Kind: "allow_once"}, {ID: "same", Label: "Reject", Kind: "reject_once"}}
	c, _ := answerControl(t, []protocol.AttentionItem{shared}, respond)
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "req-1", "same", 0, nil, false); err == nil || !strings.Contains(err.Error(), "has 2 options with the id same, so no answer can tell them apart") || strings.Contains(err.Error(), "dashboard") {
		t.Fatalf("an answer by an id two options share = %v", err)
	}
	shared.Request.Options[0].ID, shared.Request.Options[1].ID = "sa\ame", "sa\ame"
	c, _ = answerControl(t, []protocol.AttentionItem{shared}, respond)
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "req-1", "sa\ame", 0, nil, false); err == nil || !strings.Contains(err.Error(), "options with the id sa me, so") {
		t.Fatalf("an answer by a control-character id two options share = %q", err)
	}
	if respond.params() != nil {
		t.Fatalf("an ambiguous answer reached run.input.respond: %s", respond.params())
	}

	old := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:          {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "needs-attention"}}},
		protocol.MethodAttentionList:   {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{permissionItem()}}},
		protocol.MethodServerInfo:      {result: protocol.ServerInfoResult{ServerVersion: "v0.9.0"}},
		protocol.MethodRunInputRespond: respond,
	})
	if err := answer(old, &bytes.Buffer{}, nil, "r1", "req-1", "allow-1", 0, nil, true); err == nil || !strings.Contains(err.Error(), "server v0.9.0 has no Always allow") {
		t.Fatalf("--always on a server without it = %v", err)
	}
}

// A session that is not running hides its own choice, so the server refuses
// the was the record shows; ask replaces whatever choice it hides or one
// changed since the read, and allow leaves the server's refusal standing.
func TestSessionSetPermissionPromptsReplacesAHiddenChoice(t *testing.T) {
	conflict := &protocol.Error{Code: protocol.CodeConflict, Message: "run.auto_allow.set: session r1's choice is not inherit"}
	queued := protocol.Run{ID: "r1", Status: "queued"}
	on := protocol.Run{ID: "r1", Status: "running", AutoAllow: &protocol.AutoAllow{From: domain.AutoAllowSession, SetBy: "mem-ada", SetAt: "2026-11-29T10:00:00Z"}}
	for _, tc := range []struct {
		state   string
		run     protocol.Run
		current string
		refused bool
		was     []string
	}{
		{"ask", queued, protocol.AutoAllowOn, false, []string{"inherit", "on"}},
		{"allow", queued, protocol.AutoAllowOn, true, []string{"inherit"}},
		{"ask", on, protocol.AutoAllowInherit, false, []string{"on", "on", "off", "inherit"}},
	} {
		var was []string
		c := fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodServerInfo: {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}}},
			protocol.MethodRunGet:     {result: protocol.RunResult{Run: tc.run}},
			protocol.MethodRunAutoAllowSet: {byParams: func(raw json.RawMessage) any {
				var p protocol.RunAutoAllowSetParams
				_ = json.Unmarshal(raw, &p)
				was = append(was, p.Was)
				if p.Was != tc.current {
					return conflict
				}
				return protocol.RunResult{Run: protocol.Run{ID: "r1", AutoAllowOff: domain.AutoAllowSession}}
			}},
		})
		var out bytes.Buffer
		err := setPermissionPrompts(c, &out, "r1", promptStates[tc.state])
		if tc.refused != (err != nil) || (err != nil && !strings.Contains(err.Error(), conflict.Message)) || !slices.Equal(was, tc.was) {
			t.Fatalf("--permission-prompts %s on a hidden choice = %v after was %v, want refused %v after was %v", tc.state, err, was, tc.refused, tc.was)
		}
		if !tc.refused && out.String() != "session r1 permission prompts: ask, set on this session\nOnly future Enhanced tool requests change. The agent keeps its launch flags.\n" {
			t.Fatalf("--permission-prompts %s printed %q", tc.state, out.String())
		}
	}
}

// An option id the terminal would show changed gets no command to copy.
func TestNeedLinesOfferNoCommandForAControlCharacterID(t *testing.T) {
	it := permissionItem()
	it.Request.ToolKind = "execute"
	it.Request.Options[0].ID = "allow\t1"
	want := "r1 permission req-1: Run rm -rf build\n" +
		"  the option Allow once has an id with control characters; decide it in the Cloudfield dashboard\n" +
		named("  cloudfield answer r1 req-1 reject-1    # Reject")
	if got := strings.Join(needLines(it, dated), "\n"); got != want {
		t.Fatalf("need lines = %q\nwant %q", got, want)
	}
}

// An --always answer that lost to an earlier one says this call turned
// nothing on, since Always allow may be on from elsewhere.
func TestAnswerWithAlwaysAlreadyAnswered(t *testing.T) {
	tool := permissionItem()
	tool.Request.ToolKind = "execute"
	c, _ := answerControl(t, []protocol.AttentionItem{tool}, &fakeReply{result: protocol.RunInputRespondResult{Status: protocol.RunInputRespondAlreadyAnswered}})
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", 0, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, said, _ := strings.Cut(out.String(), "already answered\n"); !strings.HasPrefix(said, "This call did not turn Always allow on") {
		t.Fatalf("an --always answer already answered printed %q", out.String())
	}
}

func askItem() protocol.AttentionItem {
	return protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "r1", WorkspaceID: "ws1", Title: "Ship", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Version: 2, Text: "Merge #12 now?", Source: "ask", Pick: "merge", Reason: "checks are green",
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now", Pictures: []protocol.QuestionPicture{
				{PacketID: "pkt-1", ArtifactID: "art-1", Viewport: "desktop", Caption: "Checks page at 1440", Alt: "All checks green"},
				{PacketID: "pkt-1", ArtifactID: "art-2", Viewport: "phone", Caption: "Checks page at 390", Alt: "All checks green", Expired: true}}}},
			Default: "wait", Deadline: "2026-12-04T15:00:00Z", Urgency: protocol.QuestionUrgencySoon, State: protocol.QuestionOpen}}
}

var askRun = protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running"}

func askControl(t *testing.T, respond *fakeReply) *protocol.Client {
	t.Helper()
	return fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: askRun}},
		protocol.MethodAttentionList:  {result: protocol.AttentionListResult{Optional: []protocol.AttentionItem{askItem()}}},
		protocol.MethodQuestionAnswer: respond,
	})
}

func sentAnswer(t *testing.T, respond *fakeReply) protocol.QuestionAnswerParams {
	t.Helper()
	var p protocol.QuestionAnswerParams
	if raw := respond.params(); raw != nil {
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// A session's question lists a command per option, naming the version
// listed once the question has pictures, a group or a later version, each
// option's picture captions, and where its pictures can be seen; for an
// ended session nothing reads, only the commands are left out.
func TestNeedLinesNameAQuestionsOptionsAndPictures(t *testing.T) {
	want := []string{
		"r1 ask q-1 version 2: Merge #12 now?",
		"  the session picks merge (Merge now): checks are green",
		"  default wait (Wait for the review), taken at 2026-12-04T15:00:00Z if nobody answers",
		named("  cloudfield answer r1 q-1 --version 2 --option wait    # Wait for the review"),
		named("  cloudfield answer r1 q-1 --version 2 --option merge    # Merge now"),
		"    picture 1, desktop: Checks page at 1440",
		"    picture 2, phone: Checks page at 390 (expired)",
		named(`  cloudfield answer r1 q-1 --version 2 "<answer>"`),
		named("  this question has 2 pictures, which a terminal cannot show; view them in Needs you in the Cloudfield dashboard (cloudfield gui)"),
	}
	if got := needLines(askItem(), dated); !slices.Equal(got, want) {
		t.Fatalf("need lines = %q, want %q", got, want)
	}
	ended := askItem()
	ended.Question.Ended = true
	want = []string{
		"r1 ask q-1 version 2: Merge #12 now?",
		"  the session picks merge (Merge now): checks are green",
		"  default wait (Wait for the review), taken at 2026-12-04T15:00:00Z if nobody answers",
		"  the session ended and nothing reads an answer now; dismiss it in the Cloudfield dashboard",
		"  option wait: Wait for the review",
		"  option merge: Merge now",
		"    picture 1, desktop: Checks page at 1440",
		"    picture 2, phone: Checks page at 390 (expired)",
		named("  this question has 2 pictures, which a terminal cannot show; view them in Needs you in the Cloudfield dashboard (cloudfield gui)"),
	}
	if got := needLines(ended, dated); !slices.Equal(got, want) {
		t.Fatalf("need lines of an ended session = %q, want %q", got, want)
	}
}

// cloudfield answer sends the version the person names and never the one
// it reads at answer time; without one, a question with pictures is
// refused before anything is sent. --option chooses an option and words
// stay words; a reply that is an option's id is refused, not guessed.
func TestAnswerSendsTheVersionReviewed(t *testing.T) {
	respond := &fakeReply{result: protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2}}
	c := askControl(t, respond)
	var out bytes.Buffer
	for _, call := range []func() error{
		func() error { return chooseOption(c, &out, "r1", "q-1", "merge", 0) },
		func() error { return answer(c, &out, nil, "r1", "q-1", "use staging", 0, nil, false) },
	} {
		if err := call(); err == nil || err.Error() != named("question q-1 on session r1 has pictures, a group or a later version, so name the version you reviewed with --version <n>; it is now:\n")+
			strings.Join(needLines(askItem(), askRun), "\n") {
			t.Fatalf("answer without a version = %v", err)
		}
	}
	if respond.params() != nil {
		t.Fatalf("an answer without a version reached the server: %s", respond.params())
	}
	if err := chooseOption(c, &out, "r1", "q-1", "merge", 1); err != nil {
		t.Fatal(err)
	}
	if p := sentAnswer(t, respond); p.OptionID != "merge" || p.Version != 1 || !strings.HasPrefix(p.IdempotencyKey, "cli-answer-") {
		t.Fatalf("question.answer params = %+v, want option merge at the version named, 1, with a key", p)
	}
	first := sentAnswer(t, respond).IdempotencyKey
	if err := answer(c, &out, nil, "r1", "q-1", "use staging", 2, nil, false); err != nil {
		t.Fatal(err)
	}
	if p := sentAnswer(t, respond); p.OptionID != "" || p.Text != "use staging" || p.Version != 2 || p.IdempotencyKey == first {
		t.Fatalf("question.answer params = %+v, want words at version 2 with a new key", p)
	}
	if err := answer(c, &out, strings.NewReader("merge\n"), "r1", "q-1", "-", 2, nil, false); err != nil {
		t.Fatal(err)
	}
	if p := sentAnswer(t, respond); p.OptionID != "" || p.Text != "merge" {
		t.Fatalf("question.answer params = %+v, want the words merge from stdin", p)
	}
	if got, want := out.String(), "session r1 question q-1: answered merge (Merge now)\nsession r1 question q-1: answered in words\nsession r1 question q-1: answered in words\n"; got != want {
		t.Fatalf("answer printed %q, want %q", got, want)
	}
	before := string(respond.params())
	err := answer(c, &out, nil, "r1", "q-1", "merge", 2, nil, false)
	if err == nil || err.Error() != named(`merge is the id of option merge (Merge now); to choose it: cloudfield answer r1 q-1 --version 2 --option merge. To send merge as words: printf '%s\n' merge | cloudfield answer r1 q-1 --version 2 -`) {
		t.Fatalf("reply equal to an option id = %v", err)
	}
	if err = chooseOption(c, &out, "r1", "q-1", "ship", 2); err == nil || err.Error() != named("question q-1 on session r1 has no option ship: choose one of wait, merge, or answer in words: cloudfield answer r1 q-1 --version 2 \"<answer>\"") {
		t.Fatalf("unknown option = %v", err)
	}
	if string(respond.params()) != before {
		t.Fatalf("a refused answer reached the server: %s", respond.params())
	}
}

// The server's version_changed, already_answered and pictures_expired
// refusals are shown in its words, with where to look next.
func TestAnswerShowsQuestionRefusals(t *testing.T) {
	respond := &fakeReply{}
	c := askControl(t, respond)
	for _, tc := range []struct {
		reason, message, want string
	}{
		{protocol.ErrorReasonVersionChanged, "question.answer: question q-1 changed: it is at version 3 now; review it again and answer that version",
			"question.answer: question q-1 changed: it is at version 3 now; review it again and answer that version; it is now:\n" + strings.Join(needLines(askItem(), askRun), "\n")},
		{protocol.ErrorReasonAlreadyAnswered, "question q-1 is already answered since 2026-12-04 14:00 UTC by Ada",
			named("question q-1 is already answered since 2026-12-04 14:00 UTC by Ada; Past questions in Needs you in the Cloudfield dashboard (cloudfield gui) shows the answer")},
		{protocol.ErrorReasonPicturesExpired, "question.answer: every picture of option merge has expired; ask the session for new pictures, or answer in words",
			named("question.answer: every picture of option merge has expired; ask the session for new pictures, or answer in words; Ask for new pictures is in Needs you in the Cloudfield dashboard (cloudfield gui)")},
	} {
		data, err := json.Marshal(protocol.QuestionRefusal{Reason: tc.reason, Version: 3, State: protocol.QuestionOpen})
		if err != nil {
			t.Fatal(err)
		}
		respond.mu.Lock()
		respond.err = &protocol.Error{Code: protocol.CodeConflict, Message: tc.message, Data: data}
		respond.mu.Unlock()
		if err := chooseOption(c, &bytes.Buffer{}, "r1", "q-1", "merge", 2); err == nil || err.Error() != tc.want {
			t.Fatalf("%s refusal = %v, want %q", tc.reason, err, tc.want)
		}
	}
	refusal := "question.answer: session r1 belongs to Ada and nobody controls it, so its questions are theirs to answer; ask them, or take control in the dashboard"
	respond.mu.Lock()
	respond.err = &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
	respond.mu.Unlock()
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "q-1", "later", 2, nil, false); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("refused answer = %v, want the server's words", err)
	}
}

// A copied answer command still sends a late answer once the question took
// its default while the session is live; one of an ended session is not
// pending, and nothing is sent.
func TestAnswerSendsALateAnswerToADefaultedQuestion(t *testing.T) {
	defaulted := func(ended bool) protocol.AttentionItem {
		return protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "r1", WorkspaceID: "ws1", Reason: "Went ahead on its default: Wait",
			Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "ask", Default: "wait", Ended: ended,
				Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge now"}}, State: protocol.QuestionDefaulted}}
	}
	list := &fakeReply{result: protocol.AttentionListResult{Items: []protocol.AttentionItem{}, Defaulted: []protocol.AttentionItem{defaulted(false)}}}
	respond := &fakeReply{result: protocol.QuestionAnswerResult{State: protocol.QuestionAnsweredLate}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", CreatedAt: "2026-11-01T09:00:00Z"}}},
		protocol.MethodAttentionList:  list,
		protocol.MethodQuestionAnswer: respond,
	})
	var out bytes.Buffer
	if err := chooseOption(c, &out, "r1", "q-1", "merge", 0); err != nil {
		t.Fatal(err)
	}
	// A default taken days ago still takes a late answer, so defaults are
	// read from the session's start, not the last day's.
	var asked protocol.AttentionListParams
	if err := json.Unmarshal(list.params(), &asked); err != nil || asked.DefaultedSince != "2026-11-01T09:00:00Z" {
		t.Fatalf("attention.list params = %s, %v; want defaulted_since at the session's start", list.params(), err)
	}
	if got, want := out.String(), "session r1 question q-1: answered late merge (Merge now)\n"; got != want {
		t.Fatalf("late answer printed %q, want %q", got, want)
	}
	list.mu.Lock()
	list.result = protocol.AttentionListResult{Items: []protocol.AttentionItem{}, Defaulted: []protocol.AttentionItem{defaulted(true)}}
	list.mu.Unlock()
	if err := chooseOption(c, &out, "r1", "q-1", "merge", 0); err == nil || !strings.Contains(err.Error(), "has nothing pending for you with id q-1") {
		t.Fatalf("answer to an ended session's default = %v, want nothing pending", err)
	}
}

// A question replaced at version 2 that then took its default is not in
// cloudfield sessions, so a late answer to version 1 refused as
// version_changed lists the question as it is now, with the commands that
// answer version 2.
func TestLateAnswerToAReplacedQuestionListsItAsItIsNow(t *testing.T) {
	item := askItem()
	item.Question.State = protocol.QuestionDefaulted
	data, err := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonVersionChanged, Version: 2, State: protocol.QuestionDefaulted})
	if err != nil {
		t.Fatal(err)
	}
	refusal := "question.answer: question q-1 changed: it is at version 2 now; review it again and answer that version"
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: askRun}},
		protocol.MethodAttentionList:  {result: protocol.AttentionListResult{Defaulted: []protocol.AttentionItem{item}}},
		protocol.MethodQuestionAnswer: {err: &protocol.Error{Code: protocol.CodeConflict, Message: refusal, Data: data}},
	})
	err = answer(c, &bytes.Buffer{}, nil, "r1", "q-1", "use staging", 1, nil, false)
	if err == nil || !strings.HasPrefix(err.Error(), refusal+"; it is now:\nr1 ask q-1 version 2: Merge #12 now?\n") ||
		!strings.Contains(err.Error(), named("cloudfield answer r1 q-1 --version 2 --option merge")) {
		t.Fatalf("late answer to a replaced question = %v, want it listed as it is now", err)
	}
}

// Only --option and --version, given as such, are flags in the reply's
// place: any other argument there is the reply, as before, even one
// starting with -; --values and --always still follow it.
func TestParseAnswerArgsKeepsRepliesAsBefore(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want answerArgs
	}{
		{[]string{"r1", "q-1", "-1"}, answerArgs{run: "r1", id: "q-1", reply: "-1"}},
		{[]string{"r1", "q-1", "-1 day"}, answerArgs{run: "r1", id: "q-1", reply: "-1 day"}},
		{[]string{"r1", "q-1", "- use staging"}, answerArgs{run: "r1", id: "q-1", reply: "- use staging"}},
		{[]string{"r1", "q-1", "-"}, answerArgs{run: "r1", id: "q-1", reply: "-"}},
		{[]string{"r1", "q-1", "--option", "-1"}, answerArgs{run: "r1", id: "q-1", option: "-1"}},
		{[]string{"r1", "q-1", "--version", "2", "--option", "merge"}, answerArgs{run: "r1", id: "q-1", option: "merge", version: 2}},
		{[]string{"r1", "q-1", "--option=merge", "--version=2"}, answerArgs{run: "r1", id: "q-1", option: "merge", version: 2}},
		{[]string{"r1", "q-1", "--version", "2", "-1 day"}, answerArgs{run: "r1", id: "q-1", reply: "-1 day", version: 2}},
		{[]string{"r1", "q-1", "later", "--version", "2"}, answerArgs{run: "r1", id: "q-1", reply: "later", version: 2}},
		{[]string{"r1", "req-1", "allow-1", "--always"}, answerArgs{run: "r1", id: "req-1", reply: "allow-1", always: true}},
		{[]string{"r1", "req-1", "-1", "--values", "{}"}, answerArgs{run: "r1", id: "req-1", reply: "-1", values: "{}"}},
		{[]string{"r1", "q-1", "--"}, answerArgs{run: "r1", id: "q-1", reply: "--"}},
		{[]string{"r1", "q-1", "--", "--version=1"}, answerArgs{run: "r1", id: "q-1", reply: "--version=1"}},
		{[]string{"r1", "q-1", "--version", "1", "--", "--version=2"}, answerArgs{run: "r1", id: "q-1", reply: "--version=2", version: 1}},
		{[]string{"r1", "q-1", "--version", "2", "--", "--option merge"}, answerArgs{run: "r1", id: "q-1", reply: "--option merge", version: 2}},
		{[]string{"r1", "q-1", "--version", "2", "later", "--version", "2"}, answerArgs{run: "r1", id: "q-1", reply: "later", version: 2}},
		{[]string{"r1", "q-1", "--version", "010", "later"}, answerArgs{run: "r1", id: "q-1", reply: "later", version: 10}},
	} {
		if got, err := parseAnswerArgs(tc.args); err != nil || got != tc.want {
			t.Errorf("parseAnswerArgs(%q) = %+v, %v; want %+v", tc.args, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"r1", "q-1", "--option", "merge", "--always"}, "--option chooses an option of a session's question"},
		{[]string{"r1", "q-1", "--option", "merge", "--values", "{}"}, "--option chooses an option of a session's question"},
		{[]string{"r1", "q-1", "--option", "merge", "now"}, "quote a text answer"},
		{[]string{"r1", "q-1", "--version", "two", "--option", "merge"}, "--version"},
		{[]string{"r1", "q-1", "--version", "1", "later", "--version=2"}, "given twice, as 1 and 2"},
		{[]string{"r1", "q-1", "--option", "wait", "--option", "merge"}, "--option: given twice, as wait and merge"},
		{[]string{"r1", "q-1", "--option=wait", "--version", "2", "--option=merge"}, "--option: given twice, as wait and merge"},
		{[]string{"r1", "q-1", "--version", "1", "--version", "2", "later"}, "given twice, as 1 and 2"},
		{[]string{"r1", "q-1", "--version", "1", "--", "later", "--version=2"}, "after -- comes only the answer"},
		{[]string{"r1", "q-1", "--version", "0x2", "later"}, "not a question version"},
		{[]string{"r1", "q-1", "--version", "+2", "later"}, "not a question version"},
		{[]string{"r1", "q-1", "--version", "0", "later"}, "not a question version"},
		{[]string{"r1", "q-1", "--version", "-1", "later"}, "not a question version"},
		{[]string{"r1", "q-1", "--version", "2"}, "usage"},
		{[]string{"r1", "q-1", "--option"}, "--option needs a value"},
	} {
		if _, err := parseAnswerArgs(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseAnswerArgs(%q) = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// On a question at version 1 with no pictures and no group, a reply equal
// to an option's id still chooses it, as before, and needs no version; a
// group makes the version required and such a reply words-only.
func TestAnswerKeepsOptionRepliesForPlainQuestions(t *testing.T) {
	item := askItem()
	q := item.Question
	q.Version, q.Options[1].Pictures = 1, nil
	q.Options = append(q.Options, protocol.CoordQuestionOption{ID: "-1", Label: "Roll back one"})
	respond := &fakeReply{result: protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 1}}
	list := &fakeReply{result: protocol.AttentionListResult{Items: []protocol.AttentionItem{item}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running"}}},
		protocol.MethodAttentionList:  list,
		protocol.MethodQuestionAnswer: respond,
	})
	var out bytes.Buffer
	for _, reply := range []string{"merge", "-1"} {
		if err := answer(c, &out, nil, "r1", "q-1", reply, 0, nil, false); err != nil {
			t.Fatal(err)
		}
		if p := sentAnswer(t, respond); p.OptionID != reply || p.Text != "" || p.Version != 0 {
			t.Fatalf("question.answer params = %+v; want option %s with no version, as before", p, reply)
		}
	}
	if got, want := out.String(), "session r1 question q-1: answered merge (Merge now)\nsession r1 question q-1: answered -1 (Roll back one)\n"; got != want {
		t.Fatalf("answer printed %q, want %q", got, want)
	}
	if lines := needLines(item, dated); !slices.Contains(lines, named("  cloudfield answer r1 q-1 --option merge    # Merge now")) {
		t.Fatalf("need lines = %q, want commands without a version", lines)
	}
	q.Group = &protocol.QuestionGroup{ID: "release"}
	list.answer(protocol.AttentionListResult{Items: []protocol.AttentionItem{item}})
	if err := answer(c, &out, nil, "r1", "q-1", "merge", 0, nil, false); err == nil || !strings.Contains(err.Error(), "--version <n>") {
		t.Fatalf("reply in a group without a version = %v, want the version required", err)
	}
	if err := answer(c, &out, nil, "r1", "q-1", "merge", 1, nil, false); err == nil || !strings.Contains(err.Error(), "--version 1 --option merge") {
		t.Fatalf("reply equal to an option id in a group = %v, want refused", err)
	}
}

// --option on a teammate's question says it is answered in words, and
// --version is refused beside anything but a session's question.
func TestChooseOptionOnATeammatesQuestion(t *testing.T) {
	room := protocol.AttentionItem{Kind: protocol.AttentionKindRoomQuestion, RunID: "r1", WorkspaceID: "ws1",
		Message: &protocol.AttentionMessage{ID: "msg-q", Body: "Ship it?"}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:        {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running"}}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{room}}},
	})
	if err := chooseOption(c, &bytes.Buffer{}, "r1", "msg-q", "yes", 0); err == nil ||
		err.Error() != named(`msg-q is a teammate's question, answered in words: cloudfield answer r1 msg-q "<answer>"`) {
		t.Fatalf("--option on a teammate's question = %v", err)
	}
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "msg-q", "yes", 2, nil, false); err == nil ||
		err.Error() != "--version names the version of a session's question; msg-q is a "+protocol.AttentionKindRoomQuestion {
		t.Fatalf("--version on a teammate's question = %v", err)
	}
	sudo := domain.SudoRequestPrefix + "1"
	if err := answer(c, &bytes.Buffer{}, nil, "r1", sudo, "allow", 2, nil, false); err == nil ||
		err.Error() != "--version names the version of a session's question; "+sudo+" is a sudo request" {
		t.Fatalf("--version on a sudo request = %v", err)
	}
}
