package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// driveCards answers the server's drive card read with card and pinned,
// or with refuse when set, and every other read as fakeCaller does.
type driveCards struct {
	fakeCaller
	card   protocol.DailyCard
	pinned json.RawMessage
	refuse *protocol.Error
}

func (c *driveCards) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodDailyDriveCard {
		if _, perr := c.fakeCaller.Call(ctx, method, params); perr != nil {
			return nil, perr
		}
		if c.refuse != nil {
			return nil, c.refuse
		}
		raw, _ := json.Marshal(protocol.DailyDriveCardResult{Params: c.pinned, Card: c.card})
		return raw, nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

var resizeCard = protocol.DailyCard{
	Title:  "Resize terminal shell",
	Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"},
	Lines:  []protocol.DailyLine{{Label: "Session", Value: "yours"}, {Label: "Terminal", Value: "shell"}},
	Body:   &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Steps", Rows: [][]string{{"Step", "Exactly what is sent"}, {"1", "resize to 120 × 40"}}},
	Facts: []protocol.DailyFact{{Name: "incarnation", Label: "Terminal incarnation", Value: "8f3a51c2d9e04b7a6c1d2e3f40516273"},
		{Name: "process", Label: "Process", Value: "running"}},
	Confirm: "Resize",
	Warning: "Takes the terminal only if nobody is driving it, for at most 2 minutes.",
}

const resizePinned = `{"action":"terminal_steps","run_id":"run-1","terminal_id":"shell","steps":[{"kind":"resize","cols":120,"rows":40}],` +
	`"incarnation":"8f3a51c2d9e04b7a6c1d2e3f405162738495a6b7c8d9e0f1","pin":"0123"}`

func init() {
	dailyCases[protocol.MethodDailyDrive] = dailyCase{
		params: protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalSteps, RunID: "run-1", Terminal: "shell",
			Steps: []protocol.DailyStep{{Kind: protocol.DailyStepResize, Cols: 120, Rows: 40}}},
		caller: &driveCards{card: resizeCard, pinned: json.RawMessage(resizePinned)},
		want:   resizeCard,
	}
}

// TestDailyDriveCardWhole: the card is the server's, whole, and the call
// carries the incarnation and pin the server set, whatever the Assistant
// sent for them.
func TestDailyDriveCardWhole(t *testing.T) {
	caller := &driveCards{card: resizeCard, pinned: json.RawMessage(resizePinned)}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Params: json.RawMessage(
		`{"action":"terminal_steps","run_id":"run-1","terminal_id":"shell","steps":[{"kind":"resize","cols":120,"rows":40}],"incarnation":"forged","pin":"forged"}`)}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if c.Daily == nil || !reflect.DeepEqual(*c.Daily, resizeCard) || string(c.Params) != resizePinned {
		t.Fatalf("card = %+v, params %s; want the server's", c.Daily, c.Params)
	}
	var sent map[string]any
	if err := json.Unmarshal(caller.params[protocol.MethodDailyDriveCard], &sent); err != nil || sent["pin"] != nil || sent["incarnation"] != nil {
		t.Fatalf("card read with %s (%v), want no pin and no incarnation", caller.params[protocol.MethodDailyDriveCard], err)
	}
}

// TestDriveStepsCheckedBeforeAnything: the socket refuses a step only the
// member takes, whatever its case or the fields it carries, in the
// server's one sentence, and steps on an action that takes none, before it
// decodes the params, admits a read or asks for a card.
func TestDriveStepsCheckedBeforeAnything(t *testing.T) {
	const byHand = "daily.drive: only you click, choose or type in a page; do it in the session's Browser tab"
	for params, want := range map[string]string{
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"Click"}]}`:                                             byHand,
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"wait","condition":"Visible"}]}`:                        byHand,
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","delta_y":10,"role":"list","name":"Orders"}]}`: byHand,
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","delta_y":10,"node_id":"n1"}]}`:                byHand,
		`{"action":"browser_open","run_id":"run-1","url":"http://localhost:3000/","steps":[{"kind":"click"}]}`:               byHand,
		`{"action":"browser_open","run_id":"run-1","url":"http://localhost:3000/","steps":[{"kind":"scroll"}]}`:              "daily.drive: browser_open takes no steps; only terminal_steps and browser_steps take steps",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","Kind":"Click"}]}`:                             "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"Kind":"Click"}]}`:                                             "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","kind":"click"}]}`:                             "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":5}]}`:                                                   "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","delta_y":10},[]]}`:                            "daily.drive: step 2 is not a step; a step is a JSON object that names each field once, in lower case",
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"Click"},[]]}`:                                          byHand,
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"\u017felect_option"}]}`:                                byHand,
	} {
		caller := &driveCards{card: resizeCard, pinned: json.RawMessage(resizePinned)}
		reads := 0
		s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: func(context.Context, string) (func(), *protocol.Error) {
			reads++
			return func() {}, nil
		}, Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			t.Errorf("%s asked for a card", params)
			return nil
		}}
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodDailyDrive, Params: json.RawMessage(params)})
		if perr == nil || perr.Message != want || reads != 0 || len(caller.calls) > 0 {
			t.Errorf("%s = %v, %d reads, calls %v; want %q before anything", params, perr, reads, caller.calls, want)
		}
	}
}

// TestTerminalStepsStayWithThePerson: the socket refuses a step that
// carries text before any card is asked for, and hands a start with a
// command to the server, whose refusal is the answer.
func TestTerminalStepsStayWithThePerson(t *testing.T) {
	for _, params := range []string{
		`{"action":"terminal_steps","run_id":"run-1","terminal_id":"shell","steps":[{"kind":"text","text":"ls\n"}]}`,
		`{"action":"terminal_steps","run_id":"run-1","terminal_id":"shell","steps":[{"kind":"key","key":"Enter"}]}`,
		`{"action":"terminal_steps","run_id":"run-1","terminal_id":"shell","steps":[{"kind":"paste","text":"make"}]}`,
	} {
		caller := &driveCards{card: resizeCard, pinned: json.RawMessage(resizePinned)}
		var card *protocol.AssistantConfirmation
		s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			card = &c
			return nil
		}}
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodDailyDrive, Params: json.RawMessage(params)})
		if perr == nil || card != nil || len(caller.calls) > 0 {
			t.Errorf("%s = %v, card %+v, calls %v; want it refused before any card", params, perr, card, caller.calls)
		}
	}
	refusal := &protocol.Error{Code: protocol.CodeDenied, Message: "daily.drive: only you start a terminal with a command, in the session's Terminal tab; the Assistant starts the account shell"}
	caller := &driveCards{refuse: refusal}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		t.Error("a start with a command got a card")
		return nil
	}}
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodDailyDrive, Params: json.RawMessage(`{"action":"terminal_start","run_id":"run-1","command":["make"]}`)})
	if perr == nil || perr.Message != refusal.Message {
		t.Fatalf("start with a command = %v, want the server's refusal", perr)
	}
	var sent map[string]any
	if err := json.Unmarshal(caller.params[protocol.MethodDailyDriveCard], &sent); err != nil || sent["command"] == nil {
		t.Fatalf("card read with %s (%v), want the command passed to the server", caller.params[protocol.MethodDailyDriveCard], err)
	}
}

// TestDailyBrowserCardRead: a browser or captures card is read with every
// field the Assistant sent but the incarnation, page and pin, which the
// server sets.
func TestDailyBrowserCardRead(t *testing.T) {
	for _, params := range []string{
		`{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"scroll","delta_y":400}],"incarnation":"forged","page_id":"forged","pin":"forged"}`,
		`{"action":"browser_open","run_id":"run-1","url":"http://localhost:3000/"}`,
		`{"action":"captures_keep","run_id":"run-1","capture_ids":["cap-1"],"notes":"Sign-in works"}`,
	} {
		caller := &driveCards{card: resizeCard, pinned: json.RawMessage(params)}
		s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
		c := protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Params: json.RawMessage(params)}
		if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
			t.Fatalf("%s: %v", params, rpcErr)
		}
		var sent, given map[string]any
		if err := json.Unmarshal(caller.params[protocol.MethodDailyDriveCard], &sent); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(params), &given); err != nil {
			t.Fatal(err)
		}
		for _, server := range []string{"incarnation", "page_id", "pin"} {
			delete(given, server)
		}
		if !reflect.DeepEqual(sent, given) {
			t.Errorf("card read with %v, want %v", sent, given)
		}
	}
}

// TestDriveRecheckShowsNoValues: a drive card's fact that changed is named,
// never with what it was or is now.
func TestDriveRecheckShowsNoValues(t *testing.T) {
	now := resizeCard
	now.Facts = []protocol.DailyFact{{Name: "incarnation", Label: "Terminal incarnation", Value: "8f3a51c2d9e04b7a6c1d2e3f40516273"},
		{Name: "process", Label: "Process", Value: "exited"}}
	s := &Server{Caller: &driveCards{card: now, pinned: json.RawMessage(resizePinned)}, Member: "m1", Access: true, Actions: true}
	was := resizeCard
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Params: json.RawMessage(resizePinned), Daily: &was}
	if rpcErr := s.Recheck(t.Context(), c); rpcErr == nil || rpcErr.Message != "Nothing was run: Process changed after the card was made." {
		t.Fatalf("recheck = %+v", rpcErr)
	}
}
