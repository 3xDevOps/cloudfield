package ops

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyDriveToolBytes: cloudfield_session_drive's entry on the
// assistant's tool list, measured as TestConnectorToolList measures it.
func TestDailyDriveToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "cloudfield_session_drive")
	t.Logf("cloudfield_session_drive: %d bytes", n)
	if n > 1316 {
		t.Errorf("cloudfield_session_drive is %d bytes, want at most 1316", n)
	}
}

// TestDriveActionsCallTheirMethod: each action of cloudfield_session_drive
// calls daily.drive with its fields, and only it.
func TestDriveActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"action": "terminal_start", "run_id": "run-1", "cols": 120, "rows": 40}, `{"action":"terminal_start","run_id":"run-1","cols":120,"rows":40}`},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "resize", "cols": 100, "rows": 30}}},
			`{"action":"terminal_steps","run_id":"run-1","terminal_id":"tab-1","steps":[{"kind":"resize","cols":100,"rows":30}]}`},
		{map[string]any{"action": "terminal_stop", "run_id": "run-1", "terminal_id": "tab-1"}, `{"action":"terminal_stop","run_id":"run-1","terminal_id":"tab-1"}`},
		{map[string]any{"action": "browser_open", "run_id": "run-1", "url": "http://localhost:3000/"}, `{"action":"browser_open","run_id":"run-1","url":"http://localhost:3000/"}`},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{
			map[string]any{"kind": "navigate", "direction": "reload"},
			map[string]any{"kind": "scroll", "delta_y": 400},
			map[string]any{"kind": "viewport", "width": 390, "height": 844},
			map[string]any{"kind": "wait", "condition": "text", "match": "Settings"},
		}}, `{"action":"browser_steps","run_id":"run-1","steps":[{"kind":"navigate","direction":"reload"},` +
			`{"kind":"scroll","delta_y":400},{"kind":"viewport","width":390,"height":844},` +
			`{"kind":"wait","condition":"text","match":"Settings"}]}`},
		{map[string]any{"action": "browser_close", "run_id": "run-1"}, `{"action":"browser_close","run_id":"run-1"}`},
		{map[string]any{"action": "captures_keep", "run_id": "run-1", "capture_ids": []any{"cap-1"}, "notes": "Sign-in works"},
			`{"action":"captures_keep","run_id":"run-1","capture_ids":["cap-1"],"notes":"Sign-in works"}`},
		{map[string]any{"action": "captures_delete", "run_id": "run-1", "capture_ids": []any{"cap-1", "cap-2"}}, `{"action":"captures_delete","run_id":"run-1","capture_ids":["cap-1","cap-2"]}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{Done: 1, Total: 1})
		run(t, sessionControlTools(t, f), "cloudfield_session_drive", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != protocol.MethodDailyDrive || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only daily.drive %s", tc.args, f.calls, tc.params)
		}
	}
}

// TestDriveToolLeavesElementsToThePerson: cloudfield_session_drive refuses a
// step that clicks, chooses an option or waits on an element, in one
// sentence, and calls nothing for it.
func TestDriveToolLeavesElementsToThePerson(t *testing.T) {
	const want = "daily.drive: only you click, choose or type in a page; do it in the session's Browser tab"
	for _, step := range []map[string]any{
		{"kind": "click", "role": "button", "name": "Sign in"},
		{"kind": "Click"},
		{"kind": "select_option", "role": "combobox", "name": "Team", "values": []any{"Platform"}},
		{"kind": "wait", "condition": "visible", "role": "heading", "name": "Settings"},
		{"kind": "wait", "condition": "hidden", "role": "dialog", "name": "Loading"},
		{"kind": "wait", "condition": "visible"},
		{"kind": "wait", "condition": "Visible"},
		{"kind": "scroll", "role": "list", "name": "Orders", "delta_y": 10},
		{"kind": "scroll", "node_id": "n1", "delta_y": 10},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{})
		args := map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "scroll", "delta_y": 10}, step}}
		text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_session_drive", args)
		if !failed || len(f.calls) != 0 || text != want {
			t.Errorf("%v = %q (failed %v), called %+v; want %q before any call", step, text, failed, f.calls, want)
		}
	}
}

// TestDriveToolRefusesStepsOnAnActionWithout: steps on an action that
// takes none are refused before any call.
func TestDriveToolRefusesStepsOnAnActionWithout(t *testing.T) {
	f := newFake(t)
	args := map[string]any{"action": "browser_open", "run_id": "run-1", "url": "http://localhost:3000/", "steps": []any{map[string]any{"kind": "scroll", "delta_y": 10}}}
	text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_session_drive", args)
	if want := "cloudfield_session_drive: browser_open takes no steps; only terminal_steps and browser_steps take steps"; !failed || len(f.calls) != 0 || text != want {
		t.Errorf("open with steps = %q (failed %v), called %+v; want %q before any call", text, failed, f.calls, want)
	}
	for _, tc := range []struct {
		steps []any
		want  string
	}{
		{[]any{map[string]any{"kind": "scroll", "Kind": "Click"}}, "cloudfield_session_drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case"},
		{[]any{map[string]any{"kind": "\u017felect_option"}}, "daily.drive: only you click, choose or type in a page; do it in the session's Browser tab"},
	} {
		f := newFake(t)
		args := map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": tc.steps}
		text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_session_drive", args)
		if !failed || len(f.calls) != 0 || text != tc.want {
			t.Errorf("steps %v = %q (failed %v), called %+v; want %q before any call", tc.steps, text, failed, f.calls, tc.want)
		}
	}
}

// TestDriveToolOffersNoElementSteps: cloudfield_session_drive offers no step
// that clicks, chooses or waits on an element and no field that names one,
// and tells the Assistant to hand such a task to the person at once.
func TestDriveToolOffersNoElementSteps(t *testing.T) {
	tools := assistantTools(t, true, true)
	i := slices.IndexFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == "cloudfield_session_drive" })
	if i < 0 {
		t.Fatal("cloudfield_session_drive is not on the assistant's tool list")
	}
	schema := jsonOf(t, tools[i].InputSchema)
	for _, offered := range []string{"click", "select_option", "visible", "hidden", `"role"`, `"name"`, `"values"`} {
		if strings.Contains(schema, offered) {
			t.Errorf("cloudfield_session_drive's schema offers %s: %s", offered, schema)
		}
	}
	const handOff = "Only the member clicks, chooses or types in a page: when a task needs it, tell them at once to use the session's Browser tab; never wait or make a card for it."
	if !strings.Contains(tools[i].Description, handOff) {
		t.Errorf("cloudfield_session_drive's description = %q, want it to say %q", tools[i].Description, handOff)
	}
}

// TestDriveToolOffersNoTyping: cloudfield_session_drive takes no command and no
// step that types, and calls nothing for one.
func TestDriveToolOffersNoTyping(t *testing.T) {
	page := "daily.drive: only you click, choose or type in a page; do it in the session's Browser tab"
	terminal := "daily.drive: only you type into a terminal, in the session's Terminal tab; the Assistant starts, resizes and stops a terminal"
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "terminal_start", "run_id": "run-1", "command": []any{"make"}}, ""},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "text"}}}, terminal},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "key"}}}, terminal},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "fill", "role": "textbox", "name": "Email"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "key"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "key", "key": "Enter"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "fill", "role": "textbox", "name": "Email", "text": "pat@example.test"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "Fill", "role": "textbox", "name": "Email"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "type", "role": "textbox", "name": "Email"}}}, page},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "click", "role": "textbox", "name": "Email", "text": "pat"}}}, page},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "text", "text": "ls\n"}}}, terminal},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "hover"}}},
			"cloudfield_session_drive: step 1 is \"hover\"; a browser step is navigate, scroll, viewport, wait or reset"},
		{map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{map[string]any{"kind": "resize", "cols": 100, "rows": 30}}},
			"cloudfield_session_drive: step 1 is \"resize\"; a browser step is navigate, scroll, viewport, wait or reset"},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "click"}}},
			"cloudfield_session_drive: step 1 is \"click\"; a terminal step is a resize"},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{})
		text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_session_drive", tc.args)
		if !failed || len(f.calls) != 0 || (tc.want != "" && text != tc.want) {
			t.Errorf("%v = %q (failed %v), called %+v; want %q before any call", tc.args, text, failed, f.calls, tc.want)
		}
	}
	tools := assistantTools(t, true, true)
	i := slices.IndexFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == "cloudfield_session_drive" })
	if i < 0 {
		t.Fatal("cloudfield_session_drive is not on the assistant's tool list")
	}
	var schema struct {
		Properties map[string]struct {
			Items struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(jsonOf(t, tools[i].InputSchema)), &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties["command"]; ok {
		t.Error("cloudfield_session_drive's schema offers a command")
	}
	step := schema.Properties["steps"].Items.Properties
	for _, typed := range []string{"text", "paste", "key", "fill"} {
		if slices.Contains(step["kind"].Enum, typed) {
			t.Errorf("cloudfield_session_drive's steps offer kind %s", typed)
		}
		if _, ok := step[typed]; ok {
			t.Errorf("cloudfield_session_drive's steps take a %s field", typed)
		}
	}
}

// TestDriveRefusesANegativeSize: a negative size is refused before any call.
func TestDriveRefusesANegativeSize(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "terminal_start", "run_id": "run-1", "cols": -1},
		{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "resize", "cols": 100, "rows": -30}}},
	} {
		f := newFake(t)
		text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_session_drive", args)
		if !failed || text != "cloudfield_session_drive: cols and rows are 1 to 500" || len(f.calls) != 0 {
			t.Errorf("%v = %q (failed %v), calls %+v; want refused before any call", args, text, failed, f.calls)
		}
	}
}

// TestDriveStepTakesEmptyOptionalFields: a step's optional direction and
// condition sent empty mean left out, as they did before their enums.
func TestDriveStepTakesEmptyOptionalFields(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{Done: 1, Total: 1})
	run(t, sessionControlTools(t, f), "cloudfield_session_drive", map[string]any{"action": "browser_steps", "run_id": "run-1", "steps": []any{
		map[string]any{"kind": "navigate", "url": "http://localhost:3000/", "direction": "", "condition": ""},
	}})
	if len(f.calls) != 1 {
		t.Fatalf("called %+v, want daily.drive", f.calls)
	}
}
