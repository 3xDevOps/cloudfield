package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func attentionResult(t *testing.T, e *testEnv, member domain.MemberID) protocol.AttentionListResult {
	t.Helper()
	raw, perr := callJSON(t, e, member, protocol.MethodAttentionList, protocol.AttentionListParams{})
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	var result protocol.AttentionListResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// asksOf are the ask items of a list by question id, and the kinds of the
// other items by session.
func asksOf(items []protocol.AttentionItem) (map[string]protocol.AttentionItem, map[string][]string) {
	asks, rows := map[string]protocol.AttentionItem{}, map[string][]string{}
	for _, it := range items {
		if it.Kind == protocol.AttentionKindAsk {
			asks[it.Question.ID] = it
			continue
		}
		rows[it.RunID] = append(rows[it.RunID], it.Kind)
	}
	return asks, rows
}

// Blocking and optional questions stay separate beside a permission request on
// the same session (the liaison's "missed questions" test, with a
// report's question); a needs-input report's question replaces the
// session's needs-input row; a teammate with Steer who neither owns nor
// controls the session lists none and is refused; with the questions setting
// off, the list is today's.
func TestAttentionListsEveryQuestionByItself(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	svc := questionService(t, e)
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	newRun := func(reason string, activity domain.RunActivity) *domain.Run {
		t.Helper()
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
		return run
	}
	permission := newRun("", domain.ActivityNeedsYou)
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{permission.ID: {{
		ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test",
		Options: []acphost.Option{{ID: "a1", Name: "Allow", Kind: "allow_once"}, {ID: "r1", Name: "Reject", Kind: "reject_once"}},
	}}}
	e.runs.mu.Unlock()
	// As coord.report files a success report's questions (coord.TestReportQuestionsAreStoredOpen).
	reported := &store.Question{RunID: permission.ID, Source: store.QuestionFromReport, IdempotencyKey: "report:r1:0", Text: "Deploy to staging too?",
		Options: []store.QuestionOption{{ID: "yes", Label: "Deploy"}, {ID: "no", Label: "Skip"}}, Pick: "no", Reason: "staging is busy", Urgency: protocol.QuestionUrgencyFYI}
	if _, err := e.db.CreateQuestion(ctx, reported, protocol.CoordMaxOpenQuestions); err != nil {
		t.Fatal(err)
	}
	asked := askOwner(t, svc, permission.ID, "k1", protocol.CoordQuestionChoice{})
	needs := newRun("needs input: which database?", domain.ActivityNeedsYou)
	q := &store.Question{RunID: needs.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:1", Text: "which database?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}

	list := attentionResult(t, e, e.member.ID)
	asks, rows := asksOf(list.Items)
	optional, _ := asksOf(list.Optional)
	if len(asks) != 2 || len(optional) != 1 || optional[asked].Question == nil {
		t.Fatalf("expected report and needs-input decisions, optional default: %+v", list)
	}
	if got := rows[string(permission.ID)]; len(got) != 1 || got[0] != protocol.AttentionKindPermission {
		t.Fatalf("session with a permission request lists %v beside its questions, want its permission row", got)
	}
	if got := rows[string(needs.ID)]; len(got) != 0 {
		t.Fatalf("needs-input session lists %v besides its question, want only the question", got)
	}
	fyi := asks[reported.ID].Question
	if fyi.Text != "Deploy to staging too?" || fyi.Pick != "no" || fyi.Reason != "staging is busy" || len(fyi.Options) != 2 || fyi.Urgency != protocol.QuestionUrgencyFYI {
		t.Fatalf("report question = %+v", fyi)
	}
	owner := optional[asked].Question
	if owner.Default != "wait" || owner.Deadline == "" || owner.State != protocol.QuestionOpen || owner.Ended {
		t.Fatalf("ask question = %+v, want its default and deadline", owner)
	}
	if asks[q.ID].Reason != "Waits on your answer" {
		t.Fatalf("needs-input item reason = %q", asks[q.ID].Reason)
	}

	if teammate := attentionResult(t, e, bob.ID); len(teammate.Items)+len(teammate.Optional) != 0 {
		t.Fatalf("a teammate who neither owns nor controls the session lists %v", teammate)
	}
	if _, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "belongs to "+e.member.DisplayName) {
		t.Fatalf("teammate's answer = %v, want the owner's refusal", perr)
	}

	// Bob takes control: the session's questions are his alone, and the
	// owner lists only the session nobody controls.
	if _, _, err := e.srv.cfg.Control.Acquire(string(permission.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	if controlled := attentionResult(t, e, bob.ID); len(controlled.Optional) != 1 || controlled.Optional[0].Question.ID != asked {
		t.Fatalf("controller lists %v, want the two questions of the session he controls", controlled)
	}
	if held, _ := asksOf(attentionResult(t, e, e.member.ID).Items); len(held) != 1 || held[q.ID].Question == nil {
		t.Fatalf("while Bob controls the session the owner lists %v, want only the needs-input question of the other", held)
	}
	if state, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("controller's answer = %q, %v", state, perr)
	}
	if after, _ := asksOf(attentionResult(t, e, bob.ID).Items); len(after) != 1 || after[reported.ID].Question == nil {
		t.Fatalf("after the answer the controller lists %v, want the report's question", after)
	}

	// Answered in the session itself, the needs-input report's question
	// no longer waits, so it is not listed though nothing closed it.
	if _, err := e.store.UpdateRunStatus(ctx, needs.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	if working, rows := asksOf(attentionResult(t, e, e.member.ID).Items); working[q.ID].Question != nil || len(rows[string(needs.ID)]) != 0 {
		t.Fatalf("working session lists %v and rows %v, want neither its needs-input question nor a row", working, rows[string(needs.ID)])
	}
	if _, err := e.store.UpdateRunStatus(ctx, needs.ID, domain.RunNeedsAttention, "needs input: which database?", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}

	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	off := attentionResult(t, e, e.member.ID)
	offAsks, offRows := asksOf(off.Items)
	if len(offAsks)+len(off.Optional)+len(off.Defaulted) != 0 {
		t.Fatalf("questions off lists %v, defaulted %v", offAsks, off.Defaulted)
	}
	if got := offRows[string(needs.ID)]; len(got) != 1 || got[0] != protocol.AttentionKindNeedsInput {
		t.Fatalf("questions off: needs-input session lists %v, want today's needs-input row", got)
	}
}

func TestAttentionSeparatesAutomaticDefaultsFromBlockingDecisions(t *testing.T) {
	e, svc := newQuestionEnv(t)
	for _, urgency := range []string{protocol.QuestionUrgencySoon, protocol.QuestionUrgencyFYI, protocol.QuestionUrgencyBlocking} {
		askOwner(t, svc, e.run.ID, urgency, protocol.CoordQuestionChoice{Urgency: urgency})
	}
	list := attentionResult(t, e, e.member.ID)
	if len(list.Items) != 1 || list.Items[0].Question.Urgency != protocol.QuestionUrgencyBlocking || len(list.Optional) != 2 {
		t.Fatalf("want only the blocking choice waiting: %+v", list)
	}
	for _, it := range list.Optional {
		if !it.Question.Answers || it.Question.Default != "wait" || it.Question.Urgency == protocol.QuestionUrgencyBlocking {
			t.Fatalf("optional question: %+v", it.Question)
		}
	}
}

// A question that took its default is listed under defaulted while its
// session is live, and an answer to it is late; a question of a session
// that ended says so and is dismissed.
func TestAttentionListsDefaultedAndEndedQuestions(t *testing.T) {
	e, svc := newQuestionEnv(t)
	ctx := t.Context()
	asked := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	if _, _, err := e.db.CloseQuestion(ctx, store.QuestionClose{ID: asked, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	list := attentionResult(t, e, e.member.ID)
	if asks, _ := asksOf(list.Items); len(asks) != 0 || len(list.Defaulted) != 1 || list.Defaulted[0].Question.ID != asked ||
		list.Defaulted[0].Question.State != protocol.QuestionDefaulted || !strings.Contains(list.Defaulted[0].Reason, "Wait for the review") {
		t.Fatalf("items %+v, defaulted %+v", asks, list.Defaulted)
	}
	if state, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnsweredLate {
		t.Fatalf("different answer = %q, %v", state, perr)
	}
	if list = attentionResult(t, e, e.member.ID); len(list.Defaulted) != 0 {
		t.Fatalf("answered late still listed: %+v", list.Defaulted)
	}

	open := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	// One default taken two days ago, one just now; the session then ends.
	old := askOwner(t, svc, e.run.ID, "k3", protocol.CoordQuestionChoice{})
	recent := askOwner(t, svc, e.run.ID, "k4", protocol.CoordQuestionChoice{})
	for id, at := range map[string]time.Time{old: time.Now().Add(-48 * time.Hour), recent: time.Now()} {
		if _, _, err := e.db.CloseQuestion(ctx, store.QuestionClose{ID: id, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.store.UpdateRunStatus(ctx, e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	list = attentionResult(t, e, e.member.ID)
	asks, _ := asksOf(list.Optional)
	if q := asks[open].Question; q == nil || !q.Ended || q.ToParent || asks[open].Reason != "Asked you before it ended" {
		t.Fatalf("ended session's question = %+v", asks[open])
	}
	if len(list.Defaulted) != 1 || list.Defaulted[0].Question.ID != recent || !list.Defaulted[0].Question.Ended {
		t.Fatalf("defaulted of an ended session = %+v, want the last day's, marked ended", list.Defaulted)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodAttentionList,
		protocol.AttentionListParams{DefaultedSince: time.Now().Add(-72 * time.Hour).Format(time.RFC3339Nano)})
	var since protocol.AttentionListResult
	if perr != nil || json.Unmarshal(raw, &since) != nil || len(since.Defaulted) != 2 {
		t.Fatalf("defaulted since three days ago = %+v, %v; want both", since.Defaulted, perr)
	}
	// Nothing reads an answer to an ended top-level session's question.
	if _, perr = answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: open, OptionID: "merge"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "launch a follow-up session with your answer, or dismiss the question") {
		t.Fatalf("answer to an ended session's question = %v, want the refusal naming a follow-up or dismiss", perr)
	}
	if q, err := e.db.QuestionByID(ctx, open); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("refused answer left %+v, %v; want it open", q, err)
	}
	raw, _ = json.Marshal(protocol.QuestionDismissParams{QuestionID: open})
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodQuestionDismiss, raw); perr != nil {
		t.Fatalf("dismiss: %v", perr)
	}
	if asks, _ = asksOf(attentionResult(t, e, e.member.ID).Optional); len(asks) != 0 {
		t.Fatalf("dismissed question still listed: %+v", asks)
	}
}

// A session handed over with an open question: the new owner lists and
// answers it, and the old owner neither lists nor answers it.
func TestHandedOverQuestionIsTheNewOwners(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	asked := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	if err := e.db.TransferRun(t.Context(), e.run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if asks, _ := asksOf(attentionResult(t, e, e.member.ID).Optional); len(asks) != 0 {
		t.Fatalf("old owner lists %v", asks)
	}
	if asks, _ := asksOf(attentionResult(t, e, bob.ID).Optional); len(asks) != 1 {
		t.Fatalf("new owner lists %v, want the question", asks)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("old owner's answer = %v, want CodeDenied", perr)
	}
	if state, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("new owner's answer = %q, %v", state, perr)
	}
}

// A viewer who owns a session cannot steer it, so its questions, open or
// defaulted, are not theirs to answer and are not listed to them.
func TestViewerListsNoQuestionsOfTheirSession(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, carol := addMember(t, e, "Carol", domain.RoleViewer, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: carol.ID, Task: "read only", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	asked := askOwner(t, svc, run.ID, "k1", protocol.CoordQuestionChoice{})
	if asks, _ := asksOf(attentionResult(t, e, carol.ID).Optional); len(asks) != 0 {
		t.Fatalf("viewer lists %v, want none", asks)
	}
	if _, perr := answerQuestion(t, e.srv.Local(carol.ID), protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"}); perr == nil {
		t.Fatal("viewer's answer was taken")
	}
	// Nor is the question's text listed once it took its default.
	if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: asked, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if list := attentionResult(t, e, carol.ID); len(list.Defaulted) != 0 {
		t.Fatalf("viewer lists defaulted %+v, want none", list.Defaulted)
	}
}

// An answer to an ended attached subsession's question reaches its live
// parent only as mail: a needs-input question's answer is the session's
// next prompt, which nothing reads once it ended.
func TestOnlyMailedAnswersReachAnEndedSubsessionsParent(t *testing.T) {
	parent := &domain.Run{ID: "run-parent", Status: domain.RunRunning}
	child := &domain.Run{ID: "run-child", ParentRunID: parent.ID, Status: domain.RunCompleted}
	a := &workspaceAsks{listed: map[domain.RunID]*domain.Run{parent.ID: parent, child.ID: child}}
	for source, want := range map[string]bool{store.QuestionFromAsk: true, store.QuestionFromReport: true, store.QuestionFromNeedsInput: false} {
		if got := a.toParent(child, &store.Question{Source: source}); got != want {
			t.Errorf("%s question: to parent = %t, want %t", source, got, want)
		}
	}
}
