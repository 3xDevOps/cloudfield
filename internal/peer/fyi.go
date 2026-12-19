package peer

import "github.com/3xDevOps/cloudfield/internal/domain"

type FYI struct {
	Workspace   domain.WorkspaceID
	Topic, Note string
}
