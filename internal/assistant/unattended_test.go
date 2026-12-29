package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// engagedStore's member uses grants, is not paused, and owns every session.
type engagedStore struct{ *memStore }

func (engagedStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) { return true, nil }

func (engagedStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	return &domain.Run{ID: id, MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1"}, nil
}

func newUnattendedService(t *testing.T) (*Service, *member, *memStore) {
	t.Helper()
	st := newMemStore()
	svc := New(Config{Dir: t.TempDir(), Store: engagedStore{st}, Wake: true, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, svc.member("m1"), st
}

// TestNoTurnCallParksWithoutRules: for a member who uses grants, a
// confirmed call no running turn vouches for parks on a 24-hour card, and
// the approval rule that covers it passes it only from a running turn.
func TestNoTurnCallParksWithoutRules(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	err := svc.approver(m)(t.Context(), kill)
	c := pendingCards(t, svc, m)[0]
	if pe := (*protocol.Error)(nil); !errors.As(err, &pe) || pe.Message != fmt.Sprintf(parkedText, c.ID) {
		t.Fatalf("stop with no turn = %v, want it parked as card %s", err, c.ID)
	}
	if c.ExpiresAt.Sub(c.CreatedAt) != parkTTL {
		t.Fatalf("parked card lasts %s, want %s", c.ExpiresAt.Sub(c.CreatedAt), parkTTL)
	}
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	if err := svc.approver(m)(t.Context(), kill); err != nil {
		t.Fatalf("the same stop from a running turn = %v, want it passed by the rule", err)
	}
}

func TestNoTurnRestrictedAndReversibleCallsAreRefused(t *testing.T) {
	svc, m, _ := newUnattendedService(t)
	err := svc.approver(m)(t.Context(), protocol.AssistantConfirmation{Method: protocol.MethodEnvSave, Summary: "Save", Params: json.RawMessage(`{"workspace_id":"ws-1"}`)})
	if pe := (*protocol.Error)(nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || !strings.Contains(pe.Message, "never granted") {
		t.Fatalf("env.save with no turn = %v, want it refused", err)
	}
	if n := pendingCount(t, svc, m); n != 0 {
		t.Fatalf("%d cards, want none", n)
	}
	gate := grantGate{Caller: &actionServer{}, s: svc, m: m}
	pause := json.RawMessage(`{"run_id":"run-1"}`)
	if _, perr := gate.Call(t.Context(), protocol.MethodRunPause, pause); perr == nil || !strings.Contains(perr.Message, "no running turn") {
		t.Fatalf("run.pause with no turn = %v, want it refused", perr)
	}
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	if _, perr := gate.Call(t.Context(), protocol.MethodRunPause, pause); perr != nil {
		t.Fatalf("run.pause from a running turn = %v", perr)
	}
}

type voucherRecorder struct{ got []grant.Voucher }

func (r *voucherRecorder) Call(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	r.got = append(r.got, grant.VoucherOf(ctx))
	return json.RawMessage(`{}`), nil
}

// TestActionCallerVouches: a call is vouched for by the turn that passed it
// only while that turn still runs, and by the card a person approved.
func TestActionCallerVouches(t *testing.T) {
	svc, m, _ := newUnattendedService(t)
	rec := &voucherRecorder{}
	caller := actionCaller{Caller: rec, s: svc, m: m}
	kill := json.RawMessage(`{"run_id":"run-1"}`)
	m.mu.Lock()
	m.running, m.origin = "entry-2", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	conv := m.conversation()
	m.actions.hold(conv, protocol.AssistantAction{ID: "a-1", Method: protocol.MethodRunKill, ConfirmationID: "card-1"}, kill, time.Time{}, nil, "")
	m.actions.hold(conv, protocol.AssistantAction{ID: "a-2", Method: protocol.MethodRunKill}, kill, time.Time{}, nil, "entry-1")
	m.actions.hold(conv, protocol.AssistantAction{ID: "a-3", Method: protocol.MethodRunKill}, kill, time.Time{}, nil, "entry-2")
	for range 3 {
		_, _ = caller.Call(t.Context(), protocol.MethodRunKill, kill)
	}
	want := []grant.Voucher{{Card: "card-1"}, {}, {Turn: "entry-2"}}
	if !slices.Equal(rec.got, want) {
		t.Fatalf("vouchers = %+v, want %+v", rec.got, want)
	}
}

// grantedStore is engagedStore whose run-1 asked question q-1, and whose
// member holds grant in ws-1 under a ceiling that allows answering
// questions; a nil grant is no grant.
type grantedStore struct {
	engagedStore
	grant *store.Grant
}

func (s grantedStore) DelegateAuthority(context.Context, domain.MemberID, domain.WorkspaceID) (*store.Authority, error) {
	return &store.Authority{Grant: s.grant, Ceiling: &store.Ceiling{Capabilities: []store.GrantCapability{store.CapAnswerQuestions}}}, nil
}

func (grantedStore) QuestionByID(_ context.Context, id string) (*store.Question, error) {
	return &store.Question{ID: id, RunID: "run-1", State: protocol.QuestionOpen, Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge now"}}}, nil
}

type passRecorder struct {
	passes   []grant.Passed
	vouchers []grant.Voucher
}

func (r *passRecorder) Call(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	p, _ := grant.PassOf(ctx)
	r.passes, r.vouchers = append(r.passes, p), append(r.vouchers, grant.VoucherOf(ctx))
	return json.RawMessage(`{"state":"answered"}`), nil
}

// TestGrantAnswersAQuestionWithoutACard: from a running turn, an
// answer.questions grant passes the Assistant's question.answer with no
// card, and the call carries the grant and the need to the server; with no
// grant the same answer waits on a card, and with no running turn even a
// granted one parks.
func TestGrantAnswersAQuestionWithoutACard(t *testing.T) {
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer session run-1's question q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	st := newMemStore()
	granted := &store.Grant{ID: "grant-1", Version: 2, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}}
	svc := New(Config{Dir: t.TempDir(), Store: grantedStore{engagedStore{st}, granted}, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	m := svc.member("m1")
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	if err := svc.approver(m)(t.Context(), answer); err != nil {
		t.Fatalf("answer under the grant = %v, want it passed", err)
	}
	if n := pendingCount(t, svc, m); n != 0 {
		t.Fatalf("%d cards for an answer the grant covers, want none", n)
	}
	rec := &passRecorder{}
	if _, perr := (actionCaller{Caller: rec, s: svc, m: m}).Call(t.Context(), answer.Method, answer.Params); perr != nil {
		t.Fatal(perr)
	}
	want := grant.Passed{Origin: "person", NeedKey: "question:q-1", GrantID: "grant-1", GrantVersion: 2}
	if len(rec.passes) != 1 || rec.passes[0] != want || rec.vouchers[0] != (grant.Voucher{Turn: "entry-1"}) {
		t.Fatalf("the call carried passes %+v and vouchers %+v, want %+v from entry-1", rec.passes, rec.vouchers, want)
	}

	ungranted := New(Config{Dir: t.TempDir(), Store: grantedStore{engagedStore{newMemStore()}, nil}, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = ungranted.Close() })
	m = ungranted.member("m1")
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ungranted.approver(m)(ctx, answer) }()
	if cards := pendingCards(t, ungranted, m); len(cards) != 1 || cards[0].Method != protocol.MethodQuestionAnswer {
		t.Fatalf("cards for an answer no grant covers = %+v, want one", cards)
	}
	cancel()
	<-done

	m = svc.member("m1")
	m.mu.Lock()
	m.running = ""
	m.mu.Unlock()
	err := svc.approver(m)(t.Context(), answer)
	if pe := (*protocol.Error)(nil); !errors.As(err, &pe) || pe.Message != fmt.Sprintf(parkedText, pendingCards(t, svc, m)[0].ID) {
		t.Fatalf("answer under the grant with no running turn = %v, want it parked", err)
	}
}

// ungrantedStore's member uses no grants and owns every session.
type ungrantedStore struct{ *memStore }

func (ungrantedStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	return &domain.Run{ID: id, MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1"}, nil
}

// TestNoTurnCallParksWithoutGrants: a call no running turn vouches for is
// unattended for a member who uses no grants too: auto-approval does not pass
// it, it parks, and a reversible one is refused.
func TestNoTurnCallParksWithoutGrants(t *testing.T) {
	st := newMemStore()
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	svc := New(Config{Dir: t.TempDir(), Store: ungrantedStore{st}, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	m := svc.member("m1")
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	err := svc.approver(m)(t.Context(), kill)
	cards := pendingCards(t, svc, m)
	if pe := (*protocol.Error)(nil); len(cards) != 1 || !errors.As(err, &pe) || pe.Message != fmt.Sprintf(parkedText, cards[0].ID) {
		t.Fatalf("stop with no turn while auto-approval is on = %v with cards %+v, want it parked", err, cards)
	}
	if cards[0].ExpiresAt.Sub(cards[0].CreatedAt) != parkTTL {
		t.Fatalf("parked card lasts %s, want %s", cards[0].ExpiresAt.Sub(cards[0].CreatedAt), parkTTL)
	}
	gate := grantGate{Caller: &actionServer{}, s: svc, m: m}
	if _, perr := gate.Call(t.Context(), protocol.MethodRunPause, json.RawMessage(`{"run_id":"run-1"}`)); perr == nil || !strings.Contains(perr.Message, "no running turn") {
		t.Fatalf("run.pause with no turn = %v, want it refused", perr)
	}
}
