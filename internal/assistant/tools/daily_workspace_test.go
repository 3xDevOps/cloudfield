package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	for method, params := range map[string]any{
		protocol.MethodWorkspaceAdd:             protocol.WorkspaceAddParams{Name: "web"},
		protocol.MethodWorkspaceImport:          protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: "public"},
		protocol.MethodWorkspaceDelete:          protocol.WorkspaceDeleteParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceSettings:        protocol.WorkspaceSettingsParams{WorkspaceID: "ws-1", Questions: new(true)},
		protocol.MethodWorkspaceOrigin:          protocol.WorkspaceOriginParams{WorkspaceID: "ws-1", Origin: "https://example.com/acme/web.git"},
		protocol.MethodWorkspaceEnvironmentSet:  protocol.WorkspaceEnvironmentSetParams{WorkspaceID: "ws-1", Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "test"}}},
		protocol.MethodWorkspaceMirrorWarm:      protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorRefresh:   protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorAdopt:     protocol.WorkspaceMirrorAdoptParams{WorkspaceID: "ws-1", Generation: 3, ExpectedCommit: "cccc"},
		protocol.MethodWorkspaceMirrorDisable:   protocol.WorkspaceMirrorParams{WorkspaceID: "ws-1"},
		protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorConfigureParams{WorkspaceID: "ws-1", SourceURL: "https://example.com/acme/web.git", Branch: "main", Auth: "public"},
		protocol.MethodWorkspaceAccessRevoke:    protocol.WorkspaceAccessRevokeParams{WorkspaceID: "ws-1", MemberID: "m2"},
		protocol.MethodChildSettings:            protocol.ChildSettingsParams{Enabled: new(false)},
	} {
		card := adminTestCard(method + " card")
		dailyCases[method] = dailyCase{params: params, caller: &serverCards{card: card}, want: card}
	}
}

// TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember: a call may name
// another member only where its card names that member.
func TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember(t *testing.T) {
	named := json.RawMessage(`{"workspace_id":"ws-1","member_id":"m2"}`)
	for method := range namedMembers {
		if _, err := Prepare("m1", method, named); err != nil {
			t.Errorf("%s with member_id: %v", method, err)
		}
	}
	if _, ok := namedMembers[protocol.MethodWorkspaceAccessRevoke]; !ok {
		t.Errorf("%s does not take member_id", protocol.MethodWorkspaceAccessRevoke)
	}
	for _, method := range []string{protocol.MethodWorkspaceSettings, protocol.MethodWorkspaceDelete, protocol.MethodMemberRename, protocol.MethodMemberColor, protocol.MethodMemberGit} {
		if _, err := Prepare("m1", method, named); err == nil {
			t.Errorf("%s with member_id passed", method)
		}
	}
	if _, err := Prepare("m1", protocol.MethodWorkspaceAccessRevoke, json.RawMessage(`{"workspace_id":"ws-1","member_id":"m2","to_member_id":"m3"}`)); err == nil {
		t.Errorf("%s with to_member_id passed", protocol.MethodWorkspaceAccessRevoke)
	}
}

// adminDispatch sends one call of method from the Assistant and returns
// its refusal, the card it raised and every server call it made.
func adminDispatch(t *testing.T, method, params string) (*protocol.Error, *protocol.AssistantConfirmation, []string) {
	t.Helper()
	caller := &serverCards{card: adminTestCard(method + " card")}
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = &c
		return nil
	}}
	_, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(params)})
	return perr, card, caller.called()
}

func refusedBeforeAnyCall(t *testing.T, method string, params ...string) {
	t.Helper()
	for _, p := range params {
		if perr, card, calls := adminDispatch(t, method, p); perr == nil || card != nil || len(calls) > 0 {
			t.Errorf("%s %s = %v, card %+v, calls %v; want it refused before any card", method, p, perr, card, calls)
		}
	}
}

func TestSteerOthersRefusedFromAssistant(t *testing.T) {
	refusedBeforeAnyCall(t, protocol.MethodWorkspaceSettings,
		`{"workspace_id":"ws-1","steer_others":"admins_only"}`,
		`{"workspace_id":"ws-1","questions":true,"steer_others":null}`,
		`{"workspace_id":"ws-1","questions":true,"Steer_Others":null}`,
	)
}

func TestAssistantSettingsChangeOnlyTheNamedSwitches(t *testing.T) {
	perr, card, _ := adminDispatch(t, protocol.MethodWorkspaceSettings, `{"workspace_id":"ws-1","questions":false,"branch_prefix":"team/"}`)
	if perr != nil || card == nil || string(card.Params) != `{"workspace_id":"ws-1","questions":false,"branch_prefix":"team/"}` {
		t.Fatalf("settings = %v, card %+v; want a card carrying only the named switches", perr, card)
	}
}

func TestSetupScriptChangedOnlyByAPerson(t *testing.T) {
	refusedBeforeAnyCall(t, protocol.MethodWorkspaceEnvironmentSet,
		`{"workspace_id":"ws-1","setup_script":"make deps"}`,
		`{"workspace_id":"ws-1","setup_script":null,"set":[{"name":"MODE","value":"test"}]}`,
	)
}

func TestSecretValueRefusedFromAssistant(t *testing.T) {
	refusedBeforeAnyCall(t, protocol.MethodWorkspaceEnvironmentSet,
		`{"workspace_id":"ws-1","set":[{"name":"API_TOKEN","value":"value-1","secret":true}]}`,
		`{"workspace_id":"ws-1","set":[{"name":"API_TOKEN","value":"value-1","Secret":false}]}`,
	)
}

// TestSecretNameNotOverwrittenFromAssistant: the server's card read is the
// check that knows which names hold a secret; its refusal reaches the
// Assistant word for word and nothing is written.
func TestSecretNameNotOverwrittenFromAssistant(t *testing.T) {
	want := "API_TOKEN holds a secret; only you change or remove it."
	caller := &refusingCards{refusal: &protocol.Error{Code: protocol.CodeDenied, Message: want}}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		t.Fatal("a card was raised")
		return nil
	}}
	for _, p := range []string{
		`{"workspace_id":"ws-1","set":[{"name":"API_TOKEN","value":"plain"}]}`,
		`{"workspace_id":"ws-1","unset":["API_TOKEN"]}`,
	} {
		_, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodWorkspaceEnvironmentSet, Params: json.RawMessage(p)})
		if perr == nil || !strings.Contains(perr.Message, want) || slices.Contains(caller.called(), protocol.MethodWorkspaceEnvironmentSet) {
			t.Fatalf("%s = %v, calls %v; want the server's refusal and no write", p, perr, caller.called())
		}
	}
}

type refusingCards struct {
	fakeCaller
	refusal *protocol.Error
}

func (c *refusingCards) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil || method == protocol.MethodDailyAdminCard {
		return nil, c.refusal
	}
	return json.RawMessage(`{}`), nil
}
