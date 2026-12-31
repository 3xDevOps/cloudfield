package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMembershipRevisionTx(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	a := mustMember(t, db, "a", domain.RoleAdmin)
	b := mustMember(t, db, "b", domain.RoleViewer)
	mustBind(t, db, a.ID, "10")
	before := *mustMembership(t, db, "10")
	begin := func() *sql.Tx {
		t.Helper()
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		return tx
	}
	check := func(tx *sql.Tx, member domain.MemberID, provider, subject string, want Membership, seq int64) {
		t.Helper()
		n, err := MembershipRevisionTx(ctx, tx, member, provider, subject, want)
		if n != seq || (err == nil) != (seq > 0) {
			t.Fatalf("sequence %d, error %v, expected %d", n, err, seq)
		}
	}
	check(nil, a.ID, "github", "10", before, 0)
	tx := begin()
	check(tx, a.ID, "github", "10", before, 0)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	mustBind(t, db, b.ID, "20")
	tx = begin()
	check(tx, a.ID, "github", "10", before, 1)
	check(tx, b.ID, "github", "10", before, 0)
	check(tx, a.ID, "other", "10", before, 0)
	check(tx, a.ID, "github", "010", before, 0)
	check(tx, a.ID, "github", "20", before, 0)
	check(tx, a.ID, "github", "10", Membership{Role: domain.RoleViewer, Revision: before.Revision}, 0)
	const remove = "DELETE FROM member_identities WHERE provider='github' AND subject='10'"
	if _, err := tx.ExecContext(ctx, remove); err != nil {
		t.Fatal(err)
	}
	check(tx, a.ID, "github", "10", before, 0)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, remove); err != nil {
		t.Fatal(err)
	}
	mustBind(t, db, a.ID, "10")
	after := *mustMembership(t, db, "10")
	tx = begin()
	check(tx, a.ID, "github", "10", before, 0)
	check(tx, a.ID, "github", "10", after, 4)
	if _, err := tx.ExecContext(ctx, "DELETE FROM membership_history WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	check(tx, a.ID, "github", "10", after, 0)
}
