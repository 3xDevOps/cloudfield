package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// offService records the settings it is given and has the assistant off.
type offService struct {
	AssistantService
	got chan protocol.AssistantSettingsParams
}

func (a offService) SetSettings(_ context.Context, _ domain.MemberID, p protocol.AssistantSettingsParams) (protocol.AssistantSettings, error) {
	a.got <- p
	return protocol.AssistantSettings{}, nil
}

func (offService) Start(context.Context, domain.MemberID, protocol.AssistantStartParams) (protocol.AssistantStatus, error) {
	return protocol.AssistantStatus{}, assistant.ErrOff
}

// use_assistant reaches the service, and a start it refuses for the switch
// answers with the error that names the setting.
func TestAssistantUseSwitchReachesTheService(t *testing.T) {
	t.Parallel()
	svc := offService{got: make(chan protocol.AssistantSettingsParams, 1)}
	e := newTestEnv(t, func(c *Config) { c.Services.Assistant = svc })
	local := e.srv.Local(e.member.ID)
	if _, perr := local.Call(context.Background(), protocol.MethodAssistantSettings, json.RawMessage(`{"use_assistant":false}`)); perr != nil {
		t.Fatal(perr)
	}
	if p := <-svc.got; p.UseAssistant == nil || *p.UseAssistant {
		t.Fatalf("settings given = %+v, want use_assistant false", p)
	}
	_, perr := local.Call(context.Background(), protocol.MethodAssistantStart, json.RawMessage(`{}`))
	if perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != assistant.ErrOff.Error() {
		t.Fatalf("start while off = %v, want invalid state with %q", perr, assistant.ErrOff)
	}
}

// memory_history is the caller's own setting: it reads back on, and no
// other member's setting changes.
func TestMemoryHistorySettingIsTheMembersOwn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		db, ok := testDBOK(c.Store)
		if !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		db.SetAssistantMemory(true)
		c.Services.Assistant = assistant.New(assistant.Config{Store: db, Dir: t.TempDir(), Memory: true})
	})
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	_, b := addMember(t, e, "Member B", domain.RoleCollaborator, false)
	settings := func(member domain.MemberID, params string) protocol.AssistantSettings {
		t.Helper()
		ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: "dev-1"})
		raw, perr := e.srv.dispatch(ctx, member, protocol.MethodAssistantSettings, json.RawMessage(params))
		if perr != nil {
			t.Fatalf("settings %s: %v", params, perr)
		}
		var out protocol.AssistantSettings
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := settings(a.ID, `{}`); got.MemoryHistory {
		t.Fatal("memory history is on before the member turned it on")
	}
	if got := settings(a.ID, `{"memory_history":true}`); !got.MemoryHistory {
		t.Fatal("turning memory history on did not read back on")
	}
	if got := settings(a.ID, `{}`); !got.MemoryHistory {
		t.Fatal("memory history did not stay on")
	}
	if got := settings(b.ID, `{}`); got.MemoryHistory {
		t.Fatal("another member's memory history changed")
	}
}
