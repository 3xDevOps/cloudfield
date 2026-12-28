package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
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

// A member's export holds their own preferences, disabled ones included,
// and the notes they typed in workspaces they still reach. It leaves out a
// note pinned for them that a teammate wrote, everything of a workspace
// they lost, and any text the secret scanner flags, and it holds no ids.
// A viewer may export, a connector may not, and every export is audited
// with the file's SHA-256 and nothing else.
func TestMemberExportIsYourOwnWithinReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newScopedTestEnv(t, func(c *Config) {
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
	lost := &domain.Workspace{Name: "lost", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, lost); err != nil {
		t.Fatal(err)
	}
	aliceKey, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	bobKey, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	vicKey, vic := addMember(t, e, "Vic", domain.RoleViewer, false)
	for _, grant := range []struct {
		ws     domain.WorkspaceID
		member domain.MemberID
	}{{e.ws.ID, alice.ID}, {lost.ID, alice.ID}, {e.ws.ID, bob.ID}, {e.ws.ID, vic.ID}} {
		if err := e.db.GrantWorkspace(ctx, grant.ws, grant.member, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	aliceC, bobC := controlAs(t, e, aliceKey), controlAs(t, e, bobKey)
	call := func(c *protocol.Client, method string, params, out any) {
		t.Helper()
		if err := c.Call(method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	ws := string(e.ws.ID)
	call(aliceC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Prefer table output for lists"}, nil)
	call(aliceC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Write guides in the second person", WorkspaceID: string(lost.ID)}, nil)
	var off protocol.PreferenceResult
	call(aliceC, protocol.MethodPreferenceAdd, protocol.PreferenceAddParams{Text: "Use British spelling in docs", WorkspaceID: ws}, &off)
	disabled := false
	call(aliceC, protocol.MethodPreferenceUpdate, protocol.PreferenceUpdateParams{ID: off.Preference.ID, Enabled: &disabled}, nil)
	const secret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="
	if err := e.db.AddPreference(ctx, &store.Preference{MemberID: alice.ID, Text: "Deploy with token=" + secret, Enabled: true, Source: "settings"}); err != nil {
		t.Fatal(err)
	}
	var mine protocol.MemoryAddResult
	call(aliceC, protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: ws, Kind: protocol.MemoryKindConvention, Scope: protocol.MemoryScopeMember,
		Text: "Use bun in web/; never npm.", Files: []string{"web/package.json"}, Pin: true}, &mine)
	call(aliceC, protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(lost.ID), Kind: protocol.MemoryKindGotcha, Text: "The lost workspace needs a VPN."}, nil)
	var bobs protocol.MemoryAddResult
	call(bobC, protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: ws, Kind: protocol.MemoryKindGotcha, Text: "Integration tests need Docker running."}, &bobs)
	if _, err := e.db.PinMemory(ctx, e.ws.ID, bobs.Item.ID, alice.ID, store.MemoryScopeMember, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, lost.ID, alice.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}

	var res protocol.MemberExportResult
	call(aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{}, &res)
	sum := sha256.Sum256(res.Content)
	if res.SHA256 != hex.EncodeToString(sum[:]) || res.Size != len(res.Content) || res.Preferences != 2 || res.Notes != 1 || res.NoteWorkspaces != 1 ||
		!slices.Equal(res.Sections, []string{portable.SectionPreferences, portable.SectionNotes}) || res.Recipe != nil {
		t.Fatalf("export = %+v", res)
	}
	var file portable.File
	if err := json.Unmarshal(res.Content, &file); err != nil {
		t.Fatal(err)
	}
	wantPrefs := []portable.Preference{
		{Text: "Use British spelling in docs", Enabled: false, Workspace: "proj"},
		{Text: "Prefer table output for lists", Enabled: true, Workspace: ""},
	}
	wantNotes := []portable.Note{{Workspace: "proj", Kind: "convention", Text: "Use bun in web/; never npm.", Files: []string{"web/package.json"},
		Scope: "member", PinnedForMe: true}}
	if !slices.Equal(file.Preferences, wantPrefs) || len(file.Notes) != 1 || !slices.Equal(file.Notes[0].Files, wantNotes[0].Files) ||
		file.Notes[0].Text != wantNotes[0].Text || !file.Notes[0].PinnedForMe || file.Notes[0].Workspace != "proj" {
		t.Fatalf("file preferences %+v notes %+v; want %+v and %+v", file.Preferences, file.Notes, wantPrefs, wantNotes)
	}
	if len(file.LeftOut) != 2 || !slices.ContainsFunc(file.LeftOut, portable.LeftOut.Secret) ||
		!slices.ContainsFunc(file.LeftOut, func(l portable.LeftOut) bool { return l.Reason == "its workspace is not one you reach" }) ||
		!slices.Equal(res.LeftOut, file.LeftOut) {
		t.Fatalf("left out = %+v, result %+v", file.LeftOut, res.LeftOut)
	}
	for _, leak := range []string{secret, "lost", "VPN", "Docker", string(alice.ID), string(e.ws.ID), mine.Item.ID, "pref-", "Alice"} {
		if strings.Contains(string(res.Content), leak) {
			t.Errorf("the file holds %q:\n%s", leak, res.Content)
		}
	}

	var dry protocol.MemberExportResult
	call(aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{Only: []string{portable.SectionNotes}, DryRun: true}, &dry)
	if dry.Content != nil || dry.SHA256 != "" || dry.Notes != 1 || dry.Preferences != 0 || !slices.Equal(dry.Sections, []string{portable.SectionNotes}) {
		t.Fatalf("dry run = %+v", dry)
	}
	if err := aliceC.Call(protocol.MethodMemberExport, protocol.MemberExportParams{Only: []string{"settings"}}, nil); rpcCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("export of an unknown section = %v, want invalid params", err)
	}
	var noHomes protocol.MemberExportResult
	call(aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{Only: []string{portable.SectionRecipe}}, &noHomes)
	if len(noHomes.Sections) != 0 || !slices.Equal(noHomes.LeftOut, []portable.LeftOut{{Item: "~/.cloudfield/environment.sh", Reason: "persistent homes are not enabled"}}) {
		t.Fatalf("export of the recipe without persistent homes = %+v", noHomes)
	}

	var viewer protocol.MemberExportResult
	call(controlAs(t, e, vicKey), protocol.MethodMemberExport, protocol.MemberExportParams{}, &viewer)
	if viewer.Preferences != 0 || viewer.Notes != 0 || len(viewer.Content) == 0 {
		t.Fatalf("viewer export = %+v, want an empty file of their own", viewer)
	}

	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: alice.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if _, perr := connector.Call(ctx, protocol.MethodMemberExport, json.RawMessage(`{}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("export from a connector = %v, want denied", perr)
	}
	if _, perr := e.srv.Local(alice.ID).Call(domain.WithVia(ctx, "Slack"), protocol.MethodMemberExport, json.RawMessage(`{}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("export relayed by an app = %v, want denied", perr)
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: alice.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, entry := range entries {
		if entry.Method == protocol.MethodMemberExport {
			targets = append(targets, entry.Target)
		}
	}
	// Newest first: the app's and the connector's refusals, the recipe
	// alone, the unknown section, the dry run, then the file.
	if !slices.Equal(targets, []string{"", "", noHomes.SHA256, "", "", res.SHA256}) {
		t.Fatalf("audited exports = %q, want six, the file's by its SHA-256", targets)
	}
}

// No connector scope reaches the export, the import or the sign-ins
// export and import, so a connector app can never call them whatever it
// was granted.
func TestMemberExportHasNoConnectorScope(t *testing.T) {
	for _, method := range []string{protocol.MethodMemberExport, protocol.MethodMemberImport, protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport} {
		if scopes, ok := connectorMethodScopes[method]; ok {
			t.Fatalf("%s has connector scopes %v", method, scopes)
		}
	}
}
