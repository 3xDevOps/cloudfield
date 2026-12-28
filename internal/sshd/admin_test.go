package sshd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signing"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func addMember(t *testing.T, e *testEnv, name string, role domain.Role, pending bool) (ssh.Signer, *domain.Member) {
	t.Helper()
	signer := newSigner(t)
	m := &domain.Member{DisplayName: name, Color: "#3cb44b", Role: role, Pending: pending}
	if err := storetest.GitHubMember(context.Background(), e.db, m, signer.PublicKey()); err != nil {
		t.Fatalf("create member: %v", err)
	}
	return signer, m
}

// addKeyMember adds a member from before GitHub sign-in, with an SSH key
// and no GitHub identity: the key signs nothing in.
func addKeyMember(t *testing.T, e *testEnv, name string, role domain.Role, pending bool) (ssh.Signer, *domain.Member) {
	t.Helper()
	signer := newSigner(t)
	m := &domain.Member{DisplayName: name, PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey())), Color: "#3cb44b", Role: role, Pending: pending}
	if err := e.store.CreateMember(context.Background(), m); err != nil {
		t.Fatalf("create member: %v", err)
	}
	return signer, m
}

// signInByTailnet adds a member who signs in by tailnet login and points
// e's WhoIs, a *fakeWhoIs, at it, so e's next dial signs in as it whatever
// key it offers: the "none" method every client tries first succeeds. A
// tailnet connection has no device, so only its own checks meet the
// member's removal; on a device's connection watchDevice also aborts the
// connection once the member is gone, racing their exit status.
func signInByTailnet(t *testing.T, e *testEnv, name string, role domain.Role, pending bool) (ssh.Signer, *domain.Member) {
	t.Helper()
	m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#3cb44b", Role: role, Pending: pending}
	if err := e.store.CreateMember(context.Background(), m); err != nil {
		t.Fatalf("create member: %v", err)
	}
	e.srv.cfg.WhoIs.(*fakeWhoIs).set(WhoIsIdentity{Login: m.TailnetLogin, NodeID: "node-" + name}, nil)
	return newSigner(t), m
}

// asSuperAdmin makes e's seeded member a super admin, for tests of
// server-wide operations.
func asSuperAdmin(t *testing.T, e *testEnv) {
	t.Helper()
	m, err := e.db.GetMember(context.Background(), e.member.ID)
	if err != nil {
		t.Fatalf("get seeded member: %v", err)
	}
	m.Role = domain.RoleSuperAdmin
	if err := e.db.UpdateMember(context.Background(), m); err != nil {
		t.Fatalf("make seeded member super admin: %v", err)
	}
	e.member.Role = domain.RoleSuperAdmin
}

func controlAs(t *testing.T, e *testEnv, signer ssh.Signer) *protocol.Client {
	t.Helper()
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return controlClientOn(t, client)
}

func TestAdminRPCDeniedForNonAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	bob, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	c := controlAs(t, e, bob)

	var pe *protocol.Error
	if err := c.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "x", Environment: protocol.WorkspaceEnvironment{}}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("collaborator workspace.add = %v, want CodeDenied", err)
	}
	if err := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(e.member.ID)}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("collaborator member.remove = %v, want CodeDenied", err)
	}
}

func TestPendingDeniedExceptServerInfo(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	pat, pending := addMember(t, e, "Pat", domain.RoleCollaborator, true)
	c := controlAs(t, e, pat)

	var info protocol.ServerInfoResult
	if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		t.Fatalf("pending server.info: %v", err)
	}
	if info.Member.ID != string(pending.ID) || !info.Member.Pending {
		t.Errorf("server.info member = %+v", info.Member)
	}

	var pe *protocol.Error
	if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("pending workspace.list = %v, want CodeDenied", err)
	}
	if err := c.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "x", Environment: protocol.WorkspaceEnvironment{}}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("pending workspace.add = %v, want CodeDenied", err)
	}
	if err := c.Call(protocol.MethodWorkspaceGet, protocol.WorkspaceGetParams{WorkspaceID: string(e.ws.ID)}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("pending workspace.get = %v, want CodeDenied", err)
	}
}

func TestAdminWorkspaceAdd(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	c := controlClient(t, e)

	var ws protocol.WorkspaceAddResult
	if err := c.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "other", Environment: protocol.WorkspaceEnvironment{}}, &ws); err != nil {
		t.Fatalf("workspace.add: %v", err)
	}
	if ws.Workspace.Name != "other" || ws.Workspace.ID == "" {
		t.Errorf("workspace = %+v", ws.Workspace)
	}
	// An omitted base_branch takes the server default rather than landing
	// empty: every run branches off it.
	if ws.Workspace.BaseBranch != domain.DefaultBaseBranch {
		t.Errorf("base_branch = %q, want %q", ws.Workspace.BaseBranch, domain.DefaultBaseBranch)
	}

	var pinned protocol.WorkspaceAddResult
	if err := c.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{
		Name: "pinned", BaseBranch: "trunk",
		Environment: protocol.WorkspaceEnvironment{},
	}, &pinned); err != nil {
		t.Fatalf("workspace.add with base_branch: %v", err)
	}
	if pinned.Workspace.BaseBranch != "trunk" {
		t.Errorf("base_branch = %q, want trunk", pinned.Workspace.BaseBranch)
	}
}

func TestRefuseDeletingLastSuperAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	c := controlClient(t, e)
	var pe *protocol.Error
	if err := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(e.member.ID)}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("delete last super admin = %v, want CodeDenied", err)
	}
	if pe != nil && !strings.Contains(pe.Message, "last super admin") {
		t.Errorf("message %q does not mention the last super admin", pe.Message)
	}
}

// A console demotion landing after member.remove counted the other super
// admin must not let the removal take the last one: the delete re-reads
// the demoted caller's role and refuses.
func TestMemberRemoveRechecksTheLastSuperAdminWhenDeleting(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, second := addMember(t, e, "Second", domain.RoleSuperAdmin, false)
	e.runs.whileTerminalStopped = func() {
		if _, err := e.db.SetMemberRole(context.Background(), e.member.ID, domain.RoleAdmin, ""); err != nil {
			t.Errorf("demote the caller from the console: %v", err)
		}
	}
	c := controlClient(t, e)
	var pe *protocol.Error
	if err := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(second.ID)}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeConflict ||
		!strings.Contains(pe.Message, "member "+string(e.member.ID)+" is no longer a super admin") {
		t.Fatalf("remove the super admin left after a console demotion = %v, want the demoted caller refused", err)
	}
	if got, err := e.db.GetMember(context.Background(), second.ID); err != nil || got.Role != domain.RoleSuperAdmin {
		t.Fatalf("last super admin after the refused removal = %+v, %v", got, err)
	}
}

// A member removal's clean-up finishes when the caller's connection closes:
// Ada removes herself, her connection closes before the slow clean-up goes
// on, and that clean-up still runs.
func TestMemberRemoveCleanUpFinishesWhenTheCallersConnectionCloses(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.ownCloseLimit = time.Minute })
	asSuperAdmin(t, e)
	ctx := context.Background()
	adaKey, ada := addMember(t, e, "Ada", domain.RoleSuperAdmin, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: ada.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	client := e.dialWithTest(t, adaKey)
	forgotten := closeBeforeForgetting(t, e, client, ada.ID)
	_ = controlClientOn(t, client).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(ada.ID)}, nil)
	select {
	case <-forgotten:
	case <-time.After(time.Minute):
		t.Fatal("the removal's clean-up did not reach ForgetOMPAccount within a minute")
	}
	if a, err := e.store.RunAutoAllow(ctx, run.ID); err != nil || a.On || a.SetBy != ada.ID || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("Ada's Always allow choice after she removed herself: %+v, %v", a, err)
	}
}

// A member removal takes access away before its slow clean-up: when that
// clean-up starts, no open invitation naming the removed member's account
// is left, though joining used up only one of two.
func TestMemberRemoveDropsInvitationsBeforeTheCleanUp(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer, CreatedAt: time.Now().Add(-time.Hour)})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	m, banner, err := e.signInAs(t, octo)
	if err != nil {
		t.Fatalf("octo: %v (banner %q)", err, banner)
	}
	e.runs.whileForgettingOMPAccount = func(ctx context.Context) {
		if open, err := identities(t, e).ListInvitations(ctx); err != nil || len(open) != 0 {
			t.Errorf("open invitations when the clean-up starts: %+v, %v", open, err)
		}
	}
	if err := controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: m.ID}, nil); err != nil {
		t.Fatalf("remove octo: %v", err)
	}
}

// closeBeforeForgetting holds ForgetOMPAccount, which a merge and a member
// removal call after their commit, while it closes client, the caller's
// only connection, and waits for the server to let go of it; then it checks
// that the clean-up it runs in goes on, under a deadline. The channel it
// returns closes when ForgetOMPAccount has run.
func closeBeforeForgetting(t *testing.T, e *testEnv, client *ssh.Client, caller domain.MemberID) <-chan struct{} {
	t.Helper()
	forgotten := make(chan struct{})
	callerConnected := func() bool {
		e.srv.mu.Lock()
		defer e.srv.mu.Unlock()
		for _, id := range e.srv.connIdentities {
			if id.member == caller {
				return true
			}
		}
		return false
	}
	e.runs.whileForgettingOMPAccount = func(ctx context.Context) {
		defer close(forgotten)
		_ = client.Close()
		for deadline := time.Now().Add(30 * time.Second); callerConnected(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("the server still held the caller's connection 30s after it closed")
				return
			}
		}
		if err := ctx.Err(); err != nil {
			t.Errorf("the clean-up's context ended with the caller's connection: %v", err)
		}
		if d, ok := ctx.Deadline(); !ok || time.Until(d) > cleanUpLimit {
			t.Errorf("clean-up deadline = %v, %t; want one within %v", d, ok, cleanUpLimit)
		}
	}
	return forgotten
}

func TestMemberRemoveCleansTerminalAndHome(t *testing.T) {
	t.Parallel()
	homeRoot := t.TempDir()
	homes, err := memberhome.New(homeRoot, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes = homes })
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Target", domain.RoleCollaborator, false)
	home, err := homes.Path(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "marker")
	if writeErr := os.WriteFile(marker, []byte("keep?"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}

	c := controlClient(t, e)
	if callErr := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil); callErr != nil {
		t.Fatalf("member.remove: %v", callErr)
	}
	if _, statErr := os.Stat(home); !os.IsNotExist(statErr) {
		t.Fatalf("member home still exists: stat err = %v", statErr)
	}
	reopened, err := memberhome.New(homeRoot, homes.CacheRoot(), nil)
	if err != nil {
		t.Fatal(err)
	}
	retryOwners, err := reopened.CacheMembers()
	if err != nil || !slices.Contains(retryOwners, target.ID) {
		t.Fatalf("removed member lost its saved-image cleanup retry key: %v, %v", retryOwners, err)
	}
	calls := e.runs.Calls()
	want := "terminal-stop:" + string(target.ID)
	if len(calls) == 0 || calls[len(calls)-1] != want {
		t.Fatalf("RunController calls = %v, want final %q", calls, want)
	}
	// The member's spare session, which nobody can stop, goes first.
	if drop := "drop-spares:" + string(target.ID) + ":true"; calls[0] != drop {
		t.Fatalf("RunController calls = %v, want %q first", calls, drop)
	}
}

// The member's private signing key goes with them. One the server cannot
// delete is reported once the member is gone, not logged and forgotten.
func TestMemberRemoveDeletesTheSigningKey(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	signer, err := signing.New(keys, t.TempDir(), homes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signer.Close() })
	e := newTestEnv(t, func(c *Config) { c.Homes, c.Signing = homes, signer })
	asSuperAdmin(t, e)
	_, removed := addMember(t, e, "Removed", domain.RoleCollaborator, false)
	_, stuck := addMember(t, e, "Stuck", domain.RoleCollaborator, false)
	if err = os.WriteFile(filepath.Join(keys, string(removed.ID)), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory where the key belongs cannot be removed.
	if err = os.MkdirAll(filepath.Join(keys, string(stuck.ID), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := controlClient(t, e)

	if err = c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(removed.ID)}, nil); err != nil {
		t.Fatalf("member.remove: %v", err)
	}
	if key, kerr := signer.Key(removed.ID); kerr != nil || key != nil {
		t.Fatalf("signing key after member.remove = %q (%v), want none", key, kerr)
	}
	err = c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(stuck.ID)}, nil)
	if err == nil || !strings.Contains(err.Error(), "the member is removed, but its signing key is not") {
		t.Fatalf("member.remove with an undeletable key = %v, want the leftover reported", err)
	}
	if _, gerr := e.store.GetMember(context.Background(), stuck.ID); gerr == nil {
		t.Fatal("the member was not removed")
	}
}

func TestMemberRemovePreservesIdentityAndHomeWhenRetryMarkerCannotBeWritten(t *testing.T) {
	t.Parallel()
	homeRoot, cacheRoot, outside := t.TempDir(), t.TempDir(), t.TempDir()
	homes, err := memberhome.New(homeRoot, cacheRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes = homes })
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Target", domain.RoleCollaborator, false)
	home, err := homes.Path(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(home, "credential")
	if writeErr := os.WriteFile(credential, []byte("preserved"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	poolParent := filepath.Join(cacheRoot, string(target.ID))
	if mkdirErr := os.MkdirAll(poolParent, 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	if symlinkErr := os.Symlink(outside, filepath.Join(poolParent, memberhome.CachePoolTerminal)); symlinkErr != nil {
		t.Fatal(symlinkErr)
	}
	err = controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeUnavailable {
		t.Fatalf("unsafe retry-marker storage did not refuse removal: %v", err)
	}
	if strings.Contains(pe.Message, cacheRoot) || strings.Contains(pe.Message, outside) {
		t.Fatalf("marker failure leaked private paths: %s", pe.Message)
	}
	if _, err := e.store.GetMember(t.Context(), target.ID); err != nil {
		t.Fatalf("member row lost before retry ownership persisted: %v", err)
	}
	if body, err := os.ReadFile(credential); err != nil || string(body) != "preserved" {
		t.Fatalf("home changed after marker refusal: %q, %v", body, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("marker creation followed an unsafe pool link: %v, %v", entries, err)
	}
}

func TestMemberRemoveKeepsDeletedLegacyOwnerDiscoverableAfterHomeCleanupFailure(t *testing.T) {
	t.Parallel()
	homeRoot, cacheRoot := t.TempDir(), t.TempDir()
	cacheLockHeld := make(chan bool, 1)
	var homes *memberhome.Manager
	var target *domain.Member
	var err error
	homes, err = memberhome.New(homeRoot, cacheRoot, func(context.Context, string) error {
		unlock, available := homes.TryLockCaches(target.ID)
		if available {
			unlock()
		}
		cacheLockHeld <- !available
		return errors.New("home cleanup failed")
	})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes = homes })
	asSuperAdmin(t, e)
	_, target = addMember(t, e, "Legacy target", domain.RoleCollaborator, false)
	home, err := homes.Path(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if legacyWriteErr := os.WriteFile(filepath.Join(home, "legacy-install"), []byte("kept for retry"), 0o600); legacyWriteErr != nil {
		t.Fatal(legacyWriteErr)
	}
	if removeErr := controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil); removeErr != nil {
		t.Fatal(removeErr)
	}
	if !<-cacheLockHeld {
		t.Fatal("member home removal allowed concurrent cache provisioning")
	}
	if _, memberLookupErr := e.store.GetMember(t.Context(), target.ID); !errors.Is(memberLookupErr, store.ErrNotFound) {
		t.Fatalf("member deletion did not complete: %v", memberLookupErr)
	}
	reopened, err := memberhome.New(homeRoot, cacheRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	members, err := reopened.CacheMembers()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range members {
		found = found || id == target.ID
	}
	if !found {
		t.Fatalf("removed legacy member is no longer discoverable for home/image cleanup: %v", members)
	}
	info, err := reopened.ReadCache(target.ID, memberhome.CachePoolTerminal)
	if err != nil || info.MetadataError != "" || info.CleanupError == "" {
		t.Fatalf("durable cleanup retry cause lost: %+v, %v", info, err)
	}
	if body, err := os.ReadFile(filepath.Join(home, "legacy-install")); err != nil || string(body) != "kept for retry" {
		t.Fatalf("failed cleanup lost its retry target: %q, %v", body, err)
	}
}

func TestMemberRemoveAllowsRoomOnlyParticipant(t *testing.T) {
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Room participant", domain.RoleCollaborator, false)
	rooms, ok := e.srv.cfg.Services.Rooms.(*persistentRoomService)
	if !ok {
		t.Fatal("room service is not persistent")
	}
	roomDB, ok := rooms.db.(interface {
		CreateRoomMessage(context.Context, *store.RoomMessage) error
		GetRoomMessage(context.Context, string) (*store.RoomMessage, error)
	})
	if !ok {
		t.Fatal("room service store has no room persistence")
	}
	message := &store.RoomMessage{
		WorkspaceID:    e.ws.ID,
		RunID:          e.run.ID,
		ActorID:        target.ID,
		Kind:           store.RoomMessageComment,
		Body:           "historical note",
		IdempotencyKey: "member-remove-room-only",
	}
	if err := roomDB.CreateRoomMessage(context.Background(), message); err != nil {
		t.Fatalf("CreateRoomMessage: %v", err)
	}

	if err := controlClient(t, e).Call(protocol.MethodMemberRemove,
		protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil); err != nil {
		t.Fatalf("member.remove with room-only history: %v", err)
	}
	if _, err := e.store.GetMember(context.Background(), target.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("member lookup after member.remove: %v, want ErrNotFound", err)
	}
	got, err := roomDB.GetRoomMessage(context.Background(), message.ID)
	if err != nil {
		t.Fatalf("GetRoomMessage after member.remove: %v", err)
	}
	if got.ActorID != target.ID || got.ActorDisplayName != target.DisplayName {
		t.Fatalf("room attribution after member.remove = %q/%q, want %q/%q",
			got.ActorID, got.ActorDisplayName, target.ID, target.DisplayName)
	}
}

func TestMemberRemoveRetainsMemberWhenTerminalCleanupFails(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Target", domain.RoleCollaborator, false)
	stopErr := errors.New("terminal is still using member credentials")
	e.runs.setTerminalStopErr(stopErr)

	c := controlClient(t, e)
	var pe *protocol.Error
	err := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInternal ||
		!strings.Contains(pe.Message, "member.remove: stop terminal") {
		t.Fatalf("member.remove cleanup failure = %v, want contextual internal error", err)
	}
	if _, err := e.store.GetMember(context.Background(), target.ID); err != nil {
		t.Fatalf("member removed after terminal cleanup failure: %v", err)
	}
}

// An SSH key signs in nobody, even the one a member from before GitHub
// sign-in has, and neither does an invite code in the user name: each is
// refused with the way in, which an older client prints as it is, and
// nothing is created.
func TestKeyAndInviteCodeSignInNobody(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	key, _ := addKeyMember(t, e, "Kay", domain.RoleSuperAdmin, false)
	for name, tc := range map[string]struct {
		user   string
		signer ssh.Signer
	}{
		"a member's key": {"cloudfield", key},
		"an invite code": {"invite:" + strings.Repeat("ab", 16) + ":Jo", newSigner(t)},
	} {
		var banner strings.Builder
		if client, err := e.dialAs(tc.user, &banner, ssh.PublicKeys(tc.signer)); err == nil {
			_ = client.Close()
			t.Fatalf("%s signed in", name)
		}
		want := "this server signs people in with GitHub, not SSH keys or invite codes: run `cloudfield login`, then `cloudfield link '<invite link>'`"
		if !strings.Contains(banner.String(), want) {
			t.Errorf("%s: banner %q, want %q", name, banner.String(), want)
		}
	}
	members, err := e.store.ListMembers(context.Background())
	if err != nil || len(members) != 2 {
		t.Fatalf("members = %d, %v; want the seeded member and Kay alone", len(members), err)
	}
}
