package memstore

import (
	"strings"
	"testing"
	"time"
)

func TestMemoryRenderParseRoundTrip(t *testing.T) {
	t.Parallel()
	e := Entry{
		ID: "mem-0000000001", Kind: KindProcedure, Slug: "release", WorkspaceID: "ws-shop", Share: ShareMine, State: StateActive,
		WrittenBy: ByAssistant, SourceKind: SourceMessage, SourceRef: "msg-1", Trust: LevelOwn, Reason: "said in chat",
		ReasonBy: ByAssistant, SaidAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), UntilEvent: &UntilEvent{Kind: UntilSessionEnded, RunID: "run-1"},
		Version: 3, Body: "Tag the release.\n\n---\n\nThen promote.\n",
	}
	h, body, err := Parse(Render(e))
	if err != nil {
		t.Fatal(err)
	}
	if h != HeaderOf(e) || body != e.Body {
		t.Fatalf("Parse(Render(e)) = %+v, %q; want %+v, %q", h, body, HeaderOf(e), e.Body)
	}
	if !strings.Contains(h.Reason, "(the Assistant's summary)") || h.Scope != "workspace:ws-shop" || h.Until != "session_ended:run-1" {
		t.Fatalf("header = %+v", h)
	}
}

func TestMemoryParseRefuses(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"unknown key":     "---\nid: mem-1\nowner: member-b\n---\nbody",
		"no closing":      "---\nid: mem-1\nbody",
		"no opening":      "id: mem-1\n---\nbody",
		"body over 8 KiB": "---\nid: mem-1\n---\n" + strings.Repeat("a", MaxBody+1),
	} {
		if _, _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestMemoryParseEmptyHeader(t *testing.T) {
	t.Parallel()
	h, body, err := Parse([]byte("---\n---\nroll back first\n"))
	if err != nil || h != (Header{}) || body != "roll back first\n" {
		t.Fatalf("Parse = %+v, %q, %v", h, body, err)
	}
}
