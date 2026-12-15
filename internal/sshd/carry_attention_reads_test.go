package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCarriedRequestsAndAsksReadByKind: in attention.list, a person who
// controls a carried session reads its agent's request (its title, its
// options' labels, its form and its link), its questions' options' labels
// and the label of a default it took, and no person reads the line. An
// outsider's Assistant reads the line in their place, while that it went
// ahead on its default still reads.
func TestCarriedRequestsAndAsksReadByKind(t *testing.T) {
	c := newLiftEnv(t)
	svc := questionService(t, c.testEnv)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	c.runs.mu.Lock()
	c.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{
		ID: "req-1", Kind: acphost.RequestPermission, Title: "quokkatool rm -rf build", ToolKind: "execute",
		Schema: json.RawMessage(`{"title":"quokkaform"}`), URL: "https://example.com/quokkalink",
		Options: []acphost.Option{{ID: "a1", Name: "quokkaallow", Kind: "allow_once"}, {ID: "r1", Name: "quokkareject", Kind: "reject_once"}},
	}}}
	c.runs.mu.Unlock()
	choice := protocol.CoordQuestionChoice{Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "quokkawait"}, {ID: "go", Label: "quokkago"}}, Default: "wait"}
	open := askOwner(t, svc, run.ID, "open", choice)
	defaulted := askOwner(t, svc, run.ID, "defaulted", choice)
	if _, _, err := c.db.CloseQuestion(ctx, store.QuestionClose{ID: defaulted, To: protocol.QuestionDefaulted, Answer: "wait",
		Kind: protocol.AnswerKindDefault, OptionID: "wait", At: time.Now()}); err != nil {
		t.Fatalf("take the default: %v", err)
	}

	find := func(list protocol.AttentionListResult) (request *protocol.AttentionRequest, asked, went *protocol.AttentionItem) {
		for i, it := range list.Items {
			switch {
			case it.RunID == string(run.ID) && it.Request != nil:
				request = it.Request
			case it.Question != nil && it.Question.ID == open:
				asked = &list.Items[i]
			}
		}
		for i, it := range list.Defaulted {
			if it.Question != nil && it.Question.ID == defaulted {
				went = &list.Defaulted[i]
			}
		}
		return request, asked, went
	}
	reads := func(who string, list protocol.AttentionListResult) {
		t.Helper()
		request, asked, went := find(list)
		if request == nil || request.Title != "quokkatool rm -rf build" || request.URL == "" || len(request.Schema) == 0 ||
			len(request.Options) != 2 || request.Options[0].Label != "quokkaallow" {
			t.Errorf("%s reads the request = %+v, want the agent's own", who, request)
		}
		if asked == nil || asked.Question.Options[0].Label != "quokkawait" {
			t.Errorf("%s reads the ask = %+v, want its labels", who, asked)
		}
		if went == nil || went.Reason != wentAhead+"quokkawait" {
			t.Errorf("%s reads the defaulted ask = %+v, want its default's label", who, went)
		}
	}
	reads("the owner", attentionResult(t, c.testEnv, c.member.ID))

	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	outsiders := carryOutsiders(t, c, run.ID)
	for who, member := range outsiders {
		person := attentionResult(t, c.testEnv, member)
		if who == "a member who controls the session" {
			reads(who, person)
		}
		if raw, err := json.Marshal(person); err != nil || strings.Contains(string(raw), line) {
			t.Errorf("%s, a person, reads the line in attention.list: %s (%v)", who, raw, err)
		}
		raw, perr := c.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatalf("%s's Assistant: attention.list: %v", who, perr)
		}
		if strings.Contains(string(raw), "quokka") {
			t.Errorf("%s's Assistant reads the carried session's text in attention.list: %s", who, raw)
		}
		if who != "a member who controls the session" {
			continue
		}
		var list protocol.AttentionListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		who += "'s Assistant"
		request, asked, went := find(list)
		if request == nil || request.Title != line || request.URL != "" || request.Schema != nil || request.ToolKind != "execute" ||
			len(request.Options) != 2 || request.Options[0].Label != line || request.Options[0].ID != "a1" {
			t.Errorf("%s reads the request %+v, want the line in its title and labels, with its option ids", who, request)
		}
		if asked == nil || len(asked.Question.Options) != 2 || asked.Question.Options[1].Label != line || asked.Question.Options[1].ID != "go" {
			t.Errorf("%s reads the ask %+v, want the line in its labels", who, asked)
		}
		if went == nil || went.Reason != wentAhead+line {
			t.Errorf("%s reads the defaulted ask %+v, want %q", who, went, wentAhead+line)
		}
	}
}
