package acphost

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// The files of a turn are recorded beside its prompt, and not once the agent
// may have changed them.
func TestTurnFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool bool
		want string
	}{{"recorded before a tool call", false, "tree"}, {"a tool call comes first", true, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			var s *Session
			working, stopped := make(chan struct{}), make(chan struct{})
			m := newMockAgent(t, loadFixture(t, "claude"))
			m.onPrompt = func(m *mockAgent, _ promptCall) (any, *acp.RequestError) {
				if tc.tool {
					m.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Write", "status": "pending"})
					<-stopped
				}
				close(working)
				for !tc.tool && len(ofKind(items(t, s), KindFiles)) == 0 {
					continue
				}
				return map[string]any{"stopReason": "end_turn"}, nil
			}
			s, rec := startMock(t, m, Config{Files: func(ctx context.Context) string {
				if tc.tool {
					<-ctx.Done()
					close(stopped)
				} else {
					<-working
				}
				return "tree"
			}})
			if _, err := s.Prompt(t.Context(), textPrompt("go"), false, nil); err != nil {
				t.Fatal(err)
			}
			rec.waitIdle(t)
			got, err := FilesAt(s.Log(), ofKind(items(t, s), KindTurnStart)[0].Seq)
			if err != nil || got != tc.want {
				t.Fatalf("the turn's files are %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}
