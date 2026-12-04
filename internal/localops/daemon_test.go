package localops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/syncd"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

func TestDaemonInstallAndStatus(t *testing.T) {
	testhome.Isolate(t)

	installed, unitPath, err := DaemonStatus()
	if err != nil {
		t.Fatalf("DaemonStatus before install: %v", err)
	}
	if installed {
		t.Fatalf("fresh home reports installed at %s", unitPath)
	}
	if unitPath == "" {
		t.Fatal("DaemonStatus returned no unit path")
	}

	keyPath := filepath.Join(t.TempDir(), "aether_ed25519")
	path, note, err := InstallDaemon(syncd.Config{Server: "host:2222", RepoPath: t.TempDir(), KeyPath: keyPath})
	if err != nil {
		t.Fatalf("InstallDaemon: %v", err)
	}
	if path != unitPath {
		t.Fatalf("install path %s != status path %s", path, unitPath)
	}
	if !strings.Contains(note, "activate it with: ") {
		t.Fatalf("note = %q", note)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// systemd joins argv with spaces, launchd wraps each arg in XML, and
	// the Scheduled Task puts them in <Arguments>; the server address
	// appears verbatim in all three.
	if !strings.Contains(string(body), "host:2222") {
		t.Fatalf("unit content lacks the server address: %q", body)
	}
	// The daemon dials with the linked key, not the default one.
	if !strings.Contains(string(body), keyPath) {
		t.Fatalf("unit content lacks the key path %s: %q", keyPath, body)
	}

	installed, unitPath2, err := DaemonStatus()
	if err != nil {
		t.Fatalf("DaemonStatus after install: %v", err)
	}
	if !installed || unitPath2 != path {
		t.Fatalf("status after install = %v %s", installed, unitPath2)
	}
}

func TestInstallDaemonRunsTheCloudfieldOnPathElseAether(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a per-user Windows install has no symlinks")
	}
	testhome.Isolate(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(exe, filepath.Join(dir, "aether")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, name := range []string{"aether", "cloudfield"} {
		if name == "cloudfield" {
			if err := os.Symlink("aether", filepath.Join(dir, "cloudfield")); err != nil {
				t.Fatal(err)
			}
		}
		path, _, err := InstallDaemon(syncd.Config{Server: "host:2222", RepoPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, name); !strings.Contains(string(body), want+"<") && !strings.Contains(string(body), want+" ") {
			t.Fatalf("with %s on PATH the unit does not run %s:\n%s", name, want, body)
		}
	}
}

func TestInstallDaemonRequiresServer(t *testing.T) {
	if _, _, err := InstallDaemon(syncd.Config{RepoPath: "."}); err == nil {
		t.Fatal("InstallDaemon accepted an empty server")
	}
}
