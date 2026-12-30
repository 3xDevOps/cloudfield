package sshd

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type unreadableConversation struct{ screenConversation }

func (unreadableConversation) Subscribe(context.Context, domain.MemberID, int64, int64) (assistant.Stream, error) {
	return assistant.Stream{}, &protocol.Error{Code: protocol.CodeInternal, Message: "This conversation could not be read. Start a new conversation.",
		Data: protocol.ReasonData(protocol.ErrorReasonConversationUnreadable)}
}

func TestRefusedAssistantStreamCarriesTheReason(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.Assistant = unreadableConversation{} })
	_, ack, err := e.srv.Local(e.member.ID).Assistant(t.Context(), protocol.AssistantStreamRequest{})
	if err == nil || ack.OK {
		t.Fatalf("stream over an unreadable conversation = %+v, %v, want refused", ack, err)
	}
	if ack.Reason != protocol.ErrorReasonConversationUnreadable {
		t.Fatalf("refused ack = %+v, want reason %q", ack, protocol.ErrorReasonConversationUnreadable)
	}
	if ack.Code != protocol.CodeInternal || ack.Error != "This conversation could not be read. Start a new conversation." {
		t.Fatalf("refused ack = %+v, want the service's code and sentence", ack)
	}
}

func TestAssistantMemberCheckStoreFailure(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	s := Server{cfg: Config{Store: memberLookupFails{failing: &failing}, revalidateInterval: time.Millisecond}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ctx, revoke := context.WithCancelCause(ctx)
	defer revoke(nil)
	s.watchAssistantMembership(ctx, "member", revoke)
	if !errors.Is(context.Cause(ctx), errAssistantMemberCheck) {
		t.Fatal(context.Cause(ctx))
	}
}
