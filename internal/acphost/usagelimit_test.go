package acphost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestUsageLimitFromPromptError(t *testing.T) {
	const codexLimit = "You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at Jan 1st, 2100 12:00 AM."
	for _, tc := range []struct {
		fixture, stop, text, message string
		ok                           bool
	}{
		{"claude_usage_limit", "error", "", "You've hit your weekly limit · resets Oct 14, 9am (UTC)", true},
		{"claude_rate_limited", "error", "", "", false},
		{"codex_usage_limit", "error", codexLimit + "\n\n", codexLimit, true},
		{"codex_other_error", "end_turn", "Codex ran out of room in the model's context window. Start a new thread or clear earlier history before retrying.\n\n", "", false},
		{"opencode_quota", "error", "", "Go usage limit exceeded", true},
		{"opencode_rate_limited", "error", "", "", false},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			agent, _, _ := strings.Cut(tc.fixture, "_")
			if agent != "codex" {
				agent = "claude"
			}
			notes, result, resp := loadPromptStream(t, filepath.Join("testdata", tc.fixture+".jsonl"))
			m := newMockAgent(t, loadFixture(t, agent))
			m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
				for _, n := range notes {
					if err := m.conn.SendNotification(context.Background(), acp.ClientMethodSessionUpdate, n); err != nil {
						t.Error(err)
					}
				}
				if resp != nil {
					return nil, resp
				}
				return result, nil
			}
			s, rec := startMock(t, m, Config{})
			_, refused := s.Prompt(context.Background(), textPrompt("go"), false, nil)
			if reason := rec.waitIdle(t); reason != tc.stop {
				t.Fatalf("turn ended with %q, want %q", reason, tc.stop)
			}
			var text string
			for _, it := range ofKind(items(t, s), KindMessage) {
				if it.Message.Role == "assistant" {
					text += it.Message.Text
				}
			}
			if text != tc.text {
				t.Errorf("agent text %q, want %q", text, tc.text)
			}
			rec.mu.Lock()
			failed := rec.failed
			rec.mu.Unlock()
			errs := []error{failed}
			// An update before the error accepts the prompt: only the turn fails.
			if tc.text == "" {
				errs = append(errs, refused)
			}
			for _, err := range errs {
				message, ok := UsageLimit(err)
				if ok != tc.ok || message != tc.message {
					t.Errorf("UsageLimit(%v) = %q, %v; want %q, %v", err, message, ok, tc.message, tc.ok)
				}
			}
		})
	}
}

// loadPromptStream reads a fixture of the session/update notifications a
// prompt streams and the JSON-RPC response that ends it, skipping its
// leading # provenance line.
func loadPromptStream(t *testing.T, path string) (notes []json.RawMessage, result json.RawMessage, resp *acp.RequestError) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		var msg struct {
			Method string            `json:"method"`
			Params json.RawMessage   `json:"params"`
			Result json.RawMessage   `json:"result"`
			Error  *acp.RequestError `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		switch {
		case msg.Method == acp.ClientMethodSessionUpdate:
			notes = append(notes, msg.Params)
		case msg.Error != nil || msg.Result != nil:
			return notes, msg.Result, msg.Error
		default:
			t.Fatalf("%s: unexpected line %s", path, line)
		}
	}
	t.Fatalf("%s: no response line", path)
	return nil, nil, nil
}
