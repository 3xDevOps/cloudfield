package scheduler

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// fakeCodexBinary writes a made-up binary that embeds catalog the way the
// Codex CLI does: pretty-printed JSON between other bytes.
func fakeCodexBinary(t *testing.T, catalog any) string {
	t.Helper()
	b := []byte("\x7fELF\x00padding\x00")
	if catalog != nil {
		js, err := json.MarshalIndent(catalog, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		b = append(b, js...)
	}
	b = append(b, "\x00trailing apply_patch_tool_type \"models\": oops\x00"...)
	p := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// codexEntry is a catalog entry with the pinned fields of slug and fields
// the restriction keeps.
func codexEntry(slug string) map[string]any {
	f := codexPinnedModels[slug]
	var experimental any = []string{}
	if f.ExperimentalSupportedTools != nil {
		experimental = f.ExperimentalSupportedTools
	}
	var mode, multi any
	if f.ToolMode != "" {
		mode = f.ToolMode
	}
	if f.MultiAgentVersion != "" {
		multi = f.MultiAgentVersion
	}
	return map[string]any{"slug": slug, "visibility": "list", "shell_type": f.ShellType, "apply_patch_tool_type": "freeform",
		"supports_search_tool": f.SupportsSearchTool, "tool_mode": mode, "web_search_tool_type": f.WebSearchToolType,
		"experimental_supported_tools": experimental, "multi_agent_version": multi, "context_window": 272000,
		"model_messages": map[string]any{"instructions_template": "made-up"}}
}

func TestAssistantCodexConfigHoldsRestrictionR(t *testing.T) {
	bin := fakeCodexBinary(t, map[string]any{"models": []any{codexEntry("gpt-5.5"), codexEntry(codexDefaultModel)}})
	dir := t.TempDir()
	for model, want := range map[string]string{"gpt-5.5": "gpt-5.5", "": codexDefaultModel} {
		raw, err := codexSandboxConfig(bin, model, dir)
		if err != nil {
			t.Fatalf("model %q: %v", model, err)
		}
		var cfg map[string]any
		if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
			t.Fatalf("CODEX_CONFIG %s: %v", raw, err)
		}
		features, _ := cfg["features"].(map[string]any)
		for _, f := range []string{"shell_tool", "unified_exec", "multi_agent", "multi_agent_v2", "goals", "view_image", "apps", "plugins",
			"image_generation", "browser_use", "computer_use", "sleep_tool", "tool_suggest", "skill_search", "hooks", "memories"} {
			if v, ok := features[f]; !ok || v != false {
				t.Errorf("features.%s = %v, want false", f, v)
			}
		}
		if len(features) != 16 {
			t.Errorf("features %v, want the sixteen of restriction R", slices.Sorted(maps.Keys(features)))
		}
		for path, wantValue := range map[string]any{
			"web_search": "disabled", "agents.enabled": false, "skills.include_instructions": false, "skills.bundled.enabled": false,
			"memories.use_memories": false, "memories.generate_memories": false, "analytics.enabled": false, "feedback.enabled": false,
			"check_for_update_on_startup": false, "tools.experimental_request_user_input.enabled": false, "model": want, "model_catalog_json": "/etc/codex/" + codexCatalogFile,
		} {
			var v any = cfg
			for key := range strings.SplitSeq(path, ".") {
				m, _ := v.(map[string]any)
				v = m[key]
			}
			if v != wantValue {
				t.Errorf("%s = %v, want %v", path, v, wantValue)
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, codexCatalogFile))
		if err != nil {
			t.Fatal(err)
		}
		var catalog struct {
			Models []map[string]any `json:"models"`
		}
		if err = json.Unmarshal(b, &catalog); err != nil {
			t.Fatal(err)
		}
		if len(catalog.Models) != 1 || catalog.Models[0]["slug"] != want || catalog.Models[0]["context_window"] != float64(272000) {
			t.Fatalf("catalog %s, want the entry of %s alone", b, want)
		}
		if _, ok := catalog.Models[0]["apply_patch_tool_type"]; ok {
			t.Error("the catalog entry keeps apply_patch_tool_type")
		}
		if tools, ok := catalog.Models[0]["experimental_supported_tools"].([]any); !ok || len(tools) != 0 {
			t.Errorf("the catalog entry offers experimental tools %v, want none", catalog.Models[0]["experimental_supported_tools"])
		}
		var system, requirements map[string]any
		for name, into := range map[string]*map[string]any{codexSystemConfigFile: &system, codexRequirementsFile: &requirements} {
			b, err = os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if err = toml.Unmarshal(b, into); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		delete(cfg, "model")
		if !reflect.DeepEqual(system, cfg) {
			t.Errorf("%s = %v, want CODEX_CONFIG without the model: %v", codexSystemConfigFile, system, cfg)
		}
		wantRequirements := map[string]any{
			"features": features, "allowed_web_search_modes": []any{"disabled"}, "feedback": map[string]any{"enabled": false},
			"check_for_update_on_startup": false, "model_catalog_json": "/etc/codex/" + codexCatalogFile,
		}
		if !reflect.DeepEqual(requirements, wantRequirements) {
			t.Errorf("%s = %v, want %v", codexRequirementsFile, requirements, wantRequirements)
		}
	}
}

// lockedLog is a log destination other goroutines may write while a test
// reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *lockedLog) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Reset()
}

func TestAssistantRefusesACodexModelWithNoCatalogEntry(t *testing.T) {
	changed := codexEntry("gpt-5.5")
	changed["tool_mode"] = "code_mode_only"
	added := codexEntry("gpt-5.5")
	added["experimental_supported_tools"] = []string{"clock"}
	logs := &lockedLog{}
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	for name, tc := range map[string]struct {
		catalog any
		model   string
		reason  string
		choices string
	}{
		"no catalog":           {nil, "gpt-5.5", "catalog", ""},
		"catalog not JSON":     {"not a catalog", "gpt-5.5", "catalog", ""},
		"model not in it":      {map[string]any{"models": []any{codexEntry("gpt-6.2-astra")}}, "gpt-5.5", "not in the catalog", "gpt-6.2-astra"},
		"model not pinned":     {map[string]any{"models": []any{codexEntry("gpt-5.5"), map[string]any{"slug": "gpt-9"}}}, "gpt-9", "not pinned", "gpt-5.5"},
		"tool mode differs":    {map[string]any{"models": []any{changed, codexEntry("gpt-6.2-sol")}}, "gpt-5.5", "differs from the pinned", "gpt-6.2-sol"},
		"another tool offered": {map[string]any{"models": []any{added}}, "gpt-5.5", "differs from the pinned", ""},
	} {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			bin := fakeCodexBinary(t, tc.catalog)
			dir := t.TempDir()
			_, err := codexSandboxConfig(bin, tc.model, dir)
			want := "scheduler: Codex " + codexVersion() + " has no catalog entry for model " + tc.model +
				", so the Assistant cannot limit its tools; "
			if tc.choices == "" {
				want += "no model in its catalog can be used"
			} else {
				want += "choose another model: " + tc.choices
			}
			if err == nil || err.Error() != want {
				t.Fatalf("err = %v, want %q and no binary path or catalog fields", err, want)
			}
			if !strings.Contains(logs.String(), "has no usable catalog entry") || !strings.Contains(logs.String(), tc.reason) {
				t.Fatalf("logged %q, want the warning with its cause %q", logs.String(), tc.reason)
			}
			if _, statErr := os.Stat(filepath.Join(dir, codexCatalogFile)); !os.IsNotExist(statErr) {
				t.Errorf("a refused start wrote the catalog: %v", statErr)
			}
		})
	}
	if _, err := codexSandboxConfig(filepath.Join(t.TempDir(), "missing"), "gpt-5.5", t.TempDir()); err == nil {
		t.Error("a missing binary was accepted")
	}
}

// TestCodexAssistantToolListIsPinned fails when a pin bump moves Codex: the
// pinned table is read from that version's bundled catalog, and
// TestIntegrationAssistantTurnHasOnlyCloudfieldTools/codex checks the tool
// list the installed CLI offers under restriction R.
func TestCodexAssistantToolListIsPinned(t *testing.T) {
	if got := codexVersion(); got != codexPinnedVersion {
		t.Fatalf("Codex is pinned at %s, the Assistant's tool table at %s: read the listed models' tool fields from the new CLI's bundled catalog into codexPinnedModels", got, codexPinnedVersion)
	}
	if _, ok := codexPinnedModels[codexDefaultModel]; !ok {
		t.Fatalf("the default model %s is not pinned", codexDefaultModel)
	}
	for slug, f := range codexPinnedModels {
		if f.ShellType == "" || f.WebSearchToolType == "" {
			t.Errorf("%s: pinned fields %+v are incomplete", slug, f)
		}
	}
}
