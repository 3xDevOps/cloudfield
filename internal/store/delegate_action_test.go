package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func delegateState(t *testing.T, db *DB, member domain.MemberID, need string) string {
	t.Helper()
	var state string
	if err := db.db.QueryRow(`SELECT state FROM delegate_actions WHERE member_id = ? AND need_key = ?`, member, need).Scan(&state); err != nil {
		t.Fatalf("read the delegate action for %s: %v", need, err)
	}
	return state
}

// The delegate's answer is intended before it runs and done in the
// answer's own transaction, which writes nothing when that fails; a second call for the question is refused with
// the row it already holds; one marked failed takes a call again; a restart
// finds every intended call uncertain.
func TestDelegateActionOncePerNeed(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	now := time.Now().UTC()
	a := DelegateAction{Member: m.ID, NeedKey: "question:" + q.ID, Call: "question.answer", GrantID: "grant-1", GrantVersion: 2, At: now}

	if held, err := db.IntendDelegateAction(ctx, a); err != nil || held != nil {
		t.Fatalf("first intent = %+v, %v", held, err)
	}
	held, err := db.IntendDelegateAction(ctx, a)
	if !errors.Is(err, ErrDelegateActed) || held == nil || held.State != DelegateIntended || held.GrantID != "grant-1" || held.GrantVersion != 2 {
		t.Fatalf("second intent = %+v, %v; want it refused with the intended row", held, err)
	}

	reply := &RunMessage{WorkspaceID: ws.ID, FromRun: run.ID, Body: "answered", CorrelationID: q.ID, IdempotencyKey: "reply"}
	stray := DelegateAction{Member: m.ID, NeedKey: "question:q-never-intended"}
	if _, _, err = db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "yes", AnsweredBy: m.ID, At: now, Reply: reply, Delegate: &stray}); err == nil {
		t.Fatal("an answer whose delegate action was never intended closed the question")
	}
	if got, qerr := db.QuestionByID(ctx, q.ID); qerr != nil || got.State != "open" {
		t.Fatalf("question after a rolled-back answer = %+v, %v; want it open", got, qerr)
	}
	if n, cerr := db.CountUnackedRunMessages(ctx, run.ID); cerr != nil || n != 0 {
		t.Fatalf("mail after a rolled-back answer = %d, %v; want none", n, cerr)
	}
	var wrote *RunMessage
	if _, wrote, err = db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "yes", AnsweredBy: m.ID, At: now, Reply: reply, Delegate: &a}); err != nil || wrote == nil {
		t.Fatalf("answer = %+v, %v", wrote, err)
	}
	if got := delegateState(t, db, m.ID, a.NeedKey); got != DelegateDone {
		t.Fatalf("after the answer the action is %s, want done", got)
	}
	if held, err = db.IntendDelegateAction(ctx, a); !errors.Is(err, ErrDelegateActed) || held.State != DelegateDone {
		t.Fatalf("intent after the answer = %+v, %v; want it refused as done", held, err)
	}

	other := mustAsk(t, db, run.ID, "Tag it?")
	b := DelegateAction{Member: m.ID, NeedKey: "question:" + other.ID, Call: "question.answer", At: now}
	if _, err = db.IntendDelegateAction(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err = db.FailDelegateAction(ctx, m.ID, b.NeedKey, now); err != nil {
		t.Fatal(err)
	}
	if held, err = db.IntendDelegateAction(ctx, b); err != nil || held != nil || delegateState(t, db, m.ID, b.NeedKey) != DelegateIntended {
		t.Fatalf("intent after a failed call = %+v, %v; want it taken again", held, err)
	}
	if n, uerr := db.UncertainDelegateActions(ctx, now); uerr != nil || n != 1 {
		t.Fatalf("restart marked %d actions uncertain, %v; want the one intended", n, uerr)
	}
	if delegateState(t, db, m.ID, b.NeedKey) != DelegateUncertain || delegateState(t, db, m.ID, a.NeedKey) != DelegateDone {
		t.Fatal("a restart changed more than the intended action")
	}
	if held, err = db.IntendDelegateAction(ctx, b); !errors.Is(err, ErrDelegateActed) || held.State != DelegateUncertain {
		t.Fatalf("intent after a restart = %+v, %v; want an uncertain call never retried", held, err)
	}
}

// The delegate_actions migration runs on an existing database and checks
// its states.
func TestDelegateActionMigrationOnAnExistingDatabase(t *testing.T) {
	t.Parallel()
	version := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "CREATE TABLE delegate_actions") }) + 1
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, version-1)
	if _, err := raw.Exec(`INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1)`,
		testKey(t, "")); err != nil {
		t.Fatalf("seed v%d: %v", version-1, err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration to v%d): %v", version, err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.IntendDelegateAction(context.Background(), DelegateAction{Member: "m1", NeedKey: "question:q-1", Call: "question.answer", At: time.Now()}); err != nil {
		t.Fatalf("intent after the migration: %v", err)
	}
	if _, err = db.db.Exec(`UPDATE delegate_actions SET state = 'maybe'`); err == nil {
		t.Error("delegate_actions.state took a value outside intended, done, failed and uncertain")
	}
}
