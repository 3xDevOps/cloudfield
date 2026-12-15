package carry

import (
	"net/url"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// GitHost is the name a confined sandbox reaches its repositories by. The
// egress proxy serves it itself; no resolver knows it.
const GitHost = "git.cloudfield.internal"

// OriginURL is the origin a confined sandbox's checkout of ws points at.
func OriginURL(ws domain.WorkspaceID) string {
	return "http://" + GitHost + "/" + string(ws) + ".git"
}

// forgeHosts are the forge's hosts whatever a workspace's origin is.
var forgeHosts = []string{"github.com", "*.github.com"}

// ForgeHosts is the forge set of a confined sandbox: github.com, its
// subdomains, and the host of each of its workspaces' origins.
func ForgeHosts(wss []*domain.Workspace) []string {
	hosts := slices.Clone(forgeHosts)
	for _, ws := range wss {
		if ws == nil {
			continue
		}
		if host := OriginHost(ws.Origin); host != "" && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// OriginHost is the host name of a git remote URL, lowercase without a
// trailing dot, or "" when origin names none.
func OriginHost(origin string) string {
	var host string
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil {
			return ""
		}
		host = u.Hostname()
	} else if authority, _, ok := strings.Cut(origin, ":"); ok {
		_, host, _ = strings.Cut(authority, "@")
		if host == "" {
			host = authority
		}
		if strings.ContainsAny(host, "/\\") {
			return ""
		}
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}
