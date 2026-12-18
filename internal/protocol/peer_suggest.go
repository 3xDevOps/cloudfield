package protocol

import (
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	FeatureAssistantMemoryPeerSuggestion       = "assistant-memory-peer-suggestion"
	MethodAssistantMemoryPeerSuggestions       = "assistant.memory.peer_suggestions"
	MethodAssistantMemoryPeerResolveSuggestion = "assistant.memory.peer_resolve_suggestion"
)

type PeerSuggestion struct {
	Workspace domain.WorkspaceID `json:"workspace_id"`
	Topic     string             `json:"topic"`
	Quote     PeerPreviewQuote   `json:"quote"`
}

type PeerSuggestionsResult struct {
	Suggestions []PeerSuggestion `json:"suggestions"`
}

type PeerSuggestionParams struct {
	Workspace       domain.WorkspaceID `json:"workspace_id"`
	ID              string             `json:"id,omitempty"`
	ExpectedVersion int                `json:"expected_version,omitempty"`
	Action          string             `json:"action,omitempty"`
}

func DecodePeerSuggestion(method string, raw json.RawMessage) (PeerSuggestionParams, bool) {
	var p PeerSuggestionParams
	var fields map[string]json.RawMessage
	if len(raw) > 8192 || !ConnectionObject(raw) || json.Unmarshal(raw, &fields) != nil ||
		json.Unmarshal(fields["workspace_id"], &p.Workspace) != nil || !validID(string(p.Workspace), 256) {
		return PeerSuggestionParams{}, false
	}
	if method == MethodAssistantMemoryPeerSuggestions && len(fields) == 1 {
		return p, true
	}
	if method != MethodAssistantMemoryPeerResolveSuggestion || len(fields) != 4 ||
		json.Unmarshal(fields["id"], &p.ID) != nil || !validID(p.ID, 256) ||
		json.Unmarshal(fields["expected_version"], &p.ExpectedVersion) != nil || p.ExpectedVersion < 1 ||
		json.Unmarshal(fields["action"], &p.Action) != nil || p.Action != "share" && p.Action != "dismiss" {
		return PeerSuggestionParams{}, false
	}
	return p, true
}
