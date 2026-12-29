package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// member role writes the role to the store, never demotes the last
// approved super admin, a pending one not counting, and keeps a workspace
// owner an admin.
func TestMemberRoleCommand(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	super := &domain.Member{DisplayName: "Sam", TailnetLogin: "sam@", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	owner := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@", Color: "#3cb44b", Role: domain.RoleAdmin}
	pending := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@", Color: "#ffe119", Role: domain.RoleSuperAdmin, Pending: true}
	for _, m := range []*domain.Member{super, owner, pending} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	w := &domain.Workspace{Name: "web", OwnerID: owner.ID}
	if err = db.CreateWorkspace(ctx, w); err != nil {
		t.Fatal(err)
	}
	role := func(id domain.MemberID, r domain.Role) (string, error) {
		var out bytes.Buffer
		rerr := memberRole(ctx, &out, db, id, r)
		return out.String(), rerr
	}
	if _, err = role(super.ID, domain.RoleAdmin); err == nil || !strings.Contains(err.Error(), "refusing to demote the last approved super admin") {
		t.Fatalf("demote the last super admin = %v", err)
	}
	if _, err = role(owner.ID, domain.RoleViewer); err == nil || !strings.Contains(err.Error(), string(w.ID)) {
		t.Fatalf("demote a workspace owner = %v, want refused naming %s", err, w.ID)
	}
	if _, err = role(owner.ID, "owner"); err == nil || !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("unknown role = %v", err)
	}
	out, err := role(owner.ID, domain.RoleSuperAdmin)
	if err != nil || !strings.Contains(out, "is super_admin, was admin") {
		t.Fatalf("promote = %q, %v", out, err)
	}
	if _, err := role(super.ID, domain.RoleCollaborator); err != nil {
		t.Fatalf("demote a super admin beside another: %v", err)
	}
	if m, err := db.GetMember(ctx, super.ID); err != nil || m.Role != domain.RoleCollaborator {
		t.Fatalf("demoted member = %+v, %v", m, err)
	}
	if _, err := role("mem-nobody", domain.RoleViewer); err == nil || !strings.Contains(err.Error(), "no member mem-nobody") {
		t.Fatalf("unknown member = %v", err)
	}
}

// member link stores a link invitation for the member naming the login and
// prints its join link, whose secret only the invitation's hash matches; a
// second link replaces the first.
func TestMemberLinkCommand(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	sam := &domain.Member{DisplayName: "Sam", TailnetLogin: "sam@", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	pat := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@", Color: "#ffe119", Role: domain.RoleViewer, Pending: true}
	for _, m := range []*domain.Member{sam, pat} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	serverID := strings.Repeat("a", edgeproto.ServerIDLength)
	link := func(id domain.MemberID, login string) (string, error) {
		var out bytes.Buffer
		lerr := memberLink(ctx, &out, db, id, login, "https://edge.example", serverID)
		return out.String(), lerr
	}
	if _, err = link("mem-nobody", "octocat"); err == nil || !strings.Contains(err.Error(), "no member mem-nobody") {
		t.Fatalf("unknown member = %v", err)
	}
	// A member a tailnet login left pending gets a link: its account
	// signing in through it admits it.
	if _, err = link(pat.ID, "pat"); err != nil {
		t.Fatalf("pending member = %v", err)
	}
	if _, err = link(sam.ID, "  "); err == nil || !strings.Contains(err.Error(), "--github") {
		t.Fatalf("empty login = %v", err)
	}
	if _, err = link(sam.ID, "octo"); err != nil {
		t.Fatal(err)
	}
	out, err := link(sam.ID, " octocat ")
	if err != nil {
		t.Fatal(err)
	}
	invs, err := db.ListInvitations(ctx)
	invs = slices.DeleteFunc(invs, func(inv *domain.Invitation) bool { return inv.Member == pat.ID })
	if err != nil || len(invs) != 1 {
		t.Fatalf("invitations = %+v, %v; want only the second link to Sam", invs, err)
	}
	inv := invs[0]
	if inv.Member != sam.ID || inv.CreatedBy != sam.ID || inv.Login != "octocat" || inv.Provider != edgeproto.ProviderGitHub || inv.Role != "" {
		t.Fatalf("invitation = %+v", inv)
	}
	first, _, _ := strings.Cut(out, "\n")
	edge, sid, id, secret, err := edgeproto.ParseJoinLink(strings.TrimPrefix(first, "join link: "))
	if err != nil || edge != "https://edge.example" || sid != serverID || id != string(inv.ID) || edgeproto.HashToken(secret) != inv.SecretHash {
		t.Fatalf("join link in %q = %s %s %s, %v; want invitation %s", out, edge, sid, id, err, inv.ID)
	}
	if !strings.Contains(out, "github:octocat can link to Sam ("+string(sam.ID)+")") || !strings.Contains(out, "within about a minute") ||
		!strings.HasSuffix(out, "signing in binds it to the member\n") {
		t.Fatalf("output = %q", out)
	}
}

// member role writes to the database of a running server, so it ends the
// Always allow choices its change takes the right from, as member.role
// does: a role lowered and given back finds no choice to bring back.
func TestMemberRoleCommandEndsTheChoicesItTakesTheRightFrom(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	sam := &domain.Member{DisplayName: "Sam", TailnetLogin: "sam@", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	bob := &domain.Member{DisplayName: "Bob", TailnetLogin: "bob@", Color: "#3cb44b", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{sam, bob} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	w := &domain.Workspace{Name: "web", OwnerID: sam.ID}
	if err = db.CreateWorkspace(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err = db.GrantWorkspace(ctx, w.ID, bob.ID, sam.ID); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: w.ID, MemberID: sam.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: bob.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if err = memberRole(ctx, io.Discard, db, bob.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	if a, err := db.RunAutoAllow(ctx, run.ID); err != nil || a.On || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob.ID {
		t.Fatalf("after Bob's role was lowered and given back: %+v, %v", a, err)
	}
}
