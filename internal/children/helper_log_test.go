package children

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// A server that runs subsessions beside their sessions says in its log why
// one took a VM of its own. A server that runs none says nothing.
func TestTheLogSaysWhyASubsessionTookAVMOfItsOwn(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"on", "the parent's VM has no room: it holds 4 of 4 helpers"},
		{"off", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedLog{}
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			h := newHarness(t)
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
			h.runs.ownVM = tc.reason
			child := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
			h.settle()
			var line string
			for l := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(l, "subsession takes a VM of its own") {
					line = l
				}
			}
			if tc.reason == "" {
				if line != "" {
					t.Fatalf("a server that runs no subsession beside its session logged %q", line)
				}
				return
			}
			for _, want := range []string{"level=INFO", "run=" + child.RunID, "session=" + string(a.ID), `reason="` + tc.reason + `"`} {
				if !strings.Contains(line, want) {
					t.Errorf("log line %q lacks %s", line, want)
				}
			}
		})
	}
}
