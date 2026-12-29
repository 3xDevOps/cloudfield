package scheduler

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// cloudfieldPrefix starts the name each agent gives a tool of the bridge the
// Assistant's session calls cloudfield.
const cloudfieldPrefix = "mcp__cloudfield__"

// codexResourceReads are the tools Codex adds for reading the resources of
// the session's MCP servers whenever it has one, which no setting turns off.
// The bridge is the Assistant's only MCP server.
var codexResourceReads = []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"}

// claudeDeferredPlaceholder is the entry Claude Code adds to its tool list
// with defer_loading set. A deferred definition reaches the model only
// through a tool search, which no Assistant request offers, and Claude Code
// runs no tool of that name.
const claudeDeferredPlaceholder = "DeferredToolPlaceholder"

type toolEntry struct {
	Type         string      `json:"type"`
	Name         string      `json:"name"`
	DeferLoading bool        `json:"defer_loading"`
	Tools        []toolEntry `json:"tools"`
}

// offeredTool is one tool a model request offers: Namespace names the
// namespace entry of an OpenAI Responses request that nests it, empty for a
// top-level tool, Name is its name, or its type when it has none, Deferred
// is whether an Anthropic Messages request defers its definition, and
// Searched is whether a Responses request offers it as the output of an
// earlier tool_search call rather than in its tool list.
type offeredTool struct {
	Namespace, Name string
	Deferred        bool
	Searched        bool
}

// qualified names the tool as the model calls it: a namespace and its child
// joined by one "__", and a child of Codex's default namespace "functions"
// by its own name.
func (o offeredTool) qualified() string {
	if o.Namespace == "" || o.Namespace == "functions" {
		return o.Name
	}
	return strings.TrimSuffix(o.Namespace, "__") + "__" + o.Name
}

// offeredTools decodes the tools of an Anthropic Messages or OpenAI
// Responses request body: those it lists or adds in an additional_tools
// input item, and those its tool_search outputs return.
func offeredTools(body []byte) ([]offeredTool, error) {
	var req struct {
		Tools []toolEntry `json:"tools"`
		Input []struct {
			Type  string      `json:"type"`
			Tools []toolEntry `json:"tools"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("decode the model request: %w", err)
	}
	out := entryTools(req.Tools, false)
	for _, item := range req.Input {
		switch item.Type {
		case "additional_tools":
			out = append(out, entryTools(item.Tools, false)...)
		case "tool_search_output":
			out = append(out, entryTools(item.Tools, true)...)
		}
	}
	return out, nil
}

func entryTools(entries []toolEntry, searched bool) []offeredTool {
	var out []offeredTool
	for _, e := range entries {
		if e.Type != "namespace" {
			out = append(out, offeredTool{Name: cmp.Or(e.Name, e.Type), Deferred: e.DeferLoading, Searched: searched})
			continue
		}
		for _, inner := range e.Tools {
			out = append(out, offeredTool{Namespace: e.Name, Name: cmp.Or(inner.Name, inner.Type), Searched: searched})
		}
	}
	return out
}

// sameTools reports how got differs from the bridge's tools for ops, each
// once.
func sameTools(got, ops []string) error {
	want := make([]string, len(ops))
	for i, op := range ops {
		want[i] = cloudfieldPrefix + op
	}
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if len(want) == 0 || !slices.Equal(got, want) {
		return fmt.Errorf("offers %v, want exactly %v", got, want)
	}
	return nil
}

// claudeOffersExactly says how a Messages request differs from offering the
// bridge's tool for each op in full and, deferred, nothing but Claude
// Code's placeholder.
func claudeOffersExactly(body []byte, ops []string) error {
	tools, err := offeredTools(body)
	if err != nil {
		return err
	}
	var names []string
	for _, tool := range tools {
		switch {
		case tool.Deferred && tool.Name == claudeDeferredPlaceholder:
		case tool.Deferred:
			return fmt.Errorf("defers %q; only %s may be deferred", tool.Name, claudeDeferredPlaceholder)
		default:
			names = append(names, tool.qualified())
		}
	}
	return sameTools(names, ops)
}

// codexOffersExactly says how a Responses request differs from listing the
// bridge's tool for each op, flat or nested in the bridge's namespace, or
// listing none of them beside tool_search, and besides them nothing but
// tool_search and codexResourceReads. Its tool_search outputs, taken
// together, return the bridge's tool for each op and nothing else.
func codexOffersExactly(body []byte, ops []string) error {
	tools, err := offeredTools(body)
	if err != nil {
		return err
	}
	var cloudfield, builtins, searched []string
	for _, tool := range tools {
		name := tool.qualified()
		op, bridge := strings.CutPrefix(name, cloudfieldPrefix)
		switch {
		case tool.Searched && (!bridge || !slices.Contains(ops, op)):
			return fmt.Errorf("a tool search returned %q, not the bridge's tool for one of %v", name, ops)
		case tool.Searched:
			searched = append(searched, name)
		case bridge:
			cloudfield = append(cloudfield, name)
		default:
			builtins = append(builtins, name)
		}
	}
	for _, name := range builtins {
		if name != "tool_search" && !slices.Contains(codexResourceReads, name) {
			return fmt.Errorf("offers %q, neither the bridge's, tool_search nor a resource read; built-ins %v", name, builtins)
		}
	}
	if len(searched) > 0 {
		if err = sameTools(slices.Compact(slices.Sorted(slices.Values(searched))), ops); err != nil {
			return fmt.Errorf("the tool searches: %w", err)
		}
	}
	if len(cloudfield) == 0 && slices.Contains(builtins, "tool_search") {
		return nil
	}
	if err = sameTools(cloudfield, ops); err != nil {
		return fmt.Errorf("the bridge's tools: %w", err)
	}
	return nil
}

func TestAssistantToolOfferIsExact(t *testing.T) {
	ops := []string{"cloudfield_get_session", "cloudfield_pause_session"}
	const nested = `{"type":"namespace","name":"mcp__cloudfield__","description":"made up","tools":[` +
		`{"type":"function","name":"cloudfield_get_session"},{"type":"function","name":"cloudfield_pause_session"}]}`
	for _, c := range []struct {
		name  string
		check func([]byte, []string) error
		body  string
		ok    bool
	}{
		{"claude offers the bridge's tools", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_pause_session","input_schema":{}},{"name":"mcp__cloudfield__cloudfield_get_session","input_schema":{}}]}`, true},
		{"claude offers another server's tool of the same name", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"mcp__other__cloudfield_pause_session"}]}`, false},
		{"claude offers a built-in besides", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"mcp__cloudfield__cloudfield_pause_session"},{"name":"Bash"}]}`, false},
		{"claude offers a tool twice", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"mcp__cloudfield__cloudfield_get_session"}]}`, false},
		{"claude offers nothing", claudeOffersExactly, `{"tools":[]}`, false},
		{"claude keeps Claude Code's deferred placeholder", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"DeferredToolPlaceholder","defer_loading":true},{"name":"mcp__cloudfield__cloudfield_pause_session"}]}`, true},
		{"claude offers the placeholder in full", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"DeferredToolPlaceholder"},{"name":"mcp__cloudfield__cloudfield_pause_session"}]}`, false},
		{"claude defers a built-in", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"mcp__cloudfield__cloudfield_pause_session"},{"name":"Bash","defer_loading":true}]}`, false},
		{"claude defers a bridge tool", claudeOffersExactly,
			`{"tools":[{"name":"mcp__cloudfield__cloudfield_get_session"},{"name":"mcp__cloudfield__cloudfield_pause_session","defer_loading":true}]}`, false},
		{"codex nests the bridge's tools beside tool_search and a resource read", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"function","name":"read_mcp_resource"},{"type":"tool_search"}]}`, true},
		{"codex keeps request_user_input", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"function","name":"request_user_input"}]}`, false},
		{"codex offers the bridge's tools flat", codexOffersExactly,
			`{"tools":[{"type":"function","name":"mcp__cloudfield__cloudfield_get_session"},{"type":"function","name":"mcp__cloudfield__cloudfield_pause_session"}]}`, true},
		{"codex nests an extra tool", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__cloudfield__","tools":[{"type":"function","name":"cloudfield_get_session"},` +
				`{"type":"function","name":"cloudfield_pause_session"},{"type":"function","name":"cloudfield_made_up"}]}]}`, false},
		{"codex misses an op", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__cloudfield__","tools":[{"type":"function","name":"cloudfield_get_session"}]}]}`, false},
		{"codex nests the ops under another server", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__other__","tools":[{"type":"function","name":"cloudfield_get_session"},` +
				`{"type":"function","name":"cloudfield_pause_session"}]}]}`, false},
		{"codex substitutes another server's tool", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"namespace","name":"mcp__other__","tools":[{"type":"function","name":"cloudfield_pause_session"}]}]}`, false},
		{"codex keeps a shell", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"function","name":"shell_command"}]}`, false},
		{"codex keeps web search", codexOffersExactly, `{"tools":[` + nested + `,{"type":"web_search"}]}`, false},
		{"codex leaves the bridge's tools to tool_search", codexOffersExactly,
			`{"tools":[{"type":"function","name":"list_mcp_resources"},{"type":"tool_search"}]}`, true},
		{"codex lists no bridge tool and no tool_search", codexOffersExactly,
			`{"tools":[{"type":"function","name":"list_mcp_resources"}]}`, false},
		{"codex's tool search returns the bridge's tools", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[` + nested + `]}]}`, true},
		{"codex's tool searches return the bridge's tools between them", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[` +
				`{"type":"namespace","name":"mcp__cloudfield","tools":[{"type":"function","name":"cloudfield_get_session"}]}]},` +
				`{"type":"tool_search_output","tools":[` + nested + `]}]}`, true},
		{"codex's tool search misses an op", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[` +
				`{"type":"namespace","name":"mcp__cloudfield","tools":[{"type":"function","name":"cloudfield_get_session"}]}]}]}`, false},
		{"codex adds the bridge's tools", codexOffersExactly,
			`{"input":[{"type":"additional_tools","tools":[` + nested + `]}]}`, true},
		{"codex adds exec beside the bridge's tools", codexOffersExactly,
			`{"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec"}]},` + nested + `]}]}`, false},
		{"codex's tool search returns a shell", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[{"type":"function","name":"shell_command"}]}]}`, false},
		{"codex's tool search returns another server's tool", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[` +
				`{"type":"namespace","name":"mcp__other__","tools":[{"type":"function","name":"cloudfield_get_session"}]}]}]}`, false},
		{"codex's tool search returns a bridge tool for no op", codexOffersExactly,
			`{"tools":[{"type":"tool_search"}],"input":[{"type":"tool_search_output","tools":[` +
				`{"type":"namespace","name":"mcp__cloudfield__","tools":[{"type":"function","name":"cloudfield_made_up"}]}]}]}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.check([]byte(c.body), ops); (err == nil) != c.ok {
				t.Errorf("accepted %v, want %v: %v", err == nil, c.ok, err)
			}
		})
	}
}
