package coordcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestSkillNamesCommandAndQuotesTask(t *testing.T) {
	outsideEnhancedRun(t)
	task := "Fix /usr/local/bin/cloudfield-internal handling"
	socket := newCLISocket(t, func(protocol.Request) protocol.Response {
		result, _ := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Task: task, Capabilities: []string{
			protocol.MethodCoordInbox, protocol.MethodCoordReport, protocol.MethodCoordSend, protocol.MethodChildStart, protocol.MethodMemorySearch,
		}})
		return protocol.Response{Result: result}
	})
	var out bytes.Buffer
	cfg := Config{Socket: socket.path, Out: &out}
	if code, err := Run(t.Context(), []string{"skill"}, cfg); err != nil || code != ExitOK {
		t.Fatalf("skill = %d, %v: %s", code, err, out.String())
	}
	if !strings.Contains(out.String(), "Task summary (bounded): "+task+"\n") {
		t.Fatalf("skill changed the task it quotes:\n%s", out.String())
	}
	for _, want := range []string{"cloudfield-internal inbox --wait 30", "`cloudfield-internal skill subsessions`", "cloudfield-internal memory search"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("skill lacks %q:\n%s", want, out.String())
		}
	}
}

func TestUsageNamesCommand(t *testing.T) {
	var out bytes.Buffer
	if code, err := Run(t.Context(), []string{"report", "--help"}, Config{Out: &out, Socket: filepath.Join(t.TempDir(), "missing.sock")}); err != nil || code != ExitOK {
		t.Fatalf("report --help = %d, %v", code, err)
	}
	if !strings.HasPrefix(out.String(), "usage: "+filepath.Base(coordtransport.CLIPath)+" report ") {
		t.Fatalf("usage: %s", out.String())
	}
}

func TestHookContextNamesCommand(t *testing.T) {
	_, _, socket, _ := hookRun(t, []string{"shared.go"}, true)
	hook := func(event, input string) string {
		t.Helper()
		var out bytes.Buffer
		code, err := Run(t.Context(), []string{"hook", "claude", event}, Config{Socket: socket, In: strings.NewReader(input), Out: &out})
		if err != nil || code != ExitOK {
			t.Fatalf("hook %s = %d, %v", event, code, err)
		}
		return out.String()
	}
	start := hook("SessionStart", `{"hook_event_name":"SessionStart","source":"startup"}`)
	for _, want := range []string{"`cloudfield-internal skill`", "/usr/local/bin/cloudfield-internal inbox", "/usr/local/bin/cloudfield-internal status"} {
		if !strings.Contains(start, want) {
			t.Fatalf("SessionStart lacks %q: %s", want, start)
		}
	}
	subagent := hook("SubagentStart", `{"hook_event_name":"SubagentStart","agent_id":"a1"}`)
	if !strings.Contains(subagent, "`cloudfield-internal status --file") {
		t.Fatalf("SubagentStart: %s", subagent)
	}
	if clear := hook("SessionStart", `{"hook_event_name":"SessionStart","source":"clear"}`); !strings.Contains(clear, "`cloudfield-internal skill`") {
		t.Fatalf("SessionStart on clear: %s", clear)
	}
}

func TestOverlapEvidenceKeepsOriginalCommandNames(t *testing.T) {
	n := hookNotices{Overlap: `[{"files":["cmd/cloudfield-internal/main.go"],"task":"rename cloudfield-internal"}]`}
	text := hookContext(n, false)
	if !strings.Contains(text, n.Overlap) || !strings.Contains(text, "cloudfield-internal send") {
		t.Fatalf("quoted evidence was rewritten: %s", text)
	}
}

func TestHookFilesUseMountedCLI(t *testing.T) {
	want := map[string]string{
		"claude.json":    "3d2713824ad25c0ced9afc1a7bc8f7127ee7ce8fec82f25b7872a62e90336502",
		"codex.json":     "f3254af38f0b7b0cf2c81f8dd63a2d8e03109600d73c9d1df35a260e89096178",
		"copilot.json":   "5145c0990cf56fd2b65af822fe3fb85e1b802499cd5208c18e3da93e662ffae5",
		"cursor.json":    "9a0d7f0211230433df8ab8f502810a4e255210e08e608884ca27f93f7e75dce1",
		"gemini.json":    "2c1ba4b48f49c57fdda66485cad96e07e28f148091432969946aafee0c5718a3",
		"omp.ts":         "0c9b8ddc17ebd9dcb26a98a11f8bb844e1449a2e77d64e2c5b09f36a486fbcd9",
		"pi.ts":          "0b415e81d4d88ea4ca2a0b54c7b534fc074249acbceaa11a48778782ac9e387d",
		"opencode-v1.js": "54371e7314af32c5b9777654be3ad3dc6f5be48a6520955c72113140bda5afae",
		"opencode-v2.js": "1bcff05e492502608199c1de0b61d9c02d9fff15773f42609d58b78854341a30",
		"generic.sh":     "31a89d358d80f0fbc38c73e479d6a13ba8d8795783705fad9b0c16281a9fe3aa",
	}
	entries, err := coordhooks.Files.ReadDir(".")
	if err != nil || len(entries) != len(want) {
		t.Fatalf("hook files: %d, %v; want %d", len(entries), err, len(want))
	}
	for name, sum := range want {
		var out bytes.Buffer
		if code, err := Run(t.Context(), []string{"hook", "file", name}, Config{Out: &out}); err != nil || code != ExitOK {
			t.Fatalf("hook file %s = %d, %v", name, code, err)
		}
		got := sha256.Sum256(out.Bytes())
		if hex.EncodeToString(got[:]) != sum || !strings.Contains(out.String(), coordtransport.CLIPath) {
			t.Errorf("hook file %s is not the pinned file:\n%s", name, out.String())
		}
	}
}

func TestServerErrorsArePrintedAsWritten(t *testing.T) {
	for _, message := range []string{
		"coord.send: session run-b has finished (completed) and reads no mail. Its work is on branch cloudfield/run-read-cloudfield-internal-skill-befor-4vwawg: " +
			"its owner can launch a session on that branch; its parent session fetches that work with `cloudfield-internal subsession fetch --run-id run-b`, merges it and starts a new subsession",
		"coord.send: session run-b has finished (failed: the task says run cloudfield-internal skill first) and reads no mail",
	} {
		socket := newCLISocket(t, func(protocol.Request) protocol.Response {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeInvalidState, Message: message}}
		})
		for _, args := range [][]string{{"send", "--to", "run-b", "--body", "hi"}, {"inbox"}, {"skill"}} {
			var out bytes.Buffer
			if _, err := Run(t.Context(), args, Config{Socket: socket.path, Out: &out}); err != nil {
				t.Fatal(err)
			}
			var envelope Envelope
			if err := json.Unmarshal(out.Bytes(), &envelope); err != nil || envelope.Error == nil || !strings.Contains(envelope.Error.Message, message) {
				t.Errorf("%s printed %s, %v; want the server's error as written", args[0], out.String(), err)
			}
		}
	}
}
