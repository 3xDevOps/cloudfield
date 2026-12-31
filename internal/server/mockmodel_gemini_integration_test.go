//go:build integration

package server

import (
	"encoding/json"
	"net/http"
)

// gemini answers the Gemini API's generateContent, as one SSE event when
// stream is set. Gemini CLI asks for side answers, such as who speaks next,
// without streaming.
func (m *mockModel) gemini(w http.ResponseWriter, body []byte, stream bool) {
	var req struct {
		Contents []struct {
			Role  string            `json:"role"`
			Parts []json.RawMessage `json:"parts"`
		} `json:"contents"`
		Tools []struct {
			FunctionDeclarations []struct {
				Name string `json:"name"`
			} `json:"functionDeclarations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var after []json.RawMessage
	var segments []segment
	for _, content := range req.Contents {
		if content.Role == "model" {
			after = nil
		}
		for _, part := range content.Parts {
			if content.Role != "model" {
				after = append(after, part)
			}
			segments = append(segments, segment{user: content.Role == "user", text: string(part)})
		}
	}
	last, _ := json.Marshal(after)
	var tools []string
	for _, tool := range req.Tools {
		for _, f := range tool.FunctionDeclarations {
			tools = append(tools, f.Name)
		}
	}
	rep := m.reply(tools, m.record(body, last, tools), string(last), nil, segments)
	part := map[string]any{"text": rep.text}
	if rep.tool != "" {
		part = map[string]any{"functionCall": map[string]any{"id": m.callID("call_mock"), "name": rep.tool, "args": rep.args}}
	}
	answer, _ := json.Marshal(map[string]any{
		"candidates":    []any{map[string]any{"index": 0, "finishReason": "STOP", "content": map[string]any{"role": "model", "parts": []any{part}}}},
		"usageMetadata": map[string]int{"promptTokenCount": rep.usage, "candidatesTokenCount": 5, "totalTokenCount": rep.usage + 5},
	})
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write(append(append([]byte("data: "), answer...), "\n\n"...))
}
