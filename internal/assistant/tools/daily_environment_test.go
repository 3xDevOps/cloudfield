package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// environmentCards answers the server's environment card read with card
// and pinned, and every other read as fakeCaller does.
type environmentCards struct {
	fakeCaller
	card   protocol.DailyCard
	pinned json.RawMessage
}

func (c *environmentCards) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodDailyEnvironmentCard {
		if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
			return nil, perr
		}
		raw, _ := json.Marshal(protocol.DailyEnvironmentCardResult{Params: c.pinned, Card: c.card})
		return raw, nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

var installCard = protocol.DailyCard{
	Title:   "Install Codex",
	Target:  protocol.DailyTarget{Kind: protocol.DailyTargetEnvironment, ID: "m1", Label: "Codex"},
	Lines:   []protocol.DailyLine{{Label: "Runs in", Value: "your environment, as you, in ~"}},
	Body:    &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: "npm install -g --prefix \"$HOME/.local\" @openai/codex"},
	Facts:   []protocol.DailyFact{{Name: "member", Label: "Member", Value: "m1"}, {Name: "installed", Label: "Installed", Value: "no"}},
	Confirm: "Install",
	Warning: "Your agents' sign-ins live here; this command can read them.",
}

const installPinned = `{"action":"agent_install","agent":"codex","pin":"0123"}`

func init() {
	dailyCases[protocol.MethodDailyEnvironment] = dailyCase{
		params: protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentInstall, Agent: "codex"},
		caller: &environmentCards{card: installCard, pinned: json.RawMessage(installPinned)},
		want:   installCard,
	}
}

// TestDailyEnvironmentCardWhole: the card is the server's, whole, and the
// call carries the params the server pinned, whatever pin the Assistant
// sent.
func TestDailyEnvironmentCardWhole(t *testing.T) {
	caller := &environmentCards{card: installCard, pinned: json.RawMessage(installPinned)}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyEnvironment, Params: json.RawMessage(`{"action":"agent_install","agent":"codex","pin":"forged"}`)}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if c.Daily == nil || !reflect.DeepEqual(*c.Daily, installCard) {
		t.Fatalf("card = %+v, want the server's", c.Daily)
	}
	if string(c.Params) != installPinned {
		t.Fatalf("params = %s, want the server's pinned params", c.Params)
	}
	var sent protocol.DailyEnvironmentParams
	if err := json.Unmarshal(caller.params[protocol.MethodDailyEnvironmentCard], &sent); err != nil || sent.Pin != "" {
		t.Fatalf("card read with %s (%v), want no pin", caller.params[protocol.MethodDailyEnvironmentCard], err)
	}
}

// TestDailyEnvironmentPersonOnlyNotOffered: with both options on, the
// socket serves the environment only through daily.environment: config
// imports, the home's files, commands in the environment and the
// methods daily.environment calls stay off it.
func TestDailyEnvironmentPersonOnlyNotOffered(t *testing.T) {
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
	for _, method := range []string{
		protocol.MethodConfigImport, protocol.MethodConfigWrite, protocol.MethodProfilePush, protocol.MethodProfileRollback,
		protocol.MethodTerminalExec, protocol.MethodTerminalStop, protocol.MethodEnvReset, protocol.MethodEnvDraft,
		protocol.MethodAgentInstall, protocol.MethodAgentRemove, protocol.MethodAgentRegister,
		protocol.MethodHomeTree, protocol.MethodHomeRead, protocol.MethodHomeWrite, protocol.MethodHomeMkdir, protocol.MethodHomeRename,
		protocol.MethodHomeRemove, protocol.MethodHomeUpload, protocol.MethodHomeDownload, protocol.MethodHomeLocks,
	} {
		if rpcErr := s.Reachable(method, nil); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s is reachable from the socket: %v", method, rpcErr)
		}
	}
	if rpcErr := s.Reachable(protocol.MethodDailyEnvironment, nil); rpcErr != nil {
		t.Errorf("daily.environment with both options on = %v", rpcErr)
	}
	for _, off := range []*Server{{Access: true}, {Actions: true}} {
		if rpcErr := off.Reachable(protocol.MethodDailyEnvironment, nil); rpcErr == nil {
			t.Errorf("daily.environment reachable with access %v, actions %v", off.Access, off.Actions)
		}
	}
}

// TestDailyEnvironmentReplyHoldsNoInstallOutput: what an install printed
// never reaches the Assistant; its structured result does.
func TestDailyEnvironmentReplyHoldsNoInstallOutput(t *testing.T) {
	shape, ok := accessShape(protocol.MethodDailyEnvironment)
	if !ok {
		t.Fatal("daily.environment has no shape")
	}
	reply := `{"installed":true,"enhanced_installed":false,"error":"the install command exited 1","log_tail":"made-up output"}`
	out, err := secretscreen.Reply(shape, nil, json.RawMessage(reply))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "made-up output") || !strings.Contains(string(out), `"installed":true`) {
		t.Fatalf("reply = %s", out)
	}
}

// TestRecipeDraftTimeIsTheServers: the time a recipe is drafted as of, and
// the pin, are the server's: the Assistant's socket refuses either key, in
// any case and with any value, before any card is asked for.
func TestRecipeDraftTimeIsTheServers(t *testing.T) {
	for _, params := range []string{
		`{"action":"draft_recipe","drafted_at":"2019-01-01T00:00:00Z"}`,
		`{"action":"draft_recipe","Drafted_At":null}`,
		`{"action":"draft_recipe","pin":"made-up"}`,
	} {
		caller := &environmentCards{card: installCard, pinned: json.RawMessage(installPinned)}
		var card *protocol.AssistantConfirmation
		s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			card = &c
			return nil
		}}
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodDailyEnvironment, Params: json.RawMessage(params)})
		if perr == nil || card != nil || len(caller.calls) > 0 {
			t.Errorf("%s = %v, card %+v, calls %v; want it refused before any card", params, perr, card, caller.calls)
		}
	}
}
