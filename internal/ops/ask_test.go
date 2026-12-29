package ops

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A session's question to its owner is listed with its question id as
// answer_id and answered by cloudfield_answer with an option or in words
// through question.answer; the server's refusal comes back as it is; the
// assistant's answer reaches question.answer too, where its tool socket and
// grant decide it.
func TestConnectorAnswersASessionsQuestion(t *testing.T) {
	ask := protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "ask", Pick: "merge", Reason: "checks are green",
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait",
			Deadline: "2026-12-04T15:00:00Z", Urgency: protocol.QuestionUrgencyBlocking, State: protocol.QuestionOpen, Answers: true}}
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{ask}})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered})
	cs := connectorSession(t, f, ScopeWrite)

	_, out := run(t, cs, "cloudfield_needs_attention", map[string]any{})
	row := out["items"].([]any)[0].(map[string]any)
	untrusted := row["untrusted"].(map[string]any)
	if row["kind"] != "ask" || row["answer_id"] != "q-1" || row["answer_with"] != "cloudfield_answer with option_id or answer" ||
		untrusted["text"] != "Merge #12 now?" || untrusted["pick"] != "merge" || untrusted["default"] != "wait" || untrusted["deadline"] != "2026-12-04T15:00:00Z" {
		t.Fatalf("ask row = %v", row)
	}

	for _, c := range []struct {
		field, value, params string
	}{
		{"option_id", "merge", `{"question_id":"q-1","option_id":"merge","idempotency_key":"connector-answer-q-1-v0","run_id":"run-1"}`},
		{"answer", "use staging", `{"question_id":"q-1","text":"use staging","idempotency_key":"connector-answer-q-1-v0","run_id":"run-1"}`},
	} {
		f.calls = nil
		if text, _ := run(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", c.field: c.value}); text != "Session run-1's question q-1: answered." {
			t.Fatalf("cloudfield_answer with %s = %q", c.field, text)
		}
		if got := f.acted(); got.method != protocol.MethodQuestionAnswer || got.params != c.params {
			t.Fatalf("cloudfield_answer with %s called %s %s, want %s", c.field, got.method, got.params, c.params)
		}
	}
	if text, _, failed := try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge", "answer": "x"}); !failed ||
		!strings.Contains(text, "takes option_id, one of the item's options, or answer") {
		t.Fatalf("both option and words = %q", text)
	}

	refusal := "question.answer: ChatGPT connector con-1 needs the control scope for this"
	f.errs[protocol.MethodQuestionAnswer] = &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
	if text, _, failed := try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge"}); !failed || !strings.Contains(text, refusal) {
		t.Fatalf("refused answer = %q, want the server's words", text)
	}

	delete(f.errs, protocol.MethodQuestionAnswer)
	as := assistantSession(t, f.call)
	f.calls = nil
	if text, _ := run(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge"}); text != "Session run-1's question q-1: answered." {
		t.Fatalf("assistant's answer = %q", text)
	}
	if got := f.acted(); got.method != protocol.MethodQuestionAnswer || got.params != `{"question_id":"q-1","option_id":"merge","idempotency_key":"connector-answer-q-1-v0","run_id":"run-1"}` {
		t.Fatalf("the assistant's cloudfield_answer called %s %s, want question.answer, which its tool socket and grant decide", got.method, got.params)
	}
}

func TestOptionalQuestionIsAnswerableOutsideNeedsYou(t *testing.T) {
	for _, surface := range []Surface{Connector, Assistant} {
		f := newFake(t)
		f.answers[protocol.MethodMemberList] = returns(protocol.MemberListResult{})
		ask := replacedAsk()
		ask.Question.Default, ask.Question.Urgency, ask.Question.Answers = "a", protocol.QuestionUrgencySoon, true
		f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Optional: []protocol.AttentionItem{ask}})
		f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2})
		cs := connectorSession(t, f, ScopeWrite)
		if surface == Assistant {
			cs = dailyAssistantSession(t, f.call, true)
		}
		if text, out := run(t, cs, "cloudfield_needs_attention", nil); text != "Nothing needs you." || len(out["items"].([]any)) != 0 {
			t.Fatalf("optional question in inbox: %q %v", text, out)
		}
		if _, out := run(t, cs, "cloudfield_list_sessions", map[string]any{"needs_you": true}); len(out["runs"].([]any)) != 0 {
			t.Fatalf("optional question counted as waiting: %v", out)
		}
		text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1"})
		row := out["questions"].([]any)[0].(map[string]any)
		if out["needs_you"] != nil || !strings.Contains(text, "Optional questions") || row["optional"] != true || row["version"] != float64(2) || row["answer_id"] != "q-2" {
			t.Fatalf("optional question in session: %q %v", text, out)
		}
		args := map[string]any{"run_id": "run-1", "answer_id": "q-2", "version": 2, "option_id": "b"}
		if _, out := run(t, cs, "cloudfield_answer", args); out["state"] != protocol.QuestionAnswered {
			t.Fatalf("optional answer: %v", out)
		}
		ask.Question.InPerson = true
		if text, _, failed := try(t, cs, "cloudfield_answer", args); !failed || !strings.Contains(text, "only a person answers") {
			t.Fatalf("in-person answer: %q", text)
		}
	}
}

// A question with pictures, a group or the in-person mark points a
// connector at a person, and cloudfield_answer refuses it before calling the
// server, with or without a version. A plain question past version 1
// lists its version, and cloudfield_answer sends the version named, with a
// key, refusing to answer without one before calling the server.
func TestConnectorAnswersAQuestionByVersion(t *testing.T) {
	pictured := protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Version: 2, Text: "Which chart?", Source: "ask", State: protocol.QuestionOpen,
			Options: []protocol.CoordQuestionOption{{ID: "a", Label: "Bars", Pictures: []protocol.QuestionPicture{
				{PacketID: "pkt-1", ArtifactID: "art-1", Viewport: "desktop", Caption: "Bars", Alt: "Bars"},
				{PacketID: "pkt-1", ArtifactID: "art-2", Viewport: "phone", Caption: "Bars", Alt: "Bars"}}}, {ID: "b", Label: "Line"}}}}
	plain := pictured
	plain.Question = &protocol.AttentionQuestion{ID: "q-2", Version: 2, Text: "Which chart?", Source: "ask", State: protocol.QuestionOpen,
		Options: []protocol.CoordQuestionOption{{ID: "a", Label: "Bars"}, {ID: "b", Label: "Line"}}}
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{pictured, plain}})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2})
	cs := connectorSession(t, f, ScopeWrite)

	_, out := run(t, cs, "cloudfield_needs_attention", map[string]any{})
	rows := out["items"].([]any)
	if row := rows[0].(map[string]any); row["answer_with"] != "a person in Needs you in the Cloudfield dashboard or cloudfield answer; a connector may not answer it" {
		t.Fatalf("pictured ask row = %v, want a person to answer", row)
	}
	if row := rows[1].(map[string]any); row["version"] != float64(2) || row["answer_with"] != "cloudfield_answer with version and option_id or answer" {
		t.Fatalf("plain ask row = %v, want its version", row)
	}
	f.calls = nil
	for _, version := range []any{nil, 2} {
		args := map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "a"}
		if version != nil {
			args["version"] = version
		}
		text, _, failed := try(t, cs, "cloudfield_answer", args)
		if !failed || !strings.HasPrefix(text, "question q-1 has pictures, a group or the in-person mark, so only a person answers it: under Needs you in the Cloudfield dashboard, or with `cloudfield answer`") {
			t.Fatalf("answer naming version %v to a pictured question = %q", version, text)
		}
	}
	text, _, failed := try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a"})
	if !failed || !strings.HasPrefix(text, "question q-2 has a later version, so cloudfield_answer takes version, the one cloudfield_get_session lists") {
		t.Fatalf("answer without a version = %q", text)
	}
	for _, c := range f.calls {
		if c.method == protocol.MethodQuestionAnswer {
			t.Fatalf("a refused answer called %s %s", c.method, c.params)
		}
	}
	if _, _, failed = try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 1}); failed {
		t.Fatal("an answer naming an older version failed before the server judged it")
	}
	if got := f.acted(); got.method != protocol.MethodQuestionAnswer || got.params != `{"question_id":"q-2","option_id":"a","version":1,"idempotency_key":"connector-answer-q-2-v1","run_id":"run-1"}` {
		t.Fatalf("cloudfield_answer called %s %s, want the version named and a key", got.method, got.params)
	}
	grouped := *plain.Question
	grouped.Version, grouped.Group = 1, &protocol.QuestionGroup{ID: "charts"}
	marked := *plain.Question
	marked.Version, marked.InPerson = 1, true
	for _, q := range []*protocol.AttentionQuestion{&grouped, &marked} {
		if got := answerWith(protocol.AttentionItem{Kind: protocol.AttentionKindAsk, Question: q}); got != "a person in Needs you in the Cloudfield dashboard or cloudfield answer; a connector may not answer it" {
			t.Fatalf("answer_with of %+v = %q", q, got)
		}
	}
}

// The Assistant names no version, so its row of a question with pictures or
// past version 1 lists none and points at the person. Its cloudfield_answer to
// one with pictures is refused before the server is called; to a plain one
// past version 1 it goes to question.answer, where its tool socket gives
// its own refusal.
func TestAssistantLeavesAQuestionByVersionToThePerson(t *testing.T) {
	pictured := protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Version: 2, Text: "Which chart?", Source: "ask", State: protocol.QuestionOpen,
			Options: []protocol.CoordQuestionOption{{ID: "a", Label: "Bars", Pictures: []protocol.QuestionPicture{
				{PacketID: "pkt-1", ArtifactID: "art-1", Viewport: "desktop", Caption: "Bars", Alt: "Bars"}}}, {ID: "b", Label: "Line"}}}}
	plain := pictured
	plain.Question = &protocol.AttentionQuestion{ID: "q-2", Version: 2, Text: "Which chart?", Source: "ask", State: protocol.QuestionOpen,
		Options: []protocol.CoordQuestionOption{{ID: "a", Label: "Bars"}, {ID: "b", Label: "Line"}}}
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{pictured, plain}})
	refusal := "question.answer: question q-2 has a later version, so the Assistant cannot answer it, even on a card"
	f.errs[protocol.MethodQuestionAnswer] = &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
	as := assistantSession(t, f.call)

	_, out := run(t, as, "cloudfield_needs_attention", map[string]any{})
	for _, r := range out["items"].([]any) {
		row := r.(map[string]any)
		_, version := row["version"]
		_, pictures := row["pictures"]
		if version || pictures || row["answer_with"] != "a person in Needs you in the Cloudfield dashboard or cloudfield answer; the Assistant may not answer it" {
			t.Fatalf("assistant's ask row = %v, want no version, no pictures and the person to answer", row)
		}
	}
	f.calls = nil
	if text, _, failed := try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "a"}); !failed ||
		!strings.HasPrefix(text, "question q-1 has pictures, a group or the in-person mark, so only a person answers it") {
		t.Fatalf("assistant's answer to a pictured question = %q", text)
	}
	for _, c := range f.calls {
		if c.method == protocol.MethodQuestionAnswer {
			t.Fatalf("a refused answer called %s %s", c.method, c.params)
		}
	}
	if text, _, failed := try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a"}); !failed || !strings.Contains(text, refusal) {
		t.Fatalf("assistant's answer = %q, want the Assistant's own refusal", text)
	}
	if got := f.acted(); got.method != protocol.MethodQuestionAnswer || got.params != `{"question_id":"q-2","option_id":"a","idempotency_key":"connector-answer-q-2-v0","run_id":"run-1"}` {
		t.Fatalf("assistant's cloudfield_answer called %s %s, want question.answer with no version", got.method, got.params)
	}
}

// A permission outranks older and newer teammate questions. The session's
// questions to its owner come apart, by question id.
func TestSessionKeepsItsPriorityNeedBesideItsQuestions(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{
		{Kind: protocol.AttentionKindRoomQuestion, RunID: "run-1", WorkspaceID: "ws-1", Since: "2026-12-04T09:00:00Z",
			Message: &protocol.AttentionMessage{ID: "rm-1", Body: "Ready?"}},
		{Kind: protocol.AttentionKindPermission, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Permission requested", Since: "2026-12-04T10:00:00Z",
			Request: &protocol.AttentionRequest{ID: "req-1", Kind: "permission", Title: "Run npm test", Options: []protocol.AttentionOption{{ID: "allow", Label: "Allow"}}}},
		{Kind: protocol.AttentionKindRoomQuestion, RunID: "run-1", WorkspaceID: "ws-1", Since: "2026-12-04T10:05:00Z",
			Message: &protocol.AttentionMessage{ID: "rm-2", Body: "Shall I deploy?"}},
		{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you", Since: "2026-12-04T11:00:00Z",
			Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "ask", Urgency: protocol.QuestionUrgencySoon, State: protocol.QuestionOpen, InPerson: true}},
	}})
	cs := connectorSession(t, f)
	text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1"})
	// Each question says how it is answered: an in-person one is not the
	// connector's to answer with cloudfield_answer.
	if !strings.Contains(text, "answer each as its answer_with says") || strings.Contains(text, "answer each with cloudfield_answer") {
		t.Fatalf("cloudfield_get_session summary %q, want it to point at each question's answer_with", text)
	}
	needs, _ := out["needs_you"].(map[string]any)
	questions, _ := out["questions"].([]any)
	if needs == nil || needs["answer_id"] != "req-1" || len(questions) != 1 || questions[0].(map[string]any)["answer_id"] != "q-1" {
		t.Fatalf("cloudfield_get_session needs_you %v, questions %v; want the permission and the question apart", needs, questions)
	}
	_, out = run(t, cs, "cloudfield_list_sessions", map[string]any{})
	if row := out["runs"].([]any)[0].(map[string]any); row["needs_you"] != attentionLabel(protocol.AttentionKindPermission) {
		t.Fatalf("cloudfield_list_sessions needs_you = %v, want the permission's label", row["needs_you"])
	}
}

func TestSessionShowsOldestPermissionAndAnswersEitherByID(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{
		{Kind: protocol.AttentionKindPermission, RunID: "run-1", Since: "2026-12-04T10:00:00Z",
			Request: &protocol.AttentionRequest{ID: "req-1", Title: "Run make", Options: []protocol.AttentionOption{{ID: "build", Kind: "allow_once"}}}},
		{Kind: protocol.AttentionKindPermission, RunID: "run-1", Since: "2026-12-04T10:05:00Z",
			Request: &protocol.AttentionRequest{ID: "req-2", Title: "Run tests", Options: []protocol.AttentionOption{{ID: "test", Kind: "allow_once"}}}},
	}})
	f.answers[protocol.MethodRunInputRespond] = returns(protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered})
	cs := connectorSession(t, f, ScopeWrite, ScopeControl)
	text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1"})
	need := out["needs_you"].(map[string]any)
	options := need["untrusted"].(map[string]any)["options"].([]any)
	if need["answer_id"] != "req-1" || options[0].(map[string]any)["id"] != "build" || strings.Count(text, "The agent asks permission") != 1 {
		t.Fatalf("session = %q %v, want the oldest permission and its option", text, need)
	}
	for _, tc := range []struct{ id, action, option string }{{"req-2", "Run tests", "test"}, {"req-1", "Run make", "build"}} {
		f.calls = nil
		run(t, cs, "cloudfield_decide_approval", map[string]any{"run_id": "run-1", "answer_id": tc.id, "decision": "allow", "action": tc.action})
		want := `{"run_id":"run-1","request_id":"` + tc.id + `","option_id":"` + tc.option + `"}`
		if got := f.acted(); got.method != protocol.MethodRunInputRespond || got.params != want {
			t.Fatalf("deciding %s called %s %s, want run.input.respond %s", tc.id, got.method, got.params, want)
		}
	}
}

// An in-person question of a session that ended with nothing to read an
// answer is not one the CLI can answer either: it points at Follow up or
// Dismiss.
func TestEndedInPersonQuestionPointsAtNeedsYou(t *testing.T) {
	q := &protocol.AttentionQuestion{ID: "q-1", Text: "Tag v1.2?", Source: "ask", InPerson: true, Ended: true, State: protocol.QuestionOpen}
	got := answerWith(protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", Question: q})
	if !strings.HasPrefix(got, "Follow up or Dismiss in Needs you") {
		t.Fatalf("answer_with = %q, want Follow up or Dismiss in Needs you", got)
	}
}

// An ended session's branches Cloudfield has not published are in
// cloudfield_get_session, git's error of a failed one under untrusted, since a
// commit hook can write it.
func TestSessionSaysWhichBranchesAreNotPublished(t *testing.T) {
	f := newFake(t)
	r := testRun
	r.Status = "abandoned"
	r.PublishRefusals = []protocol.PublishRefusal{{Branch: "cloudfield/run-fix-1", Outcome: "publish-failed", Head: "5f3e2a1c9b",
		Error: "fatal: cannot lock ref 'refs/heads/cloudfield/run-fix-1'", Note: "Cloudfield could not publish commit 5f3e2a1c9b", Retry: true}}
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
	text, out := run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
	rows, _ := out["publish_refusals"].([]any)
	errs, _ := out["untrusted"].(map[string]any)["publish_errors"].(map[string]any)
	if !strings.Contains(text, "Cloudfield has not published 1 of its branches (publish_refusals); a person can publish them again with Publish again on its page.") || len(rows) != 1 ||
		rows[0].(map[string]any)["outcome"] != "publish-failed" || rows[0].(map[string]any)["head"] != "5f3e2a1c9b" || rows[0].(map[string]any)["error"] != nil ||
		rows[0].(map[string]any)["retry"] != true || errs["cloudfield/run-fix-1"] != "fatal: cannot lock ref 'refs/heads/cloudfield/run-fix-1'" {
		t.Fatalf("cloudfield_get_session = %q %v, want the failed publish, its error under untrusted", text, out)
	}

	r.PublishRefusals = []protocol.PublishRefusal{{Branch: "cloudfield/run-fix-1", Outcome: "checkout-kept", Error: "gitengine: keep the checkout: disk full",
		RetryReason: "Cloudfield keeps the session's checkout", Kept: true}}
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
	text, out = run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
	rows, _ = out["publish_refusals"].([]any)
	if strings.Contains(text, "Publish again") || len(rows) != 1 || rows[0].(map[string]any)["retry"] != false ||
		rows[0].(map[string]any)["retry_reason"] != "Cloudfield keeps the session's checkout" || rows[0].(map[string]any)["kept"] != true ||
		!strings.Contains(text, "Cloudfield keeps the checkout that holds that work, which resuming the session takes up and Discard on its page deletes.") {
		t.Fatalf("cloudfield_get_session of a kept checkout = %q %v, want why it is not tried, no Publish again, and the kept checkout", text, out)
	}
}

// A session whose close or kill waits for its wake says, in
// cloudfield_get_session, since when it sleeps and since when Cloudfield wakes
// it.
func TestSessionSaysSinceWhenItWakes(t *testing.T) {
	f := newFake(t)
	asleep, waking := "2026-12-04T10:00:00Z", "2026-12-04T11:00:00Z"
	r := testRun
	r.AsleepSince, r.Waking, r.WakingSince = &asleep, true, &waking
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
	text, out := run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
	if !strings.Contains(text, "It is asleep since "+asleep+". Cloudfield has been waking it since "+waking+".") || out["waking_since"] != waking || out["asleep_since"] != asleep {
		t.Fatalf("cloudfield_get_session = %q %v, want since when it sleeps and wakes", text, out)
	}
}

// A session with no sandbox says so in cloudfield_get_session: the step of a
// start under way, or the error of the one that failed under untrusted, and
// the tool that starts the next. A measured sandbox gives its size, its limit
// and that writes fail at it.
func TestSessionSaysWhereItsSandboxIs(t *testing.T) {
	f := newFake(t)
	get := func(sb *protocol.RunSandbox) (string, map[string]any) {
		r := testRun
		r.Sandbox = sb
		f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
		return run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
	}
	if text, out := get(&protocol.RunSandbox{State: protocol.SandboxAwake}); strings.Contains(text, "sandbox") || out["sandbox"] != nil {
		t.Fatalf("a session whose sandbox is up = %q %v, want no word of it", text, out)
	}
	text, out := get(&protocol.RunSandbox{State: protocol.SandboxStarting, Step: protocol.SandboxStepSetup})
	if !strings.Contains(text, "Its sandbox is starting (Running setup).") || out["sandbox"].(map[string]any)["state"] != protocol.SandboxStarting {
		t.Fatalf("a session whose sandbox starts = %q %v", text, out)
	}
	text, out = get(&protocol.RunSandbox{State: protocol.SandboxEnding, Step: protocol.SandboxStepSave})
	if !strings.Contains(text, "Cloudfield is saving its work and removing its sandbox (Saving work).") || out["sandbox"].(map[string]any)["state"] != protocol.SandboxEnding {
		t.Fatalf("a session whose sandbox ends = %q %v", text, out)
	}
	text, out = get(&protocol.RunSandbox{State: protocol.SandboxReleasing, Step: protocol.SandboxStepRemove})
	if !strings.Contains(text, "removing its sandbox (Removing the sandbox); the session stays open, and cloudfield_resume_session or a message starts a new sandbox.") || out["sandbox"].(map[string]any)["state"] != protocol.SandboxReleasing {
		t.Fatalf("a session whose sandbox is released = %q %v", text, out)
	}
	failed := "run the setup script: exit status 3"
	text, out = get(&protocol.RunSandbox{State: protocol.SandboxNone, Error: failed})
	if !strings.Contains(text, "It has no sandbox: the last start failed (untrusted.sandbox_error), and none starts until a person resumes it, as cloudfield_resume_session does.") ||
		strings.Contains(text, failed) || out["untrusted"].(map[string]any)["sandbox_error"] != failed {
		t.Fatalf("a session whose start failed = %q %v, want the error under untrusted only", text, out)
	}
	if text, _ = get(&protocol.RunSandbox{State: protocol.SandboxNone}); !strings.Contains(text, "It has no sandbox; cloudfield_resume_session starts one.") {
		t.Fatalf("a session with no sandbox = %q", text)
	}
	text, out = get(&protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: 25 << 29, LimitBytes: 32 << 30, BoundBytes: 32 << 30, Parts: protocol.RunDiskParts{Data: 25 << 29}}})
	if !strings.Contains(text, "Its sandbox takes 12.5 GB of disk, of a 32.0 GB limit at which writes in it fail.") || out["disk"].(map[string]any)["limit_bytes"] != float64(32<<30) {
		t.Fatalf("a measured sandbox = %q %v, want its size and limit", text, out)
	}
	text, _ = get(&protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: 40 << 30, LimitBytes: 32 << 30, AllowanceBytes: 40 << 30, BoundBytes: 40<<30 + 64<<20}})
	if !strings.Contains(text, "Its sandbox takes 40.0 GB of disk, over its 32.0 GB limit: it started at 40.0 GB, which it may keep, and writes fail once it grows past 40.1 GB.") {
		t.Fatalf("a sandbox kept over the limit = %q, want its writes to fail only once it grows past its allowance", text)
	}
	text, _ = get(&protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: 32 << 30, LimitBytes: 32 << 30, BoundBytes: 32 << 30}})
	if !strings.Contains(text, `Its sandbox takes 32.0 GB of disk, at its 32.0 GB disk limit: writes in it fail with "No space left on device" until files are deleted; the session keeps running.`) {
		t.Fatalf("a sandbox at its limit = %q, want its writes to fail and nothing removed", text)
	}
	// A container's writes do not fail at its limit, so it has no bound.
	text, _ = get(&protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: 33 << 30, LimitBytes: 32 << 30}})
	if !strings.Contains(text, "Its sandbox takes 33.0 GB of disk, of a 32.0 GB limit.") || strings.Contains(text, "writes") {
		t.Fatalf("a container over its limit = %q, want its size and limit and no word of failing writes", text)
	}
}

// A session whose agent did not restore its conversation says so in
// cloudfield_get_session, with the agent's error under untrusted, and names
// the two choices that are a person's.
func TestSessionSaysItsConversationWasNotRestored(t *testing.T) {
	f := newFake(t)
	r := testRun
	r.ConversationError = "open the agent conversation: restore conversation sess-1: Session not found"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
	text, out := run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
	if !strings.Contains(text, "Its agent did not restore its conversation (untrusted.conversation_error), so none is open and a message waits until one opens: a person chooses Retry or Start a new conversation on its page.") ||
		out["untrusted"].(map[string]any)["conversation_error"] != r.ConversationError {
		t.Fatalf("cloudfield_get_session = %q %v, want the state, the agent's error under untrusted and the two choices", text, out)
	}
}

// A Standard session whose agent is not running says that, and names
// Resume only where Cloudfield can bring the conversation back.
func TestSessionSaysItsAgentIsNotRunning(t *testing.T) {
	for resumable, choice := range map[bool]string{true: "Resume or Start a new conversation", false: "Start a new conversation"} {
		f := newFake(t)
		r := testRun
		r.Mode, r.ACP = "tui", false
		r.ConversationError, r.ConversationResumable = "the agent exited with code 0", resumable
		f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: r})
		text, out := run(t, connectorSession(t, f), "cloudfield_get_session", map[string]any{"run_id": r.ID})
		if !strings.Contains(text, "Its agent is not running and its terminal runs a shell (untrusted.conversation_error), so a message waits until the agent starts: a person chooses "+choice+" on its page.") ||
			strings.Contains(text, "did not restore") || out["untrusted"].(map[string]any)["conversation_error"] != r.ConversationError {
			t.Fatalf("cloudfield_get_session = %q %v, want the state, its reason under untrusted and %s", text, out, choice)
		}
	}
}
