package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// defaultCeiling lists all capabilities in order except merge.when and
// directive.broadcast.
var defaultCeiling = []GrantCapability{CapActClose, CapActLaunch, CapActMessage, CapActPRCreate, CapActSteer,
	CapAnswerPermissions, CapAnswerQuestions, CapObserve}

func TestGrantVersionsRevokeAndAudit(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-phone"}

	if _, err := db.GetGrant(ctx, m.ID, w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGrant with no grant = %v; want ErrNotFound", err)
	}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID,
		Capabilities: []GrantCapability{CapObserve, CapAnswerQuestions, CapObserve}, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	if g.Version != 1 || g.Revoked || g.ExpiresAt != nil || !slices.Equal(g.Capabilities, []GrantCapability{CapAnswerQuestions, CapObserve}) ||
		g.WrittenBy != m.ID || g.WrittenDevice != "dev-phone" {
		t.Fatalf("first grant = %+v", g)
	}
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve}, Writer: phone}); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetGrant from base 0 over version 1 = %v; want ErrConflict", err)
	}
	expires := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	g2, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve},
		ExpiresAt: &expires, BaseVersion: 1, Writer: GrantWriter{By: m.ID, Via: "dashboard", Card: "card-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if g2.ID != g.ID || g2.Version != 2 || g2.ExpiresAt == nil || !g2.ExpiresAt.Equal(expires) || g2.FromCard != "card-1" ||
		!slices.Equal(g2.Capabilities, []GrantCapability{CapObserve}) || !g2.CreatedAt.Equal(g.CreatedAt) {
		t.Fatalf("second version = %+v", g2)
	}

	r, err := db.RevokeGrant(ctx, m.ID, w.ID, phone)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != 3 || !r.Revoked || len(r.Capabilities) != 0 || r.ExpiresAt != nil {
		t.Fatalf("revoked grant = %+v", r)
	}
	again, err := db.RevokeGrant(ctx, m.ID, w.ID, phone)
	if err != nil || again.Version != 3 {
		t.Fatalf("revoking a revoked grant = %+v, %v; want version 3 unchanged", again, err)
	}
	got, err := db.GetGrant(ctx, m.ID, w.ID)
	if err != nil || got.Version != 3 || !got.Revoked {
		t.Fatalf("GetGrant after revoke = %+v, %v", got, err)
	}
	g4, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, BaseVersion: 3, Writer: phone})
	if err != nil || g4.Version != 4 || g4.Revoked {
		t.Fatalf("granting again after revoke = %+v, %v", g4, err)
	}
	if _, err = db.RevokeGrant(ctx, m.ID, "ws-none", phone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoking no grant = %v; want ErrNotFound", err)
	}

	entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range entries {
		if !e.Security || e.GrantID != g.ID || e.WorkspaceID != string(w.ID) || e.Member != m.ID {
			t.Errorf("audit entry %+v is not a security entry for the grant", e)
		}
		lines = append(lines, fmt.Sprintf("%s %d %s %s", e.Method, e.GrantVersion, e.Approval, e.CardID))
	}
	want := []string{"grant.set 4  ", "grant.revoke 3  ", "grant.set 2 card card-1", "grant.set 1  "}
	if !slices.Equal(lines, want) {
		t.Fatalf("audit = %q; want %q", lines, want)
	}
}

func TestGrantRefusesUnknownCapabilities(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	by := GrantWriter{By: m.ID, Via: "cli"}

	for _, caps := range [][]GrantCapability{{CapObserve, "sudo"}, {"releases"}} {
		if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: caps, Writer: by}); !errors.Is(err, ErrUnknownCapability) {
			t.Errorf("SetGrant(%q) = %v; want ErrUnknownCapability", caps, err)
		}
	}
	if _, err := db.SetCeiling(ctx, w.ID, []GrantCapability{"merge"}, 0, by); !errors.Is(err, ErrUnknownCapability) {
		t.Errorf("SetCeiling(merge) = %v; want ErrUnknownCapability", err)
	}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Writer: by}); err == nil {
		t.Error("SetGrant with no capability succeeded; want it refused")
	}
	if _, err := db.GetGrant(ctx, m.ID, w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused grant was stored: %v", err)
	}

	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: GrantCapabilities, Writer: by})
	if err != nil {
		t.Fatalf("every listed capability: %v", err)
	}
	if len(g.Capabilities) != len(GrantCapabilities) {
		t.Fatalf("stored %v; want all of %v", g.Capabilities, GrantCapabilities)
	}
	if _, err = db.db.Exec(`UPDATE delegate_grant_capabilities SET capability = 'sudo'`); err == nil {
		t.Error("delegate_grant_capabilities took an unknown capability")
	}
}

func TestCeilingDefaultAndVersions(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, admin := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	by := GrantWriter{By: admin.ID, Via: "dashboard", Device: "dev-laptop"}

	c, err := db.GetCeiling(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 0 || !slices.Equal(c.Capabilities, defaultCeiling) {
		t.Fatalf("default ceiling = %+v; want version 0 with %v", c, defaultCeiling)
	}
	c, err = db.SetCeiling(ctx, w.ID, append(DefaultCeiling(), CapMergeWhen), 0, by)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 1 || !slices.Contains(c.Capabilities, CapMergeWhen) || c.WrittenBy != admin.ID || c.WrittenDevice != "dev-laptop" {
		t.Fatalf("opened ceiling = %+v", c)
	}
	if _, err = db.SetCeiling(ctx, w.ID, nil, 0, by); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetCeiling from a stale base = %v; want ErrConflict", err)
	}
	if c, err = db.SetCeiling(ctx, w.ID, nil, 1, by); err != nil || c.Version != 2 || len(c.Capabilities) != 0 {
		t.Fatalf("closed ceiling = %+v, %v", c, err)
	}
	entries, err := db.ListAudit(ctx, AuditQuery{Member: admin.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Method != AuditCeilingSet || entries[0].GrantVersion != 2 || !entries[0].Security || entries[0].Target != string(w.ID) {
		t.Fatalf("ceiling audit = %+v", entries)
	}

	if err = db.DeleteWorkspace(ctx, w.ID); err != nil {
		t.Fatalf("a workspace with a ceiling and grants: %v", err)
	}
}

func TestPauseAndResume(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-phone"}

	if p, err := db.GetPause(ctx, m.ID); err != nil || p != nil {
		t.Fatalf("GetPause before Pause = %+v, %v; want none", p, err)
	}
	p, err := db.PauseDelegates(ctx, m.ID, phone)
	if err != nil || p.PausedBy != m.ID || p.Device != "dev-phone" || p.PausedAt.IsZero() {
		t.Fatalf("PauseDelegates = %+v, %v", p, err)
	}
	again, err := db.PauseDelegates(ctx, m.ID, GrantWriter{By: m.ID, Via: "assistant"})
	if err != nil || !again.PausedAt.Equal(p.PausedAt) || again.Device != "dev-phone" {
		t.Fatalf("a second Pause = %+v, %v; want the first kept", again, err)
	}
	ok, err := db.ResumeDelegates(ctx, m.ID, phone)
	if err != nil || !ok {
		t.Fatalf("ResumeDelegates = %v, %v; want true", ok, err)
	}
	if ok, err = db.ResumeDelegates(ctx, m.ID, phone); err != nil || ok {
		t.Fatalf("resuming twice = %v, %v; want false", ok, err)
	}
	if p, err = db.GetPause(ctx, m.ID); err != nil || p != nil {
		t.Fatalf("GetPause after Resume = %+v, %v; want none", p, err)
	}
	entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, e := range entries {
		if !e.Security || e.Target != string(m.ID) {
			t.Errorf("audit entry %+v is not a security entry for the member", e)
		}
		methods = append(methods, e.Method)
	}
	if !slices.Equal(methods, []string{AuditGrantResume, AuditGrantPause}) {
		t.Fatalf("audit methods = %q; want one resume and one pause", methods)
	}
}

// The grant migration keeps an existing database's audit and takes grants,
// ceilings and Pause on its members and workspaces.
func TestGrantMigrationOnAnExistingDatabase(t *testing.T) {
	t.Parallel()
	version := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "CREATE TABLE delegate_grants") }) + 1
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, version-1)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin) VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO audit (ts, member_id, via, method, workspace_id, target, code, security) VALUES (1, 'm1', 'cli', 'member.role', '', 'm1', 0, 1);`,
		testKey(t, "")); err != nil {
		t.Fatalf("seed v%d: %v", version-1, err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration to v%d): %v", version, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	old, err := db.ListAudit(ctx, AuditQuery{Member: "m1", Limit: 10})
	if err != nil || len(old) != 1 || old[0].Method != "member.role" || old[0].Approval != "" || old[0].GrantVersion != 0 {
		t.Fatalf("the existing audit entry after the migration = %+v, %v", old, err)
	}
	by := GrantWriter{By: "m1", Via: "cli"}
	g, err := db.SetGrant(ctx, GrantChange{Member: "m1", Workspace: "w1", Capabilities: []GrantCapability{CapObserve}, Writer: by})
	if err != nil || g.Version != 1 {
		t.Fatalf("SetGrant after the migration = %+v, %v", g, err)
	}
	c, err := db.GetCeiling(ctx, "w1")
	if err != nil || c.Version != 0 || !slices.Equal(c.Capabilities, defaultCeiling) {
		t.Fatalf("an existing workspace's ceiling = %+v, %v; want the default", c, err)
	}
	if _, err = db.PauseDelegates(ctx, "m1", by); err != nil {
		t.Fatalf("PauseDelegates after the migration: %v", err)
	}
	if _, err = db.db.Exec(`UPDATE audit SET approval = 'maybe'`); err == nil {
		t.Error("audit.approval took a value outside grant, rule, auto and card")
	}
}

func TestDelegateAuthorityReadsGrantCeilingAndPauseTogether(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	by := GrantWriter{By: m.ID, Via: "cli"}

	if _, err := db.DelegateAuthority(ctx, m.ID, "ws-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("authority in a missing workspace = %v; want ErrNotFound", err)
	}
	if _, err := db.PauseDelegates(ctx, m.ID, by); err != nil {
		t.Fatal(err)
	}
	a, err := db.DelegateAuthority(ctx, m.ID, w.ID)
	if err != nil || a.Grant != nil || a.Ceiling != nil || a.Pause != nil {
		t.Fatalf("authority with no grant = %+v, %v; want nothing read past the grant", a, err)
	}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: by})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetCeiling(ctx, w.ID, []GrantCapability{CapObserve}, 0, by); err != nil {
		t.Fatal(err)
	}
	a, err = db.DelegateAuthority(ctx, m.ID, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Grant == nil || a.Grant.ID != g.ID || a.Grant.Version != 1 || a.Ceiling == nil || a.Ceiling.Version != 1 ||
		!slices.Equal(a.Ceiling.Capabilities, []GrantCapability{CapObserve}) || a.Pause == nil || a.Pause.Via != "cli" {
		t.Fatalf("authority = grant %+v ceiling %+v pause %+v", a.Grant, a.Ceiling, a.Pause)
	}
}

func TestDelegateEngagedByAnyGrantOrPause(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	by := GrantWriter{By: m.ID, Via: "cli"}
	engaged := func(want bool, when string) {
		t.Helper()
		if got, err := db.DelegateEngaged(ctx, m.ID); err != nil || got != want {
			t.Fatalf("engaged %s = %v, %v; want %v", when, got, err, want)
		}
	}
	engaged(false, "with nothing")
	if _, err := db.PauseDelegates(ctx, m.ID, by); err != nil {
		t.Fatal(err)
	}
	engaged(true, "while paused")
	if _, err := db.ResumeDelegates(ctx, m.ID, by); err != nil {
		t.Fatal(err)
	}
	engaged(false, "after resume")
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve}, Writer: by}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RevokeGrant(ctx, m.ID, w.ID, by); err != nil {
		t.Fatal(err)
	}
	engaged(true, "with a revoked grant")
}
