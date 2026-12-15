package peer

import "github.com/3xDevOps/cloudfield/internal/domain"

// Suggestion is the note owner's preview for future lookups.
type Suggestion struct {
	Workspace domain.WorkspaceID
	Topic     string
	Quote     Quote
}
