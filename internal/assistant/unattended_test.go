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

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	svc := New(Config{Dir: t.TempDir(), Store: engagedStore{st}, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, svc.member("m1"), st
}

// TestNoTurnCallParksWithoutRules: for a member who uses grants, a
// confirmed call no running turn vouches for parks on a 24-hour card, and
// the approval rule that covers it passes it only from a running turn (D3).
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
	m.running = "entry-1"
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
	m.running = "entry-1"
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
	m.running = "entry-2"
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
