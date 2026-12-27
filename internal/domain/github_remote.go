package domain

import "regexp"

var githubRemote = regexp.MustCompile(`^(?:https://(?:[^@/]+@)?github\.com/|(?:ssh://)?git@github\.com[:/])([^/]+/[^/]+?)(?:\.git)?/?$`)

// GitHubRemoteRepository is the owner/name of a github.com remote URL, empty
// for any other URL.
func GitHubRemoteRepository(url string) string {
	if m := githubRemote.FindStringSubmatch(url); m != nil {
		return m[1]
	}
	return ""
}
