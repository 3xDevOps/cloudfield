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

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/mcpbridge"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/present"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
		Prompt: acphost.UserMessage{Turn: 1, MessageID: "msg-1", Text: c.prompt}, HavePrompt: true}, params)
	if perr != nil {
		return nil, perr
	}
	c.got <- res
	raw, _ := json.Marshal(res)
	return raw, nil
}

// presentWaitingRule has the member's Assistant raise a rule request that
// waits for Save rule: the scripted agent calls aether_present through the
// real assistant bridge and tool socket, and the conversation log records
// the member's prompt, the tool call and the chip.
func presentWaitingRule(t *testing.T, e *testEnv, db *store.DB, dir string, member domain.MemberID) store.PresentRequest {
	t.Helper()
	input, err := json.Marshal(map[string]any{"v": 1, "kind": "rule", "key": waitingWords, "subject": map[string]string{"workspace": string(e.ws.ID)},
		"reason": waitingReason, "body": map[string]any{"words": waitingWords, "scope": map[string]string{}}})
	if err != nil {
		t.Fatal(err)
	}
	prompt := "call aether_present " + string(input)
	var sess *acphost.Session
	svc := e.srv.cfg.Services.Assistant.(*assistant.Service)
	caller := presentCaller{next: e.srv.AssistantLocal(member), member: member, prompt: prompt, got: make(chan protocol.PresentResult, 1),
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
	fix.Assistant = true
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	go acpmock.New(fix).Serve(agentIn, agentOut)
	if err = os.MkdirAll(filepath.Join(dir, string(member)), 0o700); err != nil {
		t.Fatal(err)
	}
	sess, err = acphost.Start(t.Context(), hostIn, hostOut, acphost.Config{LogPath: filepath.Join(dir, string(member), "items.jsonl"), Cwd: "/", Logger: slog.Default(),
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "aether", Command: os.Args[0], Args: []string{"mcp", "--assistant", "--memory", "--socket", socket},
			Env: []acp.EnvVariable{{Name: bridgeEnv, Value: "1"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sess.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(prompt)}, false, nil); err != nil {
		t.Fatal(err)
	}
	var res protocol.PresentResult
	select {
	case res = <-caller.got:
	case <-time.After(30 * time.Second):
		b, _ := os.ReadFile(filepath.Join(dir, string(member), "items.jsonl"))
		t.Fatalf("the agent's aether_present call never reached the tool socket: %s", b)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, ended := sess.TurnStop(sess.Turn()); ended {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent's turn never ended")
		}
	}
	_ = sess.Close()
	_ = agentOut.Close()
	_ = agentIn.Close()
	<-sess.Done()
	if res.State != protocol.PresentParked {
		t.Fatalf("present = %+v; want it waiting", res)
	}
	req, err := db.PresentRequest(t.Context(), member, res.RequestID)
	if err != nil || req.Reason != waitingReason {
		t.Fatalf("stored request = %+v, %v", req, err)
	}
	return req
}

// requireChipsWithoutWords fails unless the member's conversation holds
// the request's chips in states and the agent's aether_present call, and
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
		if tc := it.ToolCall; tc != nil && strings.HasSuffix(tc.ToolName, "aether_present") {
			calls++
			if string(tc.RawInput) != `{"kind":"rule","v":1}` {
				t.Fatalf("aether_present input = %s; want only its kind and version", tc.RawInput)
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
		t.Fatalf("chips = %v and %d aether_present items; want %v and the call", got, calls, states)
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
// or the reason. The test env keeps the store as aether.db in another
// directory of this test's own temporary parent.
func requireWALWithout(t *testing.T, dir string) {
	t.Helper()
	dbs, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "*", "aether.db"))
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
	e, db, dir := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "member-b", domain.RoleCollaborator, false)
	req := presentWaitingRule(t, e, db, dir, a.ID)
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
	req := presentWaitingRule(t, e, db, dir, a.ID)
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
