package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/shadow"
)

func recordPick(t *testing.T, db *DB, m domain.MemberID, key, pick string, version int, hidden bool) {
	t.Helper()
	door, card := shadow.DoorRecorded, ""
	if len(key) > 5 && key[:5] == "call:" {
		door, card = shadow.DoorPark, key[5:]
	}
	id, err := newID("shc")
	if err != nil {
		t.Fatal(err)
	}
	err = db.RecordCall(context.Background(), shadow.Row{ID: id, Hidden: hidden, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: m, Key: key, Workspace: "ws-1", Version: version}, Wake: "wb-1", Context: "ctx-1",
		Level: contextlevel.Own, Method: "question.answer", Params: json.RawMessage(`{}`), Door: door, CardID: card, Pick: pick,
	}})
	if err != nil {
		t.Fatal(err)
	}
}

func agreementOf(t *testing.T, db *DB, m domain.MemberID, key string) string {
	t.Helper()
	var a string
	if err := db.db.QueryRowContext(context.Background(), `SELECT agreement FROM assistant_picks WHERE member_id = ? AND item_key = ?`, m, key).Scan(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAgreementNeedsTheSameVersionAndNoStandingChoice(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	at := time.Unix(1_800_000_000, 0).UTC()

	replaced := shadow.QuestionItem("q-replaced")
	recordPick(t, db, m.ID, replaced, "opt-a", 1, true)
	if err := db.RevealPick(ctx, m.ID, replaced, shadow.Close{As: "answered", Answer: "opt-a", Actor: shadow.ActorPerson, Version: 2, At: at}); err != nil {
		t.Fatalf("the person's answer to the replaced question did not commit: %v", err)
	}
	if got := agreementOf(t, db, m.ID, replaced); got != "none" {
		t.Fatalf("an answer at v2 to a v1 pick recorded %q; want none", got)
	}

	always := shadow.PermissionItem("run-a", "req-1")
	recordPick(t, db, m.ID, always, "allow_once", 0, true)
	if err := db.RevealPick(ctx, m.ID, always, shadow.Close{As: "answered", Answer: "allow_once", Actor: shadow.ActorPerson,
		Voucher: "always:" + string(m.ID), At: at}); err != nil {
		t.Fatal(err)
	}
	if got := agreementOf(t, db, m.ID, always); got != "none" {
		t.Fatalf("a request closed by an Always allow reply recorded %q; want none", got)
	}

	for pick, want := range map[string]string{"opt-a": "same", "opt-b": "different"} {
		key := shadow.QuestionItem("q-" + pick)
		recordPick(t, db, m.ID, key, pick, 1, true)
		if err := db.RevealPick(ctx, m.ID, key, shadow.Close{As: "answered", Answer: "opt-a", Actor: shadow.ActorPerson, Version: 1, At: at}); err != nil {
			t.Fatal(err)
		}
		if got := agreementOf(t, db, m.ID, key); got != want {
			t.Fatalf("a v1 person answer to pick %s recorded %q; want %q", pick, got, want)
		}
	}

	if _, err := db.db.ExecContext(ctx, `UPDATE assistant_picks SET answer_actor = 'connector' WHERE member_id = ? AND item_key = ?`,
		m.ID, shadow.QuestionItem("q-opt-a")); err == nil {
		t.Fatal("the store kept agreement same on an answer that was not a person's")
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE assistant_picks SET closed_as = 'dismissed' WHERE member_id = ? AND item_key = ?`,
		m.ID, shadow.QuestionItem("q-opt-a")); err == nil {
		t.Fatal("the store kept agreement same on a dismissal")
	}
}

func TestCallItemCannotBeHidden(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	m := mustCreateMember(t, db)
	recordPick(t, db, m.ID, shadow.CallItem("card-1"), "", 0, false)
	if _, err := db.db.ExecContext(context.Background(), `UPDATE assistant_picks SET hidden = 1 WHERE member_id = ?`, m.ID); err == nil {
		t.Fatal("the store let a call item's pick be hidden")
	}
}
