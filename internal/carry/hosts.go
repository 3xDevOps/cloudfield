package carry

import (
	"net/url"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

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

// GitHubRepository is the owner/name of the github.com repository origin
// names over https, as given, and whether it names one. Every carried
// decision, check and forge call reads a workspace's repository with it.
func GitHubRepository(origin string) (string, bool) {
	origin = domain.NormalizeOrigin(strings.TrimSpace(origin))
	rest, ok := strings.CutPrefix(origin, "https://")
	if !ok {
		return "", false
	}
	host, path, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	if _, h, found := strings.Cut(host, "@"); found {
		host = h
	}
	if !strings.EqualFold(strings.TrimSuffix(host, ":443"), "github.com") {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if !github.ValidFullName(name) {
		return "", false
	}
	return name, true
}
