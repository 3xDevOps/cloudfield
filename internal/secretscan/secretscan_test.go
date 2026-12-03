package secretscan

import (
	"sync"
	"testing"
)

const genericSecretSample = "QmFzZTY0c2VjcmV0LWFldGhlci10ZXN0LTQy"

func TestScanDetectsGenericSecret(t *testing.T) {
	hits := Scan("settings.json", []byte("token="+genericSecretSample))
	if len(hits) == 0 {
		t.Fatal("expected gitleaks finding")
	}
	if hits[0].Path != "settings.json" || hits[0].Location == "" || hits[0].Kind == "" {
		t.Fatalf("finding = %+v", hits[0])
	}
}

// gitleaks loads its default config through a package-global Viper, so
// the two detectors must not load it at the same time. Run with -race.
func TestBothDetectorsStartTogether(t *testing.T) {
	detectorOnce, markedOnce = sync.Once{}, sync.Once{}
	var wg sync.WaitGroup
	for _, scan := range []func(string, []byte) []Finding{Scan, ScanIgnoringAllow} {
		wg.Go(func() { scan("", []byte("token="+genericSecretSample)) })
	}
	wg.Wait()
	if len(ScanIgnoringAllow("", []byte("token="+genericSecretSample+" # gitleaks:allow"))) == 0 || len(Scan("", []byte("token="+genericSecretSample+" # gitleaks:allow"))) != 0 {
		t.Fatal("the marker is ignored by the wrong detector")
	}
}

func TestScanPassesPlainContent(t *testing.T) {
	if hits := Scan("Dockerfile", []byte("FROM ubuntu:24.04\nRUN apt-get update\n")); len(hits) != 0 {
		t.Fatalf("unexpected findings: %+v", hits)
	}
}
