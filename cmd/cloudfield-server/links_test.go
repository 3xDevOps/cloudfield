package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlyServeUnderSystemdLinks runs this binary, installed as
// cloudfield-server beside an cloudfield, under systemd's INVOCATION_ID in every
// mode a session runs it in: none creates a link. `serve` does once its
// data directory passed the start guard, even when the start fails later,
// which is what a release that an older updater installed relies on to
// complete the layout at its first start.
func TestOnlyServeUnderSystemdLinks(t *testing.T) {
	if argv := os.Getenv("CLOUDFIELD_SERVER_TEST_ARGV"); argv != "" {
		os.Args = strings.Split(argv, "\x1f")
		main()
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("as root, serve would link the host's own systemd unit")
	}
	run := func(t *testing.T, dir string, argv ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "cloudfield-server"), "-test.run=^TestOnlyServeUnderSystemdLinks$")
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
	links := func(dir string) []string {
		cloudfield, _ := filepath.Glob(filepath.Join(dir, "cloudfield*"))
		cfd, _ := filepath.Glob(filepath.Join(dir, "cfd*"))
		return append(cloudfield, cfd...)
	}

	dir := install(t)
	for _, argv := range [][]string{
		{"/usr/local/bin/sudo"},
		{"/usr/local/bin/cloudfield-internal", "--help"},
		{"/usr/local/bin/cloudfield-internal", "--help"},
		{"cloudfield-server", "dev-exec"},
		{"cloudfield-server", "acp-keeper"},
		{"cloudfield-server", "guest"},
		{"cloudfield-server", "vm-monitor"},
		{"cloudfield-server", "mcp", "-h"},
	} {
		run(t, dir, argv...)
		if got := links(dir); len(got) != 0 {
			t.Fatalf("%v created %v", argv, got)
		}
	}

	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "cloudfield-server", "serve", "--data-dir", notADir)
	for link, target := range map[string]string{"cloudfield": "cloudfield", "cloudfield-server": "cloudfield-server", "cfd": "cloudfield", "cfd-server": "cloudfield-server"} {
		if got, err := os.Readlink(filepath.Join(dir, link)); err != nil || got != target {
			t.Fatalf("after serve under systemd, %s -> %q, %v; want %s", link, got, err, target)
		}
	}
}
