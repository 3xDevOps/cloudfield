package protocol

import (
	"strings"
	"testing"
)

func TestPeerSuggestionExactParams(t *testing.T) {
	const list = `{"workspace_id":"ws-shop"}`
	const resolve = `{"workspace_id":"ws-shop","id":"mem-a","expected_version":2,"action":"share"}`
	for _, raw := range []string{
		`{}`, `null`, `[]`, `{"workspace_id":null}`, `{"workspace_id":" "}`,
		`{"WORKSPACE_ID":"ws-shop"}`, `{"workspace_id":"ws-shop","workspace_id":"ws-shop"}`,
		`{"workspace_id":"ws-shop","member_id":"member-a"}`, list + list,
		"{\"workspace_id\":\"\xff\"}", `{"workspace_id":"ws-\ud800"}`,
	} {
		if _, ok := DecodePeerSuggestion(MethodAssistantMemoryPeerSuggestions, []byte(raw)); ok {
			t.Error("expected only the workspace")
		}
	}
	if _, ok := DecodePeerSuggestion(MethodAssistantMemoryPeerSuggestions, []byte(resolve)); ok {
		t.Error("list takes only the workspace")
	}
	for _, raw := range []string{
		list, resolve + list,
		strings.Replace(resolve, "mem-a", "", 1),
		strings.Replace(resolve, "expected_version", "Expected_version", 1),
		strings.Replace(resolve, "2", "0", 1),
		strings.Replace(resolve, "2", "-1", 1),
		strings.Replace(resolve, "2", `"2"`, 1),
		strings.Replace(resolve, "share", "other", 1),
		strings.Replace(resolve, `"share"`, `"share","action":"dismiss"`, 1),
		strings.Replace(resolve, `"share"`, `"share","device":"dev-a"`, 1),
	} {
		if _, ok := DecodePeerSuggestion(MethodAssistantMemoryPeerResolveSuggestion, []byte(raw)); ok {
			t.Error("expected a versioned choice")
		}
	}
}
