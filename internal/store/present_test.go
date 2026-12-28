package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func addParkedRule(t *testing.T, db *DB, member domain.MemberID, ws domain.WorkspaceID, key string) PresentRequest {
	t.Helper()
	r := PresentRequest{MemberID: member, WorkspaceID: string(ws), Kind: "rule", Key: key, PayloadHash: "hash-" + key,
		Subject: `{"workspace":"` + string(ws) + `"}`, Reason: "You asked to be asked first.",
		Body:  `{"words":"ask me about database migrations first","nearest":{"path_glob":["**/migrations/**"]}}`,
		State: "parked", Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParkedAndNearestRoundTrip(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	r := addParkedRule(t, db, a.ID, ws.ID, "k1")

	err := db.inTx(ctx, func(tx *sql.Tx) error {
		_, perr := ParkedPresentRuleTx(ctx, tx, a.ID, r.ID, "another-hash")
		return perr
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("another hash: %v", err)
	}
	err = db.inTx(ctx, func(tx *sql.Tx) error {
		_, perr := ParkedPresentRuleTx(ctx, tx, b.ID, r.ID, r.PayloadHash)
		return perr
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member: %v", err)
	}
	err = db.inTx(ctx, func(tx *sql.Tx) error {
		got, perr := ParkedPresentRuleTx(ctx, tx, a.ID, r.ID, r.PayloadHash)
		if perr != nil {
			return perr
		}
		if got.Body != r.Body {
			t.Errorf("parked body %s, want %s", got.Body, r.Body)
		}
		return SavePresentRuleTx(ctx, tx, a.ID, r.ID, `{"rule_id":"rul-1","nearest":{"path_glob":["**/migrations/**"]}}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := db.PresentRequest(ctx, a.ID, r.ID)
	if err != nil || saved.State != "shown" || strings.Contains(saved.Body, "words") || !strings.Contains(saved.Body, "nearest") {
		t.Fatalf("saved %+v, %v", saved, err)
	}
	err = db.inTx(ctx, func(tx *sql.Tx) error {
		_, perr := ParkedPresentRuleTx(ctx, tx, a.ID, r.ID, r.PayloadHash)
		return perr
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("a saved request saved twice: %v", err)
	}
}

func TestPresentRuleRequestsNamingTakeMemberFirst(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	mine, other := addParkedRule(t, db, a.ID, ws.ID, "k1"), addParkedRule(t, db, a.ID, ws.ID, "k2")
	theirs := addParkedRule(t, db, b.ID, ws.ID, "k1")
	err := db.inTx(ctx, func(tx *sql.Tx) error {
		for id, rule := range map[string]string{mine.ID: "rul-1", other.ID: "rul-2"} {
			if err := SavePresentRuleTx(ctx, tx, a.ID, id, `{"rule_id":"`+rule+`"}`); err != nil {
				return err
			}
		}
		return SavePresentRuleTx(ctx, tx, b.ID, theirs.ID, `{"rule_id":"rul-1"}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.PresentRuleRequestsNaming(ctx, a.ID, "rul-1")
	if err != nil || len(got) != 1 || got[0].ID != mine.ID {
		t.Fatalf("got %+v, %v; want only %s", got, err, mine.ID)
	}
	if got, _ := db.PresentRuleRequestsNaming(ctx, b.ID, "rul-2"); len(got) != 0 {
		t.Fatalf("member-b read member-a's request: %+v", got)
	}
}

func TestForgetRuleScrubsRequestCopies(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	first, second, other := addParkedRule(t, db, a.ID, ws.ID, "k1"), addParkedRule(t, db, a.ID, ws.ID, "k2"), addParkedRule(t, db, a.ID, ws.ID, "k3")
	theirs := addParkedRule(t, db, b.ID, ws.ID, "k1")
	err := db.inTx(ctx, func(tx *sql.Tx) error {
		for id, rule := range map[string]string{first.ID: "rul-1", second.ID: "rul-2", other.ID: "rul-9"} {
			if err := SavePresentRuleTx(ctx, tx, a.ID, id, `{"rule_id":"`+rule+`"}`); err != nil {
				return err
			}
		}
		return SavePresentRuleTx(ctx, tx, b.ID, theirs.ID, `{"rule_id":"rul-1"}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	var closed []PresentRequest
	err = db.inTx(ctx, func(tx *sql.Tx) error {
		closed, err = ClosePresentRulesTx(ctx, tx, a.ID, []string{"rul-1", "rul-2"}, time.Now())
		return err
	})
	if err != nil || len(closed) != 2 {
		t.Fatalf("closed %d, %v; want 2", len(closed), err)
	}
	for _, id := range []string{first.ID, second.ID} {
		r, rerr := db.PresentRequest(ctx, a.ID, id)
		if rerr != nil || r.State != "closed" || r.Reason != "" || r.PayloadHash != "" || r.Body != "{}" || r.ClosedAt.IsZero() {
			t.Fatalf("request %s after Forget: %+v, %v", id, r, rerr)
		}
	}
	if r, _ := db.PresentRequest(ctx, a.ID, other.ID); r.State != "shown" {
		t.Fatalf("a request naming another rule was closed: %+v", r)
	}
	if r, _ := db.PresentRequest(ctx, b.ID, theirs.ID); r.State != "shown" {
		t.Fatalf("another member's request was closed: %+v", r)
	}
	err = db.inTx(ctx, func(tx *sql.Tx) error {
		_, perr := ParkedPresentRuleTx(ctx, tx, a.ID, first.ID, first.PayloadHash)
		return perr
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Save rule on a forgotten request: %v", err)
	}
}
