package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A session command or server start must not add links beside the binaries.
func TestServerDoesNotLinkBinaries(t *testing.T) {
	if argv := os.Getenv("CLOUDFIELD_SERVER_TEST_ARGV"); argv != "" {
		os.Args = strings.Split(argv, "\x1f")
		main()
		return
	}
	run := func(t *testing.T, dir string, argv ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "cloudfield-server"), "-test.run=^TestServerDoesNotLinkBinaries$")
		cmd.Env = append(os.Environ(), "INVOCATION_ID=0123456789abcdef", "HOME="+t.TempDir(),
			"CLOUDFIELD_SERVER_TEST_ARGV="+strings.Join(argv, "\x1f"))
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		t.Logf("%v: %v\n%s", argv, err, out)
	}
	install := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		self, err := os.Open(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = self.Close() }()
		f, err := os.OpenFile(filepath.Join(dir, "cloudfield-server"), os.O_CREATE|os.O_WRONLY, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(f, self); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "cloudfield"), []byte("the cli"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := func(dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("binary directory = %v, %v", entries, err)
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				t.Fatalf("unexpected binary link %s", entry.Name())
			}
		}
	}

	dir := install(t)
	for _, argv := range [][]string{
		{"/usr/local/bin/sudo"},
		{"/usr/local/bin/cloudfield-internal", "--help"},
		{"cloudfield-server", "dev-exec"},
		{"cloudfield-server", "acp-keeper"},
		{"cloudfield-server", "guest"},
		{"cloudfield-server", "vm-monitor"},
		{"cloudfield-server", "mcp", "-h"},
	} {
		run(t, dir, argv...)
		check(dir)
	}

	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "cloudfield-server", "serve", "--data-dir", notADir)
	check(dir)
}
