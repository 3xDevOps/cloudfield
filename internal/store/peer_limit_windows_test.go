package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
)

func limitsTx(t *testing.T) *sql.Tx {
	t.Helper()
	db := openTestDB(t)
	tx, err := db.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err = tx.Exec(`
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin) VALUES
			('ws-one', 'one', 1, '{}', 'main', '', ''), ('ws-two', 'two', 1, '{}', 'main', '', '');
		INSERT INTO members (id, display_name, color, role, created_at) VALUES
			('mem-a', 'A', '', 'collaborator', 1), ('mem-b', 'B', '', 'collaborator', 1);`); err != nil {
		t.Fatal(err)
	}
	return tx
}

type limitRow struct {
	binding           peer.Binding
	request           peer.Request
	effective, state  string
	visible           bool
	expires, observed time.Time
	reuse             string
}

func (s limitRow) insert(t *testing.T, tx *sql.Tx, at time.Time) {
	t.Helper()
	r := s.request
	hash := r.Hash()
	subject, err := json.Marshal(r.Subject)
	if err != nil {
		t.Fatal(err)
	}
	var closed, expires any
	if s.expires.IsZero() {
		closed = at.UnixNano()
		if s.observed.After(at) {
			closed = s.observed.UnixNano()
		}
	} else {
		expires = s.expires.UnixNano()
	}
	var by string
	if s.state == "answered" {
		by = "server"
	}
	if _, err := tx.Exec(`INSERT INTO peer_request (
		id, workspace_id, from_member, to_member, origin, kind, effective_kind, subject,
		topic_tag, note, idempotency_key, payload_hash, state, answered_by, created_at,
		closed_at, expires_at, recipient_visible, reuse_of)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`,
		r.Key, r.Workspace, s.binding.Member, r.To, s.binding.Turn, r.Kind, s.effective, string(subject),
		r.Topic, r.Note, r.Key, hash[:], s.state, by, at.UnixNano(), closed, expires, s.visible, s.reuse); err != nil {
		t.Fatal(err)
	}
	if !s.observed.IsZero() {
		if _, err := tx.Exec(`INSERT INTO peer_answer (request_id, answer_kind, facts, cites, observed_at)
			VALUES (?, ?, '{}', '[]', ?)`, r.Key, r.Kind, s.observed.UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
}

func (s limitRow) check(t *testing.T, tx *sql.Tx, now time.Time, want string, wantErr error) {
	t.Helper()
	got, err := peer.Check(t.Context(), tx, s.binding, s.request, s.effective, now)
	if got != want || !errors.Is(err, wantErr) {
		t.Fatalf("peer.Check(%+v) = %q, %v, want %q, %v", s, got, err, want, wantErr)
	}
}

func limitRequest() limitRow {
	return limitRow{
		binding:   peer.Binding{Member: "mem-a", Turn: "turn-a"},
		request:   peer.Request{Workspace: "ws-one", To: "mem-b", Topic: "release", Kind: "decision", Key: "prq-next"},
		effective: "decision", state: "unavailable",
	}
}

func TestPeerRollingLimits(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, c := range []struct {
		name string
		max  int
	}{
		{"turn", 3}, {"asker", 30}, {"pair", 10}, {"human", 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			tx := limitsTx(t)
			next := limitRequest()
			if c.name == "human" {
				next.effective = "ask_person"
			}
			for i := range c.max {
				next.check(t, tx, now, "", nil)
				row := next
				row.request.Key = fmt.Sprintf("prq-%d", i)
				row.request.Topic = fmt.Sprintf("topic-%d", i)
				row.request.Workspace = "ws-two"
				if c.name != "turn" {
					row.binding.Turn = fmt.Sprintf("turn-%d", i)
				}
				if c.name == "asker" {
					row.request.To = domain.MemberID(fmt.Sprintf("mem-b%d", i))
				}
				if c.name == "human" && i%2 == 0 {
					row.request.Kind = "ask_person"
				}
				row.insert(t, tx, now)
			}
			next.check(t, tx, now.Add(24*time.Hour-time.Nanosecond), "", peer.ErrUnavailable)
			if c.name == "turn" {
				next.check(t, tx, now.Add(24*time.Hour), "", peer.ErrUnavailable)
				next.binding.Turn = "turn-b"
			}
			next.check(t, tx, now.Add(24*time.Hour), "", nil)
			reverse := next
			reverse.binding.Member, reverse.request.To = next.request.To, next.binding.Member
			reverse.check(t, tx, now, "", nil)
			if c.name == "human" {
				next.effective = "decision"
				next.check(t, tx, now, "", nil)
			}
		})
	}
}

func TestPeerTopicBoundIgnoresRequestsHiddenFromAsker(t *testing.T) {
	tx := limitsTx(t)
	now := time.Unix(1800000000, 0)
	row := limitRequest()
	row.insert(t, tx, now)
	row.request.Key = "prq-other"
	row.check(t, tx, now, "", peer.ErrUnavailable)
	row.binding.Member, row.request.To = row.request.To, row.binding.Member
	row.check(t, tx, now, "", nil)
	if _, err := tx.Exec(`UPDATE peer_request SET recipient_visible = 1`); err != nil {
		t.Fatal(err)
	}
	row.check(t, tx, now, "", peer.ErrUnavailable)
	if _, err := tx.Exec(`UPDATE peer_request SET revoked = 1`); err != nil {
		t.Fatal(err)
	}
	row.check(t, tx, now, "", nil)
}

func TestPeerTopicBothDirections(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, state := range []string{"pending", "passed_to_person", "answered"} {
		t.Run(state, func(t *testing.T) {
			tx := limitsTx(t)
			row := limitRequest()
			row.state, row.visible = state, true
			if state != "answered" {
				row.expires = now.Add(72 * time.Hour)
			}
			if state == "passed_to_person" {
				row.effective = "ask_person"
			}
			row.insert(t, tx, now)
			next := limitRequest()
			next.request.Workspace = "ws-two"
			next.request.Key = "prq-other"
			next.request.Kind, next.effective = "preference", "preference"
			end := now.Add(30 * time.Minute)
			if row.expires.After(end) {
				end = row.expires
			}
			for range 2 {
				next.check(t, tx, end.Add(-time.Nanosecond), "", peer.ErrUnavailable)
				next.check(t, tx, end, "", nil)
				next.binding.Member, next.request.To = next.request.To, next.binding.Member
			}
		})
	}
}

func TestPeerLimitReturnsWithoutWaiting(t *testing.T) {
	tx := limitsTx(t)
	now := time.Unix(1800000000, 0)
	row := limitRequest()
	row.effective, row.state = "ask_person", "passed_to_person"
	row.expires = now.Add(72 * time.Hour)
	row.insert(t, tx, now)
	row.request.Key = "prq-another"

	var before int
	if err := tx.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, err := peer.Check(ctx, tx, row.binding, row.request, row.effective, now.Add(time.Hour))
	if id != "" || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("pending topic: got %q, %v", id, err)
	}
	var changes int
	if err := tx.QueryRow("SELECT total_changes()").Scan(&changes); err != nil {
		t.Fatal(err)
	}
	if changes != before {
		t.Fatalf("limit check made %d changes", changes-before)
	}
}

func TestPeerFYILimitFollowsEffectiveKind(t *testing.T) {
	tx := limitsTx(t)
	now := time.Unix(1800000000, 0)
	row := limitRequest()
	row.request.Kind, row.effective, row.state = "fyi", "fyi", "pending"
	row.expires = now.Add(24 * time.Hour)
	row.insert(t, tx, now)
	row.request.Workspace, row.request.To = "ws-two", "mem-c"
	row.request.Key = "prq-another"
	row.check(t, tx, row.expires.Add(-time.Nanosecond), "", peer.ErrUnavailable)
	row.check(t, tx, row.expires, "", nil)
	row.effective = "ask_person"
	row.check(t, tx, now, "", nil)
}

func TestPeerCacheScopeAndOriginalClock(t *testing.T) {
	tx := limitsTx(t)
	now := time.Unix(1800000000, 0)
	original := limitRequest()
	original.visible, original.state, original.observed = true, "answered", now
	original.request.Kind, original.effective, original.request.Note = "why", "why", "Is this current?"
	original.insert(t, tx, now.Add(-time.Second))
	next := original
	next.binding.Turn = "turn-b"
	next.request.Key = "prq-second"
	at := now.Add(10*time.Minute - time.Nanosecond)
	next.check(t, tx, at, original.request.Key, nil)
	for _, change := range []func(*limitRow){
		func(r *limitRow) { r.request.Workspace = "ws-two" },
		func(r *limitRow) { r.request.Subject.Branch = "release" },
		func(r *limitRow) { r.request.Note = "Does it apply?" },
		func(r *limitRow) { r.request.Kind, r.effective = "doing", "doing" },
		func(r *limitRow) { r.effective = "ask_person" },
	} {
		other := next
		change(&other)
		other.check(t, tx, at, "", peer.ErrUnavailable)
	}
	other := next
	other.binding.Member = "mem-c"
	other.check(t, tx, at, "", nil)
	other = next
	other.request.To = "mem-c"
	other.check(t, tx, at, "", nil)

	next.reuse, next.observed = original.request.Key, time.Time{}
	next.insert(t, tx, at)
	next.request.Key = "prq-third"
	next.check(t, tx, now.Add(10*time.Minute), "", peer.ErrUnavailable)
	next.check(t, tx, now.Add(30*time.Minute-time.Second), "", nil)
	if _, err := tx.Exec(`DELETE FROM peer_answer`); err != nil {
		t.Fatal(err)
	}
	next.check(t, tx, at, "", peer.ErrUnavailable)
}

func TestPeerCacheChargesEveryFreshKey(t *testing.T) {
	tx := limitsTx(t)
	now := time.Unix(1800000000, 0)
	row := limitRequest()
	row.visible, row.state, row.observed = true, "answered", now
	row.insert(t, tx, now)
	row.reuse, row.observed = row.request.Key, time.Time{}
	for _, key := range []string{"prq-second", "prq-third"} {
		row.request.Key = key
		row.check(t, tx, now, row.reuse, nil)
		row.insert(t, tx, now)
	}
	row.request.Key = "prq-fourth"
	row.check(t, tx, now, "", peer.ErrUnavailable)
}

func TestPeerCacheReadOnly(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, kind := range []string{"hold", "fyi", "ask_person"} {
		t.Run(kind, func(t *testing.T) {
			tx := limitsTx(t)
			row := limitRequest()
			row.visible, row.state, row.observed = true, "answered", now
			row.request.Kind, row.effective = kind, kind
			if kind == "hold" {
				row.request.Subject = peer.Subject{Run: "run-demo", Until: now.Add(time.Hour).UnixNano()}
			}
			row.insert(t, tx, now)
			row.request.Key = "prq-another"
			row.check(t, tx, now, "", peer.ErrUnavailable)
		})
	}
}
