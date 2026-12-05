package coordcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/jsonc"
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
	model, err := openCodeModel(os.Getenv, cwd, "/etc/opencode")
	if err != nil {
		return ExitFailure, err
	}
	if model == "" {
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
	provider, _, _ := strings.Cut(model, "/")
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

// openCodeModel is the top-level model OpenCode 2.4.5 configures for a
// session started in cwd, in the order it loads its config layers
// (packages/core/src/config.ts, config/discovery.ts and
// packages/cli/src/server-process.ts at v2.4.5): the global directory, the
// OPENCODE_CONFIG file, every opencode.json(c) from / down to cwd, every
// .opencode directory likewise, OPENCODE_CONFIG_CONTENT, then the system
// directory. A later layer wins. "" means none names one.
func openCodeModel(getenv func(string) string, cwd, system string) (string, error) {
	global := getenv("OPENCODE_CONFIG_DIR")
	if global == "" {
		root := getenv("XDG_CONFIG_HOME")
		if root == "" {
			root = filepath.Join(getenv("HOME"), ".config")
		}
		global = filepath.Join(root, "opencode")
	}
	files := []string{filepath.Join(global, "opencode.json"), filepath.Join(global, "opencode.jsonc")}
	if explicit := getenv("OPENCODE_CONFIG"); explicit != "" {
		files = append(files, explicit)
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
				files = append(files, filepath.Join(dir, sub, "opencode.json"), filepath.Join(dir, sub, "opencode.jsonc"))
			}
		}
	}
	var model string
	layer := func(source string, data []byte) error {
		var config map[string]json.RawMessage
		if err := json.Unmarshal(jsonc.Normalize(data), &config); err != nil {
			return fmt.Errorf("OpenCode config %s: %w", source, err)
		}
		raw, ok := config["model"]
		if !ok {
			return nil
		}
		var value string
		switch err := json.Unmarshal(raw, &value); {
		case err != nil:
			return fmt.Errorf("OpenCode config %s: model is %s, not a string", source, raw)
		case strings.Contains(value, "{"):
			return fmt.Errorf("OpenCode config %s: model %q uses a substitution Cloudfield does not resolve", source, value)
		case !strings.Contains(value, "/") || strings.HasPrefix(value, "/"):
			return fmt.Errorf("OpenCode config %s: model %q is not provider/model", source, value)
		}
		model = value
		return nil
	}
	read := func(file string) error {
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read OpenCode config: %w", err)
		}
		return layer(file, data)
	}
	for _, file := range files {
		if err := read(file); err != nil {
			return "", err
		}
	}
	if content := getenv("OPENCODE_CONFIG_CONTENT"); content != "" {
		if err := layer("OPENCODE_CONFIG_CONTENT", []byte(content)); err != nil {
			return "", err
		}
	}
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		if err := read(filepath.Join(system, name)); err != nil {
			return "", err
		}
	}
	return model, nil
}
