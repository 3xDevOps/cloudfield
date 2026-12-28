package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The notes a member exports are the live items they typed, in the order
// they typed them: not a replaced or removed note, nor a teammate's; one
// an admin pinned for themselves is still theirs. An item version 1
// cannot hold, a member item for someone else among them,
// is listed as left out with why. The notes
// import into a fresh server as they were exported. Importing them again
// skips a live item as already there, and one since removed, replaced or
// withdrawn, in any of its versions, with when; it names who did it only
// when that was recorded and the importer sees them, by the name of the
// member a merge made them.
func TestMemberExportRoundTripsTodaysNotes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	one := portableEnv(t)
	aliceC, alice := memberIn(t, one, "Alice", one.ws.ID)
	bobC, bob := memberIn(t, one, "Bob", one.ws.ID)
	carol := addTailnetMember(t, one, "Carol", domain.RoleCollaborator)
	ws := string(one.ws.ID)
	add := func(c *protocol.Client, p protocol.MemoryAddParams) string {
		t.Helper()
		p.WorkspaceID = ws
		var res protocol.MemoryAddResult
		mustCall(t, c, protocol.MethodMemoryAdd, p, &res)
		return res.Item.ID
	}
	bun := add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Use bun in web/; never npm.", Files: []string{"web/package.json"}})
	add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Scope: protocol.MemoryScopeMember, Text: "Integration tests need Docker running.", Pin: true})
	squash := add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindDecision, Text: "Squash-merge every pull request."})
	_, admin := addMember(t, one, "Ada", domain.RoleAdmin, false)
	if _, err := one.db.PinMemory(ctx, one.ws.ID, squash, admin.ID, store.MemoryScopeMember, nil); err != nil {
		t.Fatal(err)
	}
	old := add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "Run make deps."})
	deps := add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "Run make deps before make test.", Supersedes: old})
	add(bobC, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The cache lives in /tmp."})
	gone := add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindPreference, Text: "Prefer short names."})
	mustCall(t, aliceC, protocol.MethodMemoryRm, protocol.MemoryRmParams{WorkspaceID: ws, ID: gone}, nil)
	item := func(it store.KnowledgeItem, body string) *store.KnowledgeItem {
		t.Helper()
		it.WorkspaceID, it.Current = one.ws.ID, store.KnowledgeVersion{Body: body, Source: store.MemoryFromMember, AuthorID: alice.ID}
		if err := one.db.CreateKnowledge(ctx, &it); err != nil {
			t.Fatal(err)
		}
		return &it
	}
	rule := store.KnowledgeItem{Type: store.KnowledgeRule, ScopeKind: store.KnowledgeScopeWorkspace}
	fact := store.KnowledgeItem{Type: store.KnowledgeFact, ScopeKind: store.KnowledgeScopeWorkspace}
	pinGo := item(fact, "Pin Go to 1.26.")
	cache := item(fact, "Clear the build cache after a Go upgrade.")
	item(rule, "Review every migration.")
	item(store.KnowledgeItem{Type: store.KnowledgeRule, ScopeKind: store.KnowledgeScopeMember, ScopeRef: string(bob.ID)}, "Run the slow suite before asking for review.")
	item(rule, strings.Repeat("Keep handlers small. ", 60))
	item(store.KnowledgeItem{Type: store.KnowledgeLesson, ScopeKind: store.KnowledgeScopeRepository, ScopeRef: "lib"}, "Tag lib releases from main.")
	expires := time.Now().Add(time.Hour)
	rule.Directive, rule.ExpiresAt = true, &expires
	item(rule, "Hold merges until the release is out.")

	export := func(c *protocol.Client) (protocol.MemberExportResult, portable.File) {
		t.Helper()
		var res protocol.MemberExportResult
		mustCall(t, c, protocol.MethodMemberExport, protocol.MemberExportParams{Only: []string{portable.SectionNotes}}, &res)
		var f portable.File
		if err := json.Unmarshal(res.Content, &f); err != nil {
			t.Fatal(err)
		}
		return res, f
	}
	exported, file := export(aliceC)
	name, today := one.ws.Name, time.Now().UTC().Format(time.DateOnly)
	want := []portable.Note{
		{Workspace: name, Kind: "convention", Text: "Use bun in web/; never npm.", Files: []string{"web/package.json"}, Scope: "workspace"},
		{Workspace: name, Kind: "gotcha", Text: "Integration tests need Docker running.", Files: []string{}, Scope: "member", PinnedForMe: true},
		{Workspace: name, Kind: "decision", Text: "Squash-merge every pull request.", Files: []string{}, Scope: "member"},
		{Workspace: name, Kind: "gotcha", Text: "Run make deps before make test.", Files: []string{}, Scope: "workspace"},
		{Workspace: name, Kind: "gotcha", Text: "Pin Go to 1.26.", Files: []string{}, Scope: "workspace"},
		{Workspace: name, Kind: "gotcha", Text: "Clear the build cache after a Go upgrade.", Files: []string{}, Scope: "workspace"},
		{Workspace: name, Kind: "convention", Text: "Review every migration.", Files: []string{}, Scope: "workspace"},
	}
	leftOut := []portable.LeftOut{
		{Item: "convention note in " + name + ", added " + today, Reason: "it is for another member; a version-1 member note is its holder's own"},
		{Item: "convention note in " + name + ", added " + today, Reason: "its text is 1259 bytes; version 1 holds at most 1024"},
		{Item: "gotcha note in " + name + ", added " + today, Reason: "its scope is repository; version 1 holds only workspace and member notes"},
		{Item: "convention note in " + name + ", added " + today, Reason: "it is a directive, which expires; version 1 has no expiry"},
	}
	sameNote := func(x, y portable.Note) bool {
		return x.Workspace == y.Workspace && x.Kind == y.Kind && x.Text == y.Text && slices.Equal(x.Files, y.Files) && x.Scope == y.Scope && x.PinnedForMe == y.PinnedForMe
	}
	if !slices.EqualFunc(file.Notes, want, sameNote) || !slices.Equal(file.LeftOut, leftOut) || file.Preferences != nil {
		t.Fatalf("exported notes %+v, left out %+v; want %+v and %+v", file.Notes, file.LeftOut, want, leftOut)
	}

	two := portableEnv(t)
	danaC, _ := memberIn(t, two, "Dana", two.ws.ID)
	done := confirmed(t, danaC, protocol.MemberImportParams{Content: exported.Content, Workspaces: map[string]string{name: string(two.ws.ID)}})
	if added := []string{"note 1 add ", "note 2 add ", "note 3 add ", "note 4 add ", "note 5 add ", "note 6 add ", "note 7 add "}; !slices.Equal(outcomes(done), added) {
		t.Fatalf("import = %q, want %q", outcomes(done), added)
	}
	_, back := export(danaC)
	for i := range want {
		want[i].Workspace, want[i].PinnedForMe = two.ws.Name, false
	}
	if !slices.EqualFunc(back.Notes, want, sameNote) || len(back.LeftOut) != 0 {
		t.Fatalf("notes after the round trip = %+v, left out %+v; want %+v", back.Notes, back.LeftOut, want)
	}

	if err := one.db.DeleteMemory(ctx, one.ws.ID, squash, carol.ID, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := one.db.CreateMergeCode(ctx, alice.ID, "code", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	plan, err := one.db.PlanMerge(ctx, "code", carol.ID, "", now)
	if err != nil {
		t.Fatal(err)
	}
	proposal, err := one.db.ProposeMerge(ctx, store.MergeProposal{CodeHash: "code", Proposer: carol.ID, Keep: alice.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = one.db.AcceptMerge(ctx, store.MergeAccept{ProposalID: proposal.ProposalID, Caller: alice.ID, Digest: plan.Digest, Now: now}); err != nil {
		t.Fatal(err)
	}
	add(aliceC, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Use bun in web/ and scripts/.", Supersedes: bun})
	mustCall(t, bobC, protocol.MethodMemoryRm, protocol.MemoryRmParams{WorkspaceID: ws, ID: deps}, nil)
	if err = one.db.RevokeWorkspaceGrant(ctx, one.ws.ID, bob.ID, one.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = one.db.ReviseKnowledge(ctx, one.ws.ID, pinGo.ID, 1, store.KnowledgeVersion{Body: "Pin Go to 1.27.", Source: store.MemoryFromMember, AuthorID: alice.ID}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = one.db.InvalidateKnowledge(ctx, one.ws.ID, pinGo.ID, store.KnowledgeActive, alice.ID, alice.ID, "wrong version"); err != nil {
		t.Fatal(err)
	}
	next := &store.KnowledgeItem{Type: store.KnowledgeFact, WorkspaceID: one.ws.ID, ScopeKind: store.KnowledgeScopeWorkspace,
		Current: store.KnowledgeVersion{Body: "Clear the build cache after any toolchain upgrade.", Source: store.MemoryFromMember, AuthorID: alice.ID}}
	if _, err = one.db.SupersedeKnowledge(ctx, one.ws.ID, cache.ID, next, alice.ID); err != nil {
		t.Fatal(err)
	}
	var preview protocol.MemberImportResult
	mustCall(t, aliceC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: exported.Content, DryRun: true}, &preview)
	skipped := []string{"note 1 skip superseded on " + today, "note 2 skip already a note", "note 3 skip removed by Alice on " + today,
		"note 4 skip removed on " + today, "note 5 skip invalidated on " + today + " (wrong version)",
		"note 6 skip superseded on " + today + " by Alice", "note 7 skip already a note"}
	if !slices.Equal(outcomes(preview), skipped) {
		t.Fatalf("import again = %q, want %q", outcomes(preview), skipped)
	}
}
