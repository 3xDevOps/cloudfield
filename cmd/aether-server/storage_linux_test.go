package main

import (
	"flag"
	"io"
	"maps"
	"strings"
	"testing"
)

func TestStorageInstallFlagsDoNotReachServe(t *testing.T) {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	for _, name := range []string{"data-storage", "data-file-size-gib", "start", "session-runtime"} {
		fs.String(name, "", "")
	}
	if err := fs.Parse([]string{"--data-storage", "file", "--data-file-size-gib", "80", "--start=true", "--session-runtime", "vm"}); err != nil {
		t.Fatal(err)
	}
	if values := installValues(fs); !maps.Equal(values, map[string]string{"session-runtime": "vm"}) {
		t.Fatalf("install would persist %v", values)
	}
}

func TestStorageRefusesInvalidInstallation(t *testing.T) {
	for _, args := range [][]string{
		{"--data-storage", "file"},
		{"--session-runtime", "vm", "--config", "/tmp/other", "--data-storage", "auto"},
		{"--session-runtime", "vm", "--data-storage", "/dev/sdb", "--data-file-size-gib", "64"},
		{"--session-runtime", "vm", "--data-storage", "file", "--data-file-size-gib", "-1"},
		{"--session-runtime", "vm", "--data-storage", "file", "extra"},
	} {
		if err := install(args); err == nil || !strings.Contains(err.Error(), "need") && !strings.Contains(err.Error(), "unexpected argument") {
			t.Errorf("install %q: %v", args, err)
		}
	}
	if err := prepareServerStorage(t.Context(), io.Discard, t.TempDir(), vmInstall{storage: "disk"}); err == nil {
		t.Fatal("accepted ambiguous disk choice")
	}
}
