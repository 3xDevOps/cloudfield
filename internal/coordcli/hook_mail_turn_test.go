package coordcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

type mailTurnMarks struct {
	mu     sync.Mutex
	marked []domain.RunID
	undone int
}

func (m *mailTurnMarks) mark(run domain.RunID) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.marked = append(m.marked, run)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.undone++
	}
}

func (m *mailTurnMarks) want(t *testing.T, run domain.RunID, n int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.marked) != n || m.undone != 0 {
		t.Fatalf("mail turn marks %v, %d undone; want %d for %s", m.marked, m.undone, n, run)
	}
	for _, got := range m.marked {
		if got != run {
			t.Fatalf("mail turn marked %s; want %s", got, run)
		}
	}
}

// Every native hook family's wake for mail marks the turn it starts as the
// mail's, once, and a wait that wakes nothing marks none.
func TestHookWakeMarksTheMailTurn(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		var marks mailTurnMarks
		service, _, socket, run := hookRunMarking(t, nil, false, marks.mark)
		done := startClaudeWaiter(t.Context(), socket, `{"hook_event_name":"Stop","stop_hook_active":true}`)
		waitClaimed(t, run)
		marks.want(t, run, 0)
		sendHookMail(t, service, run, "wake-mail")
		if result := waitClaudeWaiter(t, done, 5*time.Second); result.code != claudeWakeExit || result.err != nil {
			t.Fatalf("wake = %d, %v; want exit %d", result.code, result.err, claudeWakeExit)
		}
		marks.want(t, run, 1)
	})
	// Each input is the one its plugin or extension sends on its first wait;
	// OpenCode's v1 and v2 plugins send the same.
	for _, tc := range []struct{ name, harness, input string }{
		{"opencode", "opencode", `{"seen_message_ids":[],"wait_seconds":0}`},
		{"pi", "pi", `{"seen_message_ids":[],"wait_seconds":0}`},
		{"omp", "omp", `{"seen_message_ids":[],"wait_seconds":0}`},
		{"generic", "generic", `{"wait_seconds":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wake := func(socket string) hookWakeResult {
				t.Helper()
				var out bytes.Buffer
				code, err := Run(t.Context(), []string{"hook", tc.harness, "wake"}, Config{Socket: socket, In: strings.NewReader(tc.input), Out: &out})
				var result hookWakeResult
				if code != ExitOK || err != nil || json.Unmarshal(out.Bytes(), &result) != nil {
					t.Fatalf("wake = %d, %v, %q", code, err, out.String())
				}
				return result
			}
			var quiet mailTurnMarks
			_, _, socket, run := hookRunMarking(t, nil, false, quiet.mark)
			if wake(socket).WakeAdmitted {
				t.Fatal("a wait with no mail woke the agent")
			}
			quiet.want(t, run, 0)

			var marks mailTurnMarks
			_, _, socket, run = hookRunMarking(t, nil, true, marks.mark)
			if !wake(socket).WakeAdmitted {
				t.Fatal("unread mail did not wake the agent")
			}
			marks.want(t, run, 1)
		})
	}
}
