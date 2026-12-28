package webgate

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A memory push carrying 4 MiB of Markdown with a line break every 64
// bytes reaches the server; a body over member.import's cap does not.
func TestMemoryPushAPIFitsTheLargestFolder(t *testing.T) {
	var calls atomic.Int32
	backend := &importTestBackend{call: func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
		calls.Add(1)
		return nil, nil
	}}
	server := importTestServer(t, backend, time.Second, time.Minute)
	content, err := json.Marshal(strings.Repeat(strings.Repeat("a", 63)+"\n", protocol.MemoryPushMaxBytes/64))
	if err != nil {
		t.Fatal(err)
	}
	largest := `{"files":[{"path":"context/a.md","content":` + string(content) + `}],"dry_run":true}`
	if status := importTestPost(t, server, protocol.MethodMemoryPush, largest); status != http.StatusOK {
		t.Fatalf("a 4 MiB folder = %d", status)
	}
	over := `{"files":[{"path":"context/a.md","content":"` + strings.Repeat("a", maxMemberImportRequestBody) + `"}]}`
	if status := importTestPost(t, server, protocol.MethodMemoryPush, over); status != http.StatusBadRequest {
		t.Fatalf("a body over the cap = %d, want 400", status)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want only the 4 MiB folder", n)
	}
}
