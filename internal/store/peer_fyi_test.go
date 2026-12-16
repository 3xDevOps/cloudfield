package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func newFYI(t *testing.T) *peerPolicyFixture {
	t.Helper()
	f := newPeerPolicyFixture(t)
	f.DB.SetAssistantMemory(true)
	if err := f.DB.MarkAssistantFirstPrompt(t.Context(), f.r.To, f.now); err != nil {
		t.Fatal(err)
	}
	f.b.Approval, f.b.CardID = "card", "card-a"
	f.r.Kind, f.r.Note = "fyi", "Queue is ready"
	f.r.Subject.Run = mustCreateRun(t, f.DB, f.r.Workspace, f.b.Member, domain.RunCompleted).ID
	return f
}

func (f *peerPolicyFixture) sendFYI(t *testing.T, check PeerCheck) {
	t.Helper()
	got, err := f.policy.SendFYI(t.Context(), f.b, f.r, check)
	if err != nil || got != (PeerReceipt{State: "unavailable"}) {
		t.Fatalf("sender result = %+v, %v", got, err)
	}
}

func (f *peerPolicyFixture) countFYI(t *testing.T, member domain.MemberID, want int) {
	t.Helper()
	if n, err := f.policy.CountFYI(t.Context(), member); err != nil || n != want {
		t.Fatalf("count = %d, %v, want %d", n, err, want)
	}
}

func (f *peerPolicyFixture) publishFYI(t *testing.T) string {
	t.Helper()
	enableTeamForTest(t, f.DB)
	f.enroll(t)
	f.sendFYI(t, f.Check)
	var id string
	if err := f.DB.db.QueryRow("SELECT id FROM peer_request WHERE recipient_visible AND state='pending'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFYIRequiresAuthorizedSender(t *testing.T) {
	f := newFYI(t)
	f.enroll(t)
	f.sendFYI(t, f.Check)
	f.count(t, "peer_request", 0)
	enableTeamForTest(t, f.DB)
	f.sendFYI(t, nil)
	deny := func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return peer.ErrUnavailable
	}
	f.sendFYI(t, deny)
	to := f.r.To
	f.r.To = "absent"
	f.sendFYI(t, deny)
	f.count(t, "peer_request", 0)
	f.r.To = to
	turn := f.b
	calls := 0
	check := func(ctx context.Context, _ *sql.Tx, b peer.Binding, p peer.Record, a, owner permissions.Actor, _ []peer.Read) error {
		calls++
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("expected bounded send")
		}
		if b != f.b || p.Binding != b || p.Request != f.r || p.RecipientVisible || a.ID != b.Member || owner.ID != f.r.To {
			t.Fatal("expected current turn and exact request")
		}
		if b != turn {
			return peer.ErrUnavailable
		}
		return nil
	}
	f.sendFYI(t, check)
	f.b = peer.Binding{Member: turn.Member, Turn: "next"}
	f.sendFYI(t, check)
	if calls != 2 {
		t.Fatalf("authorizations = %d", calls)
	}
	f.countFYI(t, to, 1)
	f.r.Note = "Other note"
	f.sendFYI(t, check)
	f.r.Key = "unused"
	f.sendFYI(t, check)
	f.r.Key, f.b = "ask-1", turn
	if _, err := f.policy.SendFYI(t.Context(), f.b, f.r, check); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("changed payload = %v", err)
	}
	f.count(t, "peer_request", 1)
}

func TestFYISenderSeesOnlyOwnAttempt(t *testing.T) {
	f := newFYI(t)
	enableTeamForTest(t, f.DB)
	f.enroll(t)
	f.policy.SignedIn = func(_ context.Context, _ *sql.Tx, member domain.MemberID) (bool, error) {
		if member == f.r.To {
			return false, errors.New("recipient sign-in")
		}
		return true, nil
	}
	f.sendFYI(t, f.Check)
	f.count(t, "peer_request WHERE recipient_visible", 0)
	f.policy.SignedIn = func(_ context.Context, _ *sql.Tx, member domain.MemberID) (bool, error) {
		return member == f.b.Member, nil
	}
	for _, key := range []string{"second", "third", "fourth", "fifth"} {
		f.r.Topic, f.r.Key = key, key
		f.sendFYI(t, f.Check)
	}
	f.count(t, "peer_request WHERE state='unavailable'", 3)
	rows, err := f.DB.ListAudit(t.Context(), AuditQuery{Member: f.b.Member, Method: "assistant.peer.fyi.unavailable", Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("sender delivery events = %d, %v", len(rows), err)
	}
}

func TestFYIRequiresAutomaticParticipants(t *testing.T) {
	for _, rule := range []string{"sender enrollment", "recipient enrollment", "ask", "mute", "sender sign-in", "recipient pause", "viewer", "workspace off"} {
		t.Run(rule, func(t *testing.T) {
			f := newFYI(t)
			enableTeamForTest(t, f.DB)
			ctx, ws := t.Context(), f.r.Workspace
			if rule != "sender enrollment" {
				if err := f.policy.Enroll(ctx, f.a, ws); err != nil {
					t.Fatal(err)
				}
			}
			if rule != "recipient enrollment" {
				if err := f.policy.Enroll(ctx, f.bDevice, ws); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch rule {
			case "ask":
				err = f.policy.SetMember(ctx, f.bDevice, ws, 1, "ask", false)
			case "mute":
				err = f.policy.SetMute(ctx, f.bDevice, ws, f.a.Member, 0, true)
			case "sender sign-in":
				f.signed[f.a.Member] = false
			case "recipient pause":
				_, err = f.DB.PauseDelegates(ctx, f.r.To, GrantWriter{By: f.r.To, Via: "dashboard", Device: string(f.bDevice.ID)})
			case "viewer":
				_, err = f.DB.db.Exec("UPDATE members SET role='viewer' WHERE id=?", f.r.To)
			case "workspace off":
				err = f.policy.SetWorkspace(ctx, f.admin, ws, 0, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.sendFYI(t, allowQuote)
			f.sendFYI(t, allowQuote)
			f.count(t, "peer_request WHERE state='unavailable' AND NOT recipient_visible", 1)
			f.countFYI(t, f.r.To, 0)
			f.count(t, "questions", 0)
			f.count(t, "push_cards", 0)
		})
	}
}

func (f *peerPolicyFixture) readTurn(_ context.Context, _ *sql.Tx, b peer.Binding, ws domain.WorkspaceID, subject peer.Subject) error {
	if b != (peer.Binding{Member: f.r.To, Turn: "turn-b"}) || ws != f.r.Workspace || subject != f.r.Subject {
		return peer.ErrUnavailable
	}
	return nil
}

func TestFYICountOnlyUntilAuthorizedRead(t *testing.T) {
	f := newFYI(t)
	ctx := t.Context()
	id := f.publishFYI(t)
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	f.countFYI(t, f.a.Member, 0)
	f.countFYI(t, f.admin.Member, 0)
	f.countFYI(t, b.Member, 1)
	for _, caller := range []peer.Binding{f.b, {Member: f.admin.Member, Turn: b.Turn}, {Member: b.Member}, {Member: b.Member, Turn: "other"}} {
		if got, err := f.policy.ReadFYI(ctx, caller, id, f.readTurn); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
			t.Fatalf("unauthorized read = %+v, %v", got, err)
		}
	}
	if got, err := f.policy.ReadFYI(ctx, b, id, nil); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
		t.Fatalf("unbound read = %+v, %v", got, err)
	}
	f.sendFYI(t, f.Check)
	f.countFYI(t, b.Member, 1)
	if got, err := f.Result(ctx, f.b, id); err != nil || got != (PeerReceipt{ID: id, State: "unavailable"}) {
		t.Fatalf("sender poll = %+v, %v", got, err)
	}

	type result struct {
		note peer.FYI
		err  error
	}
	ch := make(chan result, 2)
	for range cap(ch) {
		go func() {
			got, err := f.policy.ReadFYI(ctx, b, id, f.readTurn)
			ch <- result{got, err}
		}()
	}
	want := peer.FYI{Workspace: f.r.Workspace, Topic: f.r.Topic, Note: f.r.Note}
	delivered := 0
	for range cap(ch) {
		r := <-ch
		if r.err == nil && r.note == want {
			delivered++
		} else if !errors.Is(r.err, peer.ErrUnavailable) || r.note != (peer.FYI{}) {
			t.Fatalf("read = %+v", r)
		}
	}
	if delivered != 1 {
		t.Fatalf("read %d times", delivered)
	}
	f.sendFYI(t, f.Check)
	f.countFYI(t, b.Member, 0)
	f.count(t, "peer_request", 1)
	f.count(t, "peer_answer", 0)
	for _, member := range []domain.MemberID{f.b.Member, b.Member} {
		rows, err := f.DB.ListAudit(ctx, AuditQuery{Member: member, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range rows {
			if row.Target != id {
				continue
			}
			n++
			if row.WorkspaceID != "" || strings.Contains(fmt.Sprint(row), f.r.Note) || strings.Contains(fmt.Sprint(row), string(f.r.Subject.Run)) ||
				member == b.Member && (row.Method != "assistant.peer.fyi.read" || row.CardID != "" || row.Approval != "") {
				t.Fatalf("audit = %+v", row)
			}
		}
		if n != 1 {
			t.Fatalf("personal audit count = %d", n)
		}
	}
}

func TestFYICurrentPolicyAtDelivery(t *testing.T) {
	for _, rule := range []string{"team off", "sign-out", "revoked", "mute", "ask"} {
		t.Run(rule, func(t *testing.T) {
			f := newFYI(t)
			id := f.publishFYI(t)
			ctx, ws := t.Context(), f.r.Workspace
			var err error
			switch rule {
			case "team off":
				f.DB.memory.team.Store(false)
			case "sign-out":
				f.signed[f.r.To] = false
			case "revoked":
				err = f.DB.RevokeWorkspaceGrant(ctx, ws, f.a.Member, "")
			case "mute":
				if err = f.policy.SetMute(ctx, f.bDevice, ws, f.a.Member, 0, true); err == nil {
					err = f.policy.SetMute(ctx, f.bDevice, ws, f.a.Member, 1, false)
				}
			case "ask":
				err = f.policy.SetMember(ctx, f.bDevice, ws, 1, "ask", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.sendFYI(t, f.Check)
			f.countFYI(t, f.r.To, 0)
			b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
			if got, err := f.policy.ReadFYI(ctx, b, id, f.readTurn); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
				t.Fatalf("read = %+v, %v", got, err)
			}
		})
	}
}

func TestFYIOneOpenAcrossWorkspaces(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	ctx := t.Context()
	ws := &domain.Workspace{Name: "atlas"}
	if err := f.DB.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	for _, d := range []peer.Device{f.a, f.bDevice} {
		if err := f.DB.GrantWorkspace(ctx, ws.ID, d.Member, ""); err != nil {
			t.Fatal(err)
		}
	}
	first := f.r
	f.r.Workspace, f.r.Key, f.r.Topic = ws.ID, "second", "release"
	f.r.Subject = peer.Subject{}
	f.enroll(t)
	f.sendFYI(t, f.Check)
	f.count(t, "peer_request WHERE state='pending'", 1)
	second := f.r
	f.r = first
	if _, err := f.policy.ReadFYI(ctx, peer.Binding{Member: first.To, Turn: "turn-b"}, id, f.readTurn); err != nil {
		t.Fatal(err)
	}
	f.r.Key = "cooldown"
	f.sendFYI(t, f.Check)
	f.count(t, "peer_request WHERE state='pending'", 0)
	f.r = second
	f.sendFYI(t, f.Check)
	f.countFYI(t, f.r.To, 0)
	f.r.Key, f.r.Topic = "third", "next"
	f.sendFYI(t, f.Check)
	f.countFYI(t, f.r.To, 1)
}

func TestFYIExpiresWithoutWakeOrWait(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	f.now = f.now.Add(24*time.Hour - time.Nanosecond)
	f.countFYI(t, f.r.To, 1)
	f.now = f.now.Add(time.Nanosecond)
	f.countFYI(t, f.r.To, 0)
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	if got, err := f.policy.ReadFYI(t.Context(), b, id, f.readTurn); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
		t.Fatalf("expired read = %+v, %v", got, err)
	}
	if err := f.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.sendFYI(t, f.Check)
	f.count(t, "peer_request WHERE state='unavailable' AND expires_at IS NULL", 1)
	for _, table := range []string{"questions", "assistant_queue", "assistant_wakes", "push_cards", "peer_hold", "events"} {
		f.count(t, table, 0)
	}
}

func TestFYIReadRequiresCommittedAudit(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	if _, err := f.DB.db.Exec("CREATE TRIGGER require_audit BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	if got, err := f.policy.ReadFYI(t.Context(), b, id, f.readTurn); err == nil || got != (peer.FYI{}) {
		t.Fatalf("uncommitted read = %+v, %v", got, err)
	}
	f.countFYI(t, f.r.To, 1)
}

func TestFYIReadRechecksAtRelease(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	check := func(ctx context.Context, _ *sql.Tx, _ peer.Binding, _ domain.WorkspaceID, _ peer.Subject) error {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("expected bounded read")
		}
		f.signed[f.b.Member] = false
		return nil
	}
	if got, err := f.policy.ReadFYI(t.Context(), b, id, check); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
		t.Fatalf("sign-out = %+v, %v", got, err)
	}
	f.count(t, "audit WHERE method='assistant.peer.fyi.read'", 0)
}

func TestFYIBriefRequiresActiveAssistant(t *testing.T) {
	f := newFYI(t)
	f.publishFYI(t)
	ctx := t.Context()
	if _, err := f.DB.db.ExecContext(ctx, "UPDATE assistant_sessions SET first_prompt_at=NULL WHERE member_id=?", f.r.To); err != nil {
		t.Fatal(err)
	}
	f.policy.SignedIn = func(context.Context, *sql.Tx, domain.MemberID) (bool, error) {
		t.Fatal("expected no sign-in check")
		return false, nil
	}
	f.countFYI(t, f.r.To, 0)
	if err := f.DB.MarkAssistantFirstPrompt(ctx, f.r.To, f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.PutAssistantSettings(ctx, f.r.To, AssistantSettings{Off: true}); err != nil {
		t.Fatal(err)
	}
	f.countFYI(t, f.r.To, 0)
}

func TestFYISenderObservesOnlyAttempts(t *testing.T) {
	for _, state := range []string{"unread", "read", "signed out"} {
		t.Run(state, func(t *testing.T) {
			f := newFYI(t)
			ctx := t.Context()
			enableTeamForTest(t, f.DB)
			f.enroll(t)
			f.r.Subject = peer.Subject{}
			f.now = time.Now().UTC()
			f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
			f.signed[f.r.To] = state != "signed out"
			f.sendFYI(t, f.Check)
			f.signed[f.r.To] = true
			if state == "read" {
				var id string
				if err := f.DB.db.QueryRow("SELECT id FROM peer_request").Scan(&id); err != nil {
					t.Fatal(err)
				}
				if _, err := f.policy.ReadFYI(ctx, peer.Binding{Member: f.r.To, Turn: "turn-b"}, id, f.readTurn); err != nil {
					t.Fatal(err)
				}
			}
			query := f.r
			f.r.Topic, f.r.Key = "release", "second"
			f.sendFYI(t, f.Check)
			rows, err := f.DB.ListAudit(ctx, AuditQuery{Member: f.b.Member, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			var attempts int
			for _, e := range rows {
				if e.Target != "" {
					attempts++
					if e.Method != "assistant.peer.fyi.pending" || e.Via != "assistant" {
						t.Errorf("sender event = %q via %q", e.Method, e.Via)
					}
				}
			}
			if attempts != 2 {
				t.Errorf("attempts = %d", attempts)
			}
			f.r.Note = "Changed"
			if _, err := f.policy.SendFYI(ctx, f.b, f.r, f.Check); !errors.Is(err, peer.ErrConflict) {
				t.Errorf("authorized key change = %v", err)
			}
			f.countFYI(t, f.r.To, 1)
			f.now = f.now.Add(31 * time.Minute)
			query.Kind, query.Note, query.Key = "preference", "", "quote"
			rec, err := f.policy.AskShared(ctx, f.b, query, allowQuote)
			if err != nil || rec.State != "answered" || rec.Answer == nil {
				t.Fatalf("shared note = %+v, %v", rec, err)
			}
		})
	}
}

func TestFYIRetryChecksSenderAcrossMembershipChanges(t *testing.T) {
	f := newFYI(t)
	f.publishFYI(t)
	ctx := t.Context()
	f.r.Note = "A second note"
	var calls int
	allow := true
	check := func(_ context.Context, _ *sql.Tx, b peer.Binding, p peer.Record, a, _ permissions.Actor, _ []peer.Read) error {
		calls++
		if b != f.b || p.Request != f.r || a.ID != b.Member || !allow {
			return peer.ErrUnavailable
		}
		return nil
	}
	for _, grant := range []bool{true, false} {
		if !grant {
			if err := f.DB.RevokeWorkspaceGrant(ctx, f.r.Workspace, f.r.To, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, allow = range []bool{true, false} {
			calls = 0
			got, err := f.policy.SendFYI(ctx, f.b, f.r, check)
			if calls != 1 || got != (PeerReceipt{State: "unavailable"}) || allow && !errors.Is(err, peer.ErrConflict) || !allow && err != nil {
				t.Errorf("grant %t authorized %t: %d calls, receipt %+v, %v", grant, allow, calls, got, err)
			}
		}
	}
	f.count(t, "peer_request", 1)
}

func TestFYIAuditPaginationFollowsAttempts(t *testing.T) {
	var want []int64
	for _, state := range []string{"unread", "read", "signed out"} {
		f := newFYI(t)
		ctx := t.Context()
		enableTeamForTest(t, f.DB)
		f.enroll(t)
		f.signed[f.r.To] = state != "signed out"
		f.sendFYI(t, f.Check)
		f.signed[f.r.To] = true
		if state == "read" {
			var id string
			if err := f.DB.db.QueryRow("SELECT id FROM peer_request").Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := f.policy.ReadFYI(ctx, peer.Binding{Member: f.r.To, Turn: "turn-b"}, id, f.readTurn); err != nil {
				t.Fatal(err)
			}
		}
		for _, key := range []string{"second", "third"} {
			f.r.Key, f.r.Topic = key, key
			f.sendFYI(t, f.Check)
		}
		q := AuditQuery{Member: f.b.Member, Method: "assistant.peer.fyi.pending", Limit: 1}
		var seq []int64
		for range 3 {
			page, err := f.DB.ListAudit(ctx, q)
			if err != nil || len(page) != 1 {
				t.Fatalf("page = %d entries, %v", len(page), err)
			}
			q.Before = page[0].Seq
			seq = append(seq, q.Before)
		}
		if want == nil {
			want = seq
		}
		if !slices.Equal(seq, want) {
			t.Errorf("%s: got %v, want %v", state, seq, want)
		}
	}
}

func TestFYIRequiresDeliveryRecord(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	if _, err := f.DB.db.Exec("DELETE FROM audit WHERE target=? AND pending=1", id); err != nil {
		t.Fatal(err)
	}
	f.checkFYIUnavailable(t, id)
}
