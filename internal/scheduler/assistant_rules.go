package scheduler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// AssistantClaudeOptions start every Claude Code session of the Assistant
// with no built-in tool, no user-level settings or instructions, no MCP
// server but Cloudfield's and no auto-memory.
func AssistantClaudeOptions() map[string]any {
	return map[string]any{
		"tools":           []string{},
		"settingSources":  []string{"project"},
		"strictMcpConfig": true,
		"settings":        map[string]any{"autoMemoryEnabled": false},
	}
}

// AssistantQuestionRefusal answers Codex's request_user_input in a sandboxed
// Assistant turn.
const AssistantQuestionRefusal = "Cloudfield answers no question here; ask in your reply instead."

// AssistantSessionTitle is the title of each Codex and Claude Code session
// a sandboxed Assistant opens.
const AssistantSessionTitle = "Cloudfield Assistant"

// codexPinnedVersion is the Codex CLI codexPinnedModels was read from.
const codexPinnedVersion = "0.172.0"

// codexDefaultModel is the listed model of highest priority in
// codexPinnedVersion's catalog, which Codex runs when no model is chosen.
const codexDefaultModel = "gpt-6.2-sol"

// codexToolFields are the fields of a Codex catalog entry that decide which
// built-in tools Codex offers the model.
type codexToolFields struct {
	ShellType                  string   `json:"shell_type"`
	SupportsSearchTool         bool     `json:"supports_search_tool"`
	ToolMode                   string   `json:"tool_mode"`
	WebSearchToolType          string   `json:"web_search_tool_type"`
	ExperimentalSupportedTools []string `json:"experimental_supported_tools"`
	MultiAgentVersion          string   `json:"multi_agent_version"`
}

// codexPinnedModels are the listed models of codexPinnedVersion's bundled
// catalog. A model missing here, or whose entry in the installed CLI
// differs, is refused in the sandbox.
var codexPinnedModels = map[string]codexToolFields{
	"gpt-6.2-sol":   {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"request_user_input_async", "send_message_to_user_async", "clock", "literature_search_query", "multi_agent_v2_in_code_mode"}, MultiAgentVersion: "v2"},
	"gpt-6.2-astra": {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"request_user_input_async", "send_message_to_user_async", "clock", "literature_search_query", "multi_agent_v2_in_code_mode"}, MultiAgentVersion: "v2"},
	"gpt-6-astra":   {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"send_user_message_async", "clock"}, MultiAgentVersion: "v2"},
	"gpt-6.1-sol":   {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"send_user_message_async", "clock"}, MultiAgentVersion: "v2"},
	"gpt-6.1-terra": {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"send_user_message_async", "clock"}, MultiAgentVersion: "v2"},
	"gpt-6-sol":     {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"send_user_message_async", "clock"}, MultiAgentVersion: "v2"},
	"gpt-6-luna":    {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", ExperimentalSupportedTools: []string{"send_user_message_async", "clock"}, MultiAgentVersion: "v2"},
	"gpt-5.6-sol":   {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", MultiAgentVersion: "v2"},
	"gpt-5.6-terra": {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", MultiAgentVersion: "v2"},
	"gpt-5.6-luna":  {ShellType: "shell_command", SupportsSearchTool: true, ToolMode: "code_mode_only", WebSearchToolType: "text_and_image", MultiAgentVersion: "v1"},
	"gpt-5.5":       {ShellType: "shell_command", SupportsSearchTool: true, WebSearchToolType: "text_and_image"},
}

// codexCatalogFile is the catalog the server writes into the member's
// /etc/codex for model_catalog_json.
const codexCatalogFile = "assistant-model.json"

// codexRestriction is restriction R: no shell, patch, web, image, goal,
// sleep, question or multi-agent tool, no skills or memories, and none of
// Codex's own traffic besides its turns.
var codexRestriction = map[string]any{
	"web_search":                  "disabled",
	"agents":                      map[string]any{"enabled": false},
	"skills":                      map[string]any{"include_instructions": false, "bundled": map[string]any{"enabled": false}},
	"memories":                    map[string]any{"use_memories": false, "generate_memories": false},
	"analytics":                   map[string]any{"enabled": false},
	"feedback":                    map[string]any{"enabled": false},
	"check_for_update_on_startup": false,
	"tools":                       map[string]any{"experimental_request_user_input": map[string]any{"enabled": false}},
	"features": map[string]any{
		"shell_tool": false, "unified_exec": false, "multi_agent": false, "multi_agent_v2": false, "goals": false,
		"view_image": false, "apps": false, "plugins": false, "image_generation": false, "browser_use": false,
		"computer_use": false, "sleep_tool": false, "tool_suggest": false, "skill_search": false, "hooks": false,
		"memories": false,
	},
}

func codexVersion() string {
	profile, _ := harness.Lookup("codex")
	if profile.ACPInstall == nil {
		return ""
	}
	return profile.ACPInstall.CLIVersion
}

// codexPolicyPath is where Codex reads system-wide settings, and where the
// Assistant's catalog file is mounted.
const codexPolicyPath = "/etc/codex"

// Codex reads codexSystemConfigFile in codexPolicyPath under every thread's
// own settings and the app-server's, and enforces codexRequirementsFile over
// all of them, so restriction R holds for every thread the adapter starts.
// Only a requirement keeps unified_exec off.
const (
	codexSystemConfigFile = "config.toml"
	codexRequirementsFile = "requirements.toml"
)

var codexSystemConfig = func() []byte {
	cfg := maps.Clone(codexRestriction)
	cfg["model_catalog_json"] = path.Join(codexPolicyPath, codexCatalogFile)
	b, err := toml.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	return b
}()

var codexRequirements = func() []byte {
	b, err := toml.Marshal(map[string]any{
		"features":                    codexRestriction["features"],
		"allowed_web_search_modes":    []string{"disabled"},
		"feedback":                    codexRestriction["feedback"],
		"check_for_update_on_startup": false,
		"model_catalog_json":          path.Join(codexPolicyPath, codexCatalogFile),
	})
	if err != nil {
		panic(err)
	}
	return b
}()

// codexSandboxConfig writes model's entry of the catalog embedded in the
// Codex binary, without apply_patch_tool_type and with no experimental
// tools, as codexCatalogFile in policyDir, mounted at codexPolicyPath, and
// returns CODEX_CONFIG: restriction R on that model and catalog. "" is
// codexDefaultModel. A model whose entry is missing or differs from
// codexPinnedModels is refused with an error that names the model and the
// pinned models the catalog can run only, as it reaches the member; the
// cause is logged.
func codexSandboxConfig(binary, model, policyDir string) (string, error) {
	if model == "" {
		model = codexDefaultModel
	}
	entry, err := codexCatalogEntry(binary, model)
	if err != nil {
		slog.Warn("scheduler: the Assistant's Codex model has no usable catalog entry", "model", model, "binary", binary, "error", err)
		var usable []string
		for _, other := range slices.Sorted(maps.Keys(codexPinnedModels)) {
			if _, otherErr := codexCatalogEntry(binary, other); other != model && otherErr == nil {
				usable = append(usable, other)
			}
		}
		if len(usable) == 0 {
			return "", fmt.Errorf("scheduler: Codex %s has no catalog entry for model %s, so the Assistant cannot limit its tools; no model in its catalog can be used",
				codexVersion(), model)
		}
		return "", fmt.Errorf("scheduler: Codex %s has no catalog entry for model %s, so the Assistant cannot limit its tools; choose another model: %s",
			codexVersion(), model, strings.Join(usable, ", "))
	}
	delete(entry, "apply_patch_tool_type")
	entry["experimental_supported_tools"] = []string{}
	catalog, err := json.Marshal(map[string]any{"models": []any{entry}})
	if err != nil {
		return "", fmt.Errorf("scheduler: encode the Codex catalog entry: %w", err)
	}
	if err = writeAssistantPolicy(policyDir, map[string][]byte{
		codexCatalogFile:      catalog,
		codexSystemConfigFile: codexSystemConfig,
		codexRequirementsFile: codexRequirements,
	}); err != nil {
		return "", err
	}
	cfg := maps.Clone(codexRestriction)
	cfg["model"] = model
	cfg["model_catalog_json"] = path.Join(codexPolicyPath, codexCatalogFile)
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("scheduler: encode CODEX_CONFIG: %w", err)
	}
	return string(b), nil
}

func codexCatalogEntry(binary, model string) (map[string]any, error) {
	pinned, ok := codexPinnedModels[model]
	if !ok {
		return nil, fmt.Errorf("%s is not pinned", model)
	}
	models, err := codexCatalog(binary)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	for _, m := range models {
		var slug struct {
			Slug string `json:"slug"`
		}
		if json.Unmarshal(m, &slug) == nil && slug.Slug == model {
			raw = m
			break
		}
	}
	if raw == nil {
		return nil, fmt.Errorf("%s is not in the catalog of %s", model, binary)
	}
	var fields codexToolFields
	var entry map[string]any
	if err = errors.Join(json.Unmarshal(raw, &fields), json.Unmarshal(raw, &entry)); err != nil {
		return nil, fmt.Errorf("decode the catalog entry of %s: %w", model, err)
	}
	if len(fields.ExperimentalSupportedTools) == 0 {
		fields.ExperimentalSupportedTools = nil
	}
	if !reflect.DeepEqual(fields, pinned) {
		return nil, fmt.Errorf("the catalog entry of %s differs from the pinned one: %+v, pinned %+v", model, fields, pinned)
	}
	return entry, nil
}

// codexCatalogs caches each binary's catalog by its path, size and
// modification time.
var codexCatalogs = struct {
	sync.Mutex
	m map[string]cachedCodexCatalog
}{m: map[string]cachedCodexCatalog{}}

type cachedCodexCatalog struct {
	size   int64
	mtime  time.Time
	models []json.RawMessage
}

// codexCatalogMarker opens the pretty-printed catalog object the Codex
// binary embeds.
var codexCatalogMarker = []byte("{\n  \"models\": [")

func codexCatalog(binary string) ([]json.RawMessage, error) {
	info, err := os.Stat(binary)
	if err != nil {
		return nil, fmt.Errorf("read the Codex catalog: %w", err)
	}
	codexCatalogs.Lock()
	defer codexCatalogs.Unlock()
	if c, ok := codexCatalogs.m[binary]; ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.models, nil
	}
	b, err := os.ReadFile(binary)
	if err != nil {
		return nil, fmt.Errorf("read the Codex catalog: %w", err)
	}
	i := bytes.Index(b, codexCatalogMarker)
	if i < 0 {
		return nil, fmt.Errorf("%s has no catalog", binary)
	}
	var catalog struct {
		Models []json.RawMessage `json:"models"`
	}
	if err = json.NewDecoder(bytes.NewReader(b[i:])).Decode(&catalog); err != nil {
		return nil, fmt.Errorf("%s has no catalog that parses: %w", binary, err)
	}
	codexCatalogs.m[binary] = cachedCodexCatalog{size: info.Size(), mtime: info.ModTime(), models: catalog.Models}
	return catalog.Models, nil
}

// codexBinary is the Codex CLI the member's Assistant install holds.
func codexBinary(installDir string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(installDir, "node_modules", "@openai", "codex-linux-*", "vendor", "*", "bin", "codex"))
	if err != nil {
		return "", err
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("scheduler: find the Assistant's Codex CLI in %s: %d found", installDir, len(matches))
	}
	return matches[0], nil
}
