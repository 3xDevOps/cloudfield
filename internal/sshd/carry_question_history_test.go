package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarriedQuestionHistoryReadByKind: in question.history, the member a
// carried session was handed to reads the title it set and every version
// of what it asked, and their Assistant, outside its tree, reads the
// carried title and the line in their place, and none of the options,
// pick, default, group or answered option the session chose, in any
// version.
func TestCarriedQuestionHistoryReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run, id := carriedAsk(t, c)
	if err := c.db.SetRunTitle(ctx, run.ID, "quokkatitle"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.db.CloseQuestion(ctx, store.QuestionClose{ID: id, To: protocol.QuestionDefaulted, Answer: "wait",
		Kind: protocol.AnswerKindDefault, OptionID: "wait", At: time.Now()}); err != nil {
		t.Fatalf("take the default: %v", err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	if err := c.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatalf("hand the session to Bob: %v", err)
	}

	person, perr := questionHistory(t, c.testEnv, bob.ID, protocol.QuestionHistoryParams{})
	if perr != nil || len(person.Items) != 1 {
		t.Fatalf("Bob's history = %+v, %v", person, perr)
	}
	if it := person.Items[0]; it.Title != "quokkatitle" || it.Question.Text != "quokkaquestion" || it.Question.Reason != "quokkareason" ||
		it.Question.Group == nil || it.Question.Group.Name != "quokkagroup" || len(it.Earlier) != 1 || it.Earlier[0].Reason != "quokkareason" ||
		it.Earlier[0].Options[1].Label != "quokkago" || it.Earlier[0].Options[1].Pictures[0].Caption != "quokkacaption" {
		t.Errorf("Bob reads %+v, want what the session wrote", it)
	}

	raw, perr := c.srv.AssistantLocal(bob.ID).Call(ctx, protocol.MethodQuestionHistory, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatalf("Bob's Assistant: question.history: %v", perr)
	}
	if strings.Contains(string(raw), "quokka") {
		t.Errorf("Bob's Assistant reads the carried session's text in question.history: %s", raw)
	}
	var agent protocol.QuestionHistoryResult
	if err := json.Unmarshal(raw, &agent); err != nil {
		t.Fatal(err)
	}
	if len(agent.Items) != 1 {
		t.Fatalf("Bob's Assistant's history = %+v", agent)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	it := agent.Items[0]
	if q := it.Question; it.Title != fmt.Sprintf(carry.HiddenTitle, "Ada") || q.Text != line || q.Options != nil || q.Pick != "" || q.Reason != "" ||
		q.Default != "" || q.Group != nil || it.AnswerOption != "" {
		t.Errorf("Bob's Assistant reads %+v, want the carried title and the line, with none of the question's options, pick, default, group or answered option", it)
	}
	if len(it.Earlier) != 1 || it.Earlier[0].Options != nil || it.Earlier[0].Pick != "" || it.Earlier[0].Reason != "" {
		t.Errorf("Bob's Assistant reads the earlier versions %+v, want none of their options or pick", it.Earlier)
	}
}
