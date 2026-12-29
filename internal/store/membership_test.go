package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func mustMembership(t *testing.T, db *DB, subject string) *Membership {
	t.Helper()
	m, err := db.LookupMembership(context.Background(), "github", subject)
	if err != nil {
		t.Fatalf("LookupMembership(%s): %v", subject, err)
	}
	return m
}

// mustChange reads subject's membership, which must exist with role and a
// revision not in seen, and adds that revision to seen.
func mustChange(t *testing.T, db *DB, subject string, role domain.Role, seen map[string]bool) {
	t.Helper()
	m := mustMembership(t, db, subject)
	if m == nil || m.Role != role || len(m.Revision) != 32 || seen[m.Revision] {
		t.Fatalf("membership of %s = %+v; want role %s with a revision outside %v", subject, m, role, seen)
	}
	seen[m.Revision] = true
}

func mustBind(t *testing.T, db *DB, member domain.MemberID, subject string) {
	t.Helper()
	if err := db.BindIdentity(context.Background(), &domain.Identity{Member: member, Provider: "github", Subject: subject}); err != nil {
		t.Fatalf("BindIdentity(%s): %v", subject, err)
	}
}

func mustMember(t *testing.T, db *DB, name string, role domain.Role) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: name, TailnetLogin: name + "@", Color: "#3cb44b", Role: role}
	if err := db.CreateMember(context.Background(), m); err != nil {
		t.Fatalf("CreateMember(%s): %v", name, err)
	}
	return m
}

func setColor(db *DB, id domain.MemberID, color string) error {
	_, _, err := db.SetMemberColor(context.Background(), id, color)
	return err
}

func TestMembershipRevisionFollowsWrites(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	mustMember(t, db, "boss", domain.RoleSuperAdmin)
	dev := mustMember(t, db, "dev", domain.RoleCollaborator)
	other := mustMember(t, db, "other", domain.RoleCollaborator)
	mustBind(t, db, dev.ID, "1001")
	mustBind(t, db, other.ID, "1002")
	seen, otherSeen := map[string]bool{}, map[string]bool{}
	mustChange(t, db, "1001", domain.RoleCollaborator, seen)
	mustChange(t, db, "1002", domain.RoleCollaborator, otherSeen)
	stable := mustMembership(t, db, "1001").Revision

	dev.DisplayName = "dev two"
	for what, err := range map[string]error{
		"display name":           db.UpdateMemberDisplayName(ctx, dev.ID, "dev one"),
		"color":                  setColor(db, dev.ID, "#ffe119"),
		"git identity":           db.UpdateMemberGitIdentity(ctx, dev.ID, "Dev", "dev@example.com"),
		"same role and approval": db.UpdateMember(ctx, dev),
	} {
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	if _, err := db.SetMemberRole(ctx, other.ID, domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	mustChange(t, db, "1002", domain.RoleAdmin, otherSeen)
	if got := mustMembership(t, db, "1001"); got.Revision != stable || got.Role != domain.RoleCollaborator {
		t.Fatalf("after unrelated writes = %+v; want revision %s kept", got, stable)
	}

	for _, role := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if _, err := db.SetMemberRole(ctx, dev.ID, role, ""); err != nil {
			t.Fatal(err)
		}
		mustChange(t, db, "1001", role, seen)
	}

	dev.Pending = true
	if err := db.UpdateMember(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if got, err := db.LookupMembership(ctx, "github", "1001"); !errors.Is(err, ErrMembershipUncertain) {
		t.Fatalf("pending member = %+v, %v; want ErrMembershipUncertain", got, err)
	}
	dev.Pending = false
	if err := db.UpdateMember(ctx, dev); err != nil {
		t.Fatal(err)
	}
	mustChange(t, db, "1001", domain.RoleCollaborator, seen)

	if _, err := db.UnlinkIdentity(ctx, dev.ID, "github", "1001"); err != nil {
		t.Fatal(err)
	}
	if got := mustMembership(t, db, "1001"); got != nil {
		t.Fatalf("unlinked account = %+v; want none", got)
	}
	mustBind(t, db, dev.ID, "1001")
	mustChange(t, db, "1001", domain.RoleCollaborator, seen)

	if _, _, err := db.RemoveIdentity(ctx, "github", "1001"); err != nil {
		t.Fatal(err)
	}
	mustBind(t, db, other.ID, "1001")
	mustChange(t, db, "1001", domain.RoleAdmin, seen)

	if err := db.DeleteMember(ctx, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"1001", "1002", "1003"} {
		if got := mustMembership(t, db, subject); got != nil {
			t.Fatalf("account %s with no member = %+v; want none", subject, got)
		}
	}
	again := mustMember(t, db, "other", domain.RoleAdmin)
	mustBind(t, db, again.ID, "1002")
	mustChange(t, db, "1002", domain.RoleAdmin, otherSeen)
}

func TestMembershipRevisionMovesWithMerge(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	keep := mustMember(t, db, "keep", domain.RoleCollaborator)
	gone := &domain.Member{DisplayName: "gone", PublicKey: testKey(t, "gone"), Color: "#ffe119", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, gone); err != nil {
		t.Fatal(err)
	}
	mustBind(t, db, keep.ID, "2001")
	mustBind(t, db, gone.ID, "2002")
	bystander := mustMember(t, db, "bystander", domain.RoleCollaborator)
	mustBind(t, db, bystander.ID, "2003")
	seen := map[string]bool{}
	mustChange(t, db, "2001", domain.RoleCollaborator, seen)
	mustChange(t, db, "2002", domain.RoleCollaborator, seen)
	unrelated := *mustMembership(t, db, "2003")

	if err := db.CreateMergeCode(ctx, keep.ID, "code", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	plan, err := db.PlanMerge(ctx, "code", gone.ID, "", now)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := db.ProposeMerge(ctx, MergeProposal{CodeHash: "code", Proposer: gone.ID, Keep: keep.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AcceptMerge(ctx, MergeAccept{ProposalID: pm.ProposalID, Caller: keep.ID, Digest: plan.Digest, Now: now}); err != nil {
		t.Fatal(err)
	}
	survivor, err := db.GetMember(ctx, keep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if survivor.Role != domain.RoleCollaborator {
		t.Fatalf("the kept member's role = %s; want it unchanged", survivor.Role)
	}
	mustChange(t, db, "2002", domain.RoleCollaborator, seen)
	mustChange(t, db, "2001", domain.RoleCollaborator, seen)
	if got := mustMembership(t, db, "2002"); got.Member != keep.ID {
		t.Fatalf("moved account still names %s, want the surviving member %s", got.Member, keep.ID)
	}
	if got := *mustMembership(t, db, "2003"); got != unrelated {
		t.Fatalf("another member's account after the merge = %+v; want %+v", got, unrelated)
	}
}

func TestMembershipRevisionSurvivesRollbackAndRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	dev := mustMember(t, db, "dev", domain.RoleCollaborator)
	mustBind(t, db, dev.ID, "3001")
	want := *mustMembership(t, db, "3001")

	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var inside string
	if _, err = tx.ExecContext(ctx, `UPDATE members SET role = 'viewer' WHERE id = ?`, dev.ID); err == nil {
		err = tx.QueryRowContext(ctx, `SELECT revision FROM member_identities WHERE subject = '3001'`).Scan(&inside)
	}
	if err != nil || inside == want.Revision {
		t.Fatalf("revision inside the role's transaction = %q, %v; want it replaced", inside, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := *mustMembership(t, db, "3001"); got != want {
		t.Fatalf("after rollback = %+v; want %+v", got, want)
	}

	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := *mustMembership(t, db, "3001"); got != want {
		t.Fatalf("after restart = %+v; want %+v", got, want)
	}
}

func TestMembershipLookupRefusesUncertainRows(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	dev := mustMember(t, db, "dev", domain.RoleCollaborator)
	mustBind(t, db, dev.ID, "4001")
	good := mustMembership(t, db, "4001").Revision
	for what, change := range map[string]string{
		"no revision":      `UPDATE member_identities SET revision = ''`,
		"revision spaces":  `UPDATE member_identities SET revision = 'a b'`,
		"revision too big": `UPDATE member_identities SET revision = '` + strings.Repeat("a", 129) + `'`,
		"unknown role":     `UPDATE members SET role = 'owner'`,
		"no role":          `UPDATE members SET role = ''`,
		"merged member":    `UPDATE members SET merged_into = 'mem-other'`,
		"pending member":   `UPDATE members SET pending = 1`,
	} {
		mustExec(t, db, change)
		if got, err := db.LookupMembership(context.Background(), "github", "4001"); !errors.Is(err, ErrMembershipUncertain) {
			t.Errorf("%s: %+v, %v; want ErrMembershipUncertain", what, got, err)
		}
		mustExec(t, db, `UPDATE members SET role = 'collaborator', merged_into = '', pending = 0`)
		mustExec(t, db, `UPDATE member_identities SET revision = ?`, good)
	}
	if got := mustMembership(t, db, "4001"); got == nil || got.Revision != good {
		t.Fatalf("restored row = %+v", got)
	}
}

// Every pair a reader sees is one the writer committed: a role never
// appears with another write's revision.
func TestMembershipReadsRoleAndRevisionTogether(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	mustMember(t, db, "boss", domain.RoleSuperAdmin)
	dev := mustMember(t, db, "dev", domain.RoleCollaborator)
	mustBind(t, db, dev.ID, "5001")
	committed := map[Membership]bool{*mustMembership(t, db, "5001"): true}
	done := make(chan struct{})
	read := make([]map[Membership]bool, 4)
	var wg sync.WaitGroup
	for i := range read {
		read[i] = map[Membership]bool{}
		wg.Go(func() {
			for {
				m, err := db.LookupMembership(ctx, "github", "5001")
				if err != nil || m == nil {
					t.Errorf("read during writes = %+v, %v", m, err)
					return
				}
				read[i][*m] = true
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	for i := range 60 {
		role := []domain.Role{domain.RoleViewer, domain.RoleAdmin, domain.RoleCollaborator}[i%3]
		if _, err := db.SetMemberRole(ctx, dev.ID, role, ""); err != nil {
			t.Fatal(err)
		}
		committed[*mustMembership(t, db, "5001")] = true
	}
	close(done)
	wg.Wait()
	if len(committed) != 61 {
		t.Fatalf("writer saw %d states; want 61 distinct", len(committed))
	}
	for _, seen := range read {
		for m := range seen {
			if !committed[m] {
				t.Fatalf("a reader saw %+v, which no write committed", m)
			}
		}
	}
}

func TestMembershipRevisionMigrationFromV207(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 207)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, tailnet_login, pending, color, role, created_at) VALUES
			('m0', 'Boss', 'boss@', 0, '#e6194b', 'super_admin', 1),
			('m1', 'Ada', 'ada@', 0, '#e6194b', 'admin', 1),
			('m2', 'Bob', 'bob@', 0, '#3cb44b', 'viewer', 2),
			('m3', 'Cy', 'cy@', 1, '#3cb44b', 'collaborator', 3);
		INSERT INTO member_identities (provider, subject, member_id, created_at) VALUES
			('github', '6001', 'm1', 1), ('github', '6002', 'm1', 1), ('github', '6003', 'm2', 2), ('github', '6004', 'm3', 3);`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v207): %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	seen := map[string]bool{}
	mustChange(t, db, "6001", domain.RoleAdmin, seen)
	mustChange(t, db, "6002", domain.RoleAdmin, seen)
	mustChange(t, db, "6003", domain.RoleViewer, seen)
	if got, lookupErr := db.LookupMembership(ctx, "github", "6004"); !errors.Is(lookupErr, ErrMembershipUncertain) {
		t.Fatalf("pending member after migration = %+v, %v; want ErrMembershipUncertain", got, lookupErr)
	}
	if _, err = db.SetMemberRole(ctx, "m2", domain.RoleCollaborator, ""); err != nil {
		t.Fatal(err)
	}
	mustChange(t, db, "6003", domain.RoleCollaborator, seen)
	mustBind(t, db, "m2", "6005")
	mustChange(t, db, "6005", domain.RoleCollaborator, seen)
}
