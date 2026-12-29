package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarriedSideQuestionsReadByKind: in run.side.list, people read a
// carried session's side answers and errors, and the Assistant of a member
// who controls it reads the line in their place, with the questions a
// person asked.
func TestCarriedSideQuestionsReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	for key, finish := range map[string][2]string{"k1": {"quokkaanswer", ""}, "k2": {"", "quokkaerror"}} {
		q := &store.SideQuestion{RunID: run, AskerMemberID: c.member.ID, Question: "What is left? " + key, IdempotencyKey: key}
		if key == "k1" {
			q.Selection = "quokkaselection"
		}
		if _, err := c.db.CreateSideQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
		if _, err := c.db.FinishSideQuestion(ctx, q.ID, finish[0], finish[1]); err != nil {
			t.Fatal(err)
		}
	}
	di := carryOutsiders(t, c, run)["a member who controls the session"]
	for who, member := range map[string]domain.MemberID{"the owner": c.member.ID, "a member who controls the session": di} {
		list, perr := listSide(t, c.testEnv, member, run)
		if raw, _ := json.Marshal(list); perr != nil || !strings.Contains(string(raw), "quokkaanswer") || !strings.Contains(string(raw), "quokkaerror") || !strings.Contains(string(raw), "quokkaselection") {
			t.Errorf("%s reads %s (%v), want the selection, answer and error", who, raw, perr)
		}
	}
	raw, perr := c.srv.AssistantLocal(di).Call(ctx, protocol.MethodRunSideList, json.RawMessage(`{"run_id":"`+string(run)+`"}`))
	if perr != nil {
		t.Fatalf("run.side.list: %v", perr)
	}
	if strings.Contains(string(raw), "quokka") {
		t.Errorf("the Assistant reads the carried session's text in run.side.list: %s", raw)
	}
	var res protocol.RunSideListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	read := map[string]bool{}
	for _, q := range res.SideQuestions {
		read[q.Question] = q.Answer == line || q.Error == line
	}
	if len(read) != 2 || !read["“"+line+"”\n\nWhat is left? k1"] || !read["What is left? k2"] {
		t.Errorf("the Assistant reads %+v, want the line in place of the answer and the error", res.SideQuestions)
	}
}

type sidePromptRecorder struct {
	*fakeRuns
	requests chan scheduler.SideQuestionRequest
}

func (r sidePromptRecorder) AskSideQuestion(_ context.Context, _ domain.RunID, req scheduler.SideQuestionRequest) (string, error) {
	r.requests <- req
	return "ok", nil
}

func TestCarriedSideQuestionHidesSelectionsInAssistantContext(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	di := carryOutsiders(t, c, run)["a member who controls the session"]
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	c.runs.overridden = map[string]bool{c.run.Harness: true}
	recorder := sidePromptRecorder{c.runs, make(chan scheduler.SideQuestionRequest, 1)}
	c.srv.cfg.Runs = recorder
	ask := func(member domain.MemberID, key string) scheduler.SideQuestionRequest {
		t.Helper()
		params := protocol.RunSideAskParams{RunID: string(run), IdempotencyKey: key, Question: "Why?", Selection: "quokka", UseAssistant: true}
		if _, perr := callJSON(t, c.testEnv, member, protocol.MethodRunSideAsk, params); perr != nil {
			t.Fatal(perr)
		}
		sideSettled(t, c.testEnv, run)
		return <-recorder.requests
	}
	if got := ask(c.member.ID, "one"); got.Question != "“quokka”\n\nWhy?" {
		t.Fatalf("owner's Assistant got %q", got.Question)
	}
	got := ask(di, "two")
	want := "“" + fmt.Sprintf(carry.HiddenLine, "Ada") + "”\n\nWhy?"
	if got.Question != want || len(got.History) != 1 || got.History[0].Question != want {
		t.Fatalf("outsider's Assistant got %q and history %+v", got.Question, got.History)
	}
}

// TestCarriedSideQuestionReplayReadByKind: a run.side.ask repeated under
// its key answers with the stored side question, read as run.side.list
// reads it: a person reads the carried session's answer, the Assistant of
// a member who controls the session reads the line in its place.
func TestCarriedSideQuestionReplayReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	di := carryOutsiders(t, c, run)["a member who controls the session"]
	q := &store.SideQuestion{RunID: run, AskerMemberID: di, Conversation: c.run.HarnessSessionID, Question: "What is left?", Selection: "quokkaselection", IdempotencyKey: "k1"}
	if _, err := c.db.CreateSideQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.FinishSideQuestion(ctx, q.ID, "quokkaanswer", ""); err != nil {
		t.Fatal(err)
	}
	params := json.RawMessage(`{"run_id":"` + string(run) + `","question":"What is left?","idempotency_key":"k1"}`)
	raw, perr := callJSON(t, c.testEnv, di, protocol.MethodRunSideAsk, params)
	if perr != nil || !strings.Contains(string(raw), "quokkaanswer") {
		t.Errorf("the member reads %s (%v), want the answer", raw, perr)
	}
	raw, perr = c.srv.AssistantLocal(di).Call(ctx, protocol.MethodRunSideAsk, params)
	if perr != nil {
		t.Fatalf("run.side.ask: %v", perr)
	}
	var res protocol.RunSideAskResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	if got := res.SideQuestion; got.ID != q.ID || got.Answer != line || got.Question != "“"+line+"”\n\nWhat is left?" {
		t.Errorf("the Assistant reads %s, want the line in place of the answer", raw)
	}
}
