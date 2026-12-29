package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func mustAsk(t *testing.T, db *DB, run domain.RunID, text string) *Question {
	t.Helper()
	q := &Question{RunID: run, Source: QuestionFromReport, IdempotencyKey: text, Text: text}
	if _, err := db.CreateQuestion(context.Background(), q, 3); err != nil {
		t.Fatalf("ask %q: %v", text, err)
	}
	return q
}

func endRun(t *testing.T, db *DB, run domain.RunID) {
	t.Helper()
	if _, err := db.db.ExecContext(context.Background(), `UPDATE runs SET status = 'completed' WHERE id = ?`, run); err != nil {
		t.Fatal(err)
	}
}

// A live subsession's open questions count against its lead's cap of
// three; once the subsessions end, theirs count against no one, though
// they stay open.
func TestQuestionCapCountsOnlyLiveRunsOfTheLead(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	var subs []domain.RunID
	for i := range 3 {
		sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
		if _, err := db.db.ExecContext(ctx, `INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id,
			owner_member_id, account_member_id, harness, mode, purpose, task, base_commit, idempotency_key, request_hash, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'claude', 'tui', 'work', 'task', 'abc', ?, 'h', 'started', 1)`,
			sub.ID, lead.ID, lead.ID, lead.ID, ws.ID, m.ID, m.ID, fmt.Sprintf("child-%d", i)); err != nil {
			t.Fatal(err)
		}
		mustAsk(t, db, sub.ID, fmt.Sprintf("Which fixture for part %d?", i))
		subs = append(subs, sub.ID)
	}
	held := &Question{RunID: lead.ID, Source: QuestionFromAsk, IdempotencyKey: "lead-1", Text: "Ship it?"}
	if _, err := db.CreateQuestion(ctx, held, 3); !errors.Is(err, ErrQuestionCap) {
		t.Fatalf("lead's question with three live subsessions asking = %v, want ErrQuestionCap", err)
	}
	for _, sub := range subs {
		endRun(t, db, sub)
	}
	if created, err := db.CreateQuestion(ctx, held, 3); err != nil || !created {
		t.Fatalf("lead's question after its subsessions ended = %v, %v", created, err)
	}
	if q, err := db.QuestionByID(ctx, mustAsk(t, db, lead.ID, "Which fixture for part 0?").ID); err != nil || q.State != "open" {
		t.Fatalf("lead's second question = %+v, %v", q, err)
	}
	ended, err := db.QuestionByID(ctx, held.ID)
	if err != nil || ended.OwnerMemberID != m.ID || ended.WorkspaceID != ws.ID {
		t.Fatalf("question = %+v, %v; want the run's owner and workspace", ended, err)
	}
}

// Only one change from open wins, and the winner alone writes its reply.
func TestCloseQuestionHasOneWinner(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	reply := func(key string) *RunMessage {
		return &RunMessage{WorkspaceID: ws.ID, FromRun: run.ID, ToRun: run.ID, Body: key, CorrelationID: q.ID, IdempotencyKey: key}
	}
	now := time.Now().UTC()
	if _, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "defaulted", Kind: "default", At: now, Reply: reply("default")}); err != nil || wrote == nil || wrote.ToRun != run.ID {
		t.Fatalf("default = %+v, %v", wrote, err)
	}
	got, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "yes", AnsweredBy: m.ID, At: now, Reply: reply("answer")})
	if !errors.Is(err, ErrQuestionClosed) || wrote != nil || got.State != "defaulted" {
		t.Fatalf("answer after the default = %+v, %+v, %v; want it to lose", got, wrote, err)
	}
	if n, err := db.CountUnackedRunMessages(ctx, run.ID); err != nil || n != 1 {
		t.Fatalf("unread = %d, %v; want only the winner's reply", n, err)
	}
}

func questionsWorkspace(t *testing.T, db *DB) *domain.Workspace {
	t.Helper()
	ws := mustCreateWorkspace(t, db)
	if err := db.SetWorkspaceQuestions(context.Background(), ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	return ws
}

// With the questions setting off nothing changes a question, and the
// default is taken only while its run is live, both checked in the
// change's own transaction.
func TestQuestionChangesNeedTheSettingAndALiveRunForTheDefault(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	now := time.Now().UTC()
	if err := db.SetWorkspaceQuestions(ctx, ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []QuestionClose{{To: "answered", Kind: "words", AnsweredBy: m.ID}, {To: "defaulted", Kind: "default"}} {
		c.ID, c.Answer, c.At = q.ID, "yes", now
		if _, _, err := db.CloseQuestion(ctx, c); !errors.Is(err, ErrQuestionsOff) {
			t.Fatalf("%s with questions off = %v, want ErrQuestionsOff", c.To, err)
		}
	}
	endRun(t, db, run.ID)
	if _, err := db.DismissQuestion(ctx, q.ID, m.ID, "", now); !errors.Is(err, ErrQuestionsOff) {
		t.Fatalf("dismiss with questions off = %v, want ErrQuestionsOff", err)
	}
	if err := db.SetWorkspaceQuestions(ctx, ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if got, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "defaulted", Kind: "default", Answer: "yes", At: now}); !errors.Is(err, ErrQuestionClosed) || got.State != "open" {
		t.Fatalf("default after the run ended = %+v, %v; want it refused and the question open", got, err)
	}
}

// An answer to an ended subsession's question goes to its live parent
// while it is still attached, as its reports do; a detached one's, which
// nothing would read, is refused, and so is a needs-input question's of
// an attached one, whose answer is a prompt and not mail.
func TestAnswerOfAnEndedSubsessionGoesToItsAttachedParent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	now := time.Now().UTC()
	for _, detached := range []bool{false, true} {
		sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
		attachChild(t, db, lead, sub)
		if detached {
			if _, err := db.db.ExecContext(ctx, `UPDATE run_children SET detached = 1 WHERE run_id = ?`, sub.ID); err != nil {
				t.Fatal(err)
			}
		}
		q := mustAsk(t, db, sub.ID, "Which fixture?")
		endRun(t, db, sub.ID)
		mail := func(body string) *RunMessage {
			return &RunMessage{WorkspaceID: ws.ID, FromRun: sub.ID, Body: body, CorrelationID: q.ID, IdempotencyKey: "question:" + q.ID + ":answered"}
		}
		_, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "a", AnsweredBy: m.ID, At: now,
			Reply: mail("to the asker"), ParentReply: mail("to the parent")})
		switch {
		case detached && !errors.Is(err, ErrQuestionNoReader):
			t.Fatalf("detached subsession's answer = %+v, %v; want ErrQuestionNoReader", wrote, err)
		case detached:
			if got, getErr := db.QuestionByID(ctx, q.ID); getErr != nil || got.State != "open" {
				t.Fatalf("refused answer left %+v, %v; want it open", got, getErr)
			}
		case err != nil:
			t.Fatalf("attached subsession's answer = %v", err)
		case wrote == nil || wrote.ToRun != lead.ID || wrote.Body != "to the parent":
			t.Fatalf("attached subsession's answer = %+v, want the parent's mail to %s", wrote, lead.ID)
		}
	}
	sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	attachChild(t, db, lead, sub)
	needs := &Question{RunID: sub.ID, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:1", Text: "Which region?", Urgency: "blocking"}
	if _, err := db.CreateQuestion(ctx, needs, 0); err != nil {
		t.Fatal(err)
	}
	endRun(t, db, sub.ID)
	if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: needs.ID, To: "answered", Kind: "words", Answer: "eu-west", AnsweredBy: m.ID, At: now}); !errors.Is(err, ErrQuestionNoReader) {
		t.Fatalf("needs-input answer of an ended subsession = %v, want ErrQuestionNoReader", err)
	}
}

// A person dismisses an open question only once its run ended, and
// archiving a run dismisses its open questions.
func TestQuestionsOfEndedRunsAreDismissed(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Backport it?")
	now := time.Now().UTC()
	if _, err := db.DismissQuestion(ctx, q.ID, m.ID, "", now); !errors.Is(err, ErrQuestionRunLive) {
		t.Fatalf("dismiss while live = %v, want ErrQuestionRunLive", err)
	}
	endRun(t, db, run.ID)
	if got, err := db.DismissQuestion(ctx, q.ID, m.ID, "", now); err != nil || got.State != "dismissed" || got.AnsweredBy != m.ID {
		t.Fatalf("dismiss after the run ended = %+v, %v", got, err)
	}
	if _, err := db.DismissQuestion(ctx, q.ID, m.ID, "", now); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("second dismiss = %v, want ErrQuestionClosed", err)
	}

	other := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	open := mustAsk(t, db, other.ID, "Rename the flag?")
	endRun(t, db, other.ID)
	if archived, err := db.SetRunArchived(ctx, other.ID, &now); err != nil || !archived {
		t.Fatalf("archive = %v, %v", archived, err)
	}
	if got, err := db.QuestionByID(ctx, open.ID); err != nil || got.State != "dismissed" {
		t.Fatalf("question of an archived run = %+v, %v; want dismissed", got, err)
	}
}

// A needs-input answer whose delivery failed goes back to what the
// question is now: open while still current, superseded once the run
// asked a newer needs-input question, dismissed once the run was
// archived; and the state it ends in is returned.
func TestReopenQuestionResolvesAgainstWhatHappenedMeanwhile(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	now := time.Now().UTC()
	needsInput := func(run domain.RunID, text string) *Question {
		q := &Question{RunID: run, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + text, Text: text, Urgency: "blocking"}
		if _, err := db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		return q
	}
	answer := func(q *Question) {
		if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "eu-west", AnsweredBy: m.ID, At: now}); err != nil {
			t.Fatal(err)
		}
	}
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := needsInput(run.ID, "Which region?")
	answer(q)
	if state, err := db.ReopenQuestion(ctx, q.ID, m.ID, now); err != nil || state != "open" {
		t.Fatalf("reopen while current = %q, %v; want open", state, err)
	}
	answer(q)
	needsInput(run.ID, "Which zone?")
	if state, err := db.ReopenQuestion(ctx, q.ID, m.ID, now); err != nil || state != "superseded" {
		t.Fatalf("reopen after a newer needs-input = %q, %v; want superseded", state, err)
	}
	if state, err := db.ReopenQuestion(ctx, q.ID, m.ID, now); err != nil || state != "superseded" {
		t.Fatalf("reopen of a question no longer answered = %q, %v; want its state, superseded", state, err)
	}

	archived := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q = needsInput(archived.ID, "Which region?")
	answer(q)
	if _, err := db.db.ExecContext(ctx, `UPDATE runs SET status = 'completed', archived_at = 1 WHERE id = ?`, archived.ID); err != nil {
		t.Fatal(err)
	}
	if state, err := db.ReopenQuestion(ctx, q.ID, m.ID, now); err != nil || state != "dismissed" {
		t.Fatalf("reopen after the run was archived = %q, %v; want dismissed", state, err)
	}
}

// The same text asked in person or with another urgency is a new question,
// not the open one a connector may answer; a retry under the open one's key
// that asks it so is a key conflict.
func TestStricterAskIsNotTheOpenQuestion(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	open := mustAsk(t, db, run.ID, "Tag v1.2?")
	for _, stricter := range []Question{{InPerson: true}, {Urgency: "blocking"}} {
		retry := stricter
		retry.RunID, retry.Source, retry.IdempotencyKey, retry.Text = run.ID, QuestionFromReport, open.IdempotencyKey, open.Text
		if _, err := db.CreateQuestion(ctx, &retry, 3); !errors.Is(err, ErrQuestionKeyConflict) {
			t.Fatalf("retry of %s as %+v = %v, want a key conflict", open.ID, stricter, err)
		}
		q := stricter
		q.RunID, q.Source, q.IdempotencyKey, q.Text = run.ID, QuestionFromReport, fmt.Sprintf("stricter-%t-%s", q.InPerson, q.Urgency), open.Text
		if created, err := db.CreateQuestion(ctx, &q, 3); err != nil || !created || q.ID == open.ID {
			t.Fatalf("ask %+v = %+v, %v, %v; want a new question", stricter, q, created, err)
		}
	}
}

// Deleting a session that asked deletes its questions with it.
func TestDeleteRunDeletesItsQuestions(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Drop the old table?")
	endRun(t, db, run.ID)
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatalf("delete a session with a question: %v", err)
	}
	if _, err := db.QuestionByID(ctx, q.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("question after its session was deleted: %v, want ErrNotFound", err)
	}
}

// A handoff moves the run's questions to the new owner in its transaction.
func TestHandoffMovesQuestionsToTheNewOwner(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	from := mustCreateMember(t, db)
	to := mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, from.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-q", WorkspaceID: ws.ID, RunID: run.ID,
		ActorID: from.ID, FromMemberID: from.ID, ToMemberID: to.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.QuestionByID(ctx, q.ID); err != nil || got.OwnerMemberID != to.ID {
		t.Fatalf("question after the handoff = %+v, %v; want owner %s", got, err, to.ID)
	}
}

// While a run waits on an in-person question, a later needs-input question
// of the run is filed in person too, and a retry of it is not a conflict.
func TestNeedsInputIsInPersonWhileAnInPersonQuestionIsOpen(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	tag := &Question{RunID: run.ID, Source: QuestionFromAsk, IdempotencyKey: "tag", Text: "Tag the release?", InPerson: true}
	if _, err := db.CreateQuestion(ctx, tag, 3); err != nil {
		t.Fatal(err)
	}
	needs := &Question{RunID: run.ID, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:n2", Text: "Still waiting on the tag"}
	if _, err := db.CreateQuestion(ctx, needs, 0); err != nil || !needs.InPerson {
		t.Fatalf("needs-input beside an open in-person question = %+v, %v; want in person", needs, err)
	}
	again := &Question{RunID: run.ID, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:n2", Text: "Still waiting on the tag"}
	if _, err := db.CreateQuestion(ctx, again, 0); err != nil || again.ID != needs.ID || !again.InPerson {
		t.Fatalf("retry = %+v, %v; want %s in person", again, err, needs.ID)
	}
}

// The history of a member's questions pages their sessions' closed
// questions, the last closed first and by id among those closed together,
// each once, in the workspaces asked for, off idx_questions_closed.
func TestClosedQuestionsPageTheLastClosedFirst(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	other := &domain.Workspace{Name: "web"}
	if err := db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := db.SetWorkspaceQuestions(ctx, other.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	m, teammate := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	elsewhere := mustCreateRun(t, db, other.ID, m.ID, domain.RunRunning)
	theirs := mustCreateRun(t, db, ws.ID, teammate.ID, domain.RunRunning)
	base := time.Now().UTC()
	closeAt := func(run domain.RunID, text string, at time.Duration) *Question {
		t.Helper()
		q := mustAsk(t, db, run, text)
		if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "yes", AnsweredBy: m.ID, At: base.Add(at)}); err != nil {
			t.Fatal(err)
		}
		return q
	}
	a, b := closeAt(run.ID, "a", 0), closeAt(run.ID, "b", 0)
	c := closeAt(run.ID, "c", time.Second)
	e := closeAt(elsewhere.ID, "e", 2*time.Second)
	closeAt(theirs.ID, "f", time.Second)
	mustAsk(t, db, run.ID, "still open")
	tied := []string{a.ID, b.ID}
	if a.ID < b.ID {
		tied = []string{b.ID, a.ID}
	}
	want := append([]string{e.ID, c.ID}, tied...)

	var got []string
	var before *QuestionCursor
	for range len(want) {
		page, err := db.ClosedQuestionsOwnedBy(ctx, m.ID, []domain.WorkspaceID{ws.ID, other.ID}, before, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		got = append(got, page[0].ID)
		before = &QuestionCursor{ClosedAt: *page[0].ClosedAt, ID: page[0].ID}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("paged one at a time = %v, want %v", got, want)
	}
	if rest, err := db.ClosedQuestionsOwnedBy(ctx, m.ID, []domain.WorkspaceID{ws.ID, other.ID}, before, 1); err != nil || len(rest) != 0 {
		t.Fatalf("after the last page = %d questions, %v; want none", len(rest), err)
	}
	if one, err := db.ClosedQuestionsOwnedBy(ctx, m.ID, []domain.WorkspaceID{other.ID}, nil, 10); err != nil || len(one) != 1 || one[0].ID != e.ID {
		t.Fatalf("one workspace = %v, %v; want only %s", one, err, e.ID)
	}

	query, args, err := closedQuestionsQuery(m.ID, []domain.WorkspaceID{ws.ID}, before, 10)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.db.QueryContext(ctx, `EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Errorf("history sorts the member's every closed question: %s", detail)
		}
	}
}
