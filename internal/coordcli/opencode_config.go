package coordcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/jsonc"
)

// exitNoOpenCodeModel is hook opencode-config's exit status when no config
// names a default model; the launch wrapper prints the refusal.
const exitNoOpenCodeModel = 3

// hookOpenCodeConfig writes OPENCODE_CONFIG_CONTENT with enabled_providers
// set to the provider of the model OpenCode 2 will start on (#2120).
func hookOpenCodeConfig(out io.Writer, args []string) (int, error) {
	resume := len(args) == 1 && args[0] == "--resume"
	if len(args) > 1 || len(args) == 1 && !resume {
		return ExitUsage, errors.New("hook opencode-config: expected no argument or --resume")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ExitFailure, fmt.Errorf("hook opencode-config: %w", err)
	}
	content := os.Getenv("OPENCODE_CONFIG_CONTENT")
	provider, err := openCodeProvider(os.Getenv, cwd, "/etc/opencode")
	if err != nil {
		return ExitFailure, err
	}
	if provider == "" {
		if !resume {
			return exitNoOpenCodeModel, nil
		}
		_, err = io.WriteString(out, content)
		return ExitOK, err
	}
	config := map[string]json.RawMessage{}
	if content != "" {
		if json.Unmarshal(jsonc.Normalize([]byte(content)), &config) != nil || config == nil {
			return ExitFailure, errors.New("OPENCODE_CONFIG_CONTENT is not a JSON or JSONC object")
		}
	}
	if config["enabled_providers"], err = json.Marshal([]string{provider}); err != nil {
		return ExitFailure, err
	}
	pinned, err := json.Marshal(config)
	if err != nil {
		return ExitFailure, err
	}
	_, err = out.Write(pinned)
	return ExitOK, err
}

// openCodeLayer is one OpenCode config document and where it came from.
type openCodeLayer struct {
	source string
	config map[string]json.RawMessage
}

// openCodeProvider is the provider of the top-level model OpenCode 2.4.5
// configures for a session started in cwd, "" when no layer names one. It
// fails when a layer cannot be used, or when a layer's provider settings
// would let the session use another provider despite the pin: OpenCode
// decides provider.use on the earliest-loaded matching statement, and the
// pin rides in OPENCODE_CONFIG_CONTENT, which loads after every file but
// /etc/opencode (packages/core/src/managed-policy.ts and config.ts at
// v2.4.5).
func openCodeProvider(getenv func(string) string, cwd, system string) (string, error) {
	files, content, managed, err := openCodeLayers(getenv, cwd, system)
	if err != nil {
		return "", err
	}
	// Settings load global, explicit, project, content, then /etc/opencode;
	// a later model wins.
	var provider string
	for _, layer := range append(append(append([]openCodeLayer{}, files...), content...), managed...) {
		found, err := layerProvider(layer)
		if err != nil {
			return "", err
		}
		if found != "" {
			provider = found
		}
	}
	if provider == "" {
		return "", nil
	}
	// Policies load /etc/opencode first, then the files, then the content;
	// statements list them latest-loaded first, and the last match decides.
	var statements []providerStatement
	for _, layer := range content {
		own, err := layerStatements(layer, true)
		if err != nil {
			return "", err
		}
		pin := []providerStatement{
			{effect: "deny", resource: "*", setting: "Cloudfield's pin", source: layer.source},
			{effect: "allow", resource: provider, setting: "Cloudfield's pin", source: layer.source},
		}
		statements = append(append(statements, pin...), own...)
	}
	for i := len(files) - 1; i >= 0; i-- {
		own, err := layerStatements(files[i], false)
		if err != nil {
			return "", err
		}
		statements = append(statements, own...)
	}
	for _, layer := range managed {
		own, err := layerStatements(layer, false)
		if err != nil {
			return "", err
		}
		statements = append(statements, own...)
	}
	for _, s := range statements {
		if s.effect == "allow" && s.resource != provider && s.setting != "Cloudfield's pin" {
			return "", fmt.Errorf("OpenCode config %s: %s allows provider %q, so the session could use a provider other than %q, its model's", s.source, s.setting, s.resource, provider)
		}
	}
	for i := len(statements) - 1; i >= 0; i-- {
		if s := statements[i]; matchesProvider(s.resource, provider) {
			if s.effect == "deny" {
				return "", fmt.Errorf("OpenCode config %s: %s denies provider %q, the provider of the session's model", s.source, s.setting, provider)
			}
			break
		}
	}
	return provider, nil
}

// openCodeLayers reads the documents OpenCode 2.4.5 loads for a session
// started in cwd (packages/core/src/config.ts, config/discovery.ts and
// packages/cli/src/server-process.ts at v2.4.5): files holds the global
// directory, the OPENCODE_CONFIG file, every opencode.json(c) from / down to
// cwd and every .opencode directory likewise, in load order; content holds
// OPENCODE_CONFIG_CONTENT; managed holds /etc/opencode.
func openCodeLayers(getenv func(string) string, cwd, system string) (files, content, managed []openCodeLayer, err error) {
	global := getenv("OPENCODE_CONFIG_DIR")
	if global == "" {
		root := getenv("XDG_CONFIG_HOME")
		if root == "" {
			root = filepath.Join(getenv("HOME"), ".config")
		}
		global = filepath.Join(root, "opencode")
	}
	paths := []string{filepath.Join(global, "opencode.json"), filepath.Join(global, "opencode.jsonc")}
	if explicit := getenv("OPENCODE_CONFIG"); explicit != "" {
		paths = append(paths, explicit)
	}
	disabled := getenv("OPENCODE_CONFIG_PROJECT_DISABLE")
	if disabled == "" {
		disabled = getenv("OPENCODE_DISABLE_PROJECT_CONFIG")
	}
	if disabled != "1" && !strings.EqualFold(disabled, "true") {
		var dirs []string
		for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
			dirs = append([]string{dir}, dirs...)
			if filepath.Dir(dir) == dir {
				break
			}
		}
		for _, sub := range []string{"", ".opencode"} {
			for _, dir := range dirs {
				if filepath.Join(dir, sub) == global {
					continue
				}
				paths = append(paths, filepath.Join(dir, sub, "opencode.json"), filepath.Join(dir, sub, "opencode.jsonc"))
			}
		}
	}
	read := func(file string) ([]openCodeLayer, error) {
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read OpenCode config: %w", err)
		}
		layer, err := parseOpenCodeLayer(file, data)
		return []openCodeLayer{layer}, err
	}
	for _, file := range paths {
		layer, err := read(file)
		if err != nil {
			return nil, nil, nil, err
		}
		files = append(files, layer...)
	}
	if text := getenv("OPENCODE_CONFIG_CONTENT"); text != "" {
		layer, err := parseOpenCodeLayer("OPENCODE_CONFIG_CONTENT", []byte(text))
		if err != nil {
			return nil, nil, nil, err
		}
		content = []openCodeLayer{layer}
	}
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		layer, err := read(filepath.Join(system, name))
		if err != nil {
			return nil, nil, nil, err
		}
		managed = append(managed, layer...)
	}
	return files, content, managed, nil
}

func parseOpenCodeLayer(source string, data []byte) (openCodeLayer, error) {
	var config map[string]json.RawMessage
	if err := json.Unmarshal(jsonc.Normalize(data), &config); err != nil {
		return openCodeLayer{}, fmt.Errorf("OpenCode config %s: %w", source, err)
	}
	return openCodeLayer{source: source, config: config}, nil
}

// layerProvider is the provider of the layer's top-level model, written as
// "provider/model[#variant]" or {"providerID": ..., "model": ...}
// (packages/schema/src/config/model.ts at v2.4.5), "" without one.
func layerProvider(layer openCodeLayer) (string, error) {
	raw, ok := layer.config["model"]
	if !ok {
		return "", nil
	}
	var short string
	var explicit struct {
		ProviderID *string `json:"providerID"`
		Model      *string `json:"model"`
	}
	var provider, model string
	switch {
	case json.Unmarshal(raw, &short) == nil:
		if strings.Contains(short, "{") {
			return "", fmt.Errorf("OpenCode config %s: model %q uses a substitution Cloudfield does not resolve", layer.source, short)
		}
		var ok bool
		if provider, model, ok = strings.Cut(short, "/"); !ok {
			return "", fmt.Errorf("OpenCode config %s: model %q is not provider/model", layer.source, short)
		}
	case json.Unmarshal(raw, &explicit) == nil && explicit.ProviderID != nil && explicit.Model != nil:
		provider, model = *explicit.ProviderID, *explicit.Model
	default:
		return "", fmt.Errorf("OpenCode config %s: model is %s, neither provider/model nor {\"providerID\", \"model\"}", layer.source, raw)
	}
	if provider == "" || model == "" {
		return "", fmt.Errorf("OpenCode config %s: model %s names no provider or no model", layer.source, raw)
	}
	if strings.Contains(provider+model, "{") {
		return "", fmt.Errorf("OpenCode config %s: model %s uses a substitution Cloudfield does not resolve", layer.source, raw)
	}
	return openCodeProviderID(provider), nil
}

// openCodeProviderID renames retired provider IDs as OpenCode 2.4.5 does
// (packages/core/src/v1/config/migrate.ts).
func openCodeProviderID(id string) string {
	switch id {
	case "azure-cognitive-services":
		return "azure"
	case "google-vertex-anthropic":
		return "google-vertex"
	}
	return id
}

// providerStatement is one provider.use policy statement and the setting
// it comes from.
type providerStatement struct {
	effect, resource, setting, source string
}

// layerStatements are a layer's provider.use statements in OpenCode 2.4.5's
// order (normalizePolicies in packages/core/src/config/normalize.ts):
// enabled_providers, disabled_providers, experimental.policies, policies.
// skipEnabled leaves out enabled_providers, which the pin replaces.
func layerStatements(layer openCodeLayer, skipEnabled bool) ([]providerStatement, error) {
	var out []providerStatement
	list := func(key string) ([]string, error) {
		raw, ok := layer.config[key]
		if !ok {
			return nil, nil
		}
		var values []string
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, fmt.Errorf("OpenCode config %s: %s is %s, not a list of provider IDs", layer.source, key, raw)
		}
		return values, nil
	}
	if !skipEnabled {
		enabled, err := list("enabled_providers")
		if err != nil {
			return nil, err
		}
		if _, ok := layer.config["enabled_providers"]; ok {
			out = append(out, providerStatement{effect: "deny", resource: "*", setting: "enabled_providers", source: layer.source})
		}
		for _, id := range enabled {
			out = append(out, providerStatement{effect: "allow", resource: openCodeProviderID(id), setting: "enabled_providers", source: layer.source})
		}
	}
	disabled, err := list("disabled_providers")
	if err != nil {
		return nil, err
	}
	for _, id := range disabled {
		out = append(out, providerStatement{effect: "deny", resource: openCodeProviderID(id), setting: "disabled_providers", source: layer.source})
	}
	policies := func(setting string, raw json.RawMessage) error {
		var statements []struct {
			Action, Resource, Effect string
		}
		if err := json.Unmarshal(raw, &statements); err != nil {
			return fmt.Errorf("OpenCode config %s: %s is %s, not a list of policy statements", layer.source, setting, raw)
		}
		for _, s := range statements {
			if s.Action == "provider.use" {
				out = append(out, providerStatement{effect: s.Effect, resource: s.Resource, setting: setting, source: layer.source})
			}
		}
		return nil
	}
	var experimental struct {
		Policies json.RawMessage `json:"policies"`
	}
	if raw, ok := layer.config["experimental"]; ok && json.Unmarshal(raw, &experimental) == nil && experimental.Policies != nil {
		if err := policies("experimental.policies", experimental.Policies); err != nil {
			return nil, err
		}
	}
	if raw, ok := layer.config["policies"]; ok {
		if err := policies("policies", raw); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// matchesProvider reports whether a statement's resource, which may hold
// wildcards, matches provider.
func matchesProvider(resource, provider string) bool {
	matched, err := path.Match(resource, provider)
	return resource == provider || err == nil && matched
}
