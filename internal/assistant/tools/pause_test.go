package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type pauseStore struct {
	member    *store.Pause
	server    *store.ScopedPause
	workspace *store.ScopedPause
}

func (p *pauseStore) DelegateAuthority(_ context.Context, _ domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	a := &store.Authority{Pause: p.member, ServerPause: p.server, Ceiling: &store.Ceiling{Capabilities: store.DefaultCeiling()}}
	if p.workspace != nil && p.workspace.Workspace == ws {
		a.WorkspacePause = p.workspace
	}
	return a, nil
}

func (p *pauseStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) {
	return p.member != nil, nil
}

func (p *pauseStore) GetPause(context.Context, domain.MemberID) (*store.Pause, error) {
	return p.member, nil
}

func (p *pauseStore) GetScopePause(_ context.Context, scope string) (*store.ScopedPause, error) {
	if scope == store.ServerScope {
		return p.server, nil
	}
	return nil, nil
}

func (p *pauseStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	if id != "run-1" {
		return nil, store.ErrNotFound
	}
	return &domain.Run{ID: "run-1", MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1", Status: domain.RunRunning}, nil
}

func (p *pauseStore) AssistantSettings(context.Context, domain.MemberID) (store.AssistantSettings, error) {
	return store.AssistantSettings{}, nil
}

func (p *pauseStore) QuestionByID(context.Context, string) (*store.Question, error) {
	return nil, store.ErrNotFound
}

func (p *pauseStore) GetWatch(context.Context, string) (*store.Watch, error) {
	return nil, store.ErrNotFound
}

func (*pauseStore) InCarryScope(domain.RunID) bool { return false }

func (*pauseStore) CarriedTreeOf(context.Context, domain.MemberID, domain.RunID) (*store.CarriedTree, error) {
	return nil, store.ErrNotFound
}

// TestPauseRefusesEveryUnconfirmedToolCallInARunningTurn: while the
// member's, the workspace's or the server's Pause holds, every tool call
// that changes state and runs without a card in a turn is refused with
// that Pause's words; with no Pause, or once a person confirmed it, the
// Pause decides nothing.
func TestPauseRefusesEveryUnconfirmedToolCallInARunningTurn(t *testing.T) {
	at := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	var methods []string
	for method, tier := range tiers {
		if tier == tierReversible && grant.Acts(method) {
			methods = append(methods, method)
		}
	}
	if len(methods) == 0 {
		t.Fatal("no tool changes state without a card")
	}
	params := []byte(`{"run_id":"run-1"}`)
	turn := grant.Origin{Name: "dashboard", Running: true}
	for _, method := range methods {
		for name, c := range map[string]struct {
			pauses pauseStore
			words  string
		}{
			"member":    {pauseStore{member: &store.Pause{PausedAt: at, Via: "dashboard"}}, "paused at "},
			"workspace": {pauseStore{workspace: &store.ScopedPause{Scope: store.WorkspaceScope("ws-1"), Workspace: "ws-1", PausedAt: at, PausedBy: "m-admin"}}, "workspace_paused: "},
			"server":    {pauseStore{server: &store.ScopedPause{Scope: store.ServerScope, PausedAt: at, PausedBy: "m-super"}}, "server_paused: "},
		} {
			d := &grant.Decider{Store: &c.pauses, Now: func() time.Time { return at }}
			got, err := d.Decide(t.Context(), grant.Call{Origin: turn, Member: "m1", Method: method, Params: params})
			if err != nil || got.Kind != grant.Refuse || !strings.HasPrefix(got.Reason, c.words) {
				t.Errorf("%s under the %s Pause = %+v, %v; want refused with %q", method, name, got, err, c.words)
			}
			confirmed, err := d.Decide(t.Context(), grant.Call{Origin: turn, Member: "m1", Method: method, Params: params, Confirmed: true})
			if err != nil || confirmed.Kind == grant.Refuse {
				t.Errorf("%s confirmed under the %s Pause = %+v, %v; want it left to the card", method, name, confirmed, err)
			}
		}
		d := &grant.Decider{Store: &pauseStore{}, Now: func() time.Time { return at }}
		if got, err := d.Decide(t.Context(), grant.Call{Origin: turn, Member: "m1", Method: method, Params: params}); err != nil || got.Kind == grant.Refuse {
			t.Errorf("%s with no Pause = %+v, %v; want not refused", method, got, err)
		}
	}
}
