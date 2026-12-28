package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// memStore's member has no grant and no Pause.
func (*memStore) DelegateAuthority(context.Context, domain.MemberID, domain.WorkspaceID) (*store.Authority, error) {
	return &store.Authority{}, nil
}

func (*memStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) { return false, nil }

func (*memStore) GetPause(context.Context, domain.MemberID) (*store.Pause, error) { return nil, nil }

func (*memStore) GetScopePause(context.Context, string) (*store.ScopedPause, error) { return nil, nil }

func (*memStore) GetRun(context.Context, domain.RunID) (*domain.Run, error) {
	return nil, store.ErrNotFound
}

func (*memStore) GetWatch(context.Context, string) (*store.Watch, error) {
	return nil, store.ErrNotFound
}

func (*memStore) InCarryScope(domain.RunID) bool { return false }

func (*memStore) CarriedTreeOf(context.Context, domain.MemberID, domain.RunID) (*store.CarriedTree, error) {
	return nil, store.ErrNotFound
}

func (*memStore) QuestionByID(context.Context, string) (*store.Question, error) {
	return nil, store.ErrNotFound
}

// pausedStore is a store whose member has a Pause and no grant.
type pausedStore struct{ *memStore }

func (pausedStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) { return true, nil }

func (pausedStore) GetPause(context.Context, domain.MemberID) (*store.Pause, error) {
	return &store.Pause{PausedAt: time.Now(), Via: "dashboard"}, nil
}

func TestPauseLeavesWhatAutoApprovalCoversToACard(t *testing.T) {
	st := newMemStore()
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	svc := New(Config{Dir: t.TempDir(), Store: pausedStore{st}, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} },
		ConnectorScopes: func(method string) []string {
			return map[string][]string{protocol.MethodRunKill: {"control"}}[method]
		}})
	t.Cleanup(func() { _ = svc.Close() })
	m := svc.member("m1")
	m.origin, m.running = ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"control"}), "entry-1"
	err := svc.approver(m)(t.Context(), protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1",
		Params: []byte(`{"run_id":"run-1"}`)})
	if pe := (*protocol.Error)(nil); !errors.As(err, &pe) || !strings.HasPrefix(pe.Message, "Waiting for approval as card ") {
		t.Fatalf("stop with auto-approval on while paused = %v, want a parked card", err)
	}
}

func TestGrantOriginIsWhatTheServerKnows(t *testing.T) {
	if got := Door(protocol.AssistantDoorPhone).ForGrant(true).Name; got != "person" {
		t.Fatalf("a phone turn's grant origin = %q, want person", got)
	}
	if got := ConnectorOrigin("ChatGPT", "con-1", "grant-1", nil).ForGrant(true).Name; got != "connector:con-1" {
		t.Fatalf("a connector turn's grant origin = %q, want connector:con-1", got)
	}
}
