package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
)

type peerFixture struct {
	PeerStore
	now time.Time
	b   peer.Binding
	r   peer.Request
}

func newPeerFixture(t *testing.T) *peerFixture {
	t.Helper()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	a, b := mustCreateMember(t, db), mustCreateTeammate(t, db)
	for _, member := range []domain.MemberID{a.ID, b.ID} {
		if err := db.GrantWorkspace(t.Context(), ws.ID, member, ""); err != nil {
			t.Fatal(err)
		}
	}
	f := &peerFixture{
		now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
		b:   peer.Binding{Member: a.ID, Turn: "turn-a"},
		r:   peer.Request{Workspace: ws.ID, To: b.ID, Kind: "working_on", Subject: peer.Subject{Run: "run-abcdefghjk"}, Topic: "queue", Key: "ask-1"},
	}
	f.DB = db
	f.Now = func() time.Time { return f.now }
	f.Check = func(_ context.Context, _ *sql.Tx, _ peer.Binding, rec peer.Record, asker, owner permissions.Actor, _ []peer.Read) error {
		if asker.ID != rec.Binding.Member || owner.ID != rec.Request.To {
			return peer.ErrUnavailable
		}
		return nil
	}
	return f
}

func (f *peerFixture) reserve(t *testing.T) string {
	t.Helper()
	got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || !fresh || got.State != "pending" || !strings.HasPrefix(got.ID, "prq-") || got.ExpiresAt == nil || !got.ExpiresAt.After(f.now) || got.ExpiresAt.After(f.now.Add(5*time.Second)) {
		t.Fatalf("reservation = %+v, %t, %v", got, fresh, err)
	}
	return got.ID
}

func (f *peerFixture) evidence() ([]peer.Read, *peer.Answer) {
	cite := peer.Citation{Method: "run.list", Target: string(f.r.Subject.Run), Version: "1"}
	reads := []peer.Read{{Method: cite.Method, Target: cite.Target, Version: cite.Version, AsMember: f.b.Member, At: f.now}}
	return reads, &peer.Answer{Kind: f.r.Kind, Facts: json.RawMessage(`{"state":"running"}`), Cites: []peer.Citation{cite}, ObservedAt: f.now}
}

func (f *peerFixture) answer(t *testing.T) string {
	t.Helper()
	id := f.reserve(t)
	reads, answer := f.evidence()
	if err := f.Finish(t.Context(), f.b, id, reads, answer); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *peerFixture) count(t *testing.T, table string, want int) {
	t.Helper()
	var n int
	if err := f.DB.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
		t.Fatalf("%s count = %d, %v, want %d", table, n, err, want)
	}
}

func TestPeerConcurrentRetryHasOneEffect(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	type result struct {
		receipt PeerReceipt
		fresh   bool
		err     error
	}
	ch := make(chan result, 8)
	for range cap(ch) {
		go func() {
			r, fresh, err := f.Reserve(t.Context(), f.b, f.r)
			ch <- result{r, fresh, err}
		}()
	}
	var id string
	var started int
	for range cap(ch) {
		got := <-ch
		if got.err != nil || got.receipt.State != "pending" || id != "" && got.receipt.ID != id {
			t.Fatalf("reservation = %+v", got)
		}
		id = got.receipt.ID
		if got.fresh {
			started++
		}
	}
	if started != 1 {
		t.Fatalf("started %d times", started)
	}
	f.count(t, "peer_request", 1)
	f.count(t, "audit", 1)
}

func TestPeerKeyBindsPayload(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	b := f.b
	b.Turn = "turn-b"
	rec, fresh, err := f.Reserve(t.Context(), b, f.r)
	if err != nil || fresh || rec.ID != id || rec.State != "answered" {
		t.Fatalf("retry = %+v %t %v", rec, fresh, err)
	}
	changed := f.r
	changed.Topic = "another"
	if _, _, err := f.Reserve(t.Context(), b, changed); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("changed key = %v", err)
	}
	if got, err := f.Result(t.Context(), b, id); err != nil || got.Answer == nil || got.AnsweredBy != "server" || got.Answer.Kind != f.r.Kind || string(got.Answer.Facts) != `{"state":"running"}` {
		t.Fatalf("answer = %+v %v", got, err)
	}
	b.Member = f.r.To
	if got, err := f.Result(t.Context(), b, id); !errors.Is(err, peer.ErrUnavailable) || got.ID != "" {
		t.Fatalf("other member = %+v %v", got, err)
	}
	f.count(t, "peer_request", 1)
	f.count(t, "peer_answer", 1)
	f.count(t, "peer_read", 1)
}

func TestPeerAuditFailureRollsBack(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	stop := func() {
		t.Helper()
		if _, err := f.DB.db.Exec("CREATE TRIGGER require_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END"); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	if got, fresh, err := f.Reserve(t.Context(), f.b, f.r); err == nil || fresh || got.ID != "" {
		t.Fatalf("reservation = %+v %t %v", got, fresh, err)
	}
	f.count(t, "peer_request", 0)
	if _, err := f.DB.db.Exec("DROP TRIGGER require_audit"); err != nil {
		t.Fatal(err)
	}
	id := f.reserve(t)
	stop()
	reads, answer := f.evidence()
	if err := f.Finish(t.Context(), f.b, id, reads, answer); err == nil {
		t.Fatal("expected audit failure")
	}
	f.count(t, "peer_answer", 0)
	f.count(t, "peer_read", 0)
	if got, err := f.Result(t.Context(), f.b, id); err != nil || got.State != "pending" {
		t.Fatalf("reservation = %+v %v", got, err)
	}
}

func TestPeerAuditHiddenFromWorkspaceAdmin(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	f.b.Approval, f.b.CardID = "card", "card-a"
	id := f.answer(t)
	rows, err := f.DB.ListAudit(t.Context(), AuditQuery{Member: "mem-admin", Workspaces: []domain.WorkspaceID{f.r.Workspace}, Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("workspace audit = %+v %v", rows, err)
	}
	rows, err = f.DB.ListAudit(t.Context(), AuditQuery{Member: f.b.Member, Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("personal audit = %+v %v", rows, err)
	}
	if rows[1].Approval != "card" || rows[1].CardID != f.b.CardID || rows[1].Via != "assistant" || rows[0].Via != "server" {
		t.Fatalf("attribution = %+v %+v", rows[0], rows[1])
	}
	for _, row := range rows {
		if row.Target != id || row.WorkspaceID != "" || row.Member != f.b.Member || strings.Contains(fmt.Sprint(row), string(f.r.To)) || strings.Contains(fmt.Sprint(row), f.r.Topic) {
			t.Fatalf("audit = %+v", row)
		}
	}
}

func TestPeerReceiptsRequireCurrentAccess(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	f.Check = func(_ context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
		if len(reads) == 1 && reads[0].AsMember == f.b.Member && reads[0].Target == string(f.r.Subject.Run) {
			return peer.ErrUnavailable
		}
		return nil
	}
	if got, err := f.Result(t.Context(), f.b, id); err != nil || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("result = %+v %v", got, err)
	}
	f.count(t, "peer_answer", 0)
}

func TestPeerRevokedAnswerReplaysUnavailable(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	if err := f.DB.RevokeWorkspaceGrant(t.Context(), f.r.Workspace, f.r.To, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.GrantWorkspace(t.Context(), f.r.Workspace, f.r.To, ""); err != nil {
		t.Fatal(err)
	}
	got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || got.ID != id || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("retry = %+v %t %v", got, fresh, err)
	}
	f.count(t, "peer_answer", 0)
}

func TestPeerTerminalStateIsFinal(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	if err := f.Finish(t.Context(), f.b, id, nil, nil); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("second finish = %v", err)
	}
	f.count(t, "peer_answer", 1)
	f.count(t, "audit", 2)
}

func TestPeerExpiryWithSwitchOff(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	f.now = f.now.Add(30 * 24 * time.Hour)
	if got, err := f.Result(t.Context(), f.b, id); !errors.Is(err, peer.ErrUnavailable) || got.Answer != nil {
		t.Fatalf("expired result = %+v %v", got, err)
	}
	f.Check = nil
	if err := f.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"peer_request", "peer_answer", "peer_read", "peer_hold"} {
		f.count(t, table, 0)
	}
	f.count(t, "audit", 2)
}

func TestPeerEveryPendingStateHasAFallback(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.reserve(t)
	f.now = f.now.Add(5 * time.Second)
	got, err := f.Result(t.Context(), f.b, id)
	if err != nil || got.State != "unavailable" || got.ExpiresAt != nil || got.Answer != nil {
		t.Fatalf("after deadline = %+v %v", got, err)
	}
	f.r.Key, f.r.Topic = "another", "another"
	id = f.reserve(t)
	f.now = f.now.Add(5 * time.Second)
	if err := f.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := f.DB.db.QueryRow("SELECT state FROM peer_request WHERE id=?", id).Scan(&state); err != nil || state != "unavailable" {
		t.Fatalf("reconciled = %q %v", state, err)
	}
	f.count(t, "audit", 4)
}

func TestPeerNeverUsedHasNoEffects(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	f.Check = nil
	if _, fresh, err := f.Reserve(t.Context(), f.b, f.r); err == nil || fresh {
		t.Fatal("policy required")
	}
	f.count(t, "peer_request", 0)
	f.Check = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return peer.ErrUnavailable
	}
	got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("unavailable = %+v %t %v", got, fresh, err)
	}
	f.count(t, "peer_request", 1)
	f.count(t, "peer_read", 0)
	f.count(t, "peer_answer", 0)
	f.count(t, "peer_hold", 0)
	var visible bool
	if err := f.DB.db.QueryRow("SELECT recipient_visible FROM peer_request").Scan(&visible); err != nil || visible {
		t.Fatalf("recipient visible = %t %v", visible, err)
	}
}

func TestPeerRecipientStateNeverChangesError(t *testing.T) {
	t.Parallel()
	for _, update := range []string{"UPDATE members SET pending=1 WHERE id=?", "UPDATE members SET role='viewer' WHERE id=?", "UPDATE members SET merged_into='mem-merged' WHERE id=?", "DELETE FROM members WHERE id=?"} {
		f := newPeerFixture(t)
		if _, err := f.DB.db.Exec(update, f.r.To); err != nil {
			t.Fatal(err)
		}
		got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
		if err != nil || fresh || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil || got.ID == "" {
			t.Fatalf("%s = %+v %t %v", update, got, fresh, err)
		}
		f.count(t, "peer_request", 1)
	}
}

func TestPeerEvidenceBindsAnswer(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.reserve(t)
	for _, change := range []func([]peer.Read, *peer.Answer){
		func(r []peer.Read, _ *peer.Answer) { r[0].AsMember = f.r.To },
		func(_ []peer.Read, a *peer.Answer) { a.Cites[0].Version = "2" },
		func(_ []peer.Read, a *peer.Answer) { a.Cites = nil },
		func(_ []peer.Read, a *peer.Answer) {
			a.Facts = json.RawMessage(`{"text":"` + strings.Repeat("a", 4096) + `"}`)
		},
		func(_ []peer.Read, a *peer.Answer) { a.Kind = "hold" },
	} {
		reads, answer := f.evidence()
		change(reads, answer)
		if err := f.Finish(t.Context(), f.b, id, reads, answer); !errors.Is(err, peer.ErrInvalid) {
			t.Fatalf("answer = %+v, %v", answer, err)
		}
	}
	f.count(t, "peer_read", 0)
	f.count(t, "peer_answer", 0)
	reads, _ := f.evidence()
	if err := f.Finish(t.Context(), f.b, id, reads, nil); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_read", 1)
	f.count(t, "peer_answer", 0)
}

func TestPeerExchangeFollowsMemberAndWorkspace(t *testing.T) {
	t.Parallel()
	for _, remove := range []string{"DELETE FROM members WHERE id=(SELECT to_member FROM peer_request)", "DELETE FROM members WHERE id=(SELECT from_member FROM peer_request)", "DELETE FROM workspaces WHERE id=(SELECT workspace_id FROM peer_request)"} {
		f := newPeerFixture(t)
		f.answer(t)
		if _, err := f.DB.db.Exec(remove); err != nil {
			t.Fatal(err)
		}
		f.count(t, "peer_request", 0)
		f.count(t, "peer_read", 0)
		f.count(t, "peer_answer", 0)
	}
}

func TestPeerCurrentWorkspaceOwnerKeepsReceipts(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.answer(t)
	ctx := t.Context()
	if _, err := f.DB.SetMemberRole(ctx, f.r.To, domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.SetWorkspaceOwner(ctx, f.r.Workspace, f.r.To, ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.Result(ctx, f.b, id)
	if err != nil || got.State != "answered" || got.Answer == nil {
		t.Fatalf("result = %+v %v", got, err)
	}
}

func TestPeerCompletionRecordsObservedReadsOnPolicyChange(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.reserve(t)
	reads, answer := f.evidence()
	f.Check = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return peer.ErrUnavailable
	}
	if err := f.Finish(t.Context(), f.b, id, reads, answer); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_read", 1)
	f.count(t, "peer_answer", 0)
	got, err := f.Result(t.Context(), f.b, id)
	if err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("result = %+v %v", got, err)
	}
}

func TestPeerRejoiningExtraWorkspaceRequiresFreshAnswer(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	ctx := t.Context()
	extra := domain.Workspace{Name: "another"}
	if err := f.DB.CreateWorkspace(ctx, &extra); err != nil {
		t.Fatal(err)
	}
	for _, member := range []domain.MemberID{f.b.Member, f.r.To} {
		if err := f.DB.GrantWorkspace(ctx, extra.ID, member, ""); err != nil {
			t.Fatal(err)
		}
	}
	run := domain.Run{WorkspaceID: f.r.Workspace, MemberID: f.r.To, Status: domain.RunCompleted, Mode: domain.LaunchTUI, Task: "docs",
		Extras: []domain.RunRepo{{WorkspaceID: extra.ID, Name: "extra", Path: "/repos/extra"}}}
	if err := f.DB.CreateRun(ctx, &run); err != nil {
		t.Fatal(err)
	}
	f.r.Subject.Run = run.ID
	id := f.answer(t)
	f.r.Key, f.r.Topic = "next", "next"
	f.r.Subject.Run = "run-other"
	other := f.answer(t)
	if err := f.DB.RevokeWorkspaceGrant(ctx, extra.ID, f.b.Member, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.GrantWorkspace(ctx, extra.ID, f.b.Member, ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.Result(ctx, f.b, id)
	if err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("extra workspace = %+v %v", got, err)
	}
	got, err = f.Result(ctx, f.b, other)
	if err != nil || got.State != "answered" || got.Answer == nil {
		t.Fatalf("single workspace = %+v %v", got, err)
	}
}

func TestPeerDeadlineIncludesPublicationChecks(t *testing.T) {
	t.Parallel()
	f := newPeerFixture(t)
	id := f.reserve(t)
	reads, answer := f.evidence()
	f.Check = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		f.now = f.now.Add(2 * time.Second)
		return nil
	}
	if err := f.Finish(t.Context(), f.b, id, reads, answer); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_read", 1)
	f.count(t, "peer_answer", 0)
	got, err := f.Result(t.Context(), f.b, id)
	if err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("result = %+v %v", got, err)
	}
}

func TestPeerReplayChecksCurrentTurn(t *testing.T) {
	for _, method := range []string{"result", "retry"} {
		t.Run(method, func(t *testing.T) {
			f := newPeerFixture(t)
			id := f.answer(t)
			current := peer.Binding{Member: f.b.Member, Turn: "later"}
			f.Check = func(_ context.Context, _ *sql.Tx, caller peer.Binding, rec peer.Record, _, _ permissions.Actor, _ []peer.Read) error {
				if rec.Binding != f.b {
					t.Fatalf("origin = %+v", rec.Binding)
				}
				if caller == current {
					return peer.ErrUnavailable
				}
				return nil
			}
			var got PeerReceipt
			var err error
			if method == "result" {
				got, err = f.Result(t.Context(), current, id)
			} else {
				got, _, err = f.Reserve(t.Context(), current, f.r)
			}
			if err != nil || got.Answer != nil || got.State != "unavailable" {
				t.Fatalf("later turn = %+v, %v", got, err)
			}
		})
	}
}

func TestPeerReplayDeadlineIncludesPolicyChecks(t *testing.T) {
	for _, pending := range []bool{true, false} {
		f := newPeerFixture(t)
		id := f.reserve(t)
		if !pending {
			reads, answer := f.evidence()
			if err := f.Finish(t.Context(), f.b, id, reads, answer); err != nil {
				t.Fatal(err)
			}
		}
		f.Check = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
			if pending {
				f.now = f.now.Add(2 * time.Second)
			} else {
				f.now = f.now.Add(30 * 24 * time.Hour)
			}
			return nil
		}
		got, err := f.Result(t.Context(), f.b, id)
		if err != nil || got.Answer != nil || got.State != "unavailable" || got.ExpiresAt != nil {
			t.Fatalf("pending %t = %+v, %v", pending, got, err)
		}
	}
}

func TestPeerLookupKeepsConnectionTimeout(t *testing.T) {
	f := newPeerFixture(t)
	f.DB.db.SetMaxOpenConns(1)
	if _, err := f.DB.db.Exec("PRAGMA busy_timeout=4321"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	f.Check = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return peer.ErrInvalid
	}
	if _, _, err := f.Reserve(ctx, f.b, f.r); !errors.Is(err, peer.ErrInvalid) {
		t.Fatalf("reserve: %v", err)
	}
	var timeout int
	if err := f.DB.db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 4321 {
		t.Fatalf("connection timeout = %d, %v", timeout, err)
	}
}
