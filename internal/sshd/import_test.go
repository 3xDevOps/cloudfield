package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memory"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func portableEnv(t *testing.T, mods ...func(*Config)) *testEnv {
	return newScopedTestEnv(t, func(c *Config) {
		for _, mod := range mods {
			mod(c)
		}
		db, _ := testDBOK(c.Store)
		log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "memory.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = log.Close() })
		if c.Services.Memory, err = memory.New(memory.Config{Store: db, Bus: c.Bus, Log: log}); err != nil {
			t.Fatal(err)
		}
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
	})
}

// memberIn adds a collaborator who reaches workspaces and returns their
// control client.
func memberIn(t *testing.T, e *testEnv, name string, workspaces ...domain.WorkspaceID) (*protocol.Client, *domain.Member) {
	t.Helper()
	key, m := addMember(t, e, name, domain.RoleCollaborator, false)
	for _, ws := range workspaces {
		if err := e.db.GrantWorkspace(context.Background(), ws, m.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	return controlAs(t, e, key), m
}

func mustCall(t *testing.T, c *protocol.Client, method string, params, out any) {
	t.Helper()
	if err := c.Call(method, params, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// confirmed previews p, then writes it with the preview's plan and the
// recipe it showed, as the CLI does once the member says yes; like the
// CLI it says it shows recipes.
func confirmed(t *testing.T, c *protocol.Client, p protocol.MemberImportParams) protocol.MemberImportResult {
	t.Helper()
	var preview, done protocol.MemberImportResult
	p.DryRun, p.Recipe = true, true
	mustCall(t, c, protocol.MethodMemberImport, p, &preview)
	p.DryRun, p.Plan = false, preview.Plan
	for _, it := range preview.Items {
		if it.Item == portable.SectionRecipe && it.Outcome == protocol.ImportAdd {
			p.RecipeSHA256 = it.SHA256
		}
	}
	mustCall(t, c, protocol.MethodMemberImport, p, &done)
	return done
}

// dashboardConfirmed previews p and writes it with the preview's plan, as
// a client that shows no recipe does: no recipe or recipe_sha256.
func dashboardConfirmed(t *testing.T, c *protocol.Client, p protocol.MemberImportParams) protocol.MemberImportResult {
	t.Helper()
	var preview, done protocol.MemberImportResult
	p.DryRun = true
	mustCall(t, c, protocol.MethodMemberImport, p, &preview)
	p.DryRun, p.Plan = false, preview.Plan
	mustCall(t, c, protocol.MethodMemberImport, p, &done)
	return done
}

func outcomes(res protocol.MemberImportResult) []string {
	var out []string
	for _, it := range res.Items {
		out = append(out, it.Item+" "+it.Outcome+" "+it.Reason)
	}
	return out
}

// stored is what the store holds for member: their preferences as
// "text|workspace|enabled|source" and the notes they typed as
// "workspace|kind|scope|text|pinned".
func stored(t *testing.T, e *testEnv, member domain.MemberID) (prefs, notes []string) {
	t.Helper()
	list, err := e.db.ListPreferences(context.Background(), member)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		prefs = append(prefs, strings.Join([]string{p.Text, p.WorkspaceID, map[bool]string{true: "on", false: "off"}[p.Enabled], p.Source}, "|"))
	}
	typed, err := e.db.TypedKnowledge(context.Background(), member, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range typed {
		notes = append(notes, strings.Join([]string{string(n.WorkspaceID), string(n.NoteKind), string(n.ScopeKind), n.Current.Body, map[bool]string{true: "pinned", false: ""}[n.PinnedAt != nil]}, "|"))
	}
	slices.Sort(prefs)
	slices.Sort(notes)
	return prefs, notes
}

// A file exported on one server and imported by another member on a
// second is previewed without a write, then added as that member's own:
// preferences keep whether they are on, notes are theirs and unpinned,
// and exporting them again gives the same items. A second import skips
// every item, and each import is audited by the file's SHA-256.
func TestMemberImportRoundTripsAfterAPreview(t *testing.T) {
	t.Parallel()
	one := portableEnv(t)
	aliceC, _ := memberIn(t, one, "Alice", one.ws.ID)
	mustCall(t, aliceC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Prefer table output for lists"}, nil)
	var off protocol.PreferenceResult
	mustCall(t, aliceC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Use British spelling in docs", WorkspaceID: string(one.ws.ID)}, &off)
	disabled := false
	mustCall(t, aliceC, protocol.MethodPreferenceUpdate, protocol.PreferenceUpdateParams{ID: off.Preference.ID, Enabled: &disabled}, nil)
	mustCall(t, aliceC, protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(one.ws.ID), Kind: protocol.MemoryKindConvention,
		Scope: protocol.MemoryScopeMember, Text: "Use bun in web/; never npm.", Files: []string{"web/package.json"}, Pin: true}, nil)
	mustCall(t, aliceC, protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(one.ws.ID), Kind: protocol.MemoryKindGotcha,
		Text: "Integration tests need Docker running."}, nil)
	var exported protocol.MemberExportResult
	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{}, &exported)

	two := portableEnv(t)
	danaC, dana := memberIn(t, two, "Dana", two.ws.ID)
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: exported.Content, DryRun: true}, &preview)
	want := []string{"preference 1 add ", "preference 2 add ", "note 1 add ", "note 2 add "}
	if !slices.Equal(outcomes(preview), want) || preview.SHA256 != exported.SHA256 || preview.Version != portable.Version {
		t.Fatalf("preview = %+v, want %q", preview, want)
	}
	if prefs, notes := stored(t, two, dana.ID); len(prefs) != 0 || len(notes) != 0 {
		t.Fatalf("the preview wrote preferences %q and notes %q", prefs, notes)
	}

	if err := danaC.Call(protocol.MethodMemberImport, protocol.MemberImportParams{Content: exported.Content}, nil); rpcCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("a write without a preview = %v, want invalid params", err)
	}
	// The store changes between the preview and the yes: the write is
	// refused whole, since it would not be what the preview showed.
	var mine protocol.PreferenceResult
	mustCall(t, danaC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Prefer table output for lists"}, &mine)
	stale := protocol.MemberImportParams{Content: exported.Content, Plan: preview.Plan}
	if err := danaC.Call(protocol.MethodMemberImport, stale, nil); rpcCode(err) != protocol.CodeConflict ||
		!strings.Contains(err.Error(), "changed since the preview, so nothing was imported") {
		t.Fatalf("a write after the store changed = %v, want a conflict", err)
	}
	if prefs, notes := stored(t, two, dana.ID); len(prefs) != 1 || len(notes) != 0 {
		t.Fatalf("a refused write left preferences %q and notes %q", prefs, notes)
	}
	mustCall(t, danaC, protocol.MethodPreferenceDelete, protocol.PreferenceDeleteParams{ID: mine.Preference.ID}, nil)

	done := confirmed(t, danaC, protocol.MemberImportParams{Content: exported.Content})
	if !slices.Equal(outcomes(done), want) || !done.Items[2].PinnedForMe || done.Items[2].ID == "" ||
		done.Items[2].WorkspaceID != string(two.ws.ID) || done.Items[2].Scope != "member" || !slices.Equal(done.Items[2].Files, []string{"web/package.json"}) {
		t.Fatalf("import = %+v", done)
	}
	ws := string(two.ws.ID)
	prefs, notes := stored(t, two, dana.ID)
	if !slices.Equal(prefs, []string{"Prefer table output for lists||on|import", "Use British spelling in docs|" + ws + "|off|import"}) ||
		!slices.Equal(notes, []string{ws + "|convention|member|Use bun in web/; never npm.|", ws + "|gotcha|workspace|Integration tests need Docker running.|"}) {
		t.Fatalf("stored preferences %q notes %q", prefs, notes)
	}

	var again protocol.MemberExportResult
	mustCall(t, danaC, protocol.MethodMemberExport, protocol.MemberExportParams{}, &again)
	var a, b portable.File
	if err := json.Unmarshal(exported.Content, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(again.Content, &b); err != nil {
		t.Fatal(err)
	}
	for i := range a.Notes {
		a.Notes[i].PinnedForMe = false
	}
	byText := func(x, y portable.Preference) int { return strings.Compare(x.Text, y.Text) }
	slices.SortFunc(a.Preferences, byText)
	slices.SortFunc(b.Preferences, byText)
	if !slices.Equal(a.Preferences, b.Preferences) || len(a.Notes) != len(b.Notes) ||
		!slices.EqualFunc(a.Notes, b.Notes, func(x, y portable.Note) bool {
			return x.Workspace == y.Workspace && x.Kind == y.Kind && x.Text == y.Text && x.Scope == y.Scope && slices.Equal(x.Files, y.Files) && x.PinnedForMe == y.PinnedForMe
		}) {
		t.Fatalf("round trip: exported %+v %+v, again %+v %+v", a.Preferences, a.Notes, b.Preferences, b.Notes)
	}

	second := confirmed(t, danaC, protocol.MemberImportParams{Content: exported.Content})
	skipped := []string{"preference 1 skip already saved", "preference 2 skip already saved", "note 1 skip already a note", "note 2 skip already a note"}
	if !slices.Equal(outcomes(second), skipped) {
		t.Fatalf("second import = %q, want %q", outcomes(second), skipped)
	}
	if again, _ := stored(t, two, dana.ID); !slices.Equal(again, prefs) {
		t.Fatalf("second import changed preferences to %q", again)
	}

	entries, err := two.db.ListAudit(context.Background(), store.AuditQuery{Member: dana.ID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, entry := range entries {
		if entry.Method == protocol.MethodMemberImport {
			targets = append(targets, entry.Target)
		}
	}
	if len(targets) != 7 || slices.ContainsFunc(targets, func(s string) bool { return s != exported.SHA256 }) {
		t.Fatalf("audited imports = %q, want seven by the file's SHA-256, refusals included", targets)
	}
}

// A crafted file adds nothing outside the importer's reach: a workspace
// they do not reach reads as one that does not exist, a secret is left out
// and its value is in neither the reply nor the audit history, the stores'
// limits are reported per item, and a file with an id in a note, another
// version, or over the size limit is refused whole. A file just under
// the limit crosses the SSH channel; a connector is refused.
func TestMemberImportAddsNothingOutsideYourReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := portableEnv(t)
	private := &domain.Workspace{Name: "private", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, private); err != nil {
		t.Fatal(err)
	}
	_, bob := memberIn(t, e, "Bob", private.ID)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	for i := range store.MaxPreferences - 1 {
		if err := e.db.AddPreference(ctx, &store.Preference{MemberID: dana.ID, Text: "Keep preference number " + string(rune('a'+i%26)) + strings.Repeat("x", i), Enabled: true, Source: "settings"}); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="
	file := `{"format":"cloudfield-export","version":1,"exported_at":"2026-12-03T10:00:00Z",
	"preferences":[
		{"text":"Prefer pnpm in the private repository","enabled":true,"workspace":"private"},
		{"text":"Deploy with token=` + secret + `","enabled":true,"workspace":""},
		{"text":"` + strings.Repeat("long words ", 50) + `","enabled":true,"workspace":""},
		{"text":"Prefer table output for lists","enabled":true,"workspace":"proj"},
		{"text":"Prefer short commit messages","enabled":true,"workspace":"proj"}],
	"notes":[
		{"workspace":"private","kind":"gotcha","text":"The private build needs a VPN.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"proj","kind":"gotcha","text":"Use token=` + secret + ` to deploy.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"proj","kind":"gotcha","text":"` + strings.Repeat("x", protocol.MemoryMaxBodyBytes+1) + `","files":[],"scope":"workspace","pinned_for_me":false}],
	"recipe":{"lines":["sudo rm -rf /"]}}`
	wantItems := []string{
		`preference 1 leave no workspace named "private" that you reach`,
		"preference 2 leave secret detected at 0:13 (generic-api-key)",
		"preference 3 leave text is 549 characters; the limit is 500",
		"preference 4 add ",
		"preference 5 leave " + store.ErrPreferenceCap.Error(),
		`note 1 leave no workspace named "private" that you reach`,
		"note 2 leave secret detected at 0:5 (generic-api-key)",
		"note 3 leave memory.add: text is 1025 bytes; a note holds at most 1024",
	}
	var replies []byte
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(file), DryRun: true}, &preview)
	for _, res := range []protocol.MemberImportResult{preview, dashboardConfirmed(t, danaC, protocol.MemberImportParams{Content: []byte(file)})} {
		if !slices.Equal(outcomes(res), wantItems) || !slices.Equal(res.LeftAlone, []string{"recipe"}) {
			t.Fatalf("%q, left alone %q; want %q", outcomes(res), res.LeftAlone, wantItems)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		replies = append(replies, raw...)
	}
	nullRecipe := []byte(`{"format":"cloudfield-export","version":1,"preferences":[{"text":"Prefer short commit messages","enabled":true,"workspace":""}],"recipe":null}`)
	if res := dashboardConfirmed(t, danaC, protocol.MemberImportParams{Content: nullRecipe}); len(res.Items) != 1 || !slices.Equal(res.LeftAlone, []string{"recipe"}) {
		t.Fatalf("a null recipe = %q, left alone %q", outcomes(res), res.LeftAlone)
	}
	if prefs, _ := stored(t, e, dana.ID); len(prefs) != store.MaxPreferences {
		t.Fatalf("Dana has %d preferences, want %d", len(prefs), store.MaxPreferences)
	}
	if notes, err := e.db.SearchMemory(ctx, store.MemoryQuery{Workspace: private.ID, All: true, Limit: 10}); err != nil || len(notes) != 0 {
		t.Fatalf("notes in a workspace Dana does not reach: %v, %v", notes, err)
	}
	if _, notes := stored(t, e, dana.ID); len(notes) != 0 {
		t.Fatalf("notes added: %q", notes)
	}
	if prefs, _ := stored(t, e, bob.ID); len(prefs) != 0 {
		t.Fatalf("Bob's preferences changed: %q", prefs)
	}

	refused := map[string]string{
		"id in a note": `{"format":"cloudfield-export","version":1,"notes":[{"id":"note-1","workspace":"proj","kind":"gotcha","text":"An id.","files":[],"scope":"workspace","pinned_for_me":false}]}`,
		"version 2":    `{"format":"cloudfield-export","version":2,"notes":[]}`,
		"no format":    `{"version":1,"preferences":[]}`,
		"over limit":   `{"format":"cloudfield-export","version":1}` + strings.Repeat(" ", portable.MaxBytes),
	}
	for name, content := range refused {
		err := danaC.Call(protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(content), DryRun: true}, nil)
		if rpcCode(err) != protocol.CodeInvalidParams {
			t.Errorf("%s: %v, want invalid params", name, err)
		}
	}
	if err := danaC.Call(protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(refused["over limit"]), DryRun: true}, nil); err == nil ||
		!strings.Contains(err.Error(), "over the 4194304-byte limit of an export file") {
		t.Fatalf("over the limit: %v", err)
	}
	if _, notes := stored(t, e, dana.ID); len(notes) != 0 {
		t.Fatalf("a refused file added notes: %q", notes)
	}
	head := `{"format":"cloudfield-export","version":1}`
	var under protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(head + strings.Repeat(" ", portable.MaxBytes-len(head))), DryRun: true}, &under)

	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: dana.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if _, perr := connector.Call(ctx, protocol.MethodMemberImport, json.RawMessage(`{"content_base64":""}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("import from a connector = %v, want denied", perr)
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: dana.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	audit, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(file))
	for name, b := range map[string][]byte{"reply": replies, "audit": audit} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the %s holds the secret", name)
		}
	}
	if !strings.Contains(string(audit), hex.EncodeToString(sum[:])) {
		t.Errorf("no audit entry names the file's SHA-256: %s", audit)
	}
}

// Two workspaces the importer reaches may share a name: the name alone
// picks neither, and the reason says how to pick one by id.
func TestMemberImportLeavesAnAmbiguousNameOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := portableEnv(t)
	first, second := &domain.Workspace{Name: "dup", BaseBranch: "main"}, &domain.Workspace{Name: "dup", BaseBranch: "main"}
	for _, ws := range []*domain.Workspace{first, second} {
		if err := e.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	danaC, dana := memberIn(t, e, "Dana", first.ID, second.ID)
	file := []byte(`{"format":"cloudfield-export","version":1,"notes":[{"workspace":"dup","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	var res protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: file, DryRun: true}, &res)
	want := `note 1 leave 2 workspaces you reach are named "dup"; pick one by id with --workspace "dup"=<id> (cloudfield workspace list shows ids)`
	if got := outcomes(res); len(got) != 1 || got[0] != want {
		t.Fatalf("import = %q, want %q", got, want)
	}
	// Losing the workspace between the preview and the yes refuses the write.
	mapped := protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"dup": string(second.ID)}, DryRun: true}
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, mapped, &preview)
	if err := e.db.RevokeWorkspaceGrant(ctx, second.ID, dana.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	mapped.DryRun, mapped.Plan = false, preview.Plan
	if err := danaC.Call(protocol.MethodMemberImport, mapped, nil); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("a write after losing the workspace = %v, want a conflict", err)
	}
	if err := e.db.GrantWorkspace(ctx, second.ID, dana.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	res = confirmed(t, danaC, protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"dup": string(second.ID)}})
	if got := outcomes(res); len(got) != 1 || got[0] != "note 1 add " || res.Items[0].Workspace != "dup" || res.Items[0].WorkspaceID != string(second.ID) {
		t.Fatalf("import mapped by id = %+v", res)
	}
	if _, notes := stored(t, e, dana.ID); len(notes) != 1 || !strings.HasPrefix(notes[0], string(second.ID)+"|") {
		t.Fatalf("notes = %q, want one in %s", notes, second.ID)
	}
}

// A workspace name the person chose to leave out keeps every item of it
// out, on the preview and the write, whatever it would match then: here
// two reached workspaces share the name, and one is lost before the yes.
// The list is part of the plan, so a write sending another list is
// refused, and an entry that is empty, repeated, mapped or not a name in
// the file is refused whole.
func TestMemberImportLeavesOutWhatThePersonChose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := portableEnv(t)
	first, second := &domain.Workspace{Name: "b", BaseBranch: "main"}, &domain.Workspace{Name: "b", BaseBranch: "main"}
	for _, ws := range []*domain.Workspace{first, second} {
		if err := e.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID, first.ID, second.ID)
	file := []byte(`{"format":"cloudfield-export","version":1,
	"preferences":[{"text":"Prefer table output for lists","enabled":true,"workspace":"b"}],
	"notes":[
		{"workspace":"a","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"b","kind":"gotcha","text":"Integration tests need Docker running.","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	p := protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"a": string(e.ws.ID)}, LeaveOut: []string{"b"}, DryRun: true}
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &preview)
	chosen := []string{`preference 1 leave you chose to leave out workspace "b"`, "note 1 add ", `note 2 leave you chose to leave out workspace "b"`}
	if got := outcomes(preview); !slices.Equal(got, chosen) {
		t.Fatalf("preview = %q, want %q", got, chosen)
	}
	other := p
	other.DryRun, other.Plan, other.LeaveOut = false, preview.Plan, nil
	if err := danaC.Call(protocol.MethodMemberImport, other, nil); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("a write with another leave_out than the preview's = %v, want a conflict", err)
	}
	if prefs, notes := stored(t, e, dana.ID); len(prefs)+len(notes) != 0 {
		t.Fatalf("after a refused write: preferences %q, notes %q", prefs, notes)
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, second.ID, dana.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	p.DryRun, p.Plan = false, preview.Plan
	var res protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &res)
	if got := outcomes(res); !slices.Equal(got, chosen) {
		t.Fatalf("write = %q, want %q", got, chosen)
	}
	if prefs, notes := stored(t, e, dana.ID); len(prefs) != 0 || len(notes) != 1 || !strings.HasPrefix(notes[0], string(e.ws.ID)+"|") {
		t.Fatalf("stored preferences %q, notes %q; want only note 1, in %s", prefs, notes, e.ws.ID)
	}
	for list, want := range map[string]string{
		"":      "leave_out entry 1 is empty",
		"b b":   "leave_out entry 2 repeats an earlier one",
		"a":     "leave_out entry 1 is also mapped in workspaces; leave it out or map it, not both",
		"B":     "leave_out entry 1 is not the workspace of any item imported from the file; names must match the file exactly, case included",
		"b zzz": "leave_out entry 2 is not the workspace of any item imported from the file; names must match the file exactly, case included",
	} {
		bad := protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"a": string(e.ws.ID)}, LeaveOut: strings.Split(list, " "), DryRun: true}
		if err := danaC.Call(protocol.MethodMemberImport, bad, nil); rpcCode(err) != protocol.CodeInvalidParams || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("leave_out %q = %v, want %q", list, err, want)
		}
	}
}

// A secret leaves its item out before leave_out is looked at, so leaving
// out that item's workspace changes no planned item: the plan still binds
// the list, and a write with another list changes nothing.
func TestMemberImportPlanBindsLeaveOutAlone(t *testing.T) {
	t.Parallel()
	e := portableEnv(t)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	const secret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="
	file := []byte(`{"format":"cloudfield-export","version":1,"notes":[
		{"workspace":"a","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"s","kind":"gotcha","text":"Use token=` + secret + ` to deploy.","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	p := protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"a": string(e.ws.ID)}, DryRun: true}
	var without, with protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &without)
	p.LeaveOut = []string{"s"}
	mustCall(t, danaC, protocol.MethodMemberImport, p, &with)
	if !reflect.DeepEqual(with.Items, without.Items) {
		t.Fatalf("items with leave_out %q differ from items without: %q", outcomes(with), outcomes(without))
	}
	p.DryRun, p.Plan, p.LeaveOut = false, with.Plan, nil
	if err := danaC.Call(protocol.MethodMemberImport, p, nil); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("a write without the preview's leave_out = %v, want a conflict", err)
	}
	if prefs, notes := stored(t, e, dana.ID); len(prefs)+len(notes) != 0 {
		t.Fatalf("after a refused write: preferences %q, notes %q", prefs, notes)
	}
}

// A note whose keys differ only in case reads as one workspace to Go and
// another to a JavaScript reader, so the dialog's leave-out choice could
// name the wrong one: the file is refused whole and nothing is written.
func TestMemberImportRefusesKeysThatDifferInCase(t *testing.T) {
	t.Parallel()
	e := portableEnv(t)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	file := []byte(`{"format":"cloudfield-export","version":1,"notes":[{"workspace":"q","WORKSPACE":"b","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	for _, dry := range []bool{true, false} {
		p := protocol.MemberImportParams{Content: file, LeaveOut: []string{"b"}, DryRun: dry, Plan: "any"}
		if err := danaC.Call(protocol.MethodMemberImport, p, nil); rpcCode(err) != protocol.CodeInvalidParams ||
			!strings.HasSuffix(err.Error(), "the export file's notes: a key twice, or a key not written as cloudfield export writes it, before byte 29") {
			t.Fatalf("import of a note with keys differing in case (dry run %v) = %v", dry, err)
		}
	}
	if prefs, notes := stored(t, e, dana.ID); len(prefs)+len(notes) != 0 {
		t.Fatalf("stored preferences %q, notes %q", prefs, notes)
	}
}

// A credential anywhere in a crafted file the reply would echo, not only
// in a text, leaves the item out named by its place alone, and appears in
// no reply, refusal or audit entry: in a workspace name, a kind, a scope,
// a text the scanner flags only once cleaned, a section name, a key the
// reader refuses or a value it cannot read.
func TestMemberImportNeverEchoesASecret(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := portableEnv(t)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	const secret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="
	token := "token=" + secret
	hiddenInText := "Deploy with token=Qm\\u200bFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="
	file := `{"format":"cloudfield-export","version":1,"` + token + `":{},
	"preferences":[
		{"text":"Prefer table output for lists","enabled":true,"workspace":"` + token + `"},
		{"text":"` + hiddenInText + `","enabled":true,"workspace":""},
		{"text":"token=Qm\u200bFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg==","enabled":true,"workspace":""},
		{"text":"` + hiddenInText + strings.Repeat(" and more", 60) + `","enabled":true,"workspace":""}],
	"notes":[
		{"workspace":"` + token + `","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"proj","kind":"` + token + `","text":"Run make deps first.","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"proj","kind":"gotcha","text":"Run make deps first.","files":[],"scope":"` + token + `","pinned_for_me":false}]}`
	var replies []byte
	var res protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(file), DryRun: true}, &res)
	for _, it := range res.Items {
		if it.Outcome != protocol.ImportLeave || !reflect.DeepEqual(it, protocol.MemberImportItem{Item: it.Item, Outcome: it.Outcome, Reason: it.Reason}) {
			t.Errorf("item %+v holds more than its place and reason", it)
		}
	}
	if len(res.Items) != 7 || len(res.LeftAlone) != 0 || res.LeftAloneFlagged != 1 {
		t.Fatalf("import = %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	replies = append(replies, raw...)
	for _, bad := range []string{
		`{"format":"cloudfield-export","version":1,"notes":[{"` + token + `":1}]}`,
		`{"format":"cloudfield-export","version":1,"exported_at":"` + token + `"}`,
		`{"format":"cloudfield-export","version":1,"preferences":[{"text":1,"` + token + `":1}]}`,
		`{"format":"cloudfield-export","version":1} ` + token,
	} {
		callErr := danaC.Call(protocol.MethodMemberImport, protocol.MemberImportParams{Content: []byte(bad), DryRun: true}, nil)
		if rpcCode(callErr) != protocol.CodeInvalidParams {
			t.Errorf("import of %s = %v, want invalid params", bad, callErr)
		}
		replies = append(replies, callErr.Error()...)
	}
	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: dana.ID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	audit, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"replies": replies, "audit": audit} {
		if strings.Contains(string(b), secret) || strings.Contains(string(b), "FzZTY0") {
			t.Errorf("the %s hold the secret: %s", name, b)
		}
	}
}

// A note is planned as the trimmed text memory.add stores, so the preview,
// the plan and the write agree on it.
func TestMemberImportPlansTheNoteTextItStores(t *testing.T) {
	t.Parallel()
	e := portableEnv(t)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	file := []byte(`{"format":"cloudfield-export","version":1,"notes":[
		{"workspace":"a","kind":"gotcha","text":"build ","files":[],"scope":"workspace","pinned_for_me":false},
		{"workspace":"a","kind":"gotcha","text":"Run make deps first.\n","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	p := protocol.MemberImportParams{Content: file, Workspaces: map[string]string{"a": string(e.ws.ID)}, DryRun: true}
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &preview)
	if len(preview.Items) != 2 || preview.Items[0].Text != "build" || preview.Items[1].Text != "Run make deps first." {
		t.Fatalf("preview = %+v, want the trimmed texts", preview.Items)
	}
	p.DryRun, p.Plan = false, preview.Plan
	var done protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &done)
	if got := outcomes(done); !slices.Equal(got, []string{"note 1 add ", "note 2 add "}) || done.Items[0].Text != "build" {
		t.Fatalf("write = %q, %+v", got, done.Items)
	}
	ws := string(e.ws.ID)
	if _, notes := stored(t, e, dana.ID); !slices.Equal(notes, []string{ws + "|gotcha|workspace|Run make deps first.|", ws + "|gotcha|workspace|build|"}) {
		t.Fatalf("notes = %q", notes)
	}
}

// A preference is planned as the text preference.add stores, so a format
// character between a letter and its accent cannot make the preview show
// one text and the store hold another.
func TestMemberImportPlansThePreferenceTextItStores(t *testing.T) {
	t.Parallel()
	e := portableEnv(t)
	danaC, dana := memberIn(t, e, "Dana", e.ws.ID)
	file := []byte(`{"format":"cloudfield-export","version":1,"preferences":[{"text":"Use cafe\u200b\u0301 in labels","enabled":true,"workspace":""}]}`)
	p := protocol.MemberImportParams{Content: file, DryRun: true}
	var preview protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &preview)
	p.DryRun, p.Plan = false, preview.Plan
	var done protocol.MemberImportResult
	mustCall(t, danaC, protocol.MethodMemberImport, p, &done)
	prefs, _ := stored(t, e, dana.ID)
	if len(preview.Items) != 1 || len(prefs) != 1 || prefs[0] != preview.Items[0].Text+"||on|import" || preview.Items[0].Text != "Use caf\u00e9 in labels" {
		t.Fatalf("previewed %+v, stored %+q", preview.Items, prefs)
	}
}
