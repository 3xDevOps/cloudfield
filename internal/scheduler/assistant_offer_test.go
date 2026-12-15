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
// Assistant's session calls aether.
const cloudfieldPrefix = "mcp__aether__"

// codexPermittedBuiltins are the built-in tools docs/assistant.md says a
// sandboxed Codex may keep: its MCP resource reads, request_user_input, and
// tool_search or its JavaScript exec.
var codexPermittedBuiltins = []string{
	"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource",
	"request_user_input", "tool_search", "exec",
}

type toolEntry struct {
	Type  string      `json:"type"`
	Name  string      `json:"name"`
	Tools []toolEntry `json:"tools"`
}

// offeredTool is one tool a model request offers: Namespace names the
// namespace entry of an OpenAI Responses request that nests it, empty for a
// top-level tool, and Name is its name, or its type when it has none.
type offeredTool struct{ Namespace, Name string }

func (o offeredTool) qualified() string { return o.Namespace + o.Name }

// offeredTools decodes the tools of an Anthropic Messages or OpenAI
// Responses request body.
func offeredTools(body []byte) ([]offeredTool, error) {
	var req struct {
		Tools []toolEntry `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("decode the model request: %w", err)
	}
	var out []offeredTool
	for _, e := range req.Tools {
		if e.Type != "namespace" {
			out = append(out, offeredTool{Name: cmp.Or(e.Name, e.Type)})
			continue
		}
		for _, inner := range e.Tools {
			out = append(out, offeredTool{Namespace: e.Name, Name: cmp.Or(inner.Name, inner.Type)})
		}
	}
	return out, nil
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
// bridge's tool for each op and nothing else.
func claudeOffersExactly(body []byte, ops []string) error {
	tools, err := offeredTools(body)
	if err != nil {
		return err
	}
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.qualified()
	}
	return sameTools(names, ops)
}

// codexOffersExactly says how a Responses request differs from offering the
// bridge's tool for each op, flat or nested in the bridge's namespace, and
// besides them only permitted built-ins.
func codexOffersExactly(body []byte, ops []string) error {
	tools, err := offeredTools(body)
	if err != nil {
		return err
	}
	var cloudfield, builtins []string
	for _, tool := range tools {
		if name := tool.qualified(); strings.HasPrefix(name, cloudfieldPrefix) {
			cloudfield = append(cloudfield, name)
		} else {
			builtins = append(builtins, name)
		}
	}
	if err = sameTools(cloudfield, ops); err != nil {
		return fmt.Errorf("the bridge's tools: %w", err)
	}
	for _, name := range builtins {
		if !slices.Contains(codexPermittedBuiltins, name) {
			return fmt.Errorf("offers %q, neither the bridge's nor a permitted built-in; built-ins %v", name, builtins)
		}
	}
	return nil
}

func TestAssistantToolOfferIsExact(t *testing.T) {
	ops := []string{"aether_get_session", "aether_pause_session"}
	const nested = `{"type":"namespace","name":"mcp__aether__","description":"made up","tools":[` +
		`{"type":"function","name":"aether_get_session"},{"type":"function","name":"aether_pause_session"}]}`
	for _, c := range []struct {
		name  string
		check func([]byte, []string) error
		body  string
		ok    bool
	}{
		{"claude offers the bridge's tools", claudeOffersExactly,
			`{"tools":[{"name":"mcp__aether__aether_pause_session","input_schema":{}},{"name":"mcp__aether__aether_get_session","input_schema":{}}]}`, true},
		{"claude offers another server's tool of the same name", claudeOffersExactly,
			`{"tools":[{"name":"mcp__aether__aether_get_session"},{"name":"mcp__other__aether_pause_session"}]}`, false},
		{"claude offers a built-in besides", claudeOffersExactly,
			`{"tools":[{"name":"mcp__aether__aether_get_session"},{"name":"mcp__aether__aether_pause_session"},{"name":"Bash"}]}`, false},
		{"claude offers a tool twice", claudeOffersExactly,
			`{"tools":[{"name":"mcp__aether__aether_get_session"},{"name":"mcp__aether__aether_get_session"}]}`, false},
		{"claude offers nothing", claudeOffersExactly, `{"tools":[]}`, false},
		{"codex nests the bridge's tools and keeps permitted built-ins", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"function","name":"request_user_input"},{"type":"function","name":"read_mcp_resource"},{"type":"tool_search"}]}`, true},
		{"codex offers the bridge's tools flat", codexOffersExactly,
			`{"tools":[{"type":"function","name":"mcp__aether__aether_get_session"},{"type":"function","name":"mcp__aether__aether_pause_session"}]}`, true},
		{"codex nests an extra tool", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__aether__","tools":[{"type":"function","name":"aether_get_session"},` +
				`{"type":"function","name":"aether_pause_session"},{"type":"function","name":"aether_made_up"}]}]}`, false},
		{"codex misses an op", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__aether__","tools":[{"type":"function","name":"aether_get_session"}]}]}`, false},
		{"codex nests the ops under another server", codexOffersExactly,
			`{"tools":[{"type":"namespace","name":"mcp__other__","tools":[{"type":"function","name":"aether_get_session"},` +
				`{"type":"function","name":"aether_pause_session"}]}]}`, false},
		{"codex substitutes another server's tool", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"namespace","name":"mcp__other__","tools":[{"type":"function","name":"aether_pause_session"}]}]}`, false},
		{"codex keeps a shell", codexOffersExactly,
			`{"tools":[` + nested + `,{"type":"function","name":"shell_command"}]}`, false},
		{"codex keeps web search", codexOffersExactly, `{"tools":[` + nested + `,{"type":"web_search"}]}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.check([]byte(c.body), ops); (err == nil) != c.ok {
				t.Errorf("accepted %v, want %v: %v", err == nil, c.ok, err)
			}
		})
	}
}
