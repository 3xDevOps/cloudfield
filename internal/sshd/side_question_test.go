package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (f *fakeRuns) AskSideQuestion(ctx context.Context, run domain.RunID, req scheduler.SideQuestionRequest) (string, error) {
	if err := f.record(fmt.Sprintf("side:%s:%s", run, req.Question)); err != nil {
		return "", err
	}
	f.mu.Lock()
	answer := f.sideAnswer
	f.mu.Unlock()
	if req.Assistant != nil {
		return req.Assistant(ctx, []byte(req.Question))
	}
	return answer(req.Question, req.History)
}

func newSideQuestionEnv(t *testing.T, agent string, mode domain.LaunchMode) (*testEnv, *domain.Run) {
	t.Helper()
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: agent, Mode: mode, ACP: mode == domain.LaunchACP, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return e, run
}

func askSide(t *testing.T, e *testEnv, member domain.MemberID, run domain.RunID, key, question string) (protocol.SideQuestion, *protocol.Error) {
	t.Helper()
	raw, perr := callJSON(t, e, member, protocol.MethodRunSideAsk, protocol.RunSideAskParams{RunID: string(run), Question: question, IdempotencyKey: key})
	if perr != nil {
		return protocol.SideQuestion{}, perr
	}
	var res protocol.RunSideAskResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res.SideQuestion, nil
}

func listSide(t *testing.T, e *testEnv, member domain.MemberID, run domain.RunID) ([]protocol.SideQuestion, *protocol.Error) {
	t.Helper()
	raw, perr := callJSON(t, e, member, protocol.MethodRunSideList, protocol.RunIDParams{RunID: string(run)})
	if perr != nil {
		return nil, perr
	}
	var res protocol.RunSideListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res.SideQuestions, nil
}

// sideSettled waits until the session's side questions hold none pending and
// returns them.
func sideSettled(t *testing.T, e *testEnv, run domain.RunID) []protocol.SideQuestion {
	t.Helper()
	var list []protocol.SideQuestion
	eventually(t, "the side questions to settle", func() bool {
		var perr *protocol.Error
		list, perr = listSide(t, e, e.member.ID, run)
		return perr == nil && !slices.ContainsFunc(list, func(q protocol.SideQuestion) bool { return q.State == "pending" })
	})
	return list
}

// A side question returns pending, is answered after the call with the
// earlier answers about the same conversation as its history, and publishes
// each change; a repeat under its key asks nothing.
func TestSideQuestionIsAnsweredAfterTheCall(t *testing.T) {
	t.Parallel()
	e, run := newSideQuestionEnv(t, "claude", domain.LaunchACP)
	var (
		mu        sync.Mutex
		histories [][]scheduler.SideExchange
	)
	e.runs.sideAnswer = func(question string, history []scheduler.SideExchange) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		histories = append(histories, history)
		return "Side answer: " + question, nil
	}
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunSideQuestion}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()

	first, perr := askSide(t, e, e.member.ID, run.ID, "k1", "What is left?")
	if perr != nil || first.State != "pending" || first.AskerMemberID != string(e.member.ID) || first.Answer != "" {
		t.Fatalf("ask = %+v, %v; want it pending", first, perr)
	}
	for _, state := range []string{"pending", "answered"} {
		waitForPayload(t, sub, "a "+state+" side question event", func(p events.Payload) bool {
			q, ok := p.(events.RunSideQuestionPayload)
			return ok && q.ID == first.ID && q.State == state
		})
	}
	list := sideSettled(t, e, run.ID)
	if len(list) != 1 || list[0].Answer != "Side answer: What is left?" || list[0].AnsweredAt == "" {
		t.Fatalf("list = %+v", list)
	}
	again, perr := askSide(t, e, e.member.ID, run.ID, "k1", "What is left?")
	if perr != nil || again.ID != first.ID || again.State != "answered" {
		t.Fatalf("repeat = %+v, %v; want the answered question", again, perr)
	}
	if _, perr = askSide(t, e, e.member.ID, run.ID, "k2", "And then?"); perr != nil {
		t.Fatal(perr)
	}
	list = sideSettled(t, e, run.ID)
	if len(list) != 2 || list[1].Question != "And then?" || list[1].State != "answered" {
		t.Fatalf("list = %+v", list)
	}
	if err = e.store.SetRunAgentSession(t.Context(), run.ID, "a-new-conversation"); err != nil {
		t.Fatal(err)
	}
	if _, perr = askSide(t, e, e.member.ID, run.ID, "k3", "Where were we?"); perr != nil {
		t.Fatal(perr)
	}
	sideSettled(t, e, run.ID)
	want := [][]scheduler.SideExchange{{}, {{Question: "What is left?", Response: "Side answer: What is left?"}}, {}}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(histories) != fmt.Sprint(want) {
		t.Fatalf("histories = %v, want %v", histories, want)
	}
}

// A side question's replay is per member: a key a different asker holds on
// the session is refused with nothing of that asker's question.
func TestASideQuestionsReplayIsPerMember(t *testing.T) {
	t.Parallel()
	e, run := newSideQuestionEnv(t, "claude", domain.LaunchACP)
	e.runs.sideAnswer = func(question string, _ []scheduler.SideExchange) (string, error) {
		return "Side answer: " + question, nil
	}
	_, second := addMember(t, e, "Sam", domain.RoleAdmin, false)
	first, perr := askSide(t, e, e.member.ID, run.ID, "k", "What is left?")
	if perr != nil {
		t.Fatal(perr)
	}
	sideSettled(t, e, run.ID)
	raw, perr := callJSON(t, e, second.ID, protocol.MethodRunSideAsk, protocol.RunSideAskParams{RunID: string(run.ID), Question: "Who is asking?", IdempotencyKey: "k"})
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != "run.side.ask: this idempotency key is in use on this session; send a new key" {
		t.Fatalf("the key of a question by a different asker = %s, %v", raw, perr)
	}
	if strings.Contains(string(raw)+perr.Message, "What is left?") || strings.Contains(string(raw)+perr.Message, "Side answer") {
		t.Fatalf("refusal holds the first question: %s, %v", raw, perr)
	}
	again, perr := askSide(t, e, e.member.ID, run.ID, "k", "What is left?")
	if perr != nil || again.ID != first.ID || again.Answer != "Side answer: What is left?" {
		t.Fatalf("the asker's repeat = %+v, %v; want the answered question", again, perr)
	}
	own, perr := askSide(t, e, second.ID, run.ID, "k-sam", "Who is asking?")
	if perr != nil || own.ID == first.ID || own.AskerMemberID != string(second.ID) || own.Question != "Who is asking?" {
		t.Fatalf("a new key = %+v, %v; want a new question", own, perr)
	}
}

// A failed answer keeps the agent's real error, and a session answers one
// side question at a time.
func TestSideQuestionFailsWithTheRealErrorOneAtATime(t *testing.T) {
	t.Parallel()
	e, run := newSideQuestionEnv(t, "claude", domain.LaunchACP)
	release := make(chan struct{})
	answer := sync.OnceFunc(func() { close(release) })
	t.Cleanup(answer)
	e.runs.sideAnswer = func(string, []scheduler.SideExchange) (string, error) {
		<-release
		return "", errors.New("the agent's CLI could not answer: Unsupported control request subtype: side_question")
	}
	if _, perr := askSide(t, e, e.member.ID, run.ID, "k1", "What is left?"); perr != nil {
		t.Fatal(perr)
	}
	_, perr := askSide(t, e, e.member.ID, run.ID, "k2", "And then?")
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != "A side question is still being answered." {
		t.Fatalf("second question while the first is pending: %v", perr)
	}
	answer()
	list := sideSettled(t, e, run.ID)
	if len(list) != 1 || list[0].State != "failed" || !strings.Contains(list[0].Error, "Unsupported control request subtype") || list[0].Answer != "" {
		t.Fatalf("list = %+v", list)
	}
}

func TestSideQuestionsRespectOverridesAndAssistantOff(t *testing.T) {
	t.Parallel()
	e, run := newSideQuestionEnv(t, "codex", domain.LaunchACP)
	e.runs.overridden = map[string]bool{"codex": true, "pi": true}
	list, err := e.srv.ListAgents(t.Context(), e.member.ID, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range list {
		if e.runs.overridden[agent.Name] && (agent.SideQuestions || agent.StandardSideQuestions || !agent.AssistantSideQuestions) {
			t.Fatalf("want only Assistant answers for an override: %s", agent.Name)
		}
	}
	p := protocol.RunSideAskParams{RunID: string(run.ID), Question: "Status?", IdempotencyKey: "ask"}
	refused := func() {
		t.Helper()
		if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunSideAsk, p); perr == nil || perr.Code != protocol.CodeInvalidState {
			t.Fatalf("side question error = %v", perr)
		}
		if len(sideSettled(t, e, run.ID)) != 0 {
			t.Fatal("stored a question despite an override or disabled Assistant")
		}
	}
	refused()
	p.UseAssistant = true
	if err = e.store.PutAssistantSettings(t.Context(), e.member.ID, store.AssistantSettings{Off: true}); err != nil {
		t.Fatal(err)
	}
	refused()
}

type sideAssistant struct {
	AssistantService
	asked chan domain.MemberID
}

func (a sideAssistant) AnswerSideQuestion(_ context.Context, member domain.MemberID, _ []byte) (string, error) {
	a.asked <- member
	return "The build is running.", nil
}

func TestAssistantSideQuestionRequiresConsentFromTheAsker(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"antigravity", "codex", "copilot", "cursor", "gemini", "opencode", "mycli", "custom", "pi"} {
		t.Run(agent, func(t *testing.T) {
			mode := domain.LaunchACP
			if agent == "antigravity" {
				mode = domain.LaunchTUI
			}
			e, run := newSideQuestionEnv(t, agent, mode)
			e.runs.overridden = map[string]bool{"pi": true}
			_, asker := addMember(t, e, "Sam", domain.RoleAdmin, false)
			_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
			a := sideAssistant{asked: make(chan domain.MemberID, 3)}
			e.srv.cfg.Services.Assistant = a
			p := protocol.RunSideAskParams{RunID: string(run.ID), Question: "What is happening?", IdempotencyKey: "key"}
			ask := func(member domain.MemberID) *protocol.Error {
				_, perr := callJSON(t, e, member, protocol.MethodRunSideAsk, p)
				return perr
			}
			if perr := ask(asker.ID); perr == nil || perr.Code != protocol.CodeInvalidState {
				t.Fatalf("without consent: %v", perr)
			}
			p.UseAssistant = true
			p.IncludeActivity = mode == domain.LaunchACP
			if perr := ask(viewer.ID); perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("viewer: %v", perr)
			}
			if len(sideSettled(t, e, run.ID)) != 0 {
				t.Fatal("a refused request was stored")
			}
			for range 2 {
				if perr := ask(asker.ID); perr != nil {
					t.Fatal(perr)
				}
			}
			if list := sideSettled(t, e, run.ID); len(list) != 1 || list[0].Answer != "The build is running." || len(a.asked) != 1 || <-a.asked != asker.ID {
				t.Fatalf("want one answer on the asker's account, got %+v", list)
			}
		})
	}
}

// Asking needs Steer and listing View; a question the session cannot answer
// is refused before it is stored.
func TestSideQuestionRefusals(t *testing.T) {
	t.Parallel()
	e, run := newSideQuestionEnv(t, "claude", domain.LaunchACP)
	e.runs.sideAnswer = func(string, []scheduler.SideExchange) (string, error) { return "a", nil }
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	if _, perr := askSide(t, e, viewer.ID, run.ID, "k1", "What is left?"); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("ask from a viewer: %v", perr)
	}
	if list, perr := listSide(t, e, viewer.ID, run.ID); perr != nil || list == nil || len(list) != 0 {
		t.Fatalf("list from a viewer = %v, %v; want an empty list", list, perr)
	}
	oversize := protocol.RunSideAskParams{RunID: string(run.ID), Question: "?", Selection: strings.Repeat("x", protocol.SideQuestionMaxBytes), IdempotencyKey: "large"}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunSideAsk, oversize); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("an oversized question with a selection: %v", perr)
	}
	for _, c := range []struct {
		name, key, question string
		code                int
	}{
		{"no question", "k1", " ", protocol.CodeInvalidParams},
		{"a question too long", "k1", strings.Repeat("x", protocol.SideQuestionMaxBytes+1), protocol.CodeInvalidParams},
		{"no key", "", "What is left?", protocol.CodeInvalidParams},
	} {
		if _, perr := askSide(t, e, e.member.ID, run.ID, c.key, c.question); perr == nil || perr.Code != c.code {
			t.Errorf("%s: %v, want code %d", c.name, perr, c.code)
		}
	}
	for _, c := range []struct {
		agent string
		mode  domain.LaunchMode
		want  string
	}{
		{"codex", domain.LaunchACP, "The side question needs a different answering agent. Reload the session and try again."},
		{"claude", domain.LaunchHeadless, "Claude Code cannot answer side questions"},
	} {
		other := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: c.agent, Mode: c.mode, Status: domain.RunRunning}
		if err := e.store.CreateRun(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		if _, perr := askSide(t, e, e.member.ID, other.ID, "k1", "What is left?"); perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != c.want {
			t.Errorf("%s %s session: %v, want %q", c.agent, c.mode, perr, c.want)
		}
	}
	if list := sideSettled(t, e, run.ID); len(list) != 0 {
		t.Fatalf("refused questions were stored: %+v", list)
	}
}
