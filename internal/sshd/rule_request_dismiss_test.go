package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/mcpbridge"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/present"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	waitingWords  = "ask me before you touch the checkout page"
	waitingReason = "member-a asked to be asked first about the checkout page."
)

// ruleRequestEnv is a server with the Assistant's memory on, a real store
// and a real conversation log under dir.
func ruleRequestEnv(t *testing.T, mods ...func(*Config)) (e *testEnv, db *store.DB, dir string) {
	t.Helper()
	e = newTestEnv(t, func(c *Config) {
		dir = t.TempDir()
		var ok bool
		if db, ok = testDBOK(c.Store); !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		db.SetAssistantMemory(true)
		memory := assistant.StoreMemory{DB: db}
		svc := assistant.New(assistant.Config{Store: db, Dir: dir, Memory: true, Rules: db, MemoryIndex: memory, MemoryStore: memory})
		c.Services.Assistant = svc
		c.Services.MemberRules = db
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
		c.RewriteMemoryFiles = svc.RewriteMemoryFiles
		c.RecordScreens = svc.RecordScreens
		for _, mod := range mods {
			mod(c)
		}
	})
	return e, db, dir
}

func addWaitingRuleRequest(t *testing.T, e *testEnv, db *store.DB, member domain.MemberID, key string) store.PresentRequest {
	t.Helper()
	req := store.PresentRequest{MemberID: member, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: key, PayloadHash: "hash-" + key,
		Subject: `{"workspace":"` + string(e.ws.ID) + `"}`, Reason: waitingReason, Body: `{"words":"` + waitingWords + `","scope":{}}`,
		State: protocol.PresentParked, Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	return req
}

// requireNoWords fails when any column of the member's request id still
// holds the words or the reason.
func requireNoWords(t *testing.T, db *store.DB, member domain.MemberID, id, state string) {
	t.Helper()
	got, err := db.PresentRequest(t.Context(), member, id)
	if err != nil {
		t.Fatal(err)
	}
	row := fmt.Sprintf("%+v", got)
	if got.State != state || got.Reason != "" || got.Body != "{}" || got.PayloadHash != "" ||
		strings.Contains(row, waitingWords) || strings.Contains(row, waitingReason) {
		t.Fatalf("request = %s; want it %s with no words or reason", row, state)
	}
}

// bridgeEnv makes the test binary serve the real assistant bridge, as
// cloudfield-server mcp --assistant --memory does, on the socket after --socket.
const bridgeEnv = "SSHD_TEST_BRIDGE"

func TestMain(m *testing.M) {
	if os.Getenv(bridgeEnv) == "1" {
		i := slices.Index(os.Args, "--socket")
		if err := mcpbridge.Run(context.Background(), mcpbridge.Config{Assistant: true, Memory: true, Socket: os.Args[i+1]}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// presentCaller serves assistant.present on the member's tool socket as
// the Assistant does, recording the chip in the live conversation, and
// passes every other call to the server.
type presentCaller struct {
	ps     *present.Service
	next   *Local
	member domain.MemberID
	prompt string
	got    chan protocol.PresentResult
}

func (c presentCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method != protocol.MethodAssistantPresent {
		return c.next.Call(ctx, method, params)
	}
	res, perr := c.ps.Present(ctx, present.Call{Member: c.member, Caller: c.next, Origin: protocol.AssistantOrigin{Door: protocol.AssistantDoorDashboard},
		Prompt: acphost.UserMessage{Turn: 1, MessageID: "msg-1", Text: c.prompt}, HavePrompt: true, Level: protocol.ContextLevelOutside}, params)
	if perr != nil {
		return nil, perr
	}
	c.got <- res
	raw, _ := json.Marshal(res)
	return raw, nil
}

// presentWaitingRule has the member's Assistant raise a rule request that
// waits for Save rule, through agentPresents.
func presentWaitingRule(t *testing.T, e *testEnv, db *store.DB, dir string, member domain.MemberID, codex bool) store.PresentRequest {
	t.Helper()
	got := agentPresents(t, e, db, dir, member, codex, map[string]any{"v": 1, "kind": "rule", "key": waitingWords,
		"subject": map[string]string{"workspace": string(e.ws.ID)}, "reason": waitingReason, "body": map[string]any{"words": waitingWords, "scope": map[string]string{}}})
	if len(got) != 1 || got[0].State != protocol.PresentParked {
		t.Fatalf("present = %+v; want it waiting", got)
	}
	req, err := db.PresentRequest(t.Context(), member, got[0].RequestID)
	if err != nil || req.Reason != waitingReason {
		t.Fatalf("stored request = %+v, %v", req, err)
	}
	return req
}

// agentPresents has the member's scripted Assistant, reporting its calls
// as Codex's adapter does when codex is set and as Claude Code's otherwise,
// call cloudfield_present once for each input, in one turn, through the real assistant bridge and
// tool socket, and returns the results of the calls that did not fail. The
// conversation log records the member's prompt, the tool calls and chips.
func agentPresents(t *testing.T, e *testEnv, db *store.DB, dir string, member domain.MemberID, codex bool, inputs ...map[string]any) []protocol.PresentResult {
	t.Helper()
	var prompt strings.Builder
	for _, in := range inputs {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		prompt.WriteString("call cloudfield_present " + string(b) + "\n")
	}
	var sess *acphost.Session
	svc := e.srv.cfg.Services.Assistant.(*assistant.Service)
	caller := presentCaller{next: e.srv.AssistantLocal(member), member: member, prompt: prompt.String(), got: make(chan protocol.PresentResult, len(inputs)),
		ps: &present.Service{Store: db, Rules: svc, Memory: true,
			Record: func(_ context.Context, _ domain.MemberID, sc protocol.Screen) (int64, error) {
				return sess.RecordScreen(sc)
			}}}
	sockDir, err := os.MkdirTemp("", "sshd-tools")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	socket := filepath.Join(sockDir, "assistant.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = (&tools.Server{Caller: caller, Member: string(member)}).Serve(ctx, ln)
	}()
	defer func() { cancel(); <-served }()

	fix, err := acpmock.Load("claude")
	if err != nil {
		t.Fatal(err)
	}
	fix.Assistant, fix.CodexCalls = true, codex
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	go acpmock.New(fix).Serve(agentIn, agentOut)
	if err = os.MkdirAll(filepath.Join(dir, string(member)), 0o700); err != nil {
		t.Fatal(err)
	}
	sess, err = acphost.Start(t.Context(), hostIn, hostOut, acphost.Config{LogPath: filepath.Join(dir, string(member), "items.jsonl"), Cwd: "/", Logger: slog.Default(),
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "cloudfield", Command: os.Args[0], Args: []string{"mcp", "--assistant", "--memory", "--socket", socket},
			Env: []acp.EnvVariable{{Name: bridgeEnv, Value: "1"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sess.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(prompt.String())}, false, nil); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, ended := sess.TurnStop(sess.Turn()); ended && sess.Turn() > 0 {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(filepath.Join(dir, string(member), "items.jsonl"))
			t.Fatalf("the agent's turn never ended: %s", b)
		}
	}
	_ = sess.Close()
	_ = agentOut.Close()
	_ = agentIn.Close()
	<-sess.Done()
	close(caller.got)
	var out []protocol.PresentResult
	for res := range caller.got {
		out = append(out, res)
	}
	return out
}

// requireChipsWithoutWords fails unless the member's conversation holds
// the request's chips in states and the agent's cloudfield_present call, and
// no item but the member's own message holds the words or the reason, as
// history, item and the log's replay read it and as its file stores it.
func requireChipsWithoutWords(t *testing.T, e *testEnv, dir string, member domain.MemberID, id string, states ...string) {
	t.Helper()
	svc := e.srv.cfg.Services.Assistant.(*assistant.Service)
	clean := func(where string, it acphost.Item, b []byte) {
		t.Helper()
		own := it.Message != nil && it.Message.Role == "user"
		if !own && (bytes.Contains(b, []byte(waitingWords)) || bytes.Contains(b, []byte(waitingReason))) {
			t.Fatalf("%s holds the words or the reason: %s", where, b)
		}
	}
	page, err := svc.History(member, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	calls := 0
	for _, it := range page.Items {
		if it.Screen != nil && it.Screen.RequestID == id {
			got = append(got, it.Screen.State)
		}
		if tc := it.ToolCall; tc != nil && (tc.ToolName == "mcp__cloudfield__cloudfield_present" || tc.Title == "cloudfield: cloudfield_present") {
			calls++
			if string(tc.RawInput) != `{"kind":"rule","v":1}` {
				t.Fatalf("cloudfield_present input = %s; want only its kind and version", tc.RawInput)
			}
		}
		raw, _ := json.Marshal(it)
		clean("assistant.history", it, raw)
		one, ierr := svc.Item(member, it.Seq)
		if ierr != nil {
			t.Fatal(ierr)
		}
		raw, _ = json.Marshal(one)
		clean("assistant.item", it, raw)
	}
	if strings.Join(got, ",") != strings.Join(states, ",") || calls == 0 {
		t.Fatalf("chips = %v and %d cloudfield_present items; want %v and the call", got, calls, states)
	}
	log, err := acphost.OpenLogReadOnly(filepath.Join(dir, string(member), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	replay, err := log.Replay(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range replay.Items {
		raw, _ := json.Marshal(it)
		clean("replay", it, raw)
	}
	file, err := os.ReadFile(filepath.Join(dir, string(member), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.SplitSeq(bytes.TrimSpace(file), []byte("\n")) {
		var it acphost.Item
		if err := json.Unmarshal(line, &it); err != nil {
			t.Fatalf("items.jsonl line %s: %v", line, err)
		}
		clean("items.jsonl", it, line)
	}
}

// requireWALWithout fails when the store's write-ahead log holds the words
// or the reason. The test env keeps the store as cloudfield.db in another
// directory of this test's own temporary parent.
func requireWALWithout(t *testing.T, dir string) {
	t.Helper()
	dbs, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "*", "cloudfield.db"))
	if err != nil || len(dbs) != 1 {
		t.Fatalf("store files = %v, %v; want one", dbs, err)
	}
	b, err := os.ReadFile(dbs[0] + "-wal")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(waitingWords)) || bytes.Contains(b, []byte(waitingReason)) {
		t.Fatal("the write-ahead log holds the words or the reason")
	}
}

// conversationItems is every item of the member's conversation log.
func conversationItems(t *testing.T, dir string, member domain.MemberID) []acphost.Item {
	t.Helper()
	log, err := acphost.OpenLogReadOnly(filepath.Join(dir, string(member), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	items, err := log.ReadAfter(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestDismissedRuleRequestKeepsNoWords(t *testing.T) {
	t.Parallel()
	for name, codex := range map[string]bool{"claude": false, "codex": true} {
		t.Run(name, func(t *testing.T) { dismissedKeepsNoWords(t, codex) })
	}
}

func dismissedKeepsNoWords(t *testing.T, codex bool) {
	e, db, dir := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "member-b", domain.RoleCollaborator, false)
	req := presentWaitingRule(t, e, db, dir, a.ID, codex)
	params := protocol.RulesDismissParams{RequestID: req.ID}
	notFound := protocol.MethodMemberRulesDismiss + ": request " + req.ID + " not found"

	if perr := memoryCaller(t, e, b.ID, "dev-b")(protocol.MethodMemberRulesDismiss, params, nil); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != notFound {
		t.Fatalf("member-b's dismiss = %v; want %q", perr, notFound)
	}
	if perr := memoryCaller(t, e, a.ID, "")(protocol.MethodMemberRulesDismiss, params, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("dismiss with no device = %v; want denied", perr)
	}
	if got, err := db.PresentRequest(t.Context(), a.ID, req.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
		t.Fatalf("request after refused dismissals = %+v, %v; want it still waiting", got, err)
	}

	read := protocol.RulesRequestParams{RequestID: req.ID}
	var shown protocol.RulesRequestResult
	if perr := memoryCaller(t, e, a.ID, "")(protocol.MethodMemberRulesRequest, read, &shown); perr != nil ||
		shown.State != protocol.PresentParked || shown.Words != waitingWords || shown.Reason != waitingReason ||
		shown.PayloadHash != req.PayloadHash || shown.Enforcement != protocol.MemberRuleJudged {
		t.Fatalf("read while waiting = %+v, %v", shown, perr)
	}
	readNotFound := protocol.MethodMemberRulesRequest + ": request " + req.ID + " not found"
	if perr := memoryCaller(t, e, b.ID, "dev-b")(protocol.MethodMemberRulesRequest, read, nil); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != readNotFound {
		t.Fatalf("member-b's read = %v; want %q", perr, readNotFound)
	}
	unknown := protocol.MethodMemberRulesRequest + ": request prs-unknown not found"
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesRequest, protocol.RulesRequestParams{RequestID: "prs-unknown"}, nil); perr == nil ||
		perr.Code != protocol.CodeNotFound || perr.Message != unknown {
		t.Fatalf("read of an unknown id = %v; want %q", perr, unknown)
	}

	var res protocol.RulesDismissResult
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesDismiss, params, &res); perr != nil {
		t.Fatal(perr)
	}
	shown = protocol.RulesRequestResult{}
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesRequest, read, &shown); perr != nil ||
		shown != (protocol.RulesRequestResult{RequestID: req.ID, State: protocol.PresentDismissed}) {
		t.Fatalf("read after dismiss = %+v, %v; want the state and no words", shown, perr)
	}
	if res.RequestID != req.ID || res.State != protocol.PresentDismissed {
		t.Fatalf("dismiss = %+v", res)
	}
	requireNoWords(t, db, a.ID, req.ID, protocol.PresentDismissed)
	requireWALWithout(t, dir)

	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesDismiss, params, &res); perr != nil || res.State != protocol.PresentDismissed {
		t.Fatalf("a second dismiss = %+v, %v; want it dismissed again", res, perr)
	}
	requireChipsWithoutWords(t, e, dir, a.ID, req.ID, protocol.PresentParked, protocol.PresentDismissed, protocol.PresentDismissed)
	if rules, err := db.ListMemberRules(t.Context(), a.ID, store.RuleList{View: "all"}); err != nil || len(rules) != 0 {
		t.Fatalf("rules after dismiss = %+v, %v; want none", rules, err)
	}

	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesAdd,
		protocol.RulesAddParams{RequestID: req.ID, PayloadHash: req.PayloadHash}, nil); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("Save rule after dismiss = %v; want not found", perr)
	}
}

// leaveAfterDismiss is the store, with the caller leaving as soon as the
// request is dismissed.
type leaveAfterDismiss struct {
	*store.DB
	leave context.CancelFunc
}

func (l leaveAfterDismiss) DismissPresentRule(ctx context.Context, member domain.MemberID, id string) (store.PresentRequest, error) {
	defer l.leave()
	return l.DB.DismissPresentRule(ctx, member, id)
}

// A Dismiss whose caller leaves once the request is cleared still replaces
// its chip.
func TestDismissFinishesAfterTheCallerLeaves(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e, db, dir := ruleRequestEnv(t, func(c *Config) {
		c.Services.MemberRules = leaveAfterDismiss{DB: c.Services.MemberRules.(*store.DB), leave: cancel}
	})
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	req := addWaitingRuleRequest(t, e, db, a.ID, "k1")
	ctx = context.WithValue(ctx, connIdentityKey{}, connIdentity{member: a.ID, device: "dev-a"})
	if _, perr := e.srv.dispatch(ctx, a.ID, protocol.MethodMemberRulesDismiss, json.RawMessage(`{"request_id":"`+req.ID+`"}`)); perr != nil {
		t.Fatal(perr)
	}
	requireNoWords(t, db, a.ID, req.ID, protocol.PresentDismissed)
	if items := conversationItems(t, dir, a.ID); len(items) != 1 || items[0].Screen == nil || items[0].Screen.State != protocol.PresentDismissed {
		t.Fatalf("conversation = %+v; want the dismissed chip", items)
	}
}

// Deleting a preference leaves a rule request waiting for Save rule as it
// was, and Save rule still saves it.
func TestPreferenceDeleteKeepsWaitingRuleRequest(t *testing.T) {
	t.Parallel()
	e, db, _ := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	req := addWaitingRuleRequest(t, e, db, a.ID, "k1")
	asA := memoryCaller(t, e, a.ID, "dev-a")
	var pref protocol.PreferenceResult
	if perr := asA(protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Prefer table output in reports"}, &pref); perr != nil {
		t.Fatal(perr)
	}
	if perr := asA(protocol.MethodPreferenceDelete, protocol.PreferenceDeleteParams{ID: pref.Preference.ID}, nil); perr != nil {
		t.Fatal(perr)
	}
	if got, err := db.PresentRequest(t.Context(), a.ID, req.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
		t.Fatalf("request after a preference delete = %+v, %v; want it still waiting", got, err)
	}
	if perr := asA(protocol.MethodMemberRulesAdd, protocol.RulesAddParams{RequestID: req.ID, PayloadHash: req.PayloadHash}, nil); perr != nil {
		t.Fatalf("Save rule after a preference delete = %v", perr)
	}
}

// Forget of any of the member's entries also clears the words and reason
// of every rule request of theirs still waiting for Save rule, and closes
// its chip; a saved request naming another rule keeps its chip, and
// another member's request keeps waiting.
func TestForgetClearsUnsavedRuleRequests(t *testing.T) {
	t.Parallel()
	e, db, dir := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "member-b", domain.RoleCollaborator, false)
	req := presentWaitingRule(t, e, db, dir, a.ID, false)
	other := addWaitingRuleRequest(t, e, db, b.ID, "k1")
	saved := addWaitingRuleRequest(t, e, db, a.ID, "k2")
	rule, _, err := db.AddMemberRuleFromRequest(t.Context(), store.RuleWrite{Member: a.ID, Words: waitingWords, Source: "message", SourceRef: saved.ID,
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}, saved.ID, saved.PayloadHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	asA := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, asA, "lessons/checkout-page.md", "the checkout page has its own tests")

	if perr := asA(protocol.MethodAssistantMemoryForget,
		protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: entry.Version, Confirm: true}, nil); perr != nil {
		t.Fatal(perr)
	}
	requireNoWords(t, db, a.ID, req.ID, protocol.PresentClosed)
	requireChipsWithoutWords(t, e, dir, a.ID, req.ID, protocol.PresentParked, protocol.PresentClosed)
	requireWALWithout(t, dir)
	for _, it := range conversationItems(t, dir, a.ID) {
		if it.Screen != nil && it.Screen.RequestID == saved.ID {
			t.Fatalf("the saved request's chip was replaced: %+v", it)
		}
	}
	if got, err := db.PresentRequest(t.Context(), a.ID, saved.ID); err != nil || got.State != protocol.PresentShown || !strings.Contains(got.Body, rule.ID) {
		t.Fatalf("saved request = %+v, %v; want it shown, naming its rule", got, err)
	}
	if got, err := db.PresentRequest(t.Context(), b.ID, other.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
		t.Fatalf("member-b's request = %+v, %v; want it still waiting", got, err)
	}
}

// TestWaitingRuleRequestReadAfterItsEnd: the read answers a waiting
// request as stored, words and reason included, after the end it names
// has passed; Save rule is what judges it again.
func TestWaitingRuleRequestReadAfterItsEnd(t *testing.T) {
	t.Parallel()
	e, db, _ := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	req := store.PresentRequest{MemberID: a.ID, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: "k-ended", PayloadHash: "hash-ended",
		Subject: `{"workspace":"` + string(e.ws.ID) + `"}`, Reason: waitingReason, Body: `{"words":"` + waitingWords + `","scope":{},"until":{"at":"2026-01-02"}}`,
		State: protocol.PresentParked, Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	var shown protocol.RulesRequestResult
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesRequest, protocol.RulesRequestParams{RequestID: req.ID}, &shown); perr != nil ||
		shown.State != protocol.PresentParked || shown.Words != waitingWords || shown.Reason != waitingReason {
		t.Fatalf("read after the end = %+v, %v; want its words and reason", shown, perr)
	}
}

// TestRefusedPresentCallsKeepNoWords: each refusal of a cloudfield_present
// call leaves a tool call item that carries the server's error and holds
// neither the words nor the reason; only the member's message holds them.
func TestRefusedPresentCallsKeepNoWords(t *testing.T) {
	t.Parallel()
	for name, codex := range map[string]bool{"claude": false, "codex": true} {
		t.Run(name, func(t *testing.T) { refusedKeepNoWords(t, codex) })
	}
}

// toolText is the text of a tool call item's result: Claude's output, or
// the first text block of Codex's {result, error}.
func toolText(tc *acphost.ToolCall) string {
	var said string
	if json.Unmarshal(tc.RawOutput, &said) == nil {
		return said
	}
	var codex struct {
		Result struct {
			Content []acphost.Content `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(tc.RawOutput, &codex) == nil && len(codex.Result.Content) > 0 {
		return codex.Result.Content[0].Text
	}
	return ""
}

func refusedKeepNoWords(t *testing.T, codex bool) {
	const words, reason = "markerwords alpha bravo charlie", "markerreason delta echo foxtrot"
	e, db, dir := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	ws := map[string]string{"workspace": string(e.ws.ID)}
	call := func(key string, subject map[string]string, body map[string]any) map[string]any {
		body["words"] = words
		return map[string]any{"v": 1, "kind": "rule", "key": key, "subject": subject, "reason": reason, "body": body}
	}
	version := call("k-version", ws, map[string]any{"scope": map[string]string{}})
	version["v"] = 2
	reused := call("k-waiting", ws, map[string]any{"scope": map[string]string{}})
	reused["reason"] = reason + " again"
	agentPresents(t, e, db, dir, a.ID, codex,
		call("k-workspace", map[string]string{"workspace": "ws-missing"}, map[string]any{"scope": map[string]string{}}),
		version,
		call("k-field", ws, map[string]any{"scope": map[string]string{"session_tree": "run-a1"}}),
		call("k-widen", ws, map[string]any{"scope": map[string]string{}, "direction": "widen"}),
		call("k-waiting", ws, map[string]any{"scope": map[string]string{}}),
		reused)
	for i := range protocol.PresentMaxPerHour {
		addWaitingRuleRequest(t, e, db, a.ID, fmt.Sprintf("k-fill-%d", i))
	}
	agentPresents(t, e, db, dir, a.ID, codex, call("k-limit", ws, map[string]any{"scope": map[string]string{}}))

	file, err := os.ReadFile(filepath.Join(dir, string(a.ID), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var errs, refusals []string
	kept := 0
	for line := range bytes.SplitSeq(bytes.TrimSpace(file), []byte("\n")) {
		var it acphost.Item
		if uerr := json.Unmarshal(line, &it); uerr != nil {
			t.Fatal(uerr)
		}
		if it.Message != nil && it.Message.Role == "user" {
			continue
		}
		if bytes.Contains(line, []byte("markerwords")) || bytes.Contains(line, []byte("markerreason")) {
			t.Fatalf("an item other than the member's message holds the words or the reason: %s", line)
		}
		if tc := it.ToolCall; tc != nil && tc.Status == "failed" {
			said := toolText(tc)
			if said == "" || !codex && len(tc.Content) != 1 {
				t.Fatalf("failed call item = %s; want the server's error", line)
			}
			errs = append(errs, said)
		}
		if tc := it.ToolCall; tc != nil && tc.Status == "completed" && strings.Contains(toolText(tc), `"state":"refused"`) {
			kept++
		}
		if it.Screen != nil && it.Screen.State == protocol.PresentRefused {
			refusals = append(refusals, it.Screen.Refusal)
		}
	}
	if len(refusals) != 2 || refusals[0] != "scope.session_tree: needs scope.workspace" {
		t.Fatalf("refused chips = %q; want the field's and the widening's", refusals)
	}
	want := []string{"present: subject.workspace ws-missing not found", "present: v must be 1",
		"present: the key was used for another request; use a new key for a new request"}
	if !slices.Equal(errs, want) {
		t.Fatalf("failed calls carry %q; want %q", errs, want)
	}
	// The scripted agent sends a result on success only as Codex does.
	if wantKept := map[bool]int{false: 0, true: 3}[codex]; kept != wantKept {
		t.Fatalf("%d refused results kept; want %d", kept, wantKept)
	}
	page, err := e.srv.cfg.Services.Assistant.(*assistant.Service).History(a.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range page.Items {
		raw, _ := json.Marshal(it)
		if (it.Message == nil || it.Message.Role != "user") && (bytes.Contains(raw, []byte("markerwords")) || bytes.Contains(raw, []byte("markerreason"))) {
			t.Fatalf("history item holds the words or the reason: %s", raw)
		}
	}
}
