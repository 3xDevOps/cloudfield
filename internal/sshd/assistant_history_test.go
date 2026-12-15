package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// historyOnly is an assistant service that records Delete history calls.
type historyOnly struct {
	AssistantService
	deletes chan domain.MemberID
}

func (a historyOnly) DeleteHistory(_ context.Context, member domain.MemberID) (int, int64, error) {
	a.deletes <- member
	return 2, 300, nil
}

func (historyOnly) Status(context.Context, domain.MemberID) (protocol.AssistantStatus, error) {
	return protocol.AssistantStatus{State: protocol.AssistantStateIdle}, nil
}

func TestAssistantHistoryDeleteIsPersonOnly(t *testing.T) {
	t.Parallel()
	svc := historyOnly{deletes: make(chan domain.MemberID, 4)}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	ctx := context.Background()
	params := json.RawMessage(`{"v":1,"through":12}`)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, caller := range map[string]*Local{"assistant": e.srv.AssistantLocal(e.member.ID), "connector": connector} {
		if _, perr := caller.Call(ctx, protocol.MethodAssistantHistoryDelete, params); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("Delete history from the %s = %v, want denied", name, perr)
		}
	}
	select {
	case m := <-svc.deletes:
		t.Fatalf("a refused caller deleted the history of %s", m)
	default:
	}
	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodAssistantHistoryDelete, params)
	var got protocol.AssistantHistoryDeleteResult
	if perr != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("Delete history from the member = %s, %v", raw, perr)
	}
	if got.V != protocol.AssistantHistoryVersion || got.Conversations != 2 || got.Bytes != 300 || got.Status.State != protocol.AssistantStateIdle {
		t.Fatalf("result = %+v", got)
	}
	if m := <-svc.deletes; m != e.member.ID {
		t.Fatalf("deleted the history of %s, want %s", m, e.member.ID)
	}
}
