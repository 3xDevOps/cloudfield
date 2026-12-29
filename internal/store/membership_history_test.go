package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMembershipHistory(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mustMember(t, db, "boss", domain.RoleSuperAdmin)
	a := mustMember(t, db, "a", domain.RoleAdmin)
	b := mustMember(t, db, "b", domain.RoleCollaborator)
	mustBind(t, db, a.ID, "10")
	if _, _, err := db.MembershipHistory(ctx, nil); err == nil {
		t.Fatal("history enabled")
	}
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	var pos *MembershipPosition
	var prev *Membership
	check := func() {
		t.Helper()
		c, events, err := db.MembershipHistory(ctx, pos)
		if err != nil {
			t.Fatal(err)
		}
		next := mustMembership(t, db, "10")
		if len(events) != 1 || events[0].Subject != "10" || events[0].MembershipPosition != c.MembershipPosition || !reflect.DeepEqual(events[0].Before, prev) || !reflect.DeepEqual(events[0].After, next) {
			t.Fatalf("events %+v", events)
		}
		pos = &c.MembershipPosition
		prev = next
	}
	check()
	if _, err := db.SetMemberRole(ctx, a.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	check()
	tx, err := db.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const remove = "DELETE FROM member_identities WHERE subject='10'"
	if _, err = tx.Exec(remove); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, events, readErr := db.MembershipHistory(ctx, pos); readErr != nil || len(events) != 0 {
		t.Fatal(events, readErr)
	}
	if _, err = db.db.Exec(remove); err != nil {
		t.Fatal(err)
	}
	check()
	mustBind(t, db, a.ID, "10")
	check()
	if _, err = db.db.Exec("UPDATE member_identities SET member_id=? WHERE subject='10'", b.ID); err != nil {
		t.Fatal(err)
	}
	check()
	for _, mutate := range []func(*MembershipPosition){
		func(p *MembershipPosition) { p.Version = 0 },
		func(p *MembershipPosition) { p.Version++ },
		func(p *MembershipPosition) { p.Stream = "other" },
		func(p *MembershipPosition) { p.Sequence++ },
		func(p *MembershipPosition) { p.Prefix = [32]byte{} },
	} {
		p := *pos
		mutate(&p)
		if _, _, err = db.MembershipHistory(ctx, &p); err == nil {
			t.Fatal(p)
		}
	}
	if _, err = db.db.Exec("DELETE FROM membership_history WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.MembershipHistory(ctx, nil); err == nil {
		t.Fatal("expected sequence validation")
	}
}

func TestMembershipHistoryMerge(t *testing.T) {
	db := openTestDB(t)
	if err := db.StartMembershipHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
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
	before := *mustMembership(t, db, "2001")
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
	c, events, err := db.MembershipHistory(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Membership{}
	for _, s := range []string{"2001", "2002", "2003"} {
		want[s] = *mustMembership(t, db, s)
	}
	if !reflect.DeepEqual(want, c.Roster) || c.Sequence != int64(len(events)) || want["2001"] == before {
		t.Fatal(c)
	}
}

func TestMembershipHistoryConcurrent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	a := mustMember(t, db, "a", domain.RoleCollaborator)
	mustBind(t, db, a.ID, "12")
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for i := range 10 {
			if _, err := db.db.Exec("UPDATE members SET pending=? WHERE id=?", 1-i%2, a.ID); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 10 {
		c, _, err := db.MembershipHistory(ctx, nil)
		if err != nil {
			t.Error(err)
			break
		}
		if int64(len(c.Roster)) != c.Sequence%2 {
			t.Error(c)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	c, _, err := db.MembershipHistory(ctx, nil)
	if err != nil || c.Sequence != 11 || len(c.Roster) != 1 {
		t.Fatal(c, err)
	}
}

func TestMembershipHistorySubjects(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	m := mustMember(t, db, "dev", domain.RoleCollaborator)
	mustBind(t, db, m.ID, "01")
	if err := db.StartMembershipHistory(ctx); err == nil {
		t.Fatal("expected canonical subject")
	}
	if _, err := db.db.Exec("UPDATE member_identities SET subject='1' WHERE subject='01'"); err != nil {
		t.Fatal(err)
	}
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.StartMembershipHistory(ctx); err == nil {
		t.Fatal("stream replaced")
	}
	if _, err := db.db.Exec("UPDATE member_identities SET subject='2' WHERE subject='1'"); err != nil {
		t.Fatal(err)
	}
	c, events, err := db.MembershipHistory(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Sequence != 1 || events[1].After != nil || events[2].Before != nil || len(c.Roster) != 1 || c.Roster["2"] != *mustMembership(t, db, "2") {
		t.Fatal(events)
	}
}

func TestMembershipHistoryCopy(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	m := mustMember(t, db, "dev", domain.RoleCollaborator)
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	base, _, err := db.MembershipHistory(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "copy.db")
	if _, err = db.db.Exec("VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	for _, d := range []*DB{db, other} {
		mustBind(t, d, m.ID, "10")
		if _, err = d.db.Exec("DELETE FROM member_identities WHERE subject='10'"); err != nil {
			t.Fatal(err)
		}
	}
	cursor, _, err := db.MembershipHistory(ctx, &base.MembershipPosition)
	if err != nil {
		t.Fatal(err)
	}
	mustBind(t, other, m.ID, "11")
	head, events, err := other.MembershipHistory(ctx, &base.MembershipPosition)
	if err != nil || head.Sequence <= cursor.Sequence || len(events) != 3 || events[1].After != nil || events[1].Sequence != cursor.Sequence {
		t.Fatal(events, err)
	}
	if c, changes, readErr := other.MembershipHistory(ctx, &cursor.MembershipPosition); !errors.Is(readErr, ErrMembershipUncertain) || c != nil || changes != nil {
		t.Fatal(c, changes, readErr)
	}
}

func TestMembershipHistorySubjectRange(t *testing.T) {
	if !canonicalMembershipSubject("9223372036854775807") {
		t.Fatal("maximum subject")
	}
	for _, s := range []string{"", "0", "01", "+1", "-1", "9223372036854775808", "10000000000000000000"} {
		if canonicalMembershipSubject(s) {
			t.Fatal(s)
		}
	}
}
