package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPeerPreviewNamesOneVersion(t *testing.T) {
	const valid = `{"workspace_id":"ws-a","id":"mem-a","expected_version":4}`
	want := PeerPreviewParams{WorkspaceID: "ws-a", ID: "mem-a", ExpectedVersion: 4}
	if p, ok := DecodePeerPreview([]byte(valid)); !ok || p != want {
		t.Fatalf("params = %+v, %v", p, ok)
	}
	for _, raw := range []string{
		"", "null", "[]", "{}", valid + valid,
		`{"member_id":"mem-b",` + valid[1:], `{"to_member":"mem-b",` + valid[1:],
		`{"id":"mem-b",` + valid[1:], `{"workspace_id":"ws-b",` + valid[1:],
		strings.Replace(valid, `"id"`, `"ID"`, 1),
		strings.Replace(valid, "ws-a", "", 1), strings.Replace(valid, "mem-a", " ", 1),
		strings.Replace(valid, "mem-a", "\xff", 1), strings.Replace(valid, "ws-a", `ws-\u0000`, 1),
		strings.Replace(valid, "4", "0", 1), strings.Replace(valid, "4", "-1", 1),
		strings.Replace(valid, "4", "null", 1), strings.Replace(valid, "4", "1.5", 1),
	} {
		if _, ok := DecodePeerPreview([]byte(raw)); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestPeerPreviewQuoteFields(t *testing.T) {
	q := &PeerPreviewQuote{ID: "mem-a", Version: 4, Body: "one\ntwo", SourceKind: "session", WrittenBy: "assistant", UpdatedAt: time.Unix(0, 0).UTC()}
	raw, err := json.Marshal(PeerPreviewResult{Quote: q})
	if err != nil || string(raw) != `{"quote":{"id":"mem-a","version":4,"body":"one\ntwo","source_kind":"session","written_by":"assistant","updated_at":"1970-01-01T00:00:00Z"}}` {
		t.Fatalf("preview = %s, %v", raw, err)
	}
}
