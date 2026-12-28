package acphost

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestImageBytesNeverReachTheItemLog: a tool call's picture, as typed
// content and inside its rawOutput in the shapes adapters send, leaves no
// image bytes in the items the log stores; rawOutput keeps each picture's decoded byte count.
func TestImageBytesNeverReachTheItemLog(t *testing.T) {
	picture := []byte(strings.Repeat("picture bytes ", 40)[:559])
	data := base64.StdEncoding.EncodeToString(picture)
	var items []Item
	p := newProjector(func(it Item) { items = append(items, it) }, func() {}, func(string, string) {})
	p.update("", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"call-1","title":"cloudfield_view_capture","kind":"other","status":"pending","rawInput":{"action":"show"}}`))
	update, err := json.Marshal(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "image", "data": data, "mimeType": "image/png"}}},
		"rawOutput": []any{
			map[string]any{"type": "text", "text": "capture 1"},
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": data, "media_type": "image/png"}},
			map[string]any{"content": []any{map[string]any{"type": "image", "data": data, "mimeType": "image/png"}}},
			map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + data},
		}})
	if err != nil {
		t.Fatal(err)
	}
	p.update("", update)
	stored, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), data[:64]) {
		t.Fatalf("the item log holds the picture: %s", stored)
	}
	if !strings.Contains(string(stored), "capture 1") || strings.Count(string(stored), fmt.Sprintf(`"data":%d`, len(picture))) != 2 ||
		!strings.Contains(string(stored), fmt.Sprintf(`"image_url":%d`, len(picture))) {
		t.Fatalf("the item log lost the call's text or its pictures' byte counts: %s", stored)
	}
}
