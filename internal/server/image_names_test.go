package server

import "testing"

func TestDefaultSessionImages(t *testing.T) {
	if got := standardImageRepo + ":" + releaseImageTag("v1.4.0"); got != "ghcr.io/cloudfield-ai/cloudfield-standard:v1.4.0" {
		t.Fatalf("standard image = %s", got)
	}
	for build, want := range map[string]string{
		"v1.4.0":            "ghcr.io/cloudfield-ai/cloudfield-browser:v1.4.0",
		"dev":               "cloudfield/browser:test",
		"v1.4.0-2-gabc1234": "cloudfield/browser:test",
		"v1.4.0-dirty":      "cloudfield/browser:test",
	} {
		if got := defaultBrowserImage(build); got != want {
			t.Errorf("browser image for %s = %s, want %s", build, got, want)
		}
	}
}
