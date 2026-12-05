package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
)

func TestNativeExtensionDiscoveryOptOut(t *testing.T) {
	for _, name := range []string{"omp", "pi"} {
		for _, flag := range []string{"--no-extensions", "-ne"} {
			t.Run(name+flag, func(t *testing.T) {
				p, _ := Lookup(name)
				argv := []string{name, flag, "keep this task"}
				native, err := p.PrepareNativeLaunch("/run/aether", argv, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(native.Files) != 0 || len(native.Env) != 0 || !reflect.DeepEqual(native.Command(argv), argv) {
					t.Fatal("automatic explicit extension bypassed native discovery opt-out")
				}
			})
		}
	}
}

func TestOpenCodeNativeLauncherPreservesProcessContract(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the native launcher runs in Linux containers, not on Windows clients")
	}
	// The first line of `opencode --version`: OpenCode 2.4.4 and 2.4.5 print
	// their name and a v before the version.
	for printed, major := range map[string]string{
		"1.18.32": "1", "1.18.33": "1", "1.19.6": "1",
		"2.0.18": "2", "2.0.19": "2", "opencode v2.4.5": "2",
		"3.0.0": "3", "opencode v3.0.0": "3",
	} {
		t.Run(printed, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			binary := filepath.Join(dir, "opencode")
			// The launched process records its actual argv/environment, then
			// exits nonzero so the wrapper must preserve exec's exit semantics.
			script := "#!/bin/sh\nif [ \"$1\" = --version ]; then printf '%s\\n' \"$TEST_VERSION\"; exit; fi\nprintf '%s\\000' \"$@\" > \"$TEST_RESULT/argv\"\nprintf '%s' \"$OPENCODE_CONFIG_CONTENT\" > \"$TEST_RESULT/config\"\nexit 17\n"
			// A sibling's fork that inherits our write descriptor before its own
			// exec makes exec of binary fail with ETXTBSY (go.dev/issue/22315),
			// so a child process writes it.
			write := exec.Command("/bin/sh", "-c", `cat > "$1" && chmod 755 "$1"`, "sh", binary)
			write.Stdin = strings.NewReader(script)
			if output, err := write.CombinedOutput(); err != nil {
				t.Fatalf("write %s: %v %s", binary, err, output)
			}
			const originalConfig = `{"model":"kept/model","plugin":["user-plugin",["other-plugin",{"setting":true}]],"plugins":["-aether-mailbox"],"custom":{"url":"https://example.test/x"}}`
			env := map[string]string{"OPENCODE_CONFIG_CONTENT": originalConfig}
			p, _ := Lookup("opencode")
			argv := []string{binary, "--prompt=a task with 'quotes' and $(touch NEVER)", "--title", "keep spaces"}
			native, err := p.PrepareNativeLaunch(dir, argv, env)
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range native.Files {
				if writeErr := os.WriteFile(filepath.Join(dir, name), body, 0o444); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			command := native.Command(argv)
			cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TEST_VERSION="+printed, "TEST_RESULT="+dir, "OPENCODE_CONFIG_CONTENT="+originalConfig)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("launch result: %v %s", err, output)
			}
			if major == "3" {
				if exit.ExitCode() != 64 {
					t.Fatalf("unsupported major exit=%d", exit.ExitCode())
				}
				if _, statErr := os.Stat(filepath.Join(dir, "argv")); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatal("unknown major launched with incompatible mounted plugins")
				}
				return
			}
			if exit.ExitCode() != 17 {
				t.Fatalf("subsession exit was not preserved: %d %s", exit.ExitCode(), output)
			}
			args, err := os.ReadFile(filepath.Join(dir, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			wantArgs := argv[1:]
			if major == "2" {
				wantArgs = append([]string{"--standalone"}, wantArgs...)
			}
			if got := strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00"); !reflect.DeepEqual(got, wantArgs) {
				t.Fatalf("argument boundaries changed: %#v", got)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "NEVER")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatal("prompt was interpreted as shell code")
			}
			config, err := os.ReadFile(filepath.Join(dir, "config"))
			if err != nil {
				t.Fatal(err)
			}
			if major == "2" {
				if string(config) != originalConfig {
					t.Fatal("V2 received a V1 overlay or modified user config")
				}
				return
			}
			var actual, original map[string]json.RawMessage
			if err := json.Unmarshal(config, &actual); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(originalConfig), &original); err != nil {
				t.Fatal(err)
			}
			var plugins []json.RawMessage
			if err := json.Unmarshal(actual["plugin"], &plugins); err != nil {
				t.Fatal(err)
			}
			if len(plugins) != 4 || string(plugins[0]) != `"user-plugin"` || string(plugins[1]) != `["other-plugin",{"setting":true}]` {
				t.Fatalf("user plugin declarations lost: %s", actual["plugin"])
			}
			var status, mailbox string
			if err := json.Unmarshal(plugins[2], &status); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(plugins[3], &mailbox); err != nil {
				t.Fatal(err)
			}
			if status != "file://"+filepath.Join(dir, "opencode-status.js") || mailbox != "file://"+filepath.Join(dir, "opencode-v1.js") {
				t.Fatalf("V1 selected wrong API assets: %s", actual["plugin"])
			}
			if want := `["` + filepath.Join(dir, InstructionsFileName) + `"]`; string(actual["instructions"]) != want {
				t.Fatalf("V1 instructions = %s, want %s", actual["instructions"], want)
			}
			delete(actual, "plugin")
			delete(original, "plugin")
			delete(actual, "instructions")
			if !reflect.DeepEqual(actual, original) {
				t.Fatalf("unrelated config changed: %s", config)
			}
		})
	}
}

func TestOpenCodePurePreservesUserLaunch(t *testing.T) {
	p, _ := Lookup("opencode")
	argv := []string{"opencode", "--prompt=user task"}
	env := map[string]string{"OPENCODE_PURE": "1", "OPENCODE_CONFIG_CONTENT": "intentionally native-parsed"}
	native, err := p.PrepareNativeLaunch("/run/aether", argv, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(native.Files) != 0 || len(native.DiscoveryFiles) != 0 || !reflect.DeepEqual(native.Command(argv), argv) || !native.ReplacesStatus || native.Reporter != ReporterNone {
		t.Fatal("plugin opt-out was overridden or reporter still claimed active")
	}
}

func TestOpenCodeNativeInlineJSONC(t *testing.T) {
	p, _ := Lookup("opencode")
	const input = "{ // member configuration\n\"model\":\"user/model\",\"plugin\":[\"user-plugin\",],\"provider\":{\"endpoint\":\"https://example.test/*literal*/\",},}"
	env := map[string]string{"OPENCODE_CONFIG_CONTENT": input}
	native, err := p.PrepareNativeLaunch("/run/aether", []string{"opencode"}, env)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Model    string
		Plugin   []string
		Provider struct{ Endpoint string }
	}
	if err := json.Unmarshal(native.Files["opencode-native-v1.json"], &config); err != nil {
		t.Fatal(err)
	}
	if config.Model != "user/model" || config.Provider.Endpoint != "https://example.test/*literal*/" ||
		len(config.Plugin) != 3 || config.Plugin[0] != "user-plugin" {
		t.Fatalf("member JSONC semantics changed: %+v", config)
	}
	if env["OPENCODE_CONFIG_CONTENT"] != input {
		t.Fatal("V2 original inline config was mutated")
	}
}

// OpenCode 2's terminal client refuses --model, and starts a session on the
// first model it lists when the configured one is not listed yet (#2120).
func TestOpenCodeNativeLaunchPinsTheGivenProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the native launcher runs in Linux containers, not on Windows clients")
	}
	for _, tc := range []struct {
		name, printed, model string
		wantArgs             []string
		wantProviders        []string
	}{
		{name: "2.x with a model", printed: "opencode v2.4.5", model: "anthropic/claude-x",
			wantArgs: []string{"--standalone", "--prompt=a task"}, wantProviders: []string{"anthropic"}},
		{name: "1.x with a model", printed: "1.19.6", model: "anthropic/claude-x",
			wantArgs: []string{"--model", "anthropic/claude-x", "--prompt=a task"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			binary := filepath.Join(dir, "opencode")
			script := "#!/bin/sh\nif [ \"$1\" = --version ]; then printf '%s\\n' \"$TEST_VERSION\"; exit; fi\nprintf '%s\\000' \"$@\" > \"$TEST_RESULT/argv\"\nprintf '%s' \"$OPENCODE_CONFIG_CONTENT\" > \"$TEST_RESULT/config\"\n"
			write := exec.Command("/bin/sh", "-c", `cat > "$1" && chmod 755 "$1"`, "sh", binary)
			write.Stdin = strings.NewReader(script)
			if output, err := write.CombinedOutput(); err != nil {
				t.Fatalf("write %s: %v %s", binary, err, output)
			}
			p, _ := Lookup("opencode")
			env := map[string]string{"OPENCODE_CONFIG_CONTENT": `{"permission":"allow"}`}
			if tc.model != "" {
				if err := MergeEnv(env, p.ModelLaunchEnv(tc.model)); err != nil {
					t.Fatal(err)
				}
			}
			argv := Argv([]string{binary, "--prompt=" + TaskPlaceholder}, "a task", p.LaunchArgs(tc.model, ""))
			native, err := p.PrepareNativeLaunch(dir, argv, env)
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range native.Files {
				if writeErr := os.WriteFile(filepath.Join(dir, name), body, 0o444); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			if err = MergeEnv(env, native.Env); err != nil {
				t.Fatal(err)
			}
			command := native.Command(argv)
			cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "HOME="+dir, "TEST_VERSION="+tc.printed, "TEST_RESULT="+dir, "OPENCODE_CONFIG_CONTENT="+env["OPENCODE_CONFIG_CONTENT"])
			if output, runErr := cmd.CombinedOutput(); runErr != nil {
				t.Fatalf("launch: %v %s", runErr, output)
			}
			args, err := os.ReadFile(filepath.Join(dir, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00"); !reflect.DeepEqual(got, tc.wantArgs) {
				t.Errorf("OpenCode ran with %q, want %q", got, tc.wantArgs)
			}
			body, err := os.ReadFile(filepath.Join(dir, "config"))
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Model            string   `json:"model"`
				EnabledProviders []string `json:"enabled_providers"`
			}
			if err := json.Unmarshal(body, &config); err != nil {
				t.Fatalf("config %s: %v", body, err)
			}
			if config.Model != tc.model || !slices.Equal(config.EnabledProviders, tc.wantProviders) {
				t.Errorf("OpenCode got model %q and enabled_providers %q, want %q and %q", config.Model, config.EnabledProviders, tc.model, tc.wantProviders)
			}
		})
	}
}

// With no default model OpenCode 2's terminal starts a session on the first
// model it lists, of any provider (#2120).
func TestOpenCode2LaunchRefusesWithoutADefaultModel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the native launcher runs in Linux containers, not on Windows clients")
	}
	for _, tc := range []struct {
		name, file string
		refused    bool
	}{
		{name: "no model anywhere", refused: true},
		{name: "model in the member's config", file: ".config/opencode/opencode.json"},
		{name: "model in the project's config", file: "project/.opencode/opencode.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			project := filepath.Join(dir, "project")
			if err := os.MkdirAll(project, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.file != "" {
				path := filepath.Join(dir, tc.file)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("{\n  // the member's own default\n  \"model\": \"anthropic/claude-x\"\n}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			binary := filepath.Join(dir, "opencode")
			script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'opencode v2.4.5'; exit; fi\ntouch \"$TEST_RESULT/started\"\n"
			write := exec.Command("/bin/sh", "-c", `cat > "$1" && chmod 755 "$1"`, "sh", binary)
			write.Stdin = strings.NewReader(script)
			if output, err := write.CombinedOutput(); err != nil {
				t.Fatalf("write %s: %v %s", binary, err, output)
			}
			p, _ := Lookup("opencode")
			argv := []string{binary, "--prompt=a task"}
			native, err := p.PrepareNativeLaunch(dir, argv, map[string]string{"OPENCODE_CONFIG_CONTENT": `{"permission":"allow"}`})
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range native.Files {
				if writeErr := os.WriteFile(filepath.Join(dir, name), body, 0o444); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			command := native.Command(argv)
			cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
			cmd.Dir = project
			cmd.Env = append(os.Environ(), "HOME="+dir, "TEST_RESULT="+dir, `OPENCODE_CONFIG_CONTENT={"permission":"allow"}`)
			output, err := cmd.CombinedOutput()
			_, started := os.Stat(filepath.Join(dir, "started"))
			if !tc.refused {
				if err != nil || started != nil {
					t.Fatalf("launch with a default model: %v %s", err, output)
				}
				return
			}
			var exit *exec.ExitError
			const want = "OpenCode has no default model: set `model` in `~/.config/opencode/opencode.json` or choose one in Cloudfield\n"
			if !errors.As(err, &exit) || exit.ExitCode() != 64 || string(output) != want || started == nil {
				t.Fatalf("launch without a default model: %v %q (started %v), want exit 64 with %q", err, output, started == nil, want)
			}
		})
	}
}

func TestClaudeNativeLaunchMergesHooksIntoOneSettingsDocument(t *testing.T) {
	p, _ := Lookup("claude")
	argv := []string{"claude", "--dangerously-skip-permissions", "a task"}
	native, err := p.PrepareNativeLaunch("/run/aether", argv, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, ok := native.Files[agentstatus.ClaudeSettingsName]
	if !ok || len(native.Files) != 1 {
		t.Fatalf("files = %v, want only %s", native.Files, agentstatus.ClaudeSettingsName)
	}
	if want := []string{"--settings", "/run/aether/claude-settings.json"}; !reflect.DeepEqual(native.Args, want) {
		t.Fatalf("args = %v, want %v", native.Args, want)
	}
	if !native.ReplacesStatus || native.Reporter != ReporterFull {
		t.Fatalf("replaces status = %v, reporter = %s", native.ReplacesStatus, native.Reporter)
	}
	if native.Env[coordtransport.ManagedHooksEnv] != "1" {
		t.Fatalf("env = %v, want %s=1", native.Env, coordtransport.ManagedHooksEnv)
	}

	hooksOf := func(doc []byte) map[string][]any {
		var parsed struct {
			Hooks map[string][]any `json:"hooks"`
		}
		if decodeErr := json.Unmarshal(doc, &parsed); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		return parsed.Hooks
	}
	inbox, err := coordhooks.Files.ReadFile("claude.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(inbox), "wake") {
		t.Fatal("the copyable claude.json carries the wake hook, which would block claude -p")
	}
	wake := map[string]any{"hooks": []any{map[string]any{
		"type":        "command",
		"command":     "/usr/local/bin/aether-internal hook claude wake",
		"async":       true,
		"asyncRewake": true,
		"timeout":     float64(coordhooks.ClaudeWakeTimeout),
	}}}
	status, extra, merged := hooksOf(agentstatus.ClaudeSettings), hooksOf(inbox), hooksOf(body)
	if _, ok := extra["Stop"]; !ok {
		t.Fatal("claude.json has no Stop hook to leave out")
	}
	// A blocking inbox Stop would race the reporter's Stop.
	delete(extra, "Stop")
	for event := range extra {
		if _, ok := status[event]; !ok {
			status[event] = nil
		}
	}
	for event, entries := range status {
		want := append(slices.Clone(entries), extra[event]...)
		wakes := 0
		if event == "SessionStart" || event == "Stop" {
			want = append(want, wake)
			wakes = 1
		}
		if !reflect.DeepEqual(merged[event], want) {
			t.Fatalf("%s hooks = %v, want %v", event, merged[event], want)
		}
		raw, _ := json.Marshal(merged[event])
		if got := strings.Count(string(raw), "hook claude wake"); got != wakes {
			t.Fatalf("%s carries %d wake hooks, want %d", event, got, wakes)
		}
	}
	if len(merged) != len(status) {
		t.Fatalf("merged events = %d, want %d", len(merged), len(status))
	}

	for _, name := range []string{"omp", "pi"} {
		q, _ := Lookup(name)
		native, err := q.PrepareNativeLaunch("/run/aether", []string{name, "a task"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if native.Env[coordtransport.ManagedHooksEnv] != "1" {
			t.Fatalf("%s env = %v, want %s=1", name, native.Env, coordtransport.ManagedHooksEnv)
		}
	}
}

func TestCopilotNativeLaunchStagesPlugin(t *testing.T) {
	p, _ := Lookup("copilot")
	native, err := p.PrepareNativeLaunch("/run/aether", []string{"copilot", "--allow-all", "--interactive=task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := coordhooks.Files.ReadFile("copilot.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(native.Files["copilot-hooks.json"], want) {
		t.Fatal("staged hooks differ from copilot.json")
	}
	var manifest struct{ Name, Hooks string }
	if err := json.Unmarshal(native.Files["plugin.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name == "" || manifest.Hooks != "copilot-hooks.json" || len(native.Files) != 2 {
		t.Fatalf("manifest = %+v with %d files", manifest, len(native.Files))
	}
	if wantArgs := []string{"--plugin-dir", "/run/aether"}; !reflect.DeepEqual(native.Args, wantArgs) {
		t.Fatalf("args = %v, want %v", native.Args, wantArgs)
	}
	if native.Env[coordtransport.ManagedHooksEnv] != "1" {
		t.Fatalf("env = %v, want %s", native.Env, coordtransport.ManagedHooksEnv)
	}
}
