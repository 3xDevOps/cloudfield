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
	if err := answer(c, &out, nil, "r1", "req-1", "always-1", nil, false); err == nil || err.Error() != named("option always-1 is not allow once or reject once, and cloudfield answer never answers for always: pick one of allow-1, reject-1, or decide it in the Cloudfield dashboard") {
		t.Fatalf("answer with an always option = %v, want a refusal naming the once options", err)
	}
	if respond.params() != nil {
		t.Fatalf("an always option reached run.input.respond: %s", respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, false); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"req-1","option_id":"allow-1"}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
	if got, want := out.String(), "session r1 permission req-1: answered allow-1 (Allow once)\n"; got != want {
		t.Fatalf("answer printed %q, want %q", got, want)
	}
	if err := answer(c, &out, nil, "r1", "req-9", "allow-1", nil, false); err == nil || !strings.Contains(err.Error(), named("cloudfield sessions r1 lists what is pending")) {
		t.Fatalf("answer to nothing pending = %v", err)
	}
}

func TestAnswerShowsTheServersSudoRefusal(t *testing.T) {
	refusal := "run.input.respond: permission denied: allowing a command to run as root requires the session's owner or an admin"
	respond := &fakeReply{err: &protocol.Error{Code: protocol.CodeDenied, Message: refusal}}
	c, _ := answerControl(t, nil, respond)
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "sudo-abc", domain.SudoAllow, nil, false); err == nil || !strings.Contains(err.Error(), refusal) {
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
	err := answer(c, &bytes.Buffer{}, nil, "r1", "req-2", "allow-1", nil, false)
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
	err = answer(c, &bytes.Buffer{}, nil, "r1", "q-1", "pg", map[string]any{"name": "app"}, false)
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
	if err := answer(c, &out, strings.NewReader("yes, after CI\n"), "r1", "msg-q", "-", nil, false); err != nil {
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
	var lines []string
	for _, it := range []protocol.AttentionItem{permissionItem(), standard, waiting, stalled} {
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
		named("  cloudfield message r5 \"<reply>\"")
	if got := strings.Join(lines, "\n"); got != want {
		t.Fatalf("need lines = %q\nwant %q", got, want)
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
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, true); err == nil || !strings.Contains(err.Error(), "running Enhanced session") || respond.params() != nil {
		t.Fatalf("Background --always = %v, sent %s", err, respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, false); err != nil {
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
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with a request to use a tool") {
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
	if err := answer(ac, &out, nil, "r1", "req-1", "allow-1", nil, true); err == nil || !strings.Contains(err.Error(), "single allow once") {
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
	if err := answer(c, &out, nil, "r1", "req-1", "reject-1", nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with the allow once option") {
		t.Fatalf("--always with a reject = %v", err)
	}
	bell := permissionItem()
	bell.Request.ToolKind = "execute"
	bell.Request.Options[2].ID = "reject\a1"
	bc, _ := answerControl(t, []protocol.AttentionItem{bell}, respond)
	if err := answer(bc, &out, nil, "r1", "req-1", "reject\a1", nil, true); err == nil || !strings.Contains(err.Error(), "--always goes with the allow once option; reject 1 is Reject") {
		t.Fatalf("--always with a reject whose id has a control character = %q", err)
	}
	if err := answer(c, &out, nil, "r1", "sudo-abc", domain.SudoAllow, nil, true); err == nil || !strings.Contains(err.Error(), "sudo request, which is asked every time") {
		t.Fatalf("--always with a sudo request = %v", err)
	}
	if respond.params() != nil {
		t.Fatalf("a refused --always reached run.input.respond: %s", respond.params())
	}
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, true); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"run_id":"r1","request_id":"req-1","option_id":"allow-1","always":"session"}`; got != want {
		t.Fatalf("run.input.respond params = %s, want %s", got, want)
	}
	if got := out.String(); !strings.Contains(got, "answered allow-1") || !strings.Contains(got, named("Cloudfield now allows requests to use a tool for you in this session and every subsession under it, replacing a subsession's own choice; sudo requests, plan approvals and questions still ask. cloudfield session set r1 --permission-prompts ask turns it off")) {
		t.Fatalf("answer printed %q", got)
	}
}

func TestSessionLaunchPermissionPromptsNeedsLaunchFlagSupport(t *testing.T) {
	info := &fakeReply{result: protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}}}
	launch := &fakeReply{result: protocol.RunLaunchResult{Run: protocol.Run{ID: "r1", Status: "queued"}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo:    info,
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws1"}}}},
		protocol.MethodRunLaunch:     launch,
	})
	args := []string{"task", "--agent", "claude", "--mode", "standard", "--permission-prompts", "ask"}
	if err := runRun(args); err == nil || !strings.Contains(err.Error(), "launch flags") || launch.params() != nil {
		t.Fatalf("ask on an auto-allow-only server = %v, sent %s", err, launch.params())
	}

	info.answer(protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow, protocol.FeaturePermissionPromptDefaults}})
	_, err := captureStdout(t, func() error { return runRun(args) })
	var sent protocol.RunLaunchParams
	if err != nil || json.Unmarshal(launch.params(), &sent) != nil || sent.Mode != string(domain.LaunchTUI) || sent.PermissionPrompts != protocol.PermissionPromptsAsk {
		t.Fatalf("standard launch with ask = %v, sent %s", err, launch.params())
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
	if line := promptsLine(implicit); !strings.Contains(line, "always allow by default") || strings.Contains(line, "mem-ada") || !strings.Contains(line, named("cloudfield session set r1 --permission-prompts ask")) {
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
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "req-1", "same", nil, false); err == nil || !strings.Contains(err.Error(), "has 2 options with the id same, so no answer can tell them apart") || strings.Contains(err.Error(), "dashboard") {
		t.Fatalf("an answer by an id two options share = %v", err)
	}
	shared.Request.Options[0].ID, shared.Request.Options[1].ID = "sa\ame", "sa\ame"
	c, _ = answerControl(t, []protocol.AttentionItem{shared}, respond)
	if err := answer(c, &bytes.Buffer{}, nil, "r1", "req-1", "sa\ame", nil, false); err == nil || !strings.Contains(err.Error(), "options with the id sa me, so") {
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
	if err := answer(old, &bytes.Buffer{}, nil, "r1", "req-1", "allow-1", nil, true); err == nil || !strings.Contains(err.Error(), "server v0.9.0 has no Always allow") {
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
	if err := answer(c, &out, nil, "r1", "req-1", "allow-1", nil, true); err != nil {
		t.Fatal(err)
	}
	if _, said, _ := strings.Cut(out.String(), "already answered\n"); !strings.HasPrefix(said, "This call did not turn Always allow on") {
		t.Fatalf("an --always answer already answered printed %q", out.String())
	}
}

// cloudfield answer answers a session's question to its owner with an
// option's id, or in words, and its needs say how; the server's refusal
// is shown as it is.
func TestAnswerAnswersASessionsQuestion(t *testing.T) {
	item := protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "r1", WorkspaceID: "ws1", Title: "Ship", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "ask", Pick: "merge", Reason: "checks are green",
			Options: []protocol.AttentionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}},
			Default: "wait", Deadline: "2026-12-04T15:00:00Z", Urgency: protocol.QuestionUrgencySoon, State: protocol.QuestionOpen}}
	want := []string{
		"r1 ask q-1: Merge #12 now?",
		"  the session picks merge (Merge now): checks are green",
		"  default wait (Wait for the review), taken at 2026-12-04T15:00:00Z if nobody answers",
		named("  cloudfield answer r1 q-1 wait    # Wait for the review"),
		named("  cloudfield answer r1 q-1 merge    # Merge now"),
		named(`  cloudfield answer r1 q-1 "<answer>"`),
	}
	if got := needLines(item, dated); !slices.Equal(got, want) {
		t.Fatalf("need lines = %q, want %q", got, want)
	}
	respond := &fakeReply{result: protocol.QuestionAnswerResult{State: protocol.QuestionAnswered}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running"}}},
		protocol.MethodAttentionList:  {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{item}}},
		protocol.MethodQuestionAnswer: respond,
	})
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "q-1", "merge", nil, false); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"question_id":"q-1","option_id":"merge"}`; got != want {
		t.Fatalf("question.answer params = %s, want %s", got, want)
	}
	if err := answer(c, &out, strings.NewReader("use staging\n"), "r1", "q-1", "-", nil, false); err != nil {
		t.Fatal(err)
	}
	if got, want := string(respond.params()), `{"question_id":"q-1","text":"use staging"}`; got != want {
		t.Fatalf("question.answer params = %s, want %s", got, want)
	}
	if got, want := out.String(), "session r1 question q-1: answered merge (Merge now)\nsession r1 question q-1: answered in words\n"; got != want {
		t.Fatalf("answer printed %q, want %q", got, want)
	}
	refusal := "question.answer: session r1 belongs to Ada and nobody controls it, so its questions are theirs to answer; ask them, or take control in the dashboard"
	respond.mu.Lock()
	respond.err = &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
	respond.mu.Unlock()
	if err := answer(c, &out, nil, "r1", "q-1", "wait", nil, false); err == nil || !strings.Contains(err.Error(), refusal) {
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
				Options: []protocol.AttentionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge now"}}, State: protocol.QuestionDefaulted}}
	}
	list := &fakeReply{result: protocol.AttentionListResult{Items: []protocol.AttentionItem{}, Defaulted: []protocol.AttentionItem{defaulted(false)}}}
	respond := &fakeReply{result: protocol.QuestionAnswerResult{State: protocol.QuestionAnsweredLate}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:         {result: protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", CreatedAt: "2026-11-01T09:00:00Z"}}},
		protocol.MethodAttentionList:  list,
		protocol.MethodQuestionAnswer: respond,
	})
	var out bytes.Buffer
	if err := answer(c, &out, nil, "r1", "q-1", "merge", nil, false); err != nil {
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
	if err := answer(c, &out, nil, "r1", "q-1", "merge", nil, false); err == nil || !strings.Contains(err.Error(), "has nothing pending for you with id q-1") {
		t.Fatalf("answer to an ended session's default = %v, want nothing pending", err)
	}
}
