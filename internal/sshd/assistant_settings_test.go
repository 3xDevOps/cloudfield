package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// settingsOnly is an assistant service that refuses every model and
// records the share_view changes it gets.
type settingsOnly struct {
	AssistantService
	shared chan bool
}

func (a settingsOnly) SetSettings(context.Context, domain.MemberID, protocol.AssistantSettingsParams) (protocol.AssistantSettings, error) {
	return protocol.AssistantSettings{}, assistant.ErrUnknownModel
}

func (a settingsOnly) SetShareView(_ context.Context, _ domain.MemberID, on bool) error {
	a.shared <- on
	return nil
}

// A refused model leaves the rest of the request unapplied.
func TestAssistantSettingsRefusalChangesNothing(t *testing.T) {
	t.Parallel()
	svc := settingsOnly{shared: make(chan bool, 1)}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	_, perr := e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodAssistantSettings,
		json.RawMessage(`{"share_view":false,"model":"gpt-9","model_agent":"claude"}`))
	if perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("refused model = %v, want invalid params", perr)
	}
	select {
	case on := <-svc.shared:
		t.Fatalf("share_view was set to %t before the refusal", on)
	default:
	}
}
