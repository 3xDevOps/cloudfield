package assistant

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestMyMemoryWriteReachesOnlyTheMembersOwnMemory: assistant.my_memory.write
// names no member, and a path in the workspace's shared team/ notes is
// refused, so the write reaches only its own member's memory.
func TestMyMemoryWriteReachesOnlyTheMembersOwnMemory(t *testing.T) {
	var fields []string
	params := reflect.TypeFor[protocol.AssistantMyMemoryWriteParams]()
	for i := range params.NumField() {
		fields = append(fields, params.Field(i).Tag.Get("json"))
	}
	if want := []string{"path", "kind", "body", "reason,omitempty"}; !slices.Equal(fields, want) {
		t.Fatalf("assistant.my_memory.write params = %v, want %v", fields, want)
	}
	for _, path := range []string{"team/notes.md", "rules/x.md", "decisions/x.md", "log/x.md", "../other/x.md"} {
		if _, err := writable(path, false); err == nil {
			t.Errorf("writable(%q) = nil, want refused", path)
		}
	}
	if _, err := writable("lessons/x.md", false); err != nil {
		t.Errorf("writable(lessons/x.md) = %v", err)
	}
}
