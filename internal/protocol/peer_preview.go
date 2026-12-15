package protocol

import (
	"bytes"
	"encoding/json"
	"time"
	"unicode/utf8"
)

const (
	MethodAssistantMemoryPeerPreview  = "assistant.memory.peer_preview"
	FeatureAssistantTeam              = "assistant-team"
	FeatureAssistantMemoryPeerPreview = "assistant-memory-peer-preview"
)

type PeerPreviewParams struct {
	WorkspaceID     string `json:"workspace_id"`
	ID              string `json:"id"`
	ExpectedVersion int    `json:"expected_version"`
}

// DecodePeerPreview accepts the three fields once each, with their exact spelling.
func DecodePeerPreview(raw []byte) (PeerPreviewParams, bool) {
	var p PeerPreviewParams
	if len(raw) > 8192 || !utf8.Valid(raw) || !json.Valid(raw) {
		return p, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return p, false
	}
	fields := map[string]any{"workspace_id": &p.WorkspaceID, "id": &p.ID, "expected_version": &p.ExpectedVersion}
	for d.More() {
		tok, _ := d.Token()
		key, ok := tok.(string)
		if !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return PeerPreviewParams{}, false
		}
		delete(fields, key)
	}
	return p, validID(p.WorkspaceID, 256) && validID(p.ID, 256) && p.ExpectedVersion > 0
}

type PeerPreviewQuote struct {
	ID         string    `json:"id"`
	Version    int       `json:"version"`
	Body       string    `json:"body"`
	SourceKind string    `json:"source_kind"`
	WrittenBy  string    `json:"written_by"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type PeerPreviewResult struct {
	Quote *PeerPreviewQuote `json:"quote,omitempty"`
}
