package native

import (
	"encoding/json"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"
)

const (
	claudeID    = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f"
	otherClaude = "1c9d7a3e-2b4f-4e6a-8d1c-0f9e8d7c6b5a"
	project     = ".claude/projects/-workspace/" + claudeID
	edit        = ".claude/file-history/" + claudeID + "/edit@v1"
	mainLog     = project + ".jsonl"
	childLog    = project + "/subagents/agent-abc.jsonl"
	turns       = `{"parentUuid":null,"isSidechain":false,"sessionId":"` + claudeID + `","cwd":"/workspace","uuid":"11111111-1111-4111-8111-111111111111","type":"user","message":{"role":"user","content":"Count lines"}}
{"parentUuid":"11111111-1111-4111-8111-111111111111","isSidechain":false,"sessionId":"` + claudeID + `","cwd":"/workspace","uuid":"22222222-2222-4222-8222-222222222222","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Three lines."}]}}
`
)

func putClaude(t *testing.T, r *os.Root, name, data string) {
	t.Helper()
	if err := r.MkdirAll(path.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestClaudeRoundTrip(t *testing.T) {
	src := home(t)
	child := strings.ReplaceAll(turns, "false", `true,"agentId":"abc"`)
	want := ClaudeHistory{mainLog: []byte(turns), childLog: []byte(child), edit: []byte("before\n")}
	for name, data := range want {
		putClaude(t, src, name, string(data))
		putClaude(t, src, strings.Replace(name, claudeID, otherClaude, 1), "unrelated")
	}
	putClaude(t, src, ".claude/projects/-workspace/memory/topic.md", "unrelated")
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil || !reflect.DeepEqual(h, want) {
		t.Fatalf("capture mismatch: %v", err)
	}
	scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: [32]byte{1}, Mode: "acp", ACPHistory: [32]byte{2}, Adapter: "claude", Schema: 1, NativeID: claudeID, CWD: "/workspace"}
	frozen, pin := checkFrozen(t, src, scope)
	digest := h.Digest()
	if err = os.RemoveAll(src.Name()); err != nil {
		t.Fatal(err)
	}
	target := home(t)
	if err = frozen.Restore(target, scope, pin); err != nil {
		t.Fatal(err)
	}
	if got, readErr := CaptureClaude(target, claudeID, scope.CWD); readErr != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("claude recapture", readErr)
	}
	dst := home(t)
	if h.RestoreClaude(dst, otherClaude, "/workspace", digest) == nil || h.RestoreClaude(dst, claudeID, "/other", digest) == nil {
		t.Fatal("accepted wrong binding")
	}
	if err = h.RestoreClaude(dst, claudeID, "/workspace", digest); err != nil {
		t.Fatal(err)
	}
	got, err := CaptureClaude(dst, claudeID, "/workspace")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("restore mismatch: %v", err)
	}
	if h.RestoreClaude(dst, claudeID, "/workspace", digest) == nil {
		t.Fatal("overwrote history")
	}
	for _, name := range []string{childLog, edit} {
		saved := h[name]
		delete(h, name)
		if h.RestoreClaude(home(t), claudeID, "/workspace", digest) == nil {
			t.Fatal("accepted missing file")
		}
		h[name] = saved
	}
}
func TestClaudeVersionedRows(t *testing.T) {
	src := home(t)
	data := strings.ReplaceAll(turns, `"parentUuid":`, `"version":"2.1.358","parentUuid":`)
	putClaude(t, src, mainLog, data)
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil || string(h[mainLog]) != data {
		t.Fatalf("versioned history: %v", err)
	}
	if _, _, err = claudePaths(claudeID, "/workspace/my_app"); err == nil {
		t.Fatal("unsupported project path")
	}
}

func TestClaudeIncomplete(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(turns, `"sessionId":`, `"sessionId":"`+otherClaude+`","SessionID":`, 1),
		strings.Replace(turns, `"sessionId":`, `"sessionId":"`+otherClaude+`","sessionId":`, 1),
		strings.Replace(turns, `"sessionId":`, `"sessionid":`, 1),
		strings.Replace(turns, "{", `{"version":"unknown",`, 1), "", turns[:len(turns)-1], turns + "{\n", strings.Replace(turns, claudeID, otherClaude, 1), strings.Replace(turns, "/workspace", "/other", 1), strings.Replace(turns, "1111", "3333", 1), strings.Replace(turns, "assistant", "unknown", 1)} {
		r := home(t)
		putClaude(t, r, mainLog, bad)
		if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid history")
		}
	}
}
func TestClaudeSidecars(t *testing.T) {
	for _, name := range []string{project + "/state.db", childLog, edit + ".wal", project + "/subagents/agent-abc.meta.json"} {
		r := home(t)
		putClaude(t, r, mainLog, turns)
		putClaude(t, r, name, "{}\n")
		if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid sidecar")
		}
	}
	r := home(t)
	putClaude(t, r, mainLog, turns)
	if err := r.Symlink(".", project); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureClaude(r, claudeID, "/workspace"); err == nil {
		t.Fatal("accepted directory link")
	}
}

// A fresh text turn with shortened built-in descriptions. Keep the
// independent snapshots, request references and leaf in writer order.
func claudeTextHistory(tui, resumed bool) string {
	const (
		session  = `"sessionId":"` + claudeID + `"`
		stamp    = `"timestamp":"2026-01-01T00:00:00.000Z"`
		version  = `"version":"2.1.358",` + stamp + `,` + session
		node     = version + `,"cwd":"/workspace","isSidechain":false`
		user     = `"11111111-1111-4111-8111-111111111111"`
		attached = `"22222222-2222-4222-8222-222222222222"`
		reply    = `"33333333-3333-4333-8333-333333333333"`
		leaf     = `"44444444-4444-4444-8444-444444444444"`
		end      = `"55555555-5555-4555-8555-555555555555"`
		prompt   = `"66666666-6666-4666-8666-666666666666"`
		req      = `"77777777-7777-4777-8777-777777777777"`
		shape    = `"371e6aa5c8c74f12887b4ab3b83a52f4c38f243a9ad3526e877db21b9ba4edc2"`
		blob     = `"c898e895307a78e5fd35991cccad79b925dd818d40b14341d31b76f5f47d0ac6"`
		digest   = `"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"`
		tool     = `{"name":"Read","description":"Read text","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"],"additionalProperties":false}}`
	)
	source := `"entrypoint":"sdk-cli","permissionMode":"default","promptSource":"sdk","turnOrigin":"sdk","rowSource":"local","sentAtMs":1`
	query := "sdk"
	rows := []string{
		`{"type":"api-request-route","provider":"customEndpoint","credential":"key",` + session + `}`,
		`{"type":"atis-latch","atis":"",` + session + `}`,
	}
	if tui {
		source = `"entrypoint":"cli","permissionMode":"auto","origin":{"kind":"human"},"promptSource":"typed","turnOrigin":"human"`
		query = "repl_main_thread"
		rows = append(rows,
			`{"type":"mode","mode":"normal",`+session+`}`,
			`{"type":"permission-mode","permissionMode":"auto",`+session+`}`,
			`{"type":"file-history-snapshot","messageId":`+user+`,"snapshot":{"messageId":`+user+`,"trackedFileBackups":{},`+stamp+`},"isSnapshotUpdate":false}`)
	} else {
		rows = append(rows,
			`{"type":"queue-operation","operation":"enqueue","content":"Count lines",`+stamp+`,`+session+`}`,
			`{"type":"queue-operation","operation":"dequeue",`+stamp+`,`+session+`}`)
	}
	rows = append(rows,
		`{"type":"user","parentUuid":null,"uuid":`+user+`,`+node+`,`+source+`,"promptId":`+prompt+`,"turnPromptId":`+prompt+`,"turnPosition":{"promptIndex":1,"turnIndex":1},"message":{"role":"user","content":"Count lines"}}`,
		`{"type":"attachment","parentUuid":`+user+`,"uuid":`+attached+`,`+node+`,"attachment":{"type":"environment","snapshot":{"workingDirectory":"/workspace","additionalWorkingDirectories":[],"platform":"linux"}},"rendered":[{"content":"Linux"}],"renderedRole":"system"}`,
		`{"type":"api-request-shape",`+version+`,"shapeHash":`+shape+`,"shape":{"system":[{"type":"text","text":"Read text"}],"tools":[`+tool+`]}}`,
		`{"type":"api-request-blob",`+session+`,"hash":`+blob+`,"message":{"role":"user","content":[{"type":"text","text":"Count lines"}]}}`,
		`{"type":"api-request",`+version+`,"id":`+req+`,"shapeHash":`+shape+`,"querySource":"`+query+`","params":{"model":"example","max_tokens":100,"thinking":{"type":"adaptive","display":"omitted"}},"thread":{"type":"none"},"keep":0,"tail":[`+blob+`],"cacheControl":[{"path":["messages",0,"content",0],"value":{"type":"ephemeral"}}],"requestDigest":`+digest+`}`,
		`{"type":"assistant","parentUuid":`+attached+`,"uuid":`+reply+`,`+node+`,"session_id":"`+claudeID+`","requestRef":`+req+`,"requestedModel":"example","madeBy":"model","message":{"role":"assistant","type":"message","content":[{"type":"text","text":"Three lines."}],"stop_reason":"end_turn","stop_details":null,"usage":{"input_tokens":4,"output_tokens":3,"output_tokens_details":{"thinking_tokens":0},"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},"iterations":[],"fallback_credit":null}}}`,
		`{"type":"attachment","parentUuid":`+reply+`,"uuid":`+leaf+`,`+node+`,"attachment":{"type":"prompt_snapshot","systemPrompt":["Read text"],"contextRendering":"announced","tools":[{"name":"Read","description":"Read text","schema":`+tool+`}]}}`)
	last := leaf
	if tui {
		rows = append(rows, `{"type":"system","subtype":"turn_duration","durationMs":12,"messageCount":4,"parentUuid":`+leaf+`,"uuid":`+end+`,`+node+`}`)
		last = end
	}
	rows = append(rows,
		`{"type":"last-prompt","lastPrompt":"Count lines","leafUuid":`+last+`,`+session+`}`,
		`{"type":"cost-state","modelUsage":{"example":{"inputTokens":4,"outputTokens":3}},`+session+`}`)
	if resumed {
		const (
			nextUser    = `"88888888-8888-4888-8888-888888888888"`
			nextReply   = `"99999999-9999-4999-8999-999999999999"`
			nextRequest = `"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"`
			firstAnswer = `"1cc931db707650e6674f86f934b65c6bc21f3526ea7b99fe36ee8a1c024429ef"`
			nextPrompt  = `"ed7a097e6bba7cb34e05d179f89e8ca3754c80d3fd63bee5e1975e4305353e41"`
		)
		if tui {
			rows = append(rows,
				`{"type":"file-history-snapshot","messageId":`+nextUser+`,"snapshot":{"messageId":`+nextUser+`,"trackedFileBackups":{},`+stamp+`},"isSnapshotUpdate":false}`)
		}
		rows = append(rows,
			`{"type":"user","parentUuid":`+last+`,"uuid":`+nextUser+`,`+node+`,`+source+`,"message":{"role":"user","content":"Count again"}}`,
			`{"type":"api-request",`+version+`,"id":`+nextRequest+`,"shapeHash":`+shape+`,"querySource":"`+query+`","params":{"model":"example","max_tokens":100,"thinking":{"type":"adaptive","display":"omitted"}},"thread":{"type":"none"},"keep":0,"tail":[`+blob+`,`+firstAnswer+`,`+nextPrompt+`],"requestDigest":`+digest+`}`,
			`{"type":"assistant","parentUuid":`+nextUser+`,"uuid":`+nextReply+`,`+node+`,"requestRef":`+nextRequest+`,"requestedModel":"example","message":{"role":"assistant","content":[{"type":"text","text":"Three again."}]}}`,
			`{"type":"last-prompt","lastPrompt":"Count again","leafUuid":`+nextReply+`,`+session+`}`)
	}
	return strings.Join(rows, "\n") + "\n"
}

func TestClaudeTextHistory(t *testing.T) {
	for _, data := range []string{claudeTextHistory(false, false), claudeTextHistory(true, false), claudeTextHistory(false, true), claudeTextHistory(true, true)} {
		src := home(t)
		putClaude(t, src, mainLog, data)
		putClaude(t, src, ".claude/history.jsonl", "other prompts")
		scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: [32]byte{1}, Mode: "tui", Adapter: "claude", Schema: 1, NativeID: claudeID, CWD: "/workspace"}
		f, pin, err := Capture(src, scope)
		if err != nil {
			t.Fatal("capture text history", err)
		}
		dst := home(t)
		if err = f.Restore(dst, scope, pin); err != nil {
			t.Fatal(err)
		}
		got, err := dst.ReadFile(mainLog)
		if err != nil || string(got) != data || len(f.Objects) != 1 {
			t.Fatal("changed history", err)
		}
	}
}

func TestClaudeUnsupportedRecords(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{`"mode":"normal"`, `"mode":"unknown"`},
		{`"session_id":"` + claudeID + `"`, `"session_id":""`},
		{`"session_id":"` + claudeID + `"`, `"session_id":null`},
		{`"type":"api-request-blob"`, `"type":"api-request-blob","unknown":false`},
		{`"display":"omitted"`, `"display":"unknown"`},
		{`"path":["messages",0`, `"path":["messages",1`},
		{`"schema":{"name":"Read"`, `"schema":{"name":"Write"`},
		{`"credential":"key"`, `"credential":"key","headers":{}`},
		{`"text":"Three lines."`, `"text":"Two lines."`},
		{`"content":"Count again"`, `"content":"Other prompt"`},
		{`"permissionMode":"auto"`, `"permissionMode":"bypassPermissions"`},
		{`"credential":"key"`, `"credential":"unknown"`},
		{`"atis":""`, `"atis":"unknown"`},
		{`"sessionId":"` + claudeID, `"sessionId":"` + otherClaude},
		{`"session_id":"` + claudeID, `"session_id":"` + otherClaude},
		{`"messageId":"1111`, `"messageId":"9999`},
		{`"trackedFileBackups":{}`, `"trackedFileBackups":{"../file":{}}`},
		{`"type":"environment"`, `"type":"file"`},
		{`"workingDirectory":"/workspace"`, `"workingDirectory":"/other"`},
		{`"additionalWorkingDirectories":[]`, `"additionalWorkingDirectories":["/other"]`},
		{`"renderedRole":"system"`, `"renderedRole":"tool"`},
		{`"name":"Read"`, `"name":"Unknown"`},
		{`"file_path":{"type":"string"}`, `"file_path":{"type":"string","command":"run"}`},
		{`"thread":{"type":"none"}`, `"thread":{"type":"other"}`},
		{`"tail":["c`, `"tail":["x`},
		{`"requestRef":"7`, `"requestRef":"9`},
		{`"web_fetch_requests":0`, `"web_fetch_requests":1`},
		{`"iterations":[]`, `"iterations":[{"type":"unknown"}]`},
		{`"thinking_tokens":0`, `"thinking_tokens":0,"thinking_tokens":1`},
		{`"type":"text","text":"Three`, `"type":"tool_use","text":"Three`},
		{`"type":"prompt_snapshot"`, `"type":"prompt_snapshot","hooks":[]`},
		{`"subtype":"turn_duration"`, `"subtype":"unknown"`},
		{`"leafUuid":"5555`, `"leafUuid":"9999`},
		{`"operation":"dequeue"`, `"operation":"unknown"`},
		{`"content":"Count lines"`, `"content":"other"`},
	} {
		data := claudeTextHistory(true, true)
		if !strings.Contains(data, tc.from) {
			data = claudeTextHistory(false, true)
		}
		bad := strings.Replace(data, tc.from, tc.to, 1)
		if data == bad {
			t.Fatal("missing fixture field", tc.from)
		}
		src := home(t)
		putClaude(t, src, mainLog, bad)
		if _, err := CaptureClaude(src, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted", tc.to)
		}
		h := ClaudeHistory{mainLog: []byte(bad)}
		dst := home(t)
		if h.RestoreClaude(dst, claudeID, "/workspace", h.Digest()) == nil {
			t.Fatal("restored", tc.to)
		}
		if _, err := dst.Stat(".claude"); !os.IsNotExist(err) {
			t.Fatal("wrote before validation", tc.to)
		}
	}
}

func TestClaudeAttachmentData(t *testing.T) {
	const environment = `{"type":"environment","snapshot":{"workingDirectory":"/workspace","additionalWorkingDirectories":[],"platform":"linux"}}`
	for _, tc := range []struct {
		attachment string
		valid      bool
	}{
		{`{"type":"model","identity":{"modelId":"example"},"text":"Model information"}`, true},
		{`{"type":"date","date":"2026-01-01"}`, true},
		{`{"type":"session_context","context":{}}`, true},
		{`{"type":"total_tokens_reminder","text":"Usage"}`, true},
		{`{"type":"auto_mode","stopOwnProgramsOnly":true,"bypass":false}`, true},
		{`{"type":"remote_session_change","url":null,"managedCommit":false,"managedPr":false}`, true},
		{`{"type":"deferred_tools_delta","addedNames":["McpTaskCheck"],"addedLines":["McpTaskCheck: Check task"]}`, true},
		{`{"type":"agent_listing_delta","addedTypes":["Explore"],"builtInTypes":["Explore"],"addedLines":["Explore"],"isInitial":true}`, true},
		{`{"type":"skill_listing","content":"Review","skillCount":1,"isInitial":true,"names":["code-review"],"digests":["1234567890abcdef"]}`, true},
		{`{"type":"session_context","context":{"env":{}}}`, false},
		{`{"type":"auto_mode","stopOwnProgramsOnly":true,"bypass":true}`, false},
		{`{"type":"remote_session_change","url":"https://example.com/"}`, false},
		{`{"type":"deferred_tools_delta","addedNames":["WebFetch"],"addedLines":["WebFetch"],"pendingMcpServers":["other"]}`, false},
		{`{"type":"agent_listing_delta","addedTypes":["Other"],"builtInTypes":["Other"],"addedLines":["Other"],"isInitial":true}`, false},
		{`{"type":"skill_listing","content":"Other","skillCount":1,"isInitial":true,"names":["other"],"digests":["1234567890abcdef"]}`, false},
	} {
		src := home(t)
		data := strings.Replace(claudeTextHistory(true, false), environment, tc.attachment, 1)
		putClaude(t, src, mainLog, data)
		if _, err := CaptureClaude(src, claudeID, "/workspace"); (err == nil) != tc.valid {
			t.Errorf("attachment %s: %v", tc.attachment, err)
		}
	}
}

func TestClaudeSDKQueue(t *testing.T) {
	const (
		attribution = `"turnAttributionKey":"11111111-1111-4111-8111-111111111111"`
		prompt      = `"content":[{"type":"text","text":"Count lines"}]`
	)
	data := strings.NewReplacer(
		`"operation":"enqueue","content":"Count lines"`, `"operation":"enqueue"`,
		`"entrypoint":"sdk-cli"`, `"entrypoint":"sdk-ts"`,
		`"turnOrigin":"sdk"`, `"turnOrigin":"human","origin":{"kind":"human"},`+attribution,
		`"role":"user","content":"Count lines"`, `"role":"user",`+prompt,
	).Replace(claudeTextHistory(false, false))
	src := home(t)
	putClaude(t, src, mainLog, data)
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	dst := home(t)
	if err = h.RestoreClaude(dst, claudeID, "/workspace", h.Digest()); err != nil {
		t.Fatal(err)
	}
	got, err := dst.ReadFile(mainLog)
	if err != nil || string(got) != data {
		t.Fatal("changed SDK history", err)
	}
	lines := strings.Split(data, "\n")
	enqueue, dequeue := lines[2]+"\n", lines[3]+"\n"
	for _, bad := range []string{
		strings.Replace(data, enqueue, "", 1),
		strings.Replace(data, dequeue, "", 1),
		strings.Replace(data, enqueue, enqueue+enqueue, 1),
		strings.Replace(data, dequeue, dequeue+dequeue, 1),
		strings.Replace(data, enqueue, strings.Replace(enqueue, claudeID, otherClaude, 1), 1),
		strings.Replace(data, `"operation":"enqueue"`, `"operation":"enqueue","content":null`, 1),
		strings.Replace(data, `"operation":"enqueue"`, `"operation":"enqueue","content":""`, 1),
		strings.Replace(data, `"operation":"dequeue"`, `"operation":"dequeue","content":[]`, 1),
		strings.Replace(data, `"operation":"dequeue"`, `"operation":"dequeue","Content":"other"`, 1),
		strings.Replace(data, attribution, `"turnAttributionKey":"`+otherClaude+`"`, 1),
		strings.Replace(data, `"turnAttributionKey"`, `"TurnAttributionKey"`, 1),
		strings.Replace(data, `"sdk-ts"`, `"sdk-cli"`, 1),
		strings.Replace(data, `"turnOrigin":"human"`, `"turnOrigin":"sdk"`, 1),
		strings.Replace(data, prompt, `"content":"Count lines"`, 1),
		strings.Replace(data, prompt, `"content":[{"type":"tool_result","text":"Count lines"}]`, 1),
		strings.Replace(data, prompt, `"content":[{"type":"text","text":"Count lines"},{"type":"text","text":"extra"}]`, 1),
		data + enqueue + dequeue,
	} {
		putClaude(t, src, mainLog, bad)
		if _, err = CaptureClaude(src, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid SDK queue")
		}
	}
}

func TestClaudeResumedEnvironment(t *testing.T) {
	const (
		node        = `"version":"2.1.358","timestamp":"2026-01-01T00:00:00.000Z","sessionId":"` + claudeID + `"`
		user        = `"88888888-8888-4888-8888-888888888888"`
		update      = `"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"`
		attachment  = `{"type":"attachment","parentUuid":` + user + `,"uuid":` + update + `,` + node + `,"cwd":"/workspace","isSidechain":false,"attachment":{"type":"environment","snapshot":{"workingDirectory":"/workspace","platform":"linux","osVersion":"Linux 2","additionalWorkingDirectories":[]}},"renderedRole":"system","rendered":[{"content":"<system-reminder>\nLinux 2\n</system-reminder>"}]}` + "\n"
		initial     = `{"role":"system","content":[{"type":"text","text":"Linux 1"}]}`
		changed     = `{"role":"system","content":[{"type":"text","text":"Linux 2"}]}`
		request     = `{"type":"api-request",`
		firstAnswer = `"1cc931db707650e6674f86f934b65c6bc21f3526ea7b99fe36ee8a1c024429ef"`
		nextPrompt  = `"ed7a097e6bba7cb34e05d179f89e8ca3754c80d3fd63bee5e1975e4305353e41"`
	)
	blob := func(msg string) (string, string) {
		hash := `"` + claudeDigest(json.RawMessage(msg)) + `"`
		return hash, `{"type":"api-request-blob","sessionId":"` + claudeID + `","hash":` + hash + `,"message":` + msg + `}` + "\n"
	}
	firstHash, firstBlob := blob(initial)
	build := func(message string) string {
		hash, system := blob(message)
		data := claudeTextHistory(false, true)
		data = strings.Replace(data, request, firstBlob+request, 1)
		data = strings.Replace(data, `],"cacheControl":[{"path":["messages",0`, `,`+firstHash+`],"cacheControl":[{"path":["messages",1`, 1)
		i := strings.LastIndex(data, request)
		data = data[:i] + attachment + system + data[i:]
		data = strings.Replace(data, `"type":"assistant","parentUuid":`+user, `"type":"assistant","parentUuid":`+update, 1)
		return strings.Replace(data, firstAnswer+`,`+nextPrompt+`]`, firstHash+`,`+firstAnswer+`,`+nextPrompt+`,`+hash+`],"cacheControl":[{"path":["messages",4,"content",0],"value":{"type":"ephemeral"}}]`, 1)
	}
	data := build(changed)
	src := home(t)
	putClaude(t, src, mainLog, data)
	h, err := CaptureClaude(src, claudeID, "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	dst := home(t)
	if err = h.RestoreClaude(dst, claudeID, "/workspace", h.Digest()); err != nil {
		t.Fatal(err)
	}
	got, err := dst.ReadFile(mainLog)
	if err != nil || string(got) != data {
		t.Fatal("changed environment history", err)
	}
	_, system := blob(changed)
	for _, bad := range []string{
		build(initial),
		build(`{"role":"user","content":[{"type":"text","text":"Linux 2"}]}`),
		build(`{"role":"system","content":[{"type":"text","text":"Linux 2"}],"output_config":{"effort":"high"}}`),
		build(`{"role":"system","content":[{"type":"text","text":"Linux 2"},{"type":"text","text":"extra"}]}`),
		strings.Replace(data, attachment, strings.Replace(attachment, "/workspace", "/other", 1), 1),
		strings.Replace(data, attachment, strings.Replace(attachment, `"renderedRole":"system"`, `"renderedRole":"user"`, 1), 1),
		strings.Replace(data, `<system-reminder>`, `<other>`, 1),
		strings.Replace(data, system, system+system, 1),
		strings.Replace(data, system, "", 1),
		strings.Replace(data, firstAnswer+`,`+nextPrompt, nextPrompt+`,`+firstAnswer, 1),
		strings.Replace(data, `"text":"Three lines."`, `"text":"Two lines."`, 1),
	} {
		putClaude(t, src, mainLog, bad)
		if _, err := CaptureClaude(src, claudeID, "/workspace"); err == nil {
			t.Fatal("accepted invalid resumed environment")
		}
	}
}
