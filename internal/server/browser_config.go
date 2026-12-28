package server

import "github.com/3xDevOps/cloudfield/internal/version"

const (
	browserImageRepo           = "ghcr.io/3xdevops/cloudfield-browser"
	cloudfieldBrowserImageRepo = "ghcr.io/3xdevops/cloudfield-browser"
)

// DefaultBrowserImage follows the binary's release, never a mutable latest
// alias. Untagged source builds use the image built by make browser-image;
// operators can select a published version or digest with --browser-image.
var DefaultBrowserImage = defaultBrowserImage(version.Version, browserImageRepo)

func defaultBrowserImage(buildVersion, repo string) string {
	tag := releaseImageTag(buildVersion)
	if tag == "latest" || tag != buildVersion {
		return "cloudfield/browser:test"
	}
	return repo + ":" + buildVersion
}
