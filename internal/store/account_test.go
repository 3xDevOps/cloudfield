package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestHistoricalRunKeepsAccountMemberInUse(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	actor := mustCreateMember(t, db)
	account := mustCreateMember(t, db)
	run := &domain.Run{
		WorkspaceID:     workspace.ID,
		MemberID:        actor.ID,
		AccountMemberID: account.ID,
		Mode:            domain.LaunchTUI,
		Status:          domain.RunQueued,
	}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := db.DeleteMember(ctx, account.ID, ""); !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteMember account with dependent run: %v, want ErrInUse", err)
	}
}

func TestRunAccountMemberRoundTrips(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	actor := mustCreateMember(t, db)
	account := &domain.Member{
		DisplayName: "Account owner", PublicKey: testKey(t, "owner"),
		Color: "#4363d8", Role: domain.RoleCollaborator,
	}
	if err := db.CreateMember(ctx, account); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		WorkspaceID: workspace.ID, MemberID: actor.ID, AccountMemberID: account.ID,
		Task: "shared quota", Harness: "codex", Mode: domain.LaunchTUI,
		Status: domain.RunQueued,
	}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	got, err := db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.MemberID != actor.ID || got.AccountMember() != account.ID {
		t.Fatalf("run actor/account = %s/%s, want %s/%s", got.MemberID, got.AccountMember(), actor.ID, account.ID)
	}
}

func TestRunHomeMemberIsTheLauncherAndSurvivesHandoff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	launcher := mustCreateMember(t, db)
	owner := mustCreateMember(t, db)
	recipient := mustCreateMember(t, db)
	run := &domain.Run{
		WorkspaceID: workspace.ID, MemberID: launcher.ID, AccountMemberID: owner.ID,
		Task: "shared login", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning,
	}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := db.TransferRun(ctx, run.ID, recipient.ID); err != nil {
		t.Fatalf("TransferRun: %v", err)
	}
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{
		ID: "handoff-home", WorkspaceID: workspace.ID, RunID: run.ID,
		ActorID: recipient.ID, FromMemberID: recipient.ID, ToMemberID: owner.ID,
	}); err != nil {
		t.Fatalf("TransferRunWithHandoff: %v", err)
	}
	got, err := db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	got.HomeMemberID = recipient.ID
	if err = db.UpdateRun(ctx, got); err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	if got, err = db.GetRun(ctx, run.ID); err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.MemberID != owner.ID || got.HomeMemberID != launcher.ID || got.HomeMember() != launcher.ID {
		t.Fatalf("after handoffs owner/home = %s/%s (%s), want %s/%s", got.MemberID, got.HomeMemberID, got.HomeMember(), owner.ID, launcher.ID)
	}
	if err = db.DeleteMember(ctx, launcher.ID, ""); !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteMember of a run's home member: %v, want ErrInUse", err)
	}
}

func TestPersonalLoginMigrationPreservesAccountHistory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 220)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('owner', 'Ada', ?, '#e6194b', 'admin', 1),
			       ('launcher', 'Grace', ?, '#3cb44b', 'collaborator', 1);
		INSERT INTO workspaces (id, name, environment, base_branch, steer_others, origin, created_at)
			VALUES ('w1', 'legacy', '{}', 'main', '', '', 1);
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status,
		                  reason, branch, worktree, protected, created_at)
			VALUES ('shared', 'w1', 'launcher', 'owner', 'legacy', 'claude', 'tui', 'running', '', 'b1', '', 0, 1),
			       ('own', 'w1', 'launcher', 'launcher', 'legacy', 'claude', 'tui', 'running', '', 'b2', '', 0, 1);
		INSERT INTO account_shares (owner_member_id, grantee_member_id, created_at) VALUES ('owner', 'launcher', 1);
		INSERT INTO audit (ts, member_id, via, method, target, code, security) VALUES (1, 'owner', 'cli', 'account.share', 'launcher', 0, 1);
		INSERT INTO agent_logins (member_id, agent, id, name, position, automatic, shared, created_at) VALUES
			('owner', 'claude', 'default', 'default', 0, 0, 1, 1), ('owner', 'claude', 'lgn-work', 'work', 1, 1, 1, 1);
		UPDATE runs SET requested_account_member_id = 'launcher', account_login = 'lgn-work', fallback_order = '["owner"]' WHERE id = 'shared';
		INSERT INTO run_account_segments (run_id, seq, account_member_id, account_login, reason, started_at) VALUES
			('shared', 0, 'launcher', '', 'launch', 1), ('shared', 1, 'owner', 'lgn-work', 'usage limit', 2);
		INSERT INTO launch_defaults (member_id, agent, agents, permission, account_member_id, fallback_policy, fallback_order, source, updated_at)
			VALUES ('launcher', 'claude', '{"claude":{"model":"opus"}}', 'root', 'owner', 'ordered', '["owner"]', 'member', 1);
		INSERT INTO child_settings (member_id, enabled, off, updated_at) VALUES
			('launcher', 1, '[{"harness":"claude","account_member_id":"owner"},{"harness":"codex"},{"harness":"claude","account_member_id":"launcher"}]', 1);
	`, testKey(t, "owner"), testKey(t, "launcher")); err != nil {
		_ = raw.Close()
		t.Fatalf("seed legacy runs: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	var grants int
	if err := db.db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name = 'account_shares'`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("grant table after upgrade = %d, %v", grants, err)
	}
	if n := countRows(t, db, "audit"); n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}
	if logins, err := db.ListAgentLogins(ctx, "owner", "claude"); err != nil || len(logins) != 2 || logins[0].Automatic || !logins[1].Automatic || logins[1].ID != "lgn-work" {
		t.Fatalf("migrated logins = %+v, %v", logins, err)
	}
	checkUseAtLimit(t, db, "owner", "claude", domain.DefaultLogin, true)
	checkUseAtLimit(t, db, "owner", "claude", "lgn-work", true)
	if saved, err := db.LaunchDefaults(ctx, "launcher"); err != nil || saved.Agent != "claude" || saved.Agents["claude"].Model != "opus" || saved.Permission != domain.PermissionRoot || saved.Revision <= 1 {
		t.Fatalf("migrated defaults = %+v, %v", saved, err)
	}
	if settings, err := db.ChildSettings(ctx, "launcher"); err != nil || !settings.Enabled || len(settings.Off) != 2 || settings.Off[0].Harness != "codex" || settings.Off[1].Account != "launcher" {
		t.Fatalf("migrated subsession settings = %+v, %v", settings, err)
	}
	if segments, err := db.ListRunAccountSegments(ctx, "shared"); err != nil || len(segments) != 2 || segments[0].AccountMemberID != "launcher" || segments[1].AccountMemberID != "owner" || segments[1].AccountLogin != "lgn-work" {
		t.Fatalf("migrated account history = %+v, %v", segments, err)
	}
	if r, err := db.GetRun(ctx, "shared"); err != nil || r.MemberID != "launcher" || r.RequestedAccountMemberID != "launcher" || r.AccountLogin != "lgn-work" || len(r.Fallback.Order) != 0 {
		t.Fatalf("migrated session = %+v, %v", r, err)
	}
	for id, home := range map[domain.RunID]domain.MemberID{"shared": "owner", "own": "launcher"} {
		got, err := db.GetRun(context.Background(), id)
		if err != nil {
			t.Fatalf("GetRun %s: %v", id, err)
		}
		if got.HomeMemberID != "" || got.HomeMember() != got.AccountMember() || got.HomeMember() != home {
			t.Fatalf("migrated run %s home = %q (%s), want empty falling back to %s", id, got.HomeMemberID, got.HomeMember(), home)
		}
	}
}
