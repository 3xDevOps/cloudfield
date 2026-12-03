// Package secretscan wraps the gitleaks default detector so both server
// packages and client-shared validators can reject credential-shaped
// content with one deny vocabulary. It must stay free of server-only
// imports.
package secretscan

import (
	"fmt"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/zricethezav/gitleaks/v8/detect"
)

// Finding is one secret-scanner hit in a scanned file.
type Finding struct {
	Path     string
	Location string
	Kind     string
}

var (
	detectorOnce sync.Once
	detector     *detect.Detector
	detectorErr  error

	markedOnce     sync.Once
	markedDetector *detect.Detector
	markedErr      error
)

func secretDetector() (*detect.Detector, error) {
	detectorOnce.Do(func() {
		detector, detectorErr = detect.NewDetectorDefaultConfig()
	})
	return detector, detectorErr
}

// ignoringAllowDetector reuses the default detector's config: gitleaks
// loads it through a package-global Viper that two loads would race on.
func ignoringAllowDetector() (*detect.Detector, error) {
	markedOnce.Do(func() {
		var d *detect.Detector
		if d, markedErr = secretDetector(); markedErr == nil {
			markedDetector = detect.NewDetector(d.Config)
			markedDetector.IgnoreGitleaksAllow = true
		}
	})
	return markedDetector, markedErr
}

// Version is the gitleaks release this binary was built with, without its
// leading v; empty when the build records none.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/zricethezav/gitleaks/v8" {
				return strings.TrimPrefix(dep.Version, "v")
			}
		}
	}
	return ""
}

// Scan runs the established gitleaks detector over one file.
func Scan(rel string, content []byte) []Finding {
	d, err := secretDetector()
	return scan(d, err, rel, content)
}

// ScanIgnoringAllow is Scan for text written by someone else, in which a
// gitleaks:allow marker does not hide a finding on its line.
func ScanIgnoringAllow(rel string, content []byte) []Finding {
	d, err := ignoringAllowDetector()
	return scan(d, err, rel, content)
}

func scan(d *detect.Detector, err error, rel string, content []byte) []Finding {
	if err != nil {
		return []Finding{{Path: rel, Location: "0:0", Kind: "scanner unavailable"}}
	}
	// detect.Fragment is deprecated in favour of sources.Fragment, but Detect
	// only accepts the former until gitleaks v9, and DetectString drops the
	// file path that the path-based rules need.
	hits := d.Detect(detect.Fragment{ //nolint:staticcheck // SA1019: no v8 alternative carries FilePath
		Raw:      string(content),
		Bytes:    content,
		FilePath: rel,
	})
	out := make([]Finding, 0, len(hits))
	for _, h := range hits {
		kind := h.RuleID
		if kind == "" {
			kind = h.Description
		}
		out = append(out, Finding{
			Path:     rel,
			Location: fmt.Sprintf("%d:%d", h.StartLine, h.StartColumn),
			Kind:     kind,
		})
	}
	return out
}
