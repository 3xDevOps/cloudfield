package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var memoryMethods = []string{
	protocol.MethodAssistantMemoryList, protocol.MethodAssistantMemoryRead, protocol.MethodAssistantMemoryHistory,
	protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryShare,
	protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryQuarantineDrop,
	protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryReview,
}

func newAssistantMemoryEnv(t *testing.T, on bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) {
		db, ok := testDBOK(c.Store)
		if !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = on
		db.SetAssistantMemory(on)
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
	})
}

// memoryCaller calls as member from device; "" is a call with no device.
func memoryCaller(t *testing.T, e *testEnv, member domain.MemberID, device domain.DeviceID) func(method string, params, out any) *protocol.Error {
	return func(method string, params, out any) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: device})
		res, perr := e.srv.dispatch(ctx, member, method, raw)
		if perr == nil && out != nil {
			if err := json.Unmarshal(res, out); err != nil {
				t.Fatal(err)
			}
		}
		return perr
	}
}

func addEntry(t *testing.T, call func(string, any, any) *protocol.Error, path, body string) protocol.AssistantMemoryEntry {
	t.Helper()
	var res protocol.AssistantMemoryEntryResult
	if perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{Path: path, Body: body}, &res); perr != nil {
		t.Fatalf("add %s: %v", path, perr)
	}
	return res.Entry
}

func TestTeamShareUsesCurrentDevice(t *testing.T) {
	e := newAssistantMemoryEnv(t, true)
	ctx := t.Context()
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	dev := previewDevice(t, e, e.member.ID)
	call := memoryCaller(t, e, e.member.ID, dev)
	add := protocol.AssistantMemoryEditParams{Path: "context/queue.md", Body: "Queue", WorkspaceID: string(e.ws.ID)}
	var added protocol.AssistantMemoryEntryResult
	if perr := call(protocol.MethodAssistantMemoryEdit, add, &added); perr != nil {
		t.Fatal(perr)
	}
	if err := e.db.TouchDevice(ctx, dev, time.Now().Add(-deviceLease-time.Minute)); err != nil {
		t.Fatal(err)
	}
	share := protocol.AssistantMemoryShareParams{ID: added.Entry.ID, ExpectedVersion: added.Entry.Version, Share: "shareable"}
	raw, err := json.Marshal(share)
	if err != nil {
		t.Fatal(err)
	}
	direct := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, device: dev, direct: true})
	var receipt protocol.AssistantMemoryEntryResult
	res, perr := e.srv.dispatch(direct, e.member.ID, protocol.MethodAssistantMemoryShare, raw)
	if perr != nil || json.Unmarshal(res, &receipt) != nil || receipt.Entry.Share != "shareable" || receipt.Refresh {
		t.Fatalf("personal choice = %+v, %v", receipt, perr)
	}
	if err := e.db.EnableAssistantTeam(ctx); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.PeerPreview = func(context.Context, peer.Device, domain.WorkspaceID, string, int) (*protocol.PeerPreviewQuote, error) {
		t.Fatal("share should not request a preview")
		return nil, nil
	}
	current, err := e.db.GetMemoryEntry(ctx, e.member.ID, added.Entry.ID, memstore.AudiencePage)
	if err != nil || current.Share != memstore.ShareMine || current.Version != receipt.Entry.Version {
		t.Fatalf("Team choice = %+v, %v", current, err)
	}
	share.ExpectedVersion = current.Version
	raw, err = json.Marshal(share)
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.dispatch(direct, e.member.ID, protocol.MethodAssistantMemoryShare, raw); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("direct share = %v", perr)
	}
	if perr := call(protocol.MethodAssistantMemoryShare, share, nil); perr != nil {
		t.Fatal(perr)
	}
}

func TestMemoryMethodsAdminReadsOnlyOwn(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	_, admin := addMember(t, e, "Admin", domain.RoleSuperAdmin, false)
	asA := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, asA, "lessons/flaky-ci.md", "retry the release job once")
	asAdmin := memoryCaller(t, e, admin.ID, "dev-admin")
	own := addEntry(t, asAdmin, "lessons/admin-own.md", "the admin's own note")

	var list protocol.AssistantMemoryListResult
	if perr := asAdmin(protocol.MethodAssistantMemoryList, protocol.AssistantMemoryListParams{Folder: "lessons"}, &list); perr != nil ||
		len(list.Entries) != 1 || list.Entries[0].ID != own.ID {
		t.Fatalf("the admin lists %+v, %v; want only their own", list.Entries, perr)
	}
	if perr := asAdmin(protocol.MethodAssistantMemoryList, protocol.AssistantMemoryListParams{}, &list); perr != nil || list.Limits.Active != 1 {
		t.Fatalf("the admin's counts = %+v, %v", list.Limits, perr)
	}
	var found protocol.AssistantMemorySearchResult
	if perr := asAdmin(protocol.MethodAssistantMemorySearch, protocol.AssistantMemorySearchParams{Query: "release"}, &found); perr != nil || len(found.Entries) != 0 {
		t.Fatalf("the admin's search = %+v, %v", found.Entries, perr)
	}
	byID := map[string]any{
		protocol.MethodAssistantMemoryRead:           protocol.AssistantMemoryEntryParams{ID: entry.ID},
		protocol.MethodAssistantMemoryHistory:        protocol.AssistantMemoryHistoryParams{ID: entry.ID},
		protocol.MethodAssistantMemoryEdit:           protocol.AssistantMemoryEditParams{ID: entry.ID, Body: "changed", ExpectedVersion: 1},
		protocol.MethodAssistantMemoryForget:         protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: 1},
		protocol.MethodAssistantMemoryShare:          protocol.AssistantMemoryShareParams{ID: entry.ID, Share: "mine", ExpectedVersion: 1},
		protocol.MethodAssistantMemoryQuarantineKeep: protocol.AssistantMemoryChangeParams{ID: entry.ID, ExpectedVersion: 1},
		protocol.MethodAssistantMemoryQuarantineDrop: protocol.AssistantMemoryChangeParams{ID: entry.ID, ExpectedVersion: 1},
		protocol.MethodAssistantMemoryReview:         protocol.AssistantMemoryReviewParams{ID: entry.ID, Action: "retire", ExpectedVersion: 1},
	}
	for method, params := range byID {
		perr := asAdmin(method, params, nil)
		if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != "entry "+entry.ID+" not found" {
			t.Errorf("%s by the admin on a's entry = %v, want not found", method, perr)
		}
	}
	if perr := asAdmin(protocol.MethodAssistantMemoryRead, protocol.AssistantMemoryEntryParams{Path: "lessons/flaky-ci.md"}, nil); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("the admin reads a's path: %v", perr)
	}
	var read protocol.AssistantMemoryReadResult
	if perr := asA(protocol.MethodAssistantMemoryRead, protocol.AssistantMemoryEntryParams{ID: entry.ID}, &read); perr != nil || read.Entry.Version != 1 || read.Entry.Body != entry.Body {
		t.Fatalf("a's entry after the admin's calls = %+v, %v", read.Entry, perr)
	}
}

func TestMemoryMethodsRefuseConnectorAndNoDevice(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	noDevice := memoryCaller(t, e, a.ID, "")
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: a.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for _, method := range memoryMethods {
		if perr := noDevice(method, map[string]any{"id": "mem-1"}, nil); perr == nil || perr.Code != protocol.CodeDenied ||
			perr.Message != "memory is changed only by you in the Cloudfield app or CLI on a signed-in device" {
			t.Errorf("%s with no device = %v", method, perr)
		}
		if _, perr := connector.Call(context.Background(), method, json.RawMessage(`{"id":"mem-1"}`)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector = %v, want denied", method, perr)
		}
		if _, ok := connectorMethodScopes[method]; ok {
			t.Errorf("%s has connector scopes", method)
		}
	}
}

// The memory methods take the same person as the rules methods: the
// member's own untagged tailnet node counts; an unmarked in-process call
// does not.
func TestMemoryMethodsTakeThePersonTheRulesMethodsTake(t *testing.T) {
	t.Parallel()
	who := &fakeWhoIs{}
	e := newTestEnv(t, func(c *Config) {
		db, ok := testDBOK(c.Store)
		if !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory, c.WhoIs = true, who
		db.SetAssistantMemory(true)
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
	})
	m := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	who.set(WhoIsIdentity{Login: "tina@example.com", NodeID: "nLaptop"}, nil)
	member, node, err := e.srv.TailnetNode(context.Background(), "100.64.0.7:41000")
	if err != nil || member.ID != m.ID {
		t.Fatalf("tailnet node = %+v, %v", member, err)
	}
	dash := e.srv.TailnetLocal(m.ID, node)
	raw, perr := dash.Call(t.Context(), protocol.MethodAssistantMemoryEdit, json.RawMessage(`{"path":"lessons/flaky-ci.md","body":"retry the release job once"}`))
	if perr != nil {
		t.Fatalf("add from the tailnet dashboard = %v", perr)
	}
	var added protocol.AssistantMemoryEntryResult
	if err = json.Unmarshal(raw, &added); err != nil {
		t.Fatal(err)
	}
	if _, perr = dash.Call(t.Context(), protocol.MethodAssistantMemoryList, json.RawMessage(`{"folder":"lessons"}`)); perr != nil {
		t.Fatalf("list from the tailnet dashboard = %v", perr)
	}
	forget := fmt.Sprintf(`{"id":%q,"expected_version":%d,"confirm":true}`, added.Entry.ID, added.Entry.Version)
	if _, perr = dash.Call(t.Context(), protocol.MethodAssistantMemoryForget, json.RawMessage(forget)); perr != nil {
		t.Fatalf("forget from the tailnet dashboard = %v", perr)
	}
	for name, l := range map[string]*Local{"Local": e.srv.Local(m.ID), "AssistantLocal": e.srv.AssistantLocal(m.ID)} {
		if _, perr = l.Call(t.Context(), protocol.MethodAssistantMemoryList, json.RawMessage(`{}`)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s = %v, want denied", name, perr)
		}
	}
}

func TestMemoryMethodsSwitchOff(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, false)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	for _, method := range memoryMethods {
		if perr := call(method, map[string]any{"path": "lessons/a.md", "body": "x"}, nil); perr == nil ||
			perr.Message != "the Assistant's memory is not switched on on this server" {
			t.Errorf("%s while off = %v", method, perr)
		}
	}
}

func TestMemoryPersonAddsEntry(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	got := addEntry(t, call, "procedures/release.md", "tag, then promote")
	if got.State != "active" || got.WrittenBy != "person" || got.Trust != protocol.ContextLevelPerson || got.Source != "settings" || !got.Confirmed {
		t.Fatalf("added = %+v", got)
	}
	for path, want := range map[string]string{
		"rules/ask-me.md":     "entries are added in lessons/",
		"decisions/x.md":      "entries are added in lessons/",
		"log/2026-12-01.md":   "log/ and team/ are shown, not stored",
		"team/ws-shop/x.md":   "log/ and team/ are shown, not stored",
		"lessons/Bad Name.md": "is not a memory path",
	} {
		perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{Path: path, Body: "x"}, nil)
		if perr == nil || !strings.Contains(perr.Message, want) {
			t.Errorf("add at %s = %v, want %q", path, perr, want)
		}
	}
}

func TestMemoryMethodsPathOrID(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, call, "context/shop.md", "the shop ships on Fridays")
	for _, params := range []protocol.AssistantMemoryEntryParams{{Path: "context/shop.md"}, {ID: entry.ID}} {
		var read protocol.AssistantMemoryReadResult
		if perr := call(protocol.MethodAssistantMemoryRead, params, &read); perr != nil || read.Entry.ID != entry.ID ||
			!strings.HasPrefix(read.Markdown, "---\nid: "+entry.ID+"\npath: context/shop.md\n") {
			t.Fatalf("read %+v = %+v, %v", params, read, perr)
		}
	}
	if perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{Path: "context/shop.md", Body: "x", ExpectedVersion: 1}, nil); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("a change by path = %v, want refused", perr)
	}
	if perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{ID: entry.ID, Body: "x", ExpectedVersion: 2}, nil); perr == nil ||
		perr.Code != protocol.CodeConflict || perr.Message != "entry "+entry.ID+" changed since you saw it, so nothing was changed; reload it" {
		t.Fatalf("a stale change = %v", perr)
	}
}

func TestMemoryHistoryPatch(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, call, "procedures/release.md", "tag\npromote\n")
	if perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{ID: entry.ID, Body: "tag\nwait for CI\npromote\n", ExpectedVersion: 1}, nil); perr != nil {
		t.Fatal(perr)
	}
	var h protocol.AssistantMemoryHistoryResult
	if perr := call(protocol.MethodAssistantMemoryHistory, protocol.AssistantMemoryHistoryParams{ID: entry.ID, From: 1, To: 2}, &h); perr != nil {
		t.Fatal(perr)
	}
	if len(h.Versions) != 2 || !strings.HasPrefix(h.Patch, "diff --git a/procedures/release.md b/procedures/release.md\n") || !strings.Contains(h.Patch, "+wait for CI") {
		t.Fatalf("history = %+v", h)
	}
}

func TestMemoryForgetThroughThePage(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, call, "lessons/flaky-ci.md", "retry the release job once")
	var res protocol.AssistantMemoryForgetResult
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: 1}, &res); perr != nil ||
		res.Preview == nil || res.Preview.Entries != 1 || res.Preview.Versions != 1 {
		t.Fatalf("preview = %+v, %v", res, perr)
	}
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: 1, Confirm: true}, &res); perr != nil ||
		len(res.Forgotten) != 1 {
		t.Fatalf("forget = %+v, %v", res, perr)
	}
	var found protocol.AssistantMemorySearchResult
	if perr := call(protocol.MethodAssistantMemorySearch, protocol.AssistantMemorySearchParams{Query: "release"}, &found); perr != nil || len(found.Entries) != 0 {
		t.Fatalf("search after forget = %+v, %v", found.Entries, perr)
	}
}

func TestMemoryForgetRewritesFilesAfterCommit(t *testing.T) {
	t.Parallel()
	type rewrite struct {
		member domain.MemberID
		left   int
	}
	var rewrites []rewrite
	e := newTestEnv(t, func(c *Config) {
		db, ok := testDBOK(c.Store)
		if !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		db.SetAssistantMemory(true)
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
		c.RewriteMemoryFiles = func(ctx context.Context, member domain.MemberID) error {
			found, err := db.SearchAssistantMemory(ctx, member, memstore.Search{Query: "release", Audience: memstore.AudiencePage})
			if err != nil {
				return err
			}
			rewrites = append(rewrites, rewrite{member, len(found)})
			return nil
		}
	})
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	entry := addEntry(t, call, "lessons/flaky-ci.md", "retry the release job once")
	var res protocol.AssistantMemoryForgetResult
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: 1}, &res); perr != nil {
		t.Fatal(perr)
	}
	if len(rewrites) != 0 {
		t.Fatalf("a preview rewrote the files: %+v", rewrites)
	}
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: 1, Confirm: true}, &res); perr != nil {
		t.Fatal(perr)
	}
	if len(rewrites) != 1 || rewrites[0].member != a.ID || rewrites[0].left != 0 {
		t.Fatalf("rewrites = %+v; want one for the member, after the entry is gone", rewrites)
	}
}

func TestMemorySearchPagesByCursor(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	for i := range 25 {
		addEntry(t, call, fmt.Sprintf("lessons/deploy-%02d.md", i), "deploy step")
	}
	seen := map[string]bool{}
	var page protocol.AssistantMemorySearchResult
	if perr := call(protocol.MethodAssistantMemorySearch, protocol.AssistantMemorySearchParams{Query: "deploy"}, &page); perr != nil ||
		len(page.Entries) != 20 || page.Cursor != "20" {
		t.Fatalf("first page = %d entries, cursor %q, %v", len(page.Entries), page.Cursor, perr)
	}
	for _, en := range page.Entries {
		seen[en.ID] = true
	}
	var next protocol.AssistantMemorySearchResult
	if perr := call(protocol.MethodAssistantMemorySearch, protocol.AssistantMemorySearchParams{Query: "deploy", Cursor: page.Cursor}, &next); perr != nil ||
		len(next.Entries) != 5 || next.Cursor != "" {
		t.Fatalf("second page = %d entries, cursor %q, %v", len(next.Entries), next.Cursor, perr)
	}
	for _, en := range next.Entries {
		if seen[en.ID] {
			t.Fatalf("%s is on both pages", en.Path)
		}
	}
	if perr := call(protocol.MethodAssistantMemorySearch, protocol.AssistantMemorySearchParams{Query: "deploy", Cursor: "x"}, nil); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("a bad cursor = %v", perr)
	}
}

func TestMemoryForgetRuleWordsWhileSwitchedOff(t *testing.T) {
	t.Parallel()
	e := newAssistantMemoryEnv(t, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	db, _ := testDBOK(e.srv.cfg.Store)
	pref := &store.Preference{MemberID: a.ID, Text: "Ask me before migrations", Enabled: true, Source: "settings"}
	if err := db.AddPreference(t.Context(), pref); err != nil {
		t.Fatal(err)
	}
	call := memoryCaller(t, e, a.ID, "dev-a")
	lesson := addEntry(t, call, "lessons/flaky-ci.md", "retry once")
	rule, err := db.GetMemoryEntry(t.Context(), a.ID, pref.ID, memstore.AudiencePage)
	if err != nil || rule.Kind != memstore.KindRule {
		t.Fatalf("the preference's rule entry = %+v, %v", rule, err)
	}
	e.srv.cfg.AssistantMemory = false
	db.SetAssistantMemory(false)
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: lesson.ID, ExpectedVersion: 1, Confirm: true}, nil); perr == nil ||
		perr.Message != memstore.ErrSwitchOff.Error() {
		t.Fatalf("forget of a lesson while off = %v", perr)
	}
	var res protocol.AssistantMemoryForgetResult
	if perr := call(protocol.MethodAssistantMemoryForget, protocol.AssistantMemoryForgetParams{ID: rule.ID, ExpectedVersion: rule.Version, Confirm: true}, &res); perr != nil ||
		len(res.Forgotten) != 1 {
		t.Fatalf("forget of a rule's words while off = %+v, %v", res, perr)
	}
	if prefs, _ := db.ListPreferences(t.Context(), a.ID); len(prefs) != 0 {
		t.Fatalf("preferences after the forget = %+v", prefs)
	}
}

func TestAssistantMemorySwitchListsTheFeature(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		e := newAssistantMemoryEnv(t, on)
		var info protocol.ServerInfoResult
		if err := controlClient(t, e).Call(protocol.MethodServerInfo, nil, &info); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(info.Features, protocol.FeatureAssistantMemory); got != on {
			t.Fatalf("switch %t: server.info lists assistant-memory %t", on, got)
		}
	}
}
