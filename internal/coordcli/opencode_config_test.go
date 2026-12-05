package coordcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openCodeProvider must find the provider of the model OpenCode 2.4.5 starts
// on, from the layers it reads and in the order it applies them, and refuse
// provider settings that would outrank the pin (#2120). Each layer below
// names its own provider, so the result shows which one won.
func TestOpenCodeProviderFollowsOpenCodesConfigLayers(t *testing.T) {
	type files map[string]string
	const member = "home/.config/opencode/opencode.json"
	for _, tc := range []struct {
		name    string
		files   files
		env     map[string]string
		want    string
		wantErr string
	}{
		{name: "none"},
		{name: "member config only", files: files{member: `{"model":"member/a"}`}, want: "member"},
		{name: "JSONC with a comment", files: files{"home/.config/opencode/opencode.jsonc": "{\n // mine\n \"model\": \"jsonc/b\",\n}"}, want: "jsonc"},
		{name: "the explicit form", files: files{member: `{"model":{"providerID":"explicit","model":"m","variant":"high"}}`}, want: "explicit"},
		{name: "a retired provider ID", files: files{member: `{"model":"azure-cognitive-services/gpt"}`}, want: "azure"},
		{name: "XDG_CONFIG_HOME", files: files{"xdg/opencode/opencode.json": `{"model":"xdg/x"}`, member: `{"model":"member/a"}`},
			env: map[string]string{"XDG_CONFIG_HOME": "xdg"}, want: "xdg"},
		{name: "OPENCODE_CONFIG_DIR", files: files{"dir/opencode.json": `{"model":"dir/d"}`}, env: map[string]string{"OPENCODE_CONFIG_DIR": "dir"}, want: "dir"},
		{name: "OPENCODE_CONFIG over the global directory", files: files{member: `{"model":"member/a"}`, "explicit.json": `{"model":"explicit/e"}`},
			env: map[string]string{"OPENCODE_CONFIG": "explicit.json"}, want: "explicit"},
		{name: "project over OPENCODE_CONFIG", files: files{"explicit.json": `{"model":"explicit/e"}`, "repo/opencode.json": `{"model":"project/p"}`},
			env: map[string]string{"OPENCODE_CONFIG": "explicit.json"}, want: "project"},
		{name: "nearest project file wins", files: files{"repo/opencode.json": `{"model":"outer/o"}`, "repo/sub/opencode.json": `{"model":"inner/i"}`}, want: "inner"},
		{name: ".opencode over the project file", files: files{"repo/sub/opencode.json": `{"model":"file/f"}`, "repo/.opencode/opencode.json": `{"model":"dot/d"}`}, want: "dot"},
		{name: "project config disabled", files: files{"repo/opencode.json": `{"model":"project/p"}`}, env: map[string]string{"OPENCODE_DISABLE_PROJECT_CONFIG": "true"}},
		{name: "OPENCODE_CONFIG_CONTENT over files", files: files{"repo/sub/opencode.json": `{"model":"file/f"}`},
			env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"model":"content/c"}`}, want: "content"},
		{name: "system over OPENCODE_CONFIG_CONTENT", files: files{"etc/opencode.jsonc": `{"model":"system/s"}`},
			env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"model":"content/c"}`}, want: "system"},
		{name: "a broken file", files: files{"repo/opencode.json": `{"model":`}, wantErr: "repo/opencode.json"},
		{name: "a model with no provider", files: files{member: `{"model":"claude"}`}, wantErr: `"claude" is not provider/model`},
		{name: "a substituted model", files: files{member: `{"model":"{env:MODEL}"}`}, wantErr: "substitution"},
		{name: "a substituted explicit model", files: files{member: `{"model":{"providerID":"{env:P}","model":"m"}}`}, wantErr: "substitution"},
		{name: "the member's own pin to the model's provider", files: files{member: `{"model":"anthropic/a","enabled_providers":["anthropic"]}`}, want: "anthropic"},
		{name: "a policy pin to the model's provider", files: files{member: `{"model":"anthropic/a","policies":[{"action":"provider.use","resource":"*","effect":"deny"},{"action":"provider.use","resource":"anthropic","effect":"allow"}]}`}, want: "anthropic"},
		{name: "another provider disabled", files: files{member: `{"model":"anthropic/a","disabled_providers":["opencode"]}`}, want: "anthropic"},
		{name: "a project that enables another provider", files: files{member: `{"model":"anthropic/a"}`, "repo/opencode.json": `{"enabled_providers":["opencode"]}`},
			wantErr: `repo/opencode.json: enabled_providers allows provider "opencode"`},
		{name: "the member enabling extra providers", files: files{member: `{"model":"anthropic/a","enabled_providers":["anthropic","openai"]}`},
			wantErr: `opencode.json: enabled_providers allows provider "openai"`},
		{name: "a policy allowing every provider", files: files{member: `{"model":"anthropic/a","experimental":{"policies":[{"action":"provider.use","resource":"*","effect":"allow"}]}}`},
			wantErr: `experimental.policies allows provider "*"`},
		{name: "the session's own config allowing another provider", files: files{member: `{"model":"anthropic/a"}`},
			env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"policies":[{"action":"provider.use","resource":"openai","effect":"allow"}]}`}, wantErr: `OPENCODE_CONFIG_CONTENT: policies allows provider "openai"`},
		{name: "the model's provider disabled", files: files{member: `{"model":"anthropic/a"}`, "repo/opencode.json": `{"disabled_providers":["anthropic"]}`},
			wantErr: `repo/opencode.json: disabled_providers denies provider "anthropic"`},
		{name: "the model's provider denied by a wildcard", files: files{"etc/opencode.json": `{"policies":[{"action":"provider.use","resource":"anth*","effect":"deny"}]}`, member: `{"model":"anthropic/a"}`},
			wantErr: `policies denies provider "anthropic"`},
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
			got, err := openCodeProvider(func(key string) string { return env[key] }, cwd, filepath.Join(root, "etc"))
			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("openCodeProvider = %q, %v; want an error naming %q", got, err, tc.wantErr)
			case tc.wantErr == "" && (err != nil || got != tc.want):
				t.Fatalf("openCodeProvider = %q, %v; want %q", got, err, tc.want)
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
