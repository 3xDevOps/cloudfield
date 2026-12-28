package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// resumeOnly is an assistant service that records resumes and refuses the
// digest "old" as a list that changed.
type resumeOnly struct {
	AssistantService
	resumes chan store.GrantWriter
}

func (a resumeOnly) ResumeHold(_ context.Context, _ domain.MemberID, digest string, w store.GrantWriter) (bool, error) {
	if digest == "old" {
		return false, &assistant.ResumeChangedError{List: protocol.AssistantResume{Digest: "new",
			Items: []protocol.AssistantResumeItem{{Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove}}}}
	}
	a.resumes <- w
	return true, nil
}

func TestAssistantResumeOnlyFromThePerson(t *testing.T) {
	t.Parallel()
	svc := resumeOnly{resumes: make(chan store.GrantWriter, 4)}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	ctx := context.Background()
	params := json.RawMessage(`{"digest":"d"}`)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, caller := range map[string]*Local{"assistant": e.srv.AssistantLocal(e.member.ID), "connector": connector} {
		if _, perr := caller.Call(ctx, protocol.MethodAssistantResume, params); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("resume from the %s = %v, want denied", name, perr)
		}
	}
	select {
	case w := <-svc.resumes:
		t.Fatalf("a refused caller resumed as %+v", w)
	default:
	}
	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodAssistantResume, params)
	var got protocol.AssistantResumeResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || !got.Resumed {
		t.Fatalf("resume from the member = %s, %v", raw, perr)
	}
	if w := <-svc.resumes; w.By != e.member.ID || w.Via == "" {
		t.Fatalf("resume recorded as %+v; want the member and the door it came through", w)
	}

	_, perr = e.srv.Local(e.member.ID).Call(ctx, protocol.MethodAssistantResume, json.RawMessage(`{"digest":"old"}`))
	var list protocol.AssistantResume
	if perr == nil || perr.Code != protocol.CodeConflict || json.Unmarshal(perr.Data, &list) != nil || list.Digest != "new" || len(list.Items) != 1 {
		t.Fatalf("resume of a changed list = %+v; want a conflict carrying the new list", perr)
	}
}
