package coordcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openCodeModel must find the model OpenCode 2.4.5 starts on, from the
// layers it reads and in the order it applies them (#2120).
func TestOpenCodeModelFollowsOpenCodesConfigLayers(t *testing.T) {
	type files map[string]string
	for _, tc := range []struct {
		name    string
		files   files
		env     map[string]string
		want    string
		wantErr string
	}{
		{name: "none"},
		{name: "member config only", files: files{"home/.config/opencode/opencode.json": `{"model":"anthropic/a"}`}, want: "anthropic/a"},
		{name: "JSONC with a comment", files: files{"home/.config/opencode/opencode.jsonc": "{\n // mine\n \"model\": \"openai/b\",\n}"}, want: "openai/b"},
		{name: "XDG_CONFIG_HOME", files: files{"xdg/opencode/opencode.json": `{"model":"anthropic/x"}`, "home/.config/opencode/opencode.json": `{"model":"anthropic/home"}`},
			env: map[string]string{"XDG_CONFIG_HOME": "xdg"}, want: "anthropic/x"},
		{name: "OPENCODE_CONFIG_DIR", files: files{"dir/opencode.json": `{"model":"anthropic/dir"}`}, env: map[string]string{"OPENCODE_CONFIG_DIR": "dir"}, want: "anthropic/dir"},
		{name: "OPENCODE_CONFIG over the global directory", files: files{"home/.config/opencode/opencode.json": `{"model":"anthropic/a"}`, "explicit.json": `{"model":"anthropic/e"}`},
			env: map[string]string{"OPENCODE_CONFIG": "explicit.json"}, want: "anthropic/e"},
		{name: "project over OPENCODE_CONFIG", files: files{"explicit.json": `{"model":"anthropic/e"}`, "repo/opencode.json": `{"model":"anthropic/p"}`},
			env: map[string]string{"OPENCODE_CONFIG": "explicit.json"}, want: "anthropic/p"},
		{name: "nearest project file wins", files: files{"repo/opencode.json": `{"model":"anthropic/outer"}`, "repo/sub/opencode.json": `{"model":"anthropic/inner"}`}, want: "anthropic/inner"},
		{name: ".opencode over the project file", files: files{"repo/sub/opencode.json": `{"model":"anthropic/file"}`, "repo/.opencode/opencode.json": `{"model":"anthropic/dot"}`}, want: "anthropic/dot"},
		{name: "project config disabled", files: files{"repo/opencode.json": `{"model":"anthropic/p"}`}, env: map[string]string{"OPENCODE_DISABLE_PROJECT_CONFIG": "true"}},
		{name: "OPENCODE_CONFIG_CONTENT over files", files: files{"repo/sub/opencode.json": `{"model":"anthropic/file"}`},
			env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"model":"openai/content"}`}, want: "openai/content"},
		{name: "system over OPENCODE_CONFIG_CONTENT", files: files{"etc/opencode.jsonc": `{"model":"anthropic/system"}`},
			env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"model":"openai/content"}`}, want: "anthropic/system"},
		{name: "a broken file", files: files{"repo/opencode.json": `{"model":`}, wantErr: "repo/opencode.json"},
		{name: "a model with no provider", files: files{"home/.config/opencode/opencode.json": `{"model":"claude"}`}, wantErr: `"claude" is not provider/model`},
		{name: "a substituted model", files: files{"home/.config/opencode/opencode.json": `{"model":"{env:MODEL}"}`}, wantErr: "substitution"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range tc.files {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			env := map[string]string{"HOME": filepath.Join(root, "home")}
			for key, value := range tc.env {
				if key == "OPENCODE_CONFIG_CONTENT" || key == "OPENCODE_DISABLE_PROJECT_CONFIG" {
					env[key] = value
				} else {
					env[key] = filepath.Join(root, value)
				}
			}
			cwd := filepath.Join(root, "repo", "sub")
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			got, err := openCodeModel(func(key string) string { return env[key] }, cwd, filepath.Join(root, "etc"))
			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("openCodeModel = %q, %v; want an error naming %q", got, err, tc.wantErr)
			case tc.wantErr == "" && (err != nil || got != tc.want):
				t.Fatalf("openCodeModel = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestHookOpenCodeConfigPinsTheProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Chdir(t.TempDir())
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"permission":"allow"}`)

	var out bytes.Buffer
	if code, err := hookOpenCodeConfig(&out, nil); code != exitNoOpenCodeModel || err != nil {
		t.Fatalf("with no model: exit %d, %v; want %d", code, err, exitNoOpenCodeModel)
	}
	out.Reset()
	if code, err := hookOpenCodeConfig(&out, []string{"--resume"}); code != ExitOK || err != nil || out.String() != `{"permission":"allow"}` {
		t.Fatalf("resumed with no model: exit %d, %v, %q; want the config unchanged", code, err, out.String())
	}

	config := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"model":"anthropic/claude-x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code, err := hookOpenCodeConfig(&out, nil); code != ExitOK || err != nil {
		t.Fatalf("with the member's model: exit %d, %v", code, err)
	}
	var got struct {
		Permission       string   `json:"permission"`
		EnabledProviders []string `json:"enabled_providers"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Permission != "allow" || len(got.EnabledProviders) != 1 || got.EnabledProviders[0] != "anthropic" {
		t.Fatalf("config = %s (%v), want the permission kept and only anthropic enabled", out.String(), err)
	}
}
