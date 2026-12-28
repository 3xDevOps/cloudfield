package sshd

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func questionHistory(t *testing.T, e *testEnv, member domain.MemberID, params protocol.QuestionHistoryParams) (protocol.QuestionHistoryResult, *protocol.Error) {
	t.Helper()
	var result protocol.QuestionHistoryResult
	raw, perr := callJSON(t, e, member, protocol.MethodQuestionHistory, params)
	if perr == nil {
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
	}
	return result, perr
}

// historyLines are a history's items, one line each: question, state, the
// option or words, who answered and through what.
func historyLines(items []protocol.QuestionHistoryItem) []string {
	lines := []string{}
	for _, it := range items {
		lines = append(lines, fmt.Sprintf("%s %s option=%q text=%q by=%q through=%q",
			it.Question.ID, it.Question.State, it.AnswerOption, it.AnswerText, it.AnsweredBy, it.AnsweredThrough))
	}
	return lines
}

// The history lists each closed question of the caller's sessions, the
// last closed first, with how it closed: an option, words, a default, a
// late answer through a connector, a dismissal. An open question is not
// in it, nor is a teammate's session's.
func TestQuestionHistoryListsHowEachQuestionClosed(t *testing.T) {
	e, svc := newQuestionEnv(t)
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	owner := e.srv.Local(e.member.ID)
	answer := func(caller *Local, params protocol.QuestionAnswerParams) {
		t.Helper()
		if _, perr := answerQuestion(t, caller, params); perr != nil {
			t.Fatalf("answer %+v: %v", params, perr)
		}
	}
	option := askOwner(t, svc, e.run.ID, "option", protocol.CoordQuestionChoice{})
	answer(owner, protocol.QuestionAnswerParams{QuestionID: option, OptionID: "merge"})
	words := askOwner(t, svc, e.run.ID, "words", protocol.CoordQuestionChoice{})
	answer(owner, protocol.QuestionAnswerParams{QuestionID: words, Text: "rebase onto main first"})
	defaulted := askOwner(t, svc, e.run.ID, "defaulted", protocol.CoordQuestionChoice{})
	late := askOwner(t, svc, e.run.ID, "late", protocol.CoordQuestionChoice{})
	for _, id := range []string{defaulted, late} {
		if _, _, err := e.db.CloseQuestion(ctx, store.QuestionClose{ID: id, To: protocol.QuestionDefaulted, Kind: "default", OptionID: "wait", Answer: "wait", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite})
	answer(connector, protocol.QuestionAnswerParams{QuestionID: late, OptionID: "merge"})
	open := askOwner(t, svc, e.run.ID, "open", protocol.CoordQuestionChoice{})
	theirs := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Task: "theirs", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, theirs); err != nil {
		t.Fatal(err)
	}
	bobs := askOwner(t, svc, theirs.ID, "bobs", protocol.CoordQuestionChoice{})
	answer(e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: bobs, OptionID: "wait"})

	me, them := string(e.member.ID), string(bob.ID)
	want := []string{
		late + ` answered_late option="merge" text="" by="` + me + `" through="ChatGPT connector con-test"`,
		defaulted + ` defaulted option="wait" text="" by="" through=""`,
		words + ` answered option="" text="rebase onto main first" by="` + me + `" through=""`,
		option + ` answered option="merge" text="" by="` + me + `" through=""`,
	}
	got, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil || fmt.Sprint(historyLines(got.Items)) != fmt.Sprint(want) || got.Next != "" {
		t.Fatalf("history = %q, next %q, %v\nwant %q", historyLines(got.Items), got.Next, perr, want)
	}
	first := got.Items[0]
	if first.RunID != string(e.run.ID) || first.WorkspaceID != string(e.ws.ID) || first.Title == "" || first.Harness != "claude" ||
		first.AskedAt == "" || first.ClosedAt == "" || len(first.Question.Options) != 2 || first.Question.Ended {
		t.Fatalf("history item = %+v", first)
	}
	bobsList, perr := questionHistory(t, e, bob.ID, protocol.QuestionHistoryParams{})
	if perr != nil || fmt.Sprint(historyLines(bobsList.Items)) != fmt.Sprint([]string{bobs + ` answered option="wait" text="" by="` + them + `" through=""`}) {
		t.Fatalf("teammate's history = %q, %v; want their own question alone", historyLines(bobsList.Items), perr)
	}

	// The session ends, its open question is dismissed, and its history stays.
	if _, err := e.store.UpdateRunStatus(ctx, e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodQuestionDismiss, protocol.QuestionDismissParams{QuestionID: open}); perr != nil {
		t.Fatalf("dismiss: %v", perr)
	}
	got, perr = questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil || len(got.Items) != 5 || historyLines(got.Items)[0] != open+` dismissed option="" text="" by="`+me+`" through=""` || !got.Items[0].Question.Ended {
		t.Fatalf("history after the session ended = %q, %v; want the dismissal first", historyLines(got.Items), perr)
	}
}

// Only the questions of the sessions a member owns now, in workspaces
// they still reach, are theirs: a handoff moves a session's history to
// its new owner, and a workspace taken away takes its questions with it,
// also from a session that reached into it. Pages list each question
// once, and limit is bounded.
func TestQuestionHistoryFollowsTheOwnerAndTheirReach(t *testing.T) {
	e := newScopedTestEnv(t, nil)
	svc := questionService(t, e)
	ctx := t.Context()
	_, u := addMember(t, e, "U", domain.RoleCollaborator, false)
	lost := &domain.Workspace{Name: "lost", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, lost); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetWorkspaceQuestions(ctx, lost.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []domain.WorkspaceID{e.ws.ID, lost.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, u.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	run := func(ws domain.WorkspaceID, extras ...domain.RunRepo) *domain.Run {
		t.Helper()
		r := &domain.Run{WorkspaceID: ws, MemberID: u.ID, Task: "task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Extras: extras}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	kept, gone := run(e.ws.ID), run(lost.ID)
	reaching := run(e.ws.ID, domain.RunRepo{WorkspaceID: lost.ID, Name: "lost", Path: "/repos/lost", BaseBranch: "main"})
	closed := func(r *domain.Run, key string) string {
		t.Helper()
		id := askOwner(t, svc, r.ID, key, protocol.CoordQuestionChoice{})
		if _, _, err := e.db.CloseQuestion(ctx, store.QuestionClose{ID: id, To: protocol.QuestionAnswered, Kind: "words", Answer: "merge", AnsweredBy: u.ID, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	var listed []string
	for i := range 5 {
		listed = append(listed, closed(kept, fmt.Sprint("kept-", i)))
		if i == 2 {
			closed(gone, "gone")
			closed(reaching, "reaching")
		}
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, lost.ID, u.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}

	var paged []string
	before := ""
	for range len(listed) + 2 {
		page, perr := questionHistory(t, e, u.ID, protocol.QuestionHistoryParams{Before: before, Limit: 2})
		if perr != nil {
			t.Fatal(perr)
		}
		for _, it := range page.Items {
			paged = append(paged, it.Question.ID)
		}
		if before = page.Next; before == "" {
			break
		}
	}
	slices.Reverse(listed)
	if fmt.Sprint(paged) != fmt.Sprint(listed) {
		t.Fatalf("paged history = %v, want %v: the last closed first, each once, none of the workspace taken away", paged, listed)
	}
	if one, perr := questionHistory(t, e, u.ID, protocol.QuestionHistoryParams{WorkspaceID: string(e.ws.ID)}); perr != nil || len(one.Items) != len(listed) {
		t.Fatalf("history of the workspace kept = %q, %v; want its %d questions", historyLines(one.Items), perr, len(listed))
	}
	_, attentionErr := callJSON(t, e, u.ID, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: string(lost.ID)})
	if _, perr := questionHistory(t, e, u.ID, protocol.QuestionHistoryParams{WorkspaceID: string(lost.ID)}); perr == nil || attentionErr == nil || perr.Code != attentionErr.Code {
		t.Fatalf("history of a workspace taken away = %v, want attention.list's refusal %v", perr, attentionErr)
	}
	for _, limit := range []int{-1, protocol.QuestionHistoryMaxPage + 1} {
		if _, perr := questionHistory(t, e, u.ID, protocol.QuestionHistoryParams{Limit: limit}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("limit %d = %v, want CodeInvalidParams", limit, perr)
		}
	}

	if err := e.db.TransferRun(ctx, kept.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if after, perr := questionHistory(t, e, u.ID, protocol.QuestionHistoryParams{}); perr != nil || len(after.Items) != 0 {
		t.Fatalf("old owner's history after the handoff = %q, %v; want none", historyLines(after.Items), perr)
	}
	if after, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{}); perr != nil || len(after.Items) != len(listed) || after.Items[0].AnsweredBy != string(u.ID) {
		t.Fatalf("new owner's history after the handoff = %q, %v; want the session's %d questions", historyLines(after.Items), perr, len(listed))
	}
	// As attention.list lists no question there, nor does the history.
	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if off, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{}); perr != nil || len(off.Items) != 0 {
		t.Fatalf("history with the questions setting off = %q, %v; want none", historyLines(off.Items), perr)
	}
}
