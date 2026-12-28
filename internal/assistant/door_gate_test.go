package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/mcpbridge"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// doorFacts is the wake door's view of a running wake whose member owns
// every workspace and is neither off nor held.
type doorFacts struct{}

func (doorFacts) WakeState(context.Context, string) (string, error)            { return "running", nil }
func (doorFacts) AssistantOff(context.Context, domain.MemberID) (bool, error)  { return false, nil }
func (doorFacts) AssistantHeld(context.Context, domain.MemberID) (bool, error) { return false, nil }
func (doorFacts) Watch(context.Context, string) (*store.Watch, error)          { return nil, store.ErrNotFound }
func (doorFacts) RunPullRequests(context.Context, domain.RunID) ([]*store.RunPullRequest, error) {
	return nil, nil
}
func (doorFacts) OwnsWorkspace(context.Context, domain.MemberID, domain.WorkspaceID) (bool, error) {
	return true, nil
}
func (doorFacts) InputRequest(context.Context, domain.RunID, string) (*grant.InputRequest, error) {
	return nil, store.ErrNotFound
}

// batchEvents is WakeReads whose claimed wake batch wkb-1 holds one need
// of run-1.
type batchEvents struct{ WakeReads }

func (batchEvents) WokenMemberEvents(_ context.Context, _ domain.MemberID, batch string) ([]*store.MemberEvent, error) {
	if batch != "wkb-1" {
		return nil, nil
	}
	return []*store.MemberEvent{{NeedKey: domain.QuestionNeed("q-1"), RunID: "run-1", BatchID: "wkb-1"}}, nil
}

// pickLog records the picks and the counted calls of wake turns.
type pickLog struct {
	mu    sync.Mutex
	calls []shadow.Call
	tries []store.WakeTry
	cards []string
	fail  error
}

func (p *pickLog) Record(_ context.Context, c shadow.Call) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return "", p.fail
	}
	p.calls = append(p.calls, c)
	return "call-1", nil
}

func (p *pickLog) note(_ context.Context, batch string, t store.WakeTry, card string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if batch != "wkb-1" {
		return false, fmt.Errorf("noted on batch %q", batch)
	}
	p.tries, p.cards = append(p.tries, t), append(p.cards, card)
	return false, nil
}

// newWakeGateService is a service with wake turns on whose member m1 has
// an approval rule for run.kill in ws-1, auto-approval on and an
// answer.questions grant, and the context of a call from wake wkb-1.
func newWakeGateService(t *testing.T) (*Service, *member, *pickLog, *actionServer, context.Context) {
	t.Helper()
	st := newMemStore()
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutAssistantSettings(t.Context(), "m1", store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true}); err != nil {
		t.Fatal(err)
	}
	log, server := &pickLog{}, &actionServer{}
	granted := &store.Grant{ID: "grant-1", Version: 1, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}}
	svc := New(Config{Dir: t.TempDir(), Store: grantedStore{engagedStore{st}, granted}, Wake: true,
		Caller: func(domain.MemberID) tools.Caller { return server }, WakeReads: batchEvents{}, Picks: log, NoteWakeCall: log.note})
	svc.doors.Facts = doorFacts{}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.WithValue(t.Context(), oneOffKey{}, oneOffBinding{Kind: OneOffWake, Ref: "wkb-1", Origin: WakeOrigin("wkb-1")})
	return svc, svc.member("m1"), log, server, ctx
}

func pendingNow(t *testing.T, svc *Service, m *member) []protocol.AssistantConfirmation {
	t.Helper()
	cards, err := svc.openCards(t.Context(), m.id)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(cards, func(c protocol.AssistantConfirmation) bool { return c.State != protocol.AssistantCardPending })
}

// A call from a turn the Assistant started on its own is never passed by
// an approval rule, auto-approval or a grant: it parks on a card.
func TestWakeCallNeverPassesByRuleOrAutoApproval(t *testing.T) {
	svc, m, log, server, ctx := newWakeGateService(t)
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	err := svc.approver(m)(ctx, kill)
	cards := pendingNow(t, svc, m)
	var pe *protocol.Error
	if !errors.As(err, &pe) || len(cards) != 1 || pe.Message != fmt.Sprintf(parkedText, cards[0].ID) {
		t.Fatalf("run.kill covered by a rule and auto-approval = %v with cards %+v, want it parked", err, cards)
	}
	if cards[0].Origin.Door != protocol.AssistantDoorWake {
		t.Fatalf("the parked card's origin = %+v, want the wake door", cards[0].Origin)
	}
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	if err = svc.approver(m)(ctx, answer); err == nil {
		t.Fatal("question.answer under a grant passed from a wake")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.calls) != 0 || len(log.tries) != 2 {
		t.Fatalf("server calls %v and counted calls %+v, want no call and two counted", server.calls, log.tries)
	}
}

// An answer on the member's own open question is recorded as the pick,
// bound to its wake, before its text comes back; a pick that cannot be
// recorded is refused.
func TestEveryWakeCallIsRecordedBeforeItsAnswer(t *testing.T) {
	svc, m, log, _, ctx := newWakeGateService(t)
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer q-1", Reason: "the tests pass",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	err := svc.approver(m)(ctx, answer)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Message != fmt.Sprintf(recordedText, "question q-1") {
		t.Fatalf("wake answer = %v, want it recorded", err)
	}
	if len(log.calls) != 1 {
		t.Fatalf("recorded calls = %+v, want one", log.calls)
	}
	got := log.calls[0]
	if got.Wake != "wkb-1" || got.Door != shadow.DoorRecorded || got.Item.Key != "question:q-1" || got.Item.Member != "m1" ||
		got.Item.Run != "run-1" || got.Pick != "merge" || got.Reason != "the tests pass" || got.CardID != "" || got.Need != "" {
		t.Fatalf("recorded call = %+v", got)
	}
	if len(log.tries) != 1 || log.tries[0].Outcome != store.WakeCallRecorded {
		t.Fatalf("counted calls = %+v, want one recorded", log.tries)
	}

	log.fail = errors.New("disk full")
	err = svc.approver(m)(ctx, answer)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || pe.Message != "disk full" {
		t.Fatalf("wake answer with a failing record = %v, want it refused", err)
	}
	if len(log.tries) != 2 || log.tries[1].Outcome != store.WakeCallRefused {
		t.Fatalf("counted calls = %+v, want the second refused", log.tries)
	}
}

// A parked call is recorded on its own card with the need it answers; one
// whose record fails leaves no card. A refusal and a reversible call are
// counted on the wake and reach nothing.
func TestParkRecordsItsCardAndRefusalIsOnTheWake(t *testing.T) {
	svc, m, log, server, ctx := newWakeGateService(t)
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	_ = svc.approver(m)(ctx, kill)
	cards := pendingNow(t, svc, m)
	if len(cards) != 1 || len(log.calls) != 1 {
		t.Fatalf("cards %+v and recorded calls %+v, want one each", cards, log.calls)
	}
	if got := log.calls[0]; got.Door != shadow.DoorPark || got.CardID != cards[0].ID || got.Item.Key != shadow.CallItem(cards[0].ID) ||
		got.Need != domain.QuestionNeed("q-1") || got.Wake != "wkb-1" {
		t.Fatalf("recorded park = %+v", got)
	}
	if log.cards[0] != cards[0].ID || log.tries[0].Outcome != store.WakeCallParked {
		t.Fatalf("counted %+v with cards %v, want the park with its card", log.tries, log.cards)
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}

	log.fail = errors.New("disk full")
	if err := svc.approver(m)(ctx, kill); err == nil || len(pendingNow(t, svc, m)) != 0 {
		t.Fatalf("park with a failing record = %v, cards %+v; want it refused with no card", err, pendingNow(t, svc, m))
	}
	log.fail = nil

	other := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-2", OtherMember: true,
		Params: json.RawMessage(`{"run_id":"run-2"}`)}
	err := svc.approver(m)(ctx, other)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Message != "run.kill was not run: the call acts for another member" && pe.Message != "run.kill was not run: session run-2 is not your own" {
		t.Fatalf("a call for another member = %v, want it refused", err)
	}
	last := log.tries[len(log.tries)-1]
	if last.Outcome != store.WakeCallRefused || last.Reason != pe.Message {
		t.Fatalf("last counted call = %+v, want the refusal", last)
	}
	_, perr := grantGate{Caller: server, s: svc, m: m}.Call(ctx, protocol.MethodWatchCreate, json.RawMessage(`{"target_kind":"run","run_id":"run-1"}`))
	if perr == nil || !strings.HasPrefix(perr.Message, "watch.create was not run: ") {
		t.Fatalf("a reversible call from a wake = %v, want it refused", perr)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.calls) != 0 {
		t.Fatalf("server calls %v, want none", server.calls)
	}
}

// A one-off's call is decided with the one-off's origin, not the
// conversation's, and as unattended: its card carries the one-off's door.
func TestAOneOffsCallCarriesItsOriginToTheGrant(t *testing.T) {
	svc, m, _ := newUnattendedService(t)
	origin := ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})
	ctx := context.WithValue(t.Context(), oneOffKey{}, oneOffBinding{Kind: OneOffWake, Ref: "r1", Origin: origin})
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	_ = svc.approver(m)(ctx, kill)
	cards := pendingNow(t, svc, m)
	if len(cards) != 1 || cards[0].Origin.Door != protocol.AssistantDoorConnector || cards[0].Origin.ConnectorID != "con-1" {
		t.Fatalf("cards %+v, want one carrying the one-off's connector origin", cards)
	}
}

// askingServer is actionServer whose Needs you holds question q-1 of
// run-1.
type askingServer struct{ *actionServer }

func (a askingServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAttentionList {
		return json.RawMessage(`{"items":[{"kind":"ask","run_id":"run-1","workspace_id":"ws-1","question":{"id":"q-1","text":"Merge #12 now?",
			"source":"ask","options":[{"id":"wait","label":"Wait"},{"id":"merge","label":"Merge now"}],"state":"open"}}]}`), nil
	}
	return a.actionServer.Call(ctx, method, params)
}

// A pick sent with a reason over the tool socket of a turn the Assistant
// started on its own is recorded with that reason, and nothing reaches the
// session.
func TestAPickIsRecordedWithTheReasonItWasSentWith(t *testing.T) {
	svc, m, log, server, ctx := newWakeGateService(t)
	sock := filepath.Join(t.TempDir(), "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: askingServer{server}, Confirm: svc.approver(m), Member: string(m.id), Wake: true}
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(serveCtx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	err = coordtransport.Call(t.Context(), sock, protocol.MethodQuestionAnswer,
		map[string]string{"question_id": "q-1", "option_id": "merge", "reason": "the tests pass"}, nil)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf(recordedText, "question q-1")) {
		t.Fatalf("a pick with a reason = %v, want it recorded", err)
	}
	if len(log.calls) != 1 || log.calls[0].Pick != "merge" || log.calls[0].Reason != "the tests pass" || strings.Contains(string(log.calls[0].Params), "reason") {
		t.Fatalf("recorded calls = %+v; want the pick merge with its reason, off its params", log.calls)
	}
	if server.ran(protocol.MethodQuestionAnswer) {
		t.Fatal("the pick reached the session")
	}
}

// A permission's pick is the option it names, never words beside it.
func TestAPermissionsPickIsItsOption(t *testing.T) {
	c := &protocol.AssistantConfirmation{Method: protocol.MethodRunInputRespond,
		Params: json.RawMessage(`{"run_id":"run-1","request_id":"p-1","option_id":"allow","text":"why"}`)}
	if got := pick(c); got != "allow" {
		t.Fatalf("pick of a permission with words = %q, want its option %q", got, "allow")
	}
}

// inPersonServer is actionServer whose Needs you holds in-person question
// q-1 of run-1.
type inPersonServer struct{ *actionServer }

func (a inPersonServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAttentionList {
		return json.RawMessage(`{"items":[{"kind":"ask","run_id":"run-1","workspace_id":"ws-1","question":{"id":"q-1","version":1,"text":"Merge #12 now?",
			"source":"ask","in_person":true,"options":[{"id":"wait","label":"Wait"},{"id":"merge","label":"Merge now"}],"state":"open"}}]}`), nil
	}
	return a.actionServer.Call(ctx, method, params)
}

// Through the MCP tools of a turn the Assistant started on its own, a pick
// on an in-person question is recorded with the reason it was sent with,
// and nothing reaches the session.
func TestAnInPersonPickAndItsReasonGoThroughTheTurnsTools(t *testing.T) {
	svc, m, log, server, ctx := newWakeGateService(t)
	sock := filepath.Join(t.TempDir(), "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: inPersonServer{server}, Confirm: svc.approver(m), Member: string(m.id), Wake: true}
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(serveCtx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	toBridge, fromClient := io.Pipe()
	toClient, fromBridge := io.Pipe()
	go func() {
		_ = mcpbridge.Run(t.Context(), mcpbridge.Config{Socket: sock, Assistant: true, Methods: wake.Methods, In: toBridge, Out: fromBridge})
	}()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), &mcp.IOTransport{Reader: toClient, Writer: fromClient}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_answer",
		Arguments: map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge", "reason": "the release notes are ready"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || !strings.Contains(text, fmt.Sprintf(recordedText, "question q-1")) {
		t.Fatalf("cloudfield_answer with a reason = %q, want the pick recorded", text)
	}
	if len(log.calls) != 1 || log.calls[0].Pick != "merge" || log.calls[0].Reason != "the release notes are ready" {
		t.Fatalf("recorded calls = %+v; want the pick merge with its reason", log.calls)
	}
	if server.ran(protocol.MethodQuestionAnswer) {
		t.Fatal("the pick reached the session")
	}
}
