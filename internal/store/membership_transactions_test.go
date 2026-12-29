package store

import (
	"context"
	"crypto/sha256"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMembershipTransactions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := templateDBPath(t)
	open := func() *DB {
		t.Helper()
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	writer := open()
	a := mustMember(t, writer, "a", domain.RoleAdmin)
	b := mustMember(t, writer, "b", domain.RoleCollaborator)
	mustBind(t, writer, a.ID, "10")
	mustBind(t, writer, b.ID, "20")
	if err := writer.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	reader := open()
	base, initial, err := reader.MembershipHistory(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	oldA, oldB := mustMembership(t, writer, "10"), mustMembership(t, writer, "20")
	if base.Sequence != 2 || !maps.Equal(base.Roster, map[string]Membership{"10": *oldA, "20": *oldB}) {
		t.Fatalf("initial checkpoint %+v", base)
	}
	want := base
	var changes []MembershipChange
	check := func() {
		t.Helper()
		got, events, err := reader.MembershipHistory(ctx, &base.MembershipPosition)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) || len(events) != len(changes) || (len(events) > 0 && !reflect.DeepEqual(events, changes)) {
			t.Fatalf("got %+v with %+v, want %+v with %+v", got, events, want, changes)
		}
	}
	// The writer stays open across both reads. Only committed checkpoints
	// are used to resume the stream.
	write := func(role domain.Role, from, to string, commit bool) {
		t.Helper()
		tx, err := writer.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		exec := func(query string, args ...any) {
			t.Helper()
			result, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("affected %d rows: %v", n, err)
			}
			check()
		}
		exec("UPDATE members SET role=? WHERE id=?", role, a.ID)
		exec("UPDATE member_identities SET subject=? WHERE provider='github' AND subject=?", to, from)
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write(domain.RoleViewer, "20", "30", true)
	newA, newB := mustMembership(t, writer, "10"), mustMembership(t, writer, "30")
	if newA.Role != domain.RoleViewer || newB.Role != oldB.Role || newA.Revision == oldA.Revision || newB.Revision == oldB.Revision {
		t.Fatalf("updated memberships %+v %+v", newA, newB)
	}
	changes = []MembershipChange{
		{Subject: "10", Before: oldA, After: newA},
		{Subject: "20", Before: oldB},
		{Subject: "30", After: newB},
	}
	digest := sha256.New()
	digest.Write([]byte(base.Stream + "\x00"))
	extend := func(e MembershipChange) {
		var m Membership
		if e.After != nil {
			m = *e.After
		}
		digest.Write([]byte(e.Subject + "\x00" + string(m.Role) + "\x00" + m.Revision + "\x00"))
	}
	for _, e := range initial {
		extend(e)
	}
	pos := base.MembershipPosition
	for i, e := range changes {
		extend(e)
		pos.Sequence++
		digest.Sum(pos.Prefix[:0])
		changes[i].MembershipPosition = pos
	}
	want = &MembershipCheckpoint{MembershipPosition: pos, Roster: map[string]Membership{"10": *newA, "30": *newB}}
	check()
	write(domain.RoleAdmin, "30", "20", false)
	check()
	for _, db := range []*DB{reader, writer} {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	reader = open()
	check()
}
