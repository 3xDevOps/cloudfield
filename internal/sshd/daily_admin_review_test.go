package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// testToken is shaped like a GitHub token; it is not one.
const testToken = "ghp_TESTONLYnotarealtoken0123456789abcd"

// TestAdminCardsAlwaysEncodeLineArrays: a card's lines and facts are
// arrays, never null, whatever the action shows.
func TestAdminCardsAlwaysEncodeLineArrays(t *testing.T) {
	t.Parallel()
	keys := api.NewKeys(t.TempDir())
	e := newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Secrets = secretstore.New(t.TempDir())
		c.Services.Mirrors = &mirrorRPCFake{}
		c.Services.Linear = &api.Service{Keys: keys}
	})
	if err := keys.Put(e.member.ID, "key-1"); err != nil {
		t.Fatal(err)
	}
	ws := string(e.ws.ID)
	for method, params := range map[string]any{
		protocol.MethodWorkspaceEnvironmentSet: protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}}},
		protocol.MethodLinearDisconnect:        struct{}{},
		protocol.MethodWorkspaceSettings:       protocol.WorkspaceSettingsParams{WorkspaceID: ws, Questions: new(false)},
		protocol.MethodWorkspaceOrigin:         protocol.WorkspaceOriginParams{WorkspaceID: ws, Origin: "https://example.com/acme/web.git"},
		protocol.MethodMemberColor:             protocol.MemberColorParams{Color: "#3cb44b"},
		protocol.MethodWorkspaceAdd:            protocol.WorkspaceAddParams{Name: "web"},
	} {
		card := mustAdminCard(t, e, e.member.ID, method, params)
		raw, err := json.Marshal(card)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"lines":null`) || strings.Contains(string(raw), `"facts":null`) {
			t.Errorf("%s card = %s, want arrays", method, raw)
		}
	}
}

// TestAdminCardsNeverShowCredentials: no card shows text shaped like a
// secret, an origin or source with a credential in it, or a source that
// is not public.
func TestAdminCardsNeverShowCredentials(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	withUser := "https://bob:hunter2pass@git.example.com/acme/web.git"
	for what, c := range map[string]struct {
		method string
		params any
	}{
		"origin with a credential": {protocol.MethodWorkspaceOrigin, protocol.WorkspaceOriginParams{WorkspaceID: ws, Origin: withUser}},
		"variable shaped like a token": {protocol.MethodWorkspaceEnvironmentSet,
			protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: testToken}}}},
		"new workspace variable": {protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "web", Environment: protocol.WorkspaceEnvironment{Variables: map[string]string{"MODE": testToken}}}},
		"import source with a credential": {protocol.MethodWorkspaceImport,
			protocol.WorkspaceImportParams{Name: "web", SourceURL: withUser, BaseBranch: "main", Auth: string(domain.MirrorAuthPublic)}},
		"import source over ssh": {protocol.MethodWorkspaceImport,
			protocol.WorkspaceImportParams{Name: "web", SourceURL: "ssh://git@example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic)}},
		"import origin with a credential": {protocol.MethodWorkspaceImport,
			protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic), Origin: withUser}},
		"mirror source with a credential": {protocol.MethodWorkspaceMirrorConfigure,
			protocol.WorkspaceMirrorConfigureParams{WorkspaceID: ws, SourceURL: withUser, Branch: "main", Auth: string(domain.MirrorAuthPublic)}},
	} {
		card, perr := adminCardFor(t, e, e.member.ID, c.method, c.params)
		raw, _ := json.Marshal(card)
		if perr == nil || strings.Contains(perr.Message, "hunter2pass") || strings.Contains(perr.Message, testToken) {
			t.Errorf("%s: card = %s, %+v; want refused without the credential", what, raw, perr)
		}
	}
	if err := e.db.SetWorkspaceOrigin(t.Context(), e.ws.ID, withUser); err != nil {
		t.Fatal(err)
	}
	card, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceOrigin, protocol.WorkspaceOriginParams{WorkspaceID: ws, Origin: "https://git.example.com/acme/web.git"})
	raw, _ := json.Marshal(card)
	if perr == nil || strings.Contains(string(raw), "hunter2pass") || strings.Contains(perr.Message, "hunter2pass") {
		t.Errorf("card replacing an origin with a credential = %s, %+v; want refused without it", raw, perr)
	}
}

// TestAdminCardsRespectExtraRepoVisibility: a session in a workspace the
// member does not reach is never named, titled or linked on a card or in
// its refusal; a delete that would remove one is refused, counting them.
func TestAdminCardsRespectExtraRepoVisibility(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Secrets = secretstore.New(t.TempDir())
		c.Services.Mirrors = &mirrorRPCFake{}
	})
	_, ann := addMember(t, e, "Ann", domain.RoleAdmin, false)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	a := &domain.Workspace{Name: "web", BaseBranch: "main", OwnerID: ann.ID}
	if err := e.db.CreateWorkspace(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(t.Context(), a.ID, bob.ID, ann.ID); err != nil {
		t.Fatal(err)
	}
	session := func(member domain.MemberID, status domain.RunStatus, title string) *domain.Run {
		r := &domain.Run{WorkspaceID: a.ID, MemberID: member, Task: title, Title: title, Harness: "claude", Mode: domain.LaunchTUI, Status: status,
			Extras: []domain.RunRepo{{WorkspaceID: e.ws.ID, Name: "b", Path: "/repos/b", BaseBranch: "main"}}}
		if err := e.db.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	ended := session(e.member.ID, domain.RunCompleted, "Private title")
	if err := e.db.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: ended.ID, Repository: "acme/private", Number: 7,
		URL: "https://github.com/acme/private/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	hidden := func(what string, perr *protocol.Error, card protocol.DailyCard, runs ...*domain.Run) {
		t.Helper()
		raw, _ := json.Marshal(card)
		text := string(raw)
		if perr != nil {
			text += perr.Message
		}
		for _, r := range runs {
			for _, leak := range []string{string(r.ID), r.Title, "acme/private"} {
				if strings.Contains(text, leak) {
					t.Errorf("%s shows %q: %s", what, leak, text)
				}
			}
		}
	}
	del := protocol.WorkspaceDeleteParams{WorkspaceID: string(a.ID)}
	card, perr := adminCardFor(t, e, ann.ID, protocol.MethodWorkspaceDelete, del)
	if want := "1 session of web is in a workspace you cannot see"; perr == nil || !strings.Contains(perr.Message, want) {
		t.Errorf("delete card = %+v, want refused: %s", perr, want)
	}
	hidden("delete card", perr, card, ended)

	live := session(bob.ID, domain.RunRunning, "Live private title")
	card, perr = adminCardFor(t, e, ann.ID, protocol.MethodWorkspaceDelete, del)
	if perr == nil {
		t.Error("delete card with a live session made")
	}
	hidden("delete card with a live session", perr, card, ended, live)

	card, perr = adminCardFor(t, e, ann.ID, protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(a.ID), MemberID: string(bob.ID)})
	if perr == nil || !strings.Contains(perr.Message, "1 session in a workspace you cannot see") {
		t.Errorf("access revoke card = %+v, want refused counting the hidden session", perr)
	}
	hidden("access revoke card", perr, card, live)
}

// TestDeletePreviewNeverWarmsMirror: making a delete card reads what the
// server holds and never fetches the workspace's mirror.
func TestDeletePreviewNeverWarmsMirror(t *testing.T) {
	t.Parallel()
	var fetched atomic.Int32
	e := newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Secrets = secretstore.New(t.TempDir())
		c.Services.Mirrors = fetchingMirrors{&mirrorRPCFake{}, func() { fetched.Add(1) }}
	})
	w := &domain.Workspace{Name: "web", BaseBranch: "main", OwnerID: e.member.ID}
	if err := e.db.CreateWorkspace(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CreateRun(t.Context(), &domain.Run{WorkspaceID: w.ID, MemberID: e.member.ID, Task: "x", Title: "x", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunCompleted, Branch: "cf/x", BaseBranch: "main", BaseCommit: "aaaa", LastCommit: "bbbb", LastCommitAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)})
	if n := fetched.Load(); n != 0 {
		t.Fatalf("the delete card fetched the mirror %d times", n)
	}
	if cardLine(card, "Unmerged work") == "" {
		t.Errorf("card = %+v, want the unmerged work shown from what the server holds", card)
	}
}

// TestDeleteCardTracksNotesAndRefusesSchedules: the delete card counts
// and pins the team notes it deletes, and refuses what the deletion
// itself refuses.
func TestDeleteCardTracksNotesAndRefusesSchedules(t *testing.T) {
	t.Parallel()
	e, w, _ := deleteEnv(t)
	note := func(title string) {
		t.Helper()
		m := &store.Memory{WorkspaceID: w.ID, Kind: store.MemoryConvention, Scope: store.MemoryScopeWorkspace, Source: store.MemoryFromMember,
			Title: title, Body: title, AuthorID: e.member.ID}
		if _, err := e.db.InsertMemory(t.Context(), m, nil); err != nil {
			t.Fatal(err)
		}
	}
	note("use make")
	params := protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params)
	if got := cardLine(card, "Also deletes"); !strings.Contains(got, "1 team notes") {
		t.Fatalf("also deleted = %q, want the team notes counted", got)
	}
	note("run the linter")
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params, card); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("delete after a note was added = %+v, want refused", perr)
	}
	if _, err := e.db.GetWorkspace(t.Context(), w.ID); err != nil {
		t.Fatalf("workspace gone: %v", err)
	}

	s, _ := templateCardEnv(t)
	_, perr := adminCardFor(t, s, s.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(s.ws.ID)})
	if perr == nil || !strings.Contains(perr.Message, "remove workspace schedules before deleting the workspace") {
		t.Fatalf("delete card with a schedule = %+v, want the deletion's refusal", perr)
	}
}

// TestRevocationsKeepReplacementGrantsAndKeys: a revocation from a card
// removes only what the card showed; a key or access made again while the
// card waited stays.
func TestRevocationsKeepReplacementGrantsAndKeys(t *testing.T) {
	t.Parallel()
	keys := api.NewKeys(t.TempDir())
	e := newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Secrets = secretstore.New(t.TempDir())
		c.Services.Mirrors = &mirrorRPCFake{}
		c.Services.Linear = &api.Service{Keys: keys}
	})
	if err := keys.Put(e.member.ID, "key-1"); err != nil {
		t.Fatal(err)
	}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{})
	if err := keys.Put(e.member.ID, "key-2"); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{}, card); perr == nil || perr.Code != protocol.CodeConflict {
		t.Errorf("disconnect of a replaced key = %+v, want refused", perr)
	}
	if key, err := keys.Get(e.member.ID); err != nil || key != "key-2" {
		t.Errorf("key = %q, %v; want the new key kept", key, err)
	}
	card = mustAdminCard(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{})
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{}, card); perr != nil {
		t.Fatalf("disconnect of the shown key: %v", perr)
	}

	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	access := protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(bob.ID)}
	card = mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, access)
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceAccessRevoke, repoParams(t, access)); perr != nil {
		t.Fatal(perr)
	}
	time.Sleep(10 * time.Millisecond)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, access, card); perr == nil || perr.Code != protocol.CodeConflict {
		t.Errorf("revoke of access granted again = %+v, want refused", perr)
	}
	grants, err := e.db.ListWorkspaceGrants(t.Context(), e.ws.ID)
	if err != nil || len(grants) == 0 {
		t.Errorf("grants = %v, %v; want Bob's new access kept", grants, err)
	}
}

// TestAdminCardsIdentifyTargetsAndAffectedMembers: a workspace card names
// the workspace and a member by id beside the name, and pins who has
// access to the workspace it changes.
func TestAdminCardsIdentifyTargetsAndAffectedMembers(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	settings := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Questions: new(false)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings)
	if got := cardLine(card, "Workspace"); !strings.Contains(got, string(e.ws.ID)) || !strings.Contains(got, e.ws.Name) {
		t.Errorf("workspace line = %q, want its name and id", got)
	}
	revoke := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(bob.ID)})
	if got := cardLine(revoke, "Member"); !strings.Contains(got, string(bob.ID)) {
		t.Errorf("member line = %q, want Bob's id", got)
	}
	_, carol := addMember(t, e, "Carol", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, carol.ID, ""); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings, card); perr == nil {
		t.Error("settings after a new member got access ran, want refused")
	}
}

// linearSavedAgain is a Linear service whose key is saved again, or whose
// store fails, in the step that deletes it.
type linearSavedAgain struct {
	*api.Service
	err error
}

func (l linearSavedAgain) DisconnectKey(domain.MemberID, string) error { return l.err }

// TestLinearDisconnectReportsAKeySavedAgain: a disconnect whose key was
// saved again as it ran answers that nothing was removed, and a store
// error is reported as itself.
func TestLinearDisconnectReportsAKeySavedAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err       error
		wantReply string
		wantError string
	}{
		{api.ErrKeyChanged, `"error":"Nothing was removed: your saved Linear key changed while it was being removed."`, ""},
		{errors.New("linear: delete key: disk full"), "", "disk full"},
	} {
		keys := api.NewKeys(t.TempDir())
		e := newTestEnv(t, func(c2 *Config) {
			c2.AssistantActions = true
			c2.Services.Linear = linearSavedAgain{Service: &api.Service{Keys: keys}, err: c.err}
		})
		if err := keys.Put(e.member.ID, "key-1"); err != nil {
			t.Fatal(err)
		}
		card := mustAdminCard(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{})
		out, perr := runAdminCardReply(t, e, e.member.ID, protocol.MethodLinearDisconnect, struct{}{}, card)
		if c.wantReply != "" && (perr != nil || !strings.Contains(string(out), c.wantReply)) {
			t.Errorf("disconnect of a key saved again = %s, %+v; want %s", out, perr, c.wantReply)
		}
		if c.wantError != "" && (perr == nil || !strings.Contains(perr.Message, c.wantError) || strings.Contains(perr.Message, "changed")) {
			t.Errorf("disconnect with a store error = %+v; want the error itself", perr)
		}
	}
}

// TestAccessFactCoversEveryoneWhoReachesTheWorkspace: a promotion that
// lets a member reach the workspace ends a waiting card, and a revoke card
// for a member who keeps access by their role says so.
func TestAccessFactCoversEveryoneWhoReachesTheWorkspace(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	_, carol := addMember(t, e, "Carol", domain.RoleCollaborator, false)
	settings := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Questions: new(false)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings)
	carol.Role = domain.RoleSuperAdmin
	if err := e.db.UpdateMember(t.Context(), carol); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings, card); perr == nil {
		t.Error("settings after a promotion to super admin ran, want refused")
	}
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, carol.ID, ""); err != nil {
		t.Fatal(err)
	}
	asSuperAdmin(t, e)
	revoke := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(carol.ID)})
	if want := "Carol keeps access to proj as a super admin; this removes only their grant."; revoke.Warning != want {
		t.Errorf("warning = %q, want %q", revoke.Warning, want)
	}
}

// TestDeleteRefusesAccessGrantedAfterTheCard: a delete from a card runs
// only while the members who reach the workspace are the ones the card
// pinned.
func TestDeleteRefusesAccessGrantedAfterTheCard(t *testing.T) {
	t.Parallel()
	e, w, _ := deleteEnv(t)
	params := protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params)
	_, dan := addMember(t, e, "Dan", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), w.ID, dan.ID, ""); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params, card); perr == nil || !strings.Contains(perr.Message, "Members who reach the workspace") {
		t.Fatalf("delete after a new grant = %+v, want refused naming who reaches the workspace", perr)
	}
	if _, err := e.db.GetWorkspace(t.Context(), w.ID); err != nil {
		t.Fatalf("workspace = %v, want it kept", err)
	}
}

// TestOnlyTheAssistantsDeleteHoldsTheGrantLock: a person's own
// workspace.delete runs while grants of access hold their lock; the
// Assistant's waits for it.
func TestOnlyTheAssistantsDeleteHoldsTheGrantLock(t *testing.T) {
	t.Parallel()
	e, w, _ := deleteEnv(t)
	var deleted atomic.Int32
	e.srv.cfg.DeleteWorkspace = func(context.Context, domain.WorkspaceID, domain.MemberID) error {
		deleted.Add(1)
		return nil
	}
	params := protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params)
	e.srv.registerMu.Lock()
	locked := true
	defer func() {
		if locked {
			e.srv.registerMu.Unlock()
		}
	}()
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceDelete, repoParams(t, params)); perr != nil || deleted.Load() != 1 {
		t.Fatalf("a person's delete while grants hold their lock = %+v, deleted %d; want it run", perr, deleted.Load())
	}
	done := make(chan *protocol.Error, 1)
	go func() { done <- runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params, card) }()
	select {
	case perr := <-done:
		t.Fatalf("the Assistant's delete returned %+v while grants held their lock, want it to wait", perr)
	case <-time.After(200 * time.Millisecond):
	}
	locked = false
	e.srv.registerMu.Unlock()
	if perr := <-done; perr != nil || deleted.Load() != 2 {
		t.Fatalf("the Assistant's delete = %+v, deleted %d; want it run once the lock was free", perr, deleted.Load())
	}
}

// TestMembersWithAccessFactFitsAnyTeamAndSurvivesARename: the pinned
// access fact is a count and a digest of member ids, so it fits a card at
// any team size and a rename does not end a waiting card.
func TestMembersWithAccessFactFitsAnyTeamAndSurvivesARename(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	var first *domain.Member
	for i := range 200 {
		_, m := addMember(t, e, fmt.Sprintf("Member with a long display name number %03d", i), domain.RoleCollaborator, false)
		if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = m
		}
	}
	settings := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Questions: new(false)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings)
	got := cardFact(card, "people")
	if !strings.HasPrefix(got, "200 (") || len(got) > 40 {
		t.Fatalf("access fact = %q, want the count and a short digest", got)
	}
	if err := e.db.UpdateMemberDisplayName(t.Context(), first.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, settings, card); perr != nil {
		t.Fatalf("settings after a rename = %+v, want it run", perr)
	}
}

// TestCardsShowActualSettingsAndEnvironmentChanges: a card shows what the
// call changes, including what it clears without naming it, and refuses a
// call that names one variable twice.
func TestCardsShowActualSettingsAndEnvironmentChanges(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	e.srv.cfg.Services.Watches = &fakePrefs{prefs: protocol.NotifyPrefs{Push: new(true), Level: protocol.NotifyAll,
		QuietHours: &protocol.QuietHours{Start: "22:00", End: "07:00", TZ: "Europe/Berlin"}}}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodNotifyPrefsSet, protocol.NotifyPrefs{Level: protocol.NotifyBlockers})
	if got := cardLine(card, "Quiet hours"); got != "22:00 to 07:00 Europe/Berlin → none" {
		t.Errorf("quiet hours line = %q, want the hours the change clears", got)
	}
	ws := string(e.ws.ID)
	for _, p := range []protocol.WorkspaceEnvironmentSetParams{
		{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}, {Name: "MODE", Value: "prod"}}},
		{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}}, Unset: []string{"MODE"}},
	} {
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, p)
		if perr == nil || !strings.Contains(perr.Message, "MODE is named more than once") {
			t.Errorf("card for %+v = %+v, want refused", p, perr)
		}
		if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, p, anyCard); perr == nil || !strings.Contains(perr.Message, "MODE is named more than once") {
			t.Errorf("call for %+v = %+v, want refused", p, perr)
		}
	}
}
