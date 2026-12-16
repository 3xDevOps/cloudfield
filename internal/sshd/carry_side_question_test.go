package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
		if raw, _ := json.Marshal(list); perr != nil || !strings.Contains(string(raw), "quokkaanswer") || !strings.Contains(string(raw), "quokkaerror") {
			t.Errorf("%s reads %s (%v), want the answer and the error", who, raw, perr)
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
	if len(read) != 2 || !read["What is left? k1"] || !read["What is left? k2"] {
		t.Errorf("the Assistant reads %+v, want the line in place of the answer and the error", res.SideQuestions)
	}
}
