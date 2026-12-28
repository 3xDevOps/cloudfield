package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/selfupdate/releasetest"
	"github.com/3xDevOps/cloudfield/internal/version"
)

func digestOf(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func TestUseReleaseImageNamesFollowsTheSignedManifest(t *testing.T) {
	oldOnly := map[string]string{"cloudfield-browser": digestOf("b"), "cloudfield-edge": digestOf("e"), "cloudfield-standard": digestOf("5")}
	both := map[string]string{"cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5")}
	for name, images := range map[string]map[string]string{
		"both names":      {"cloudfield-browser": digestOf("b"), "cloudfield-edge": digestOf("e"), "cloudfield-standard": digestOf("5"), "cloudfield-browser": both["cloudfield-browser"], "cloudfield-standard": both["cloudfield-standard"]},
		"old names only":  oldOnly,
		"no images":       nil,
		"one new name":    {"cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5"), "cloudfield-standard": digestOf("5")},
		"another digest":  {"cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5"), "cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("c")},
		"a malformed one": {"cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5"), "cloudfield-browser": "latest", "cloudfield-standard": digestOf("5")},
	} {
		t.Run(name, func(t *testing.T) {
			defer restoreImageDefaults()()
			version.Version = "v1.4.0"
			DefaultStandardImage = standardImageRepo + ":v1.4.0"
			DefaultBrowserImage = defaultBrowserImage("v1.4.0", browserImageRepo)
			host := releasetest.Serve(t, "v1.4.0", map[string][]byte{"cloudfield-server-linux-amd64": []byte("server")})
			host.SetImages(images)
			if err := UseReleaseImageNames(t.Context(), host.URL); err != nil {
				t.Fatal(err)
			}
			wantStandard, wantBrowser := standardImageRepo+":v1.4.0", browserImageRepo+":v1.4.0"
			if name == "both names" {
				wantStandard, wantBrowser = cloudfieldStandardImageRepo+":v1.4.0", cloudfieldBrowserImageRepo+":v1.4.0"
			}
			if DefaultStandardImage != wantStandard || DefaultBrowserImage != wantBrowser {
				t.Fatalf("images = %s, %s; want %s, %s", DefaultStandardImage, DefaultBrowserImage, wantStandard, wantBrowser)
			}
			var wantAliases []runtime.ImageAlias
			if name == "both names" {
				wantAliases = []runtime.ImageAlias{
					{Name: wantStandard, Legacy: standardImageRepo + ":v1.4.0", Digest: digestOf("5")},
					{Name: wantBrowser, Legacy: browserImageRepo + ":v1.4.0", Digest: digestOf("b")},
				}
			}
			if !slices.Equal(releaseImageAliases, wantAliases) {
				t.Fatalf("aliases = %v, want %v", releaseImageAliases, wantAliases)
			}
		})
	}
}

func TestUseReleaseImageNamesKeepsTheOldNamesWithoutAManifest(t *testing.T) {
	defer restoreImageDefaults()()
	version.Version = "v1.4.0"
	DefaultStandardImage = standardImageRepo + ":v1.4.0"
	host := releasetest.Serve(t, "v1.4.0", map[string][]byte{"cloudfield-server-linux-amd64": []byte("server")})
	host.Unsign()
	if err := UseReleaseImageNames(t.Context(), host.URL); err == nil {
		t.Fatal("an unsigned release was read without an error")
	}
	if DefaultStandardImage != standardImageRepo+":v1.4.0" {
		t.Fatalf("standard image = %s", DefaultStandardImage)
	}
}

func TestUseReleaseImageNamesLeavesADevelopmentBuildAlone(t *testing.T) {
	for _, build := range []string{"dev", "v1.4.0-2-gabc1234", "v1.4.0-dirty"} {
		t.Run(build, func(t *testing.T) {
			defer restoreImageDefaults()()
			version.Version = build
			before := standardImageRepo + ":" + releaseImageTag(build)
			DefaultStandardImage = before
			host := releasetest.Serve(t, "v1.4.0", map[string][]byte{"cloudfield-server-linux-amd64": []byte("server")})
			host.SetImages(map[string]string{"cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5"), "cloudfield-browser": digestOf("b"), "cloudfield-standard": digestOf("5")})
			if err := UseReleaseImageNames(t.Context(), host.URL); err != nil {
				t.Fatal(err)
			}
			if DefaultStandardImage != before {
				t.Fatalf("a development build changed its image to %s", DefaultStandardImage)
			}
		})
	}
}

// A pinned image has no alias, even one named like a release image.
func TestImageAliasesLeavePinnedImagesAlone(t *testing.T) {
	defer restoreImageDefaults()()
	standard := runtime.ImageAlias{Name: cloudfieldStandardImageRepo + ":v1.4.0", Legacy: standardImageRepo + ":v1.4.0", Digest: digestOf("5")}
	browser := runtime.ImageAlias{Name: cloudfieldBrowserImageRepo + ":v1.4.0", Legacy: browserImageRepo + ":v1.4.0", Digest: digestOf("b")}
	releaseImageAliases = []runtime.ImageAlias{standard, browser}
	for _, c := range []struct {
		standard, browser string
		want              []runtime.ImageAlias
	}{
		{standard.Name, browser.Name, []runtime.ImageAlias{standard, browser}},
		{"registry.example/x/cloudfield-standard:prod", browser.Name, []runtime.ImageAlias{browser}},
		{standard.Name, "registry.example/x/cloudfield-browser:prod", []runtime.ImageAlias{standard}},
		{cloudfieldStandardImageRepo + ":v1.3.0", cloudfieldBrowserImageRepo + ":v1.3.0", nil},
	} {
		if got := imageAliases(Config{StandardImage: c.standard, BrowserImage: c.browser}); !slices.Equal(got, c.want) {
			t.Errorf("imageAliases(%s, %s) = %v, want %v", c.standard, c.browser, got, c.want)
		}
	}
}

func restoreImageDefaults() func() {
	v, s, b, a := version.Version, DefaultStandardImage, DefaultBrowserImage, releaseImageAliases
	return func() { version.Version, DefaultStandardImage, DefaultBrowserImage, releaseImageAliases = v, s, b, a }
}
