package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMembershipTransactions(t *testing.T) {
	path := templateDBPath(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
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
	checkFrom := func(after MembershipPosition, expected []MembershipChange) {
		t.Helper()
		got, events, readErr := reader.MembershipHistory(ctx, &after)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !reflect.DeepEqual(got, want) || len(events) != len(expected) || (len(events) > 0 && !reflect.DeepEqual(events, expected)) {
			t.Fatalf("got %+v with %+v, want %+v with %+v", got, events, want, expected)
		}
	}
	check := func() {
		t.Helper()
		checkFrom(base.MembershipPosition, changes)
	}
	// The writer stays open across both reads. Only committed checkpoints
	// are used to resume the stream.
	write := func(role domain.Role, from, to string, commit bool) Membership {
		t.Helper()
		tx, txErr := writer.db.BeginTx(ctx, nil)
		if txErr != nil {
			t.Fatal(txErr)
		}
		defer func() { _ = tx.Rollback() }()
		exec := func(query string, args ...any) {
			t.Helper()
			result, execErr := tx.ExecContext(ctx, query, args...)
			if execErr != nil {
				t.Fatal(execErr)
			}
			if n, countErr := result.RowsAffected(); countErr != nil || n != 1 {
				t.Fatalf("affected %d rows: %v", n, countErr)
			}
			check()
		}
		exec("UPDATE members SET role=? WHERE id=?", role, a.ID)
		mid := Membership{Role: role}
		if scanErr := tx.QueryRowContext(ctx, "SELECT revision FROM member_identities WHERE provider='github' AND subject='10'").Scan(&mid.Revision); scanErr != nil {
			t.Fatal(scanErr)
		}
		exec("UPDATE member_identities SET subject=? WHERE provider='github' AND subject=?", to, from)
		// Both writes actually reached the journal, including the attempt we roll back.
		var head int64
		if scanErr := tx.QueryRowContext(ctx, "SELECT head FROM membership_stream WHERE singleton=1").Scan(&head); scanErr != nil || head != want.Sequence+3 {
			t.Fatalf("writer head %d, want %d: %v", head, want.Sequence+3, scanErr)
		}
		if commit {
			txErr = tx.Commit()
		} else {
			txErr = tx.Rollback()
		}
		if txErr != nil {
			t.Fatal(txErr)
		}
		return mid
	}

	// Hold a read transaction across the commit while another reader polls.
	snapshot := open()
	tx, err := snapshot.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	checkSnapshot := func() {
		t.Helper()
		got, events, readErr := readMembershipHistory(ctx, tx, &base.MembershipPosition, true)
		if readErr != nil || !reflect.DeepEqual(got, base) || len(events) != 0 {
			t.Fatalf("snapshot changed: %+v %+v %v", got, events, readErr)
		}
	}
	checkSnapshot()
	write(domain.RoleViewer, "20", "15", true)
	checkSnapshot()
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	newA, newB := mustMembership(t, writer, "10"), mustMembership(t, writer, "15")
	if newA.Role != domain.RoleViewer || newB.Role != oldB.Role || newA.Revision == oldA.Revision || newB.Revision == oldB.Revision {
		t.Fatalf("updated memberships %+v %+v", newA, newB)
	}
	changes = []MembershipChange{
		{Subject: "10", Before: oldA, After: newA},
		{Subject: "20", Before: oldB},
		{Subject: "15", After: newB},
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
	want = &MembershipCheckpoint{MembershipPosition: pos, Roster: map[string]Membership{"10": *newA, "15": *newB}}
	check()
	write(domain.RoleAdmin, "15", "20", false)
	check()
	checkFrom(pos, nil)
	for _, db := range []*DB{reader, writer, snapshot} {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	reader = open()
	check()
	checkFrom(pos, nil)

	// A role change followed by a move of the same subject must retain
	// its intermediate revision and follow the last committed position.
	writer = open()
	mid := write(domain.RoleAdmin, "10", "7", true)
	moved := mustMembership(t, writer, "7")
	if mid.Revision == "" || mid.Revision == newA.Revision || mid.Revision == moved.Revision || moved.Role != mid.Role {
		t.Fatal("unexpected revisions on a role change and move")
	}
	next := []MembershipChange{
		{Subject: "10", Before: newA, After: &mid},
		{Subject: "10", Before: &mid},
		{Subject: "7", After: moved},
	}
	end := pos
	for i, e := range next {
		extend(e)
		end.Sequence++
		digest.Sum(end.Prefix[:0])
		next[i].MembershipPosition = end
	}
	want = &MembershipCheckpoint{MembershipPosition: end, Roster: map[string]Membership{"7": *moved, "15": *newB}}
	checkFrom(pos, next)
	changes = append(changes, next...)
	check()
}
