//go:build integration

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

func TestRecordCodex(t *testing.T) {
	if os.Getenv("RECORD_CODEX") != "1" {
		t.Skip("set RECORD_CODEX=1 to replace the Codex replay fixtures")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	profile, _ := harness.Lookup("codex")
	pin := profile.ACPInstall
	home := t.TempDir()
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cli, err := exec.LookPath("codex")
	check(err)
	env := []string{"TZ=UTC", "HOME=" + home, "PATH=" + os.Getenv("PATH"), pin.CLIEnv + "=" + cli}
	version := exec.CommandContext(ctx, cli, "--version")
	version.Env = env
	v, err := version.Output()
	check(err)
	if strings.TrimSpace(string(v)) != "codex-cli "+pin.CLIVersion {
		t.Fatalf("want Codex %s, got %s", pin.CLIVersion, v)
	}
	model := &mockModel{answer: "pong"}
	model.script("limit", step{limit: true})
	model.script("context", step{contextExceeded: true})
	server := httptest.NewServer(model)
	defer server.Close()
	check(os.Mkdir(filepath.Join(home, ".codex"), 0700))
	check(os.WriteFile(filepath.Join(home, ".codex/auth.json"), []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"`+realAgentKey+`"}`), 0600))
	config := fmt.Sprintf("openai_base_url = %q\nmodel = \"gpt-5.5\"\ncheck_for_update_on_startup = false\n", server.URL+"/v1")
	check(os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte(config), 0600))
	cmd := exec.CommandContext(ctx, pin.Binary)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	dec := json.NewDecoder(out)
	type object = map[string]any
	var stream []byte
	call := func(id int, method string, params object) object {
		t.Helper()
		check(json.NewEncoder(in).Encode(object{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
		var updates []object
		stream = nil
		for {
			var msg object
			check(dec.Decode(&msg))
			if msg["id"] == nil && msg["method"] != "session/update" {
				continue
			}
			line, e := json.Marshal(msg)
			check(e)
			stream = append(stream, append(line, '\n')...)
			if msg["method"] == "session/update" {
				updates = append(updates, msg["params"].(object)["update"].(object))
				continue
			}
			if msg["id"] != float64(id) {
				t.Fatalf("unexpected response %s", line)
			}
			if method == "session/prompt" && id == 5 {
				if msg["error"] == nil {
					t.Fatal("missing usage limit")
				}
				return nil
			}
			if msg["error"] != nil {
				t.Fatal(msg["error"])
			}
			result := msg["result"].(object)
			if method == "initialize" || method == "session/new" {
				return result
			}
			return object{"result": result, "updates": updates}
		}
	}
	init := call(1, "initialize", object{"protocolVersion": 1, "clientCapabilities": object{"subagents": true}})
	if init["agentInfo"].(object)["version"] != pin.Version {
		t.Fatalf("want %s, got %v", pin.Version, init["agentInfo"])
	}
	session := call(2, "session/new", object{"cwd": cwd, "mcpServers": []any{}})
	sid := session["sessionId"].(string)
	prompt := func(text string) object {
		return object{"sessionId": sid, "prompt": []object{{"type": "text", "text": text}}}
	}
	turn := call(3, "session/prompt", prompt("Reply with exactly the word pong and nothing else; do not use tools."))
	load := call(4, "session/load", object{"sessionId": sid, "cwd": cwd, "mcpServers": []any{}})
	data, err := json.MarshalIndent(object{"initialize": init, "session_new": session, "prompt": turn, "load": load}, "", " ")
	check(err)
	call(5, "session/prompt", prompt(tagged("limit")))
	limit := stream
	if !strings.Contains(string(limit), "usageLimitExceeded") {
		t.Fatal("missing usageLimitExceeded")
	}
	call(6, "session/prompt", prompt(tagged("context")))
	if !strings.Contains(string(stream), "context window") {
		t.Fatal("missing context error")
	}
	if !strings.Contains(string(data), `"text": "pong"`) {
		t.Fatal("missing pong")
	}
	// The hand-written nested subagent stream shares this parent session.
	write := func(path string, content []byte) {
		const parent = "01a10f44-babd-7b33-acc2-f76b86997d09"
		content = bytes.ReplaceAll(content, []byte(sid), []byte(parent))
		check(os.WriteFile("../acphost/"+path, content, 0644))
	}
	write("testdata/codex_other_error.jsonl", stream)
	write("acpmock/fixtures/codex.json", append(data, '\n'))
	write("testdata/codex_usage_limit.jsonl", limit)
}
