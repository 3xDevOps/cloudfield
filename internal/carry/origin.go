package carry

import "github.com/cloudfield-ai/cloudfield/internal/domain"

// GitHost is the reserved host a confined sandbox reaches the git endpoint
// at; the egress proxy serves it itself.
const GitHost = domain.CarriedGitHost

// OriginURL is the origin of a confined sandbox's checkout of ws.
func OriginURL(ws domain.WorkspaceID) string {
	return "http://" + GitHost + "/" + string(ws) + ".git"
}

// Origin is the origin a checkout of ws gets in a sandbox: the endpoint
// when the sandbox is confined, the workspace's own otherwise.
func Origin(ws *domain.Workspace, confined bool) string {
	if confined {
		return OriginURL(ws.ID)
	}
	return ws.Origin
}
