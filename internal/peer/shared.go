package peer

import "time"

// Quote is a whole source text, with the same attribution in owner
// previews and answers.
type Quote struct {
	ID         string    `json:"id"`
	Version    string    `json:"version"`
	Body       string    `json:"body"`
	SourceKind string    `json:"source_kind"`
	WrittenBy  string    `json:"written_by"`
	UpdatedAt  time.Time `json:"updated_at"`
	Trust      string    `json:"trust"`
}
