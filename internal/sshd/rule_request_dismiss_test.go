package sshd

import (
	"encoding/json"
	"fmt"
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
func ruleRequestEnv(t *testing.T) (e *testEnv, db *store.DB, dir string) {
	t.Helper()
	dir = t.TempDir()
	e = newTestEnv(t, func(c *Config) {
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
	req := addWaitingRuleRequest(t, e, db, a.ID, "k1")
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

	items := conversationItems(t, dir, a.ID)
	if len(items) != 1 || items[0].Kind != acphost.KindScreen || items[0].Screen.RequestID != req.ID ||
		items[0].Screen.State != protocol.PresentDismissed {
		t.Fatalf("conversation = %+v; want one dismissed chip", items)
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

	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesDismiss, params, nil); perr == nil || perr.Message != notFound {
		t.Fatalf("a second dismiss = %v; want %q", perr, notFound)
	}
	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodMemberRulesAdd,
		protocol.RulesAddParams{RequestID: req.ID, PayloadHash: req.PayloadHash}, nil); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("Save rule after dismiss = %v; want not found", perr)
	}
}

// Forget of any of the member's entries also clears the words and reason
// of every rule request of theirs still waiting for Save rule, and closes
// its chip; another member's request keeps waiting.
func TestForgetClearsUnsavedRuleRequests(t *testing.T) {
	t.Parallel()
	e, db, dir := ruleRequestEnv(t)
	_, a := addMember(t, e, "member-a", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "member-b", domain.RoleCollaborator, false)
	req := addWaitingRuleRequest(t, e, db, a.ID, "k1")
	other := addWaitingRuleRequest(t, e, db, b.ID, "k1")
	asA := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, asA, "lessons/checkout-page.md", "the checkout page has its own tests")

	if perr := asA(protocol.MethodAssistantMemoryForget,
		protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: entry.Version, Confirm: true}, nil); perr != nil {
		t.Fatal(perr)
	}
	requireNoWords(t, db, a.ID, req.ID, protocol.PresentClosed)
	items := conversationItems(t, dir, a.ID)
	if len(items) == 0 {
		t.Fatal("no chip was replaced")
	}
	last := items[len(items)-1]
	if last.Kind != acphost.KindScreen || last.Screen.RequestID != req.ID || last.Screen.State != protocol.PresentClosed || last.Screen.Rule != nil {
		t.Fatalf("last item = %+v; want the request's chip closed", last)
	}
	if got, err := db.PresentRequest(t.Context(), b.ID, other.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
		t.Fatalf("member-b's request = %+v, %v; want it still waiting", got, err)
	}
}
