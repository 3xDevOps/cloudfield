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
	read := func(vars map[string]string) func(string) string {
		return func(name string) string { return envname.Get(envOf(vars), name) }
	}
	want, err := parseOptions(nil, read(legacy))
	if err != nil {
		t.Fatalf("legacy file: %v", err)
	}
	if want.github == nil || want.dataDir != "/var/lib/aether-edge" || want.proxyListen != "127.0.0.1:8443" {
		t.Fatalf("legacy file read as %+v", want)
	}
	got, err := parseOptions(nil, read(renamed))
	if err != nil {
		t.Fatalf("renamed file: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("new names read as %+v, old names as %+v", got, want)
	}
}

// The packaged examples name each setting as CLOUDFIELD_EDGE_*. Only the
// Compose image digest, which the updater reads and writes under its old
// name, keeps AETHER_EDGE_.
func TestPackagedExamplesNameSettingsAsCloudfield(t *testing.T) {
	old := regexp.MustCompile(`\bAETHER_EDGE_[A-Z][A-Z_]*[A-Z]\b`)
	for _, file := range []string{
		"aether-edge.env.example", "aether-edge-update.env.example", "compose.yaml", "compose.relay.yaml",
	} {
		raw, err := os.ReadFile("../../packaging/edge/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range old.FindAllString(string(raw), -1) {
			if name != "AETHER_EDGE_DIGEST" {
				t.Errorf("%s names %s; write %s", file, name, envname.New(name))
			}
		}
	}
}
