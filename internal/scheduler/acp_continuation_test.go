package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
)

func TestPromptSeqSkipsAStoredItemWithNoMessage(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "run.items.jsonl")
	stored := `{"seq":1,"kind":"turn_start"}
{"seq":2,"kind":"message","message":{"role":"user","message_id":"a","text":"go on"}}
{"seq":3,"kind":"message"}
`
	if err := os.WriteFile(path, []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := acphost.OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	if got := promptSeq(log, "go on"); got != 2 {
		t.Fatalf("promptSeq = %d, want 2", got)
	}
}
