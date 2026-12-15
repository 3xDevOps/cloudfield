package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/preference"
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
	req := addWaitingRuleRequest(t, e, db, a.ID, waitingWords)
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

	var res protocol.RulesDismissResult
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesDismiss, params, &res); perr != nil {
		t.Fatal(perr)
	}
	if res.RequestID != req.ID || res.State != protocol.PresentDismissed {
		t.Fatalf("dismiss = %+v", res)
	}
	requireNoWords(t, db, a.ID, req.ID, protocol.PresentDismissed)
	requireWALWithout(t, dir)

	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesDismiss, params, &res); perr != nil || res.State != protocol.PresentDismissed {
		t.Fatalf("a second dismiss = %+v, %v; want it dismissed again", res, perr)
	}
	items := conversationItems(t, dir, a.ID)
	if len(items) != 2 {
		t.Fatalf("conversation = %+v; want a dismissed chip from each dismiss", items)
	}
	for _, it := range items {
		if it.Kind != acphost.KindScreen || it.Screen.RequestID != req.ID || it.Screen.State != protocol.PresentDismissed {
			t.Fatalf("item = %+v; want the request's dismissed chip", it)
		}
	}
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), waitingWords) || strings.Contains(string(raw), waitingReason) {
			t.Fatalf("conversation item holds the words or reason: %s", raw)
		}
	}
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
	req := addWaitingRuleRequest(t, e, db, a.ID, "k1")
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
	items := conversationItems(t, dir, a.ID)
	if len(items) != 1 || items[0].Kind != acphost.KindScreen || items[0].Screen.RequestID != req.ID ||
		items[0].Screen.State != protocol.PresentClosed || items[0].Screen.Rule != nil {
		t.Fatalf("conversation = %+v; want only the waiting request's chip closed", items)
	}
	if got, err := db.PresentRequest(t.Context(), a.ID, saved.ID); err != nil || got.State != protocol.PresentShown || !strings.Contains(got.Body, rule.ID) {
		t.Fatalf("saved request = %+v, %v; want it shown, naming its rule", got, err)
	}
	if got, err := db.PresentRequest(t.Context(), b.ID, other.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
		t.Fatalf("member-b's request = %+v, %v; want it still waiting", got, err)
	}
}
