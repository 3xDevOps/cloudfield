package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestPackagedExamplesNameSettingsAsCloudfield(t *testing.T) {
	setting := regexp.MustCompile(`\b[A-Z]+_EDGE_[A-Z0-9_]+\b`)
	for _, file := range []string{
		"cloudfield-edge.env.example", "cloudfield-edge-update.env.example", "compose.yaml", "compose.relay.yaml",
	} {
		raw, err := os.ReadFile("../../packaging/edge/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range setting.FindAllString(string(raw), -1) {
			if !strings.HasPrefix(name, "CLOUDFIELD_EDGE_") {
				t.Errorf("%s names %s, want a CLOUDFIELD_EDGE_ setting", file, name)
			}
		}
	}
}
