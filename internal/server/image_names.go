package server

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// UseReleaseImageNames points DefaultStandardImage and DefaultBrowserImage at
// the cloudfield-* repositories when this build's signed release manifest
// lists both session images under those names, each at the digest of its
// cloudfield-* twin. A release without them, such as every one before the
// cloudfield-* names were published, keeps the cloudfield-* names, as does a
// build that is not a release. An error leaves the cloudfield-* names, which
// every release publishes.
func UseReleaseImageNames(ctx context.Context, baseURL string) error {
	tag := releaseImageTag(version.Version)
	if tag == "latest" || tag != version.Version {
		return nil
	}
	m, err := selfupdate.FetchManifestFrom(ctx, baseURL, tag)
	if err != nil {
		return fmt.Errorf("server: read the %s release manifest to name its session images: %w", tag, err)
	}
	if !publishesCloudfieldImages(m) {
		return nil
	}
	DefaultStandardImage = cloudfieldStandardImageRepo + ":" + tag
	DefaultBrowserImage = defaultBrowserImage(version.Version, cloudfieldBrowserImageRepo)
	releaseImageAliases = []runtime.ImageAlias{
		{Name: DefaultStandardImage, Legacy: standardImageRepo + ":" + tag, Digest: m.Images["cloudfield-standard"]},
		{Name: DefaultBrowserImage, Legacy: browserImageRepo + ":" + tag, Digest: m.Images["cloudfield-browser"]},
	}
	return nil
}

// releaseImageAliases are the two names of this release's session images
// that UseReleaseImageNames found in its signed manifest; none otherwise.
var releaseImageAliases []runtime.ImageAlias

// imageAliases are the release aliases of the images cfg runs; a pinned
// image has none.
func imageAliases(cfg Config) []runtime.ImageAlias {
	var aliases []runtime.ImageAlias
	for _, a := range releaseImageAliases {
		if a.Name == cfg.StandardImage || a.Name == cfg.BrowserImage {
			aliases = append(aliases, a)
		}
	}
	return aliases
}

func publishesCloudfieldImages(m selfupdate.Manifest) bool {
	for _, name := range selfupdate.CloudfieldImageNames {
		digest := m.Images[name]
		if !selfupdate.ValidImageDigest(digest) || digest != m.Images["cloudfield-"+name[len("cloudfield-"):]] {
			return false
		}
	}
	return true
}
