package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMembershipContractVector(t *testing.T) {
	type boundary struct {
		Seq    int64
		Prefix string
	}
	var v struct {
		V       int
		Stream  string
		Backup  int64 `json:"backup_at"`
		Fence   int64 `json:"fence_at"`
		Batches []struct {
			Name, Writer string
			From, To     boundary
			Changes      []struct {
				Seq           int64
				Subject       string
				Before, After *Membership
			}
			Roster map[string]Membership
		}
	}
	data, err := os.ReadFile("testdata/membership-contract-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != "a8bfa552dbda77163c8eccf3441c7b53e60dc7f859c6a025580485045ea0deac" {
		t.Fatal("unexpected v1 membership vector")
	}
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if v.V != 1 || len(v.Batches) != 8 || v.Backup != 4 || v.Fence != 15 {
		t.Fatal("invalid membership vector")
	}
	ctx := context.Background()
	db := openTestDB(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, execErr := db.db.ExecContext(ctx, query, args...); execErr != nil {
			t.Fatal(execErr)
		}
	}
	final := v.Batches[len(v.Batches)-1]
	for subject, m := range final.Roster {
		member := mustMember(t, db, "member"+subject, m.Role)
		mustBind(t, db, member.ID, subject)
		exec("UPDATE member_identities SET revision=? WHERE provider='github' AND subject=?", m.Revision, subject)
	}
	if err = db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	// Replace only the initial snapshot in this temporary database.
	exec("DELETE FROM membership_history")
	exec("UPDATE membership_stream SET stream=?,head=0", v.Stream)
	digest := sha256.New()
	digest.Write([]byte(v.Stream + "\x00"))
	pos := MembershipPosition{Version: v.V, Stream: v.Stream}
	digest.Sum(pos.Prefix[:0])
	var positions []MembershipPosition
	var want []MembershipChange
	roster := map[string]Membership{}
	checkBoundary := func(b boundary) {
		t.Helper()
		if b.Seq != pos.Sequence || b.Prefix != hex.EncodeToString(pos.Prefix[:]) {
			t.Fatalf("boundary %+v differs from %+v", b, pos)
		}
	}
	for _, batch := range v.Batches {
		checkBoundary(batch.From)
		// These labels describe the example. The store sees only the stream.
		writer := "one"
		if batch.From.Seq >= v.Fence {
			writer = "two"
		}
		if batch.Writer != writer || (batch.From.Seq < v.Fence && batch.To.Seq > v.Fence) {
			t.Fatalf("unexpected writer boundary for %s", batch.Name)
		}
		positions = append(positions, pos)
		for _, e := range batch.Changes {
			var m Membership
			if e.After != nil {
				m = *e.After
				roster[e.Subject] = m
			} else {
				delete(roster, e.Subject)
			}
			exec("INSERT INTO membership_history(seq,subject,role,revision) VALUES(?,?,?,?)", e.Seq, e.Subject, m.Role, m.Revision)
			digest.Write([]byte(e.Subject + "\x00" + string(m.Role) + "\x00" + m.Revision + "\x00"))
			digest.Sum(pos.Prefix[:0])
			pos.Sequence = e.Seq
			want = append(want, MembershipChange{MembershipPosition: pos, Subject: e.Subject, Before: e.Before, After: e.After})
		}
		checkBoundary(batch.To)
		if !maps.Equal(roster, batch.Roster) {
			t.Fatalf("%s replay differs", batch.Name)
		}
	}
	for _, from := range append(positions, pos) {
		c, events, readErr := db.MembershipHistory(ctx, &from)
		if readErr != nil {
			t.Fatalf("from %d: %v", from.Sequence, readErr)
		}
		if c.MembershipPosition != pos || !maps.Equal(c.Roster, final.Roster) {
			t.Fatalf("from %d: checkpoint %+v", from.Sequence, c)
		}
		suffix := want[from.Sequence:]
		if len(events) != len(suffix) {
			t.Fatalf("from %d: got %d changes, want %d", from.Sequence, len(events), len(suffix))
		}
		for i, e := range events {
			if !reflect.DeepEqual(e, suffix[i]) {
				t.Fatalf("from %d: change %d differs", from.Sequence, e.Sequence)
			}
		}
	}
	requireMismatch := func(from MembershipPosition) {
		t.Helper()
		if _, _, readErr := db.MembershipHistory(ctx, &from); !errors.Is(readErr, ErrMembershipUncertain) {
			t.Fatalf("from %d: expected inconsistent history, got %v", from.Sequence, readErr)
		}
	}
	for i, from := range positions {
		from.Prefix = positions[(i+1)%len(positions)].Prefix
		requireMismatch(from)
	}
	backup := positions[1]
	if backup.Sequence != v.Backup {
		t.Fatal("unexpected backup position")
	}
	requireClean := func() {
		t.Helper()
		c, _, readErr := db.MembershipHistory(ctx, &backup)
		if readErr != nil || c.MembershipPosition != pos || !maps.Equal(c.Roster, final.Roster) {
			t.Fatalf("expected original checkpoint: %v", readErr)
		}
	}
	requireClean()
	// An earlier revision can be valid in the stream but disagree with the live row.
	exec("UPDATE membership_history SET role='admin',revision='c2' WHERE seq=15")
	requireMismatch(backup)
	m := final.Roster["103"]
	exec("UPDATE membership_history SET role=?,revision=? WHERE seq=15", m.Role, m.Revision)
	requireClean()
	exec("UPDATE membership_stream SET head=head+1")
	requireMismatch(backup)
	exec("UPDATE membership_stream SET head=head-1")
	requireClean()
	exec("DELETE FROM membership_history WHERE seq=16")
	requireMismatch(backup)
	exec("UPDATE membership_stream SET head=15")
	requireMismatch(backup)
	next := final.Roster["105"]
	exec("INSERT INTO membership_history(seq,subject,role,revision) VALUES(16,'105',?,?)", next.Role, next.Revision)
	requireClean()
	exec("INSERT INTO membership_history(seq,subject,role,revision) VALUES(17,'106','viewer','f1')")
	requireMismatch(backup)
	exec("DELETE FROM membership_history WHERE seq=17")
	exec("UPDATE membership_stream SET head=16")
	requireClean()
	exec("DELETE FROM membership_history WHERE seq=12")
	requireMismatch(backup)
}

func TestMembershipContractWriters(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mustMember(t, db, "owner", domain.RoleSuperAdmin)
	keep := mustMember(t, db, "keep", domain.RoleAdmin)
	gone := &domain.Member{DisplayName: "gone", PublicKey: testKey(t, "gone"), Color: "#ffe119", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, gone); err != nil {
		t.Fatal(err)
	}
	mustBind(t, db, keep.ID, "104")
	mustBind(t, db, gone.ID, "103")
	if err := db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	prev, _, err := db.MembershipHistory(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range prev.Roster {
		seen[m.Revision] = true
	}
	// Each group is one statement. Compare subjects without assuming row order.
	check := func(groups ...map[string]domain.Role) {
		t.Helper()
		c, events, readErr := db.MembershipHistory(ctx, &prev.MembershipPosition)
		if readErr != nil {
			t.Fatal(readErr)
		}
		roster := maps.Clone(prev.Roster)
		p := prev.MembershipPosition
		for _, group := range groups {
			for len(group) > 0 {
				if len(events) == 0 {
					t.Fatalf("missing changes for %v", group)
				}
				e := events[0]
				events = events[1:]
				role, ok := group[e.Subject]
				if !ok || e.Sequence != p.Sequence+1 || e.Stream != p.Stream || e.Version != 1 || e.Prefix == p.Prefix {
					t.Fatalf("unexpected change %+v", e)
				}
				delete(group, e.Subject)
				p = e.MembershipPosition
				old, present := roster[e.Subject]
				if present != (e.Before != nil) || present && old != *e.Before {
					t.Fatalf("before mismatch at %d", e.Sequence)
				}
				if role == "" {
					if e.After != nil || !present {
						t.Fatal("expected removal")
					}
					delete(roster, e.Subject)
				} else {
					if e.After == nil || e.After.Role != role || seen[e.After.Revision] {
						t.Fatalf("after mismatch at %d", e.Sequence)
					}
					seen[e.After.Revision] = true
					roster[e.Subject] = *e.After
				}
			}
		}
		if len(events) != 0 || p != c.MembershipPosition || !maps.Equal(roster, c.Roster) {
			t.Fatalf("checkpoint mismatch %+v", c)
		}
		for subject, m := range roster {
			if *mustMembership(t, db, subject) != m {
				t.Fatalf("lookup mismatch for %s", subject)
			}
		}
		prev = c
	}
	first := mustMember(t, db, "first", domain.RoleAdmin)
	second := mustMember(t, db, "second", domain.RoleAdmin)
	mustBind(t, db, first.ID, "101")
	check(map[string]domain.Role{"101": domain.RoleAdmin})
	if _, err = db.db.ExecContext(ctx, "UPDATE member_identities SET member_id=? WHERE provider='github' AND subject='101'", second.ID); err != nil {
		t.Fatal(err)
	}
	check(map[string]domain.Role{"101": domain.RoleAdmin})
	if _, err = db.db.ExecContext(ctx, "UPDATE member_identities SET subject='106' WHERE provider='github' AND subject='101'"); err != nil {
		t.Fatal(err)
	}
	check(map[string]domain.Role{"101": ""}, map[string]domain.Role{"106": domain.RoleAdmin})
	if _, _, err = db.RemoveIdentity(ctx, "github", "103"); err != nil {
		t.Fatal(err)
	}
	check(map[string]domain.Role{"103": ""})
	mustBind(t, db, gone.ID, "103")
	check(map[string]domain.Role{"103": domain.RoleCollaborator})
	if _, err = db.SetMemberRole(ctx, gone.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	check(map[string]domain.Role{"103": domain.RoleViewer})
	now := time.Now().UTC()
	if err = db.CreateMergeCode(ctx, keep.ID, "code", now, now.Add(time.Minute)); err != nil {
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
	check(map[string]domain.Role{"103": domain.RoleAdmin},
		map[string]domain.Role{"103": domain.RoleAdmin, "104": domain.RoleAdmin},
		map[string]domain.Role{"103": domain.RoleViewer, "104": domain.RoleViewer})
	m, err := db.GetMemberByIdentity(ctx, "github", "103")
	if err != nil || m == nil || m.ID != keep.ID {
		t.Fatalf("merge rebind: %v", err)
	}
}
