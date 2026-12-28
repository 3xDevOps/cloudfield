package main

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/envname"
)

// testdata/legacy-edge.env holds the settings of an edge configured before
// CLOUDFIELD_EDGE_ names existed. An update must start it exactly as the
// same file written with the new names does.
func TestLegacyEnvFileStartsTheSame(t *testing.T) {
	raw, err := os.ReadFile("testdata/legacy-edge.env")
	if err != nil {
		t.Fatal(err)
	}
	legacy, renamed := map[string]string{}, map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		name, value, _ := strings.Cut(line, "=")
		legacy[name], renamed[envname.New(name)] = value, value
	}
	want, err := parseOptions(nil, envOf(legacy))
	if err != nil {
		t.Fatalf("legacy file: %v", err)
	}
	if want.github == nil || want.dataDir != "/var/lib/cloudfield-edge" || want.proxyListen != "127.0.0.1:8443" {
		t.Fatalf("legacy file read as %+v", want)
	}
	got, err := parseOptions(nil, envOf(renamed))
	if err != nil {
		t.Fatalf("renamed file: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("new names read as %+v, old names as %+v", got, want)
	}
}

// The packaged examples name each setting as CLOUDFIELD_EDGE_*. Only the
// Compose image digest, which the updater reads and writes under its old
// name, keeps CLOUDFIELD_EDGE_.
func TestPackagedExamplesNameSettingsAsCloudfield(t *testing.T) {
	old := regexp.MustCompile(`\bCLOUDFIELD_EDGE_[A-Z][A-Z_]*[A-Z]\b`)
	for _, file := range []string{
		"cloudfield-edge.env.example", "cloudfield-edge-update.env.example", "compose.yaml", "compose.relay.yaml",
	} {
		raw, err := os.ReadFile("../../packaging/edge/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range old.FindAllString(string(raw), -1) {
			if name != "CLOUDFIELD_EDGE_DIGEST" {
				t.Errorf("%s names %s; write %s", file, name, envname.New(name))
			}
		}
	}
}
