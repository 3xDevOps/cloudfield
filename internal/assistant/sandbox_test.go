package assistant

import (
	"encoding/json"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func TestAssistantSessionCarriesTheSandboxRules(t *testing.T) {
	w := newIdleWorld(t)
	options := map[string]any{"tools": []string{}, "settingSources": []string{"project"}}
	w.host.launch = &scheduler.AssistantLaunch{Argv: []string{"acpmock"}, Mode: "auto", ClaudeOptions: options}
	var mu sync.Mutex
	sent := map[string]string{}
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method != acp.AgentMethodSessionNew && method != acp.AgentMethodSessionResume && method != acp.AgentMethodSessionLoad {
			return
		}
		var p struct {
			Meta struct {
				ClaudeCode struct {
					Options json.RawMessage `json:"options"`
				} `json:"claudeCode"`
			} `json:"_meta"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		sent[method] = string(p.Meta.ClaudeCode.Options)
		mu.Unlock()
	}
	w.start()
	// A restarted server opens the stored conversation again.
	w.crash()
	w.start()
	mu.Lock()
	defer mu.Unlock()
	if len(sent) < 2 {
		t.Fatalf("sessions opened: %v; want a new one and the conversation opened again", sent)
	}
	for method, got := range sent {
		if got != `{"settingSources":["project"],"tools":[]}` {
			t.Errorf("%s _meta.claudeCode.options = %s, want the launch's options", method, got)
		}
	}
}
