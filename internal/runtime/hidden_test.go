package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerHiddenPathsAreUpperPlaceholders(t *testing.T) {
	dir := t.TempDir()
	home, overlay := filepath.Join(dir, "home"), filepath.Join(dir, "overlay")
	for _, d := range []string{filepath.Join(home, ".config", "gh"), filepath.Join(home, ".ssh"), filepath.Join(overlay, "upper", ".ssh"), filepath.Join(overlay, "work"), filepath.Join(dir, "outside")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(home, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	lower := map[string]string{".config/gh/hosts.yml": "made-up login\n", ".git-credentials": "made-up\n", ".ssh/id_ed25519": "made-up key\n"}
	for name, data := range lower {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// What an earlier sandbox left in upper: a symlink out of the overlay
	// where a directory leads, and a file where a hidden path is.
	if err := os.Symlink(filepath.Join(dir, "outside"), filepath.Join(overlay, "upper", ".config")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlay, "upper", ".ssh", "id_ed25519"), []byte("left by the session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := Mount{HostPath: home, ContainerPath: "/root", Overlay: overlay, Hidden: ".config/gh/hosts.yml\n.git-credentials\n.ssh/id_ed25519"}
	if err := validateHidden(m, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteHidden(m); err != nil {
		t.Fatal(err)
	}
	for _, h := range m.HiddenPaths() {
		p := filepath.Join(overlay, "upper", h)
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("%s: %v", h, err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o444 {
			t.Errorf("%s in upper is %v, want a regular file 0444", h, info.Mode())
		}
		if data, _ := os.ReadFile(p); string(data) != HiddenPlaceholder {
			t.Errorf("%s in upper reads %q", h, data)
		}
	}
	if info, err := os.Lstat(filepath.Join(overlay, "upper", ".config")); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("upper .config = %v, %v; want a directory 0700 like the lower one", info, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "outside")); len(entries) != 0 {
		t.Errorf("the symlink's target got %v", entries)
	}
	for name, data := range lower {
		if got, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(got) != data {
			t.Errorf("lower %s = %q, %v; want it unchanged", name, got, err)
		}
	}
	if err := WriteHidden(m); err != nil {
		t.Fatalf("a second start: %v", err)
	}
}

// A start that hides nothing after one that hid paths removes that start's
// placeholders, and keeps what the session wrote at a hidden path since.
func TestUnconfinedStartShowsTheHiddenFilesAgain(t *testing.T) {
	dir := t.TempDir()
	home, overlay := filepath.Join(dir, "home"), filepath.Join(dir, "overlay")
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(overlay, "upper"), filepath.Join(overlay, "work")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{".git-credentials": "made-up\n", ".netrc": "made-up\n", ".ssh/id_ed25519": "made-up key\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	confined := Mount{HostPath: home, ContainerPath: "/root", Overlay: overlay, Hidden: ".git-credentials\n.netrc\n.ssh"}
	if err := WriteHidden(confined); err != nil {
		t.Fatal(err)
	}
	// The session replaced one placeholder with a file of its own.
	netrc := filepath.Join(overlay, "upper", ".netrc")
	if err := os.Remove(netrc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(netrc, []byte("written by the session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteHidden(Mount{HostPath: home, ContainerPath: "/root", Overlay: overlay}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".git-credentials", ".ssh"} {
		if _, err := os.Lstat(filepath.Join(overlay, "upper", rel)); !os.IsNotExist(err) {
			t.Errorf("%s is still in upper: %v", rel, err)
		}
	}
	if data, err := os.ReadFile(netrc); err != nil || string(data) != "written by the session\n" {
		t.Errorf("the session's .netrc = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(overlay, hiddenRecord)); !os.IsNotExist(err) {
		t.Errorf("the record of hidden paths stays: %v", err)
	}
}

func TestHiddenNeedsACleanPathUnderAnOverlay(t *testing.T) {
	for _, m := range []Mount{
		{HostPath: "/h", Hidden: ".git-credentials"},
		{HostPath: "/h", Overlay: "/o", Hidden: "../x"},
		{HostPath: "/h", Overlay: "/o", Hidden: "/etc/passwd"},
		{HostPath: "/h", Overlay: "/o", Hidden: ".config//gh/hosts.yml"},
		{HostPath: "/h", Overlay: "/o", Hidden: ".netrc\n\n.git-credentials"},
	} {
		if err := validateHidden(m, false); err == nil || !strings.Contains(err.Error(), "hidden") {
			t.Errorf("validateHidden(%v) = %v, want a refusal", m.Hidden, err)
		}
	}
}
