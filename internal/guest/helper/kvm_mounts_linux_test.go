//go:build kvm

package helper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// TestKVMCheckHomeBinds binds a home and a login file from a stand-in for
// the file service's root, as the helper does at boot, then breaks the
// login's mount each way a session would otherwise sign in with the home's
// own file.
func TestKVMCheckHomeBinds(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	cases := []struct {
		name  string
		state bool
		after func(t *testing.T, home, root string)
		want  string
	}{
		{"both mounted", false, func(*testing.T, string, string) {}, ""},
		{"login never mounted", false, func(t *testing.T, home, _ string) {
			unmount(t, filepath.Join(home, ".claude/.credentials.json"))
		}, "is not a mount point"},
		{"directory above covered", false, func(t *testing.T, home, _ string) {
			dir := filepath.Join(home, ".claude")
			mount(t, "tmpfs", dir, "tmpfs", 0)
			writeFile(t, filepath.Join(dir, ".credentials.json"), "home's own")
		}, "another mount covers it"},
		{"login covered at its target", false, func(t *testing.T, home, root string) {
			mount(t, filepath.Join(root, "0", "other"), filepath.Join(home, ".claude/.credentials.json"), "", unix.MS_BIND)
		}, "another mount covers it"},
		{"covered by a later state mount", true, func(t *testing.T, home, _ string) {
			mount(t, "tmpfs", filepath.Join(home, ".claude"), "tmpfs", 0)
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Private, as the guest's root is (enterRoot): under shared
			// propagation a bind over a mount point is copied to its peers and
			// what the target shows depends on the host's mount tree.
			dir := t.TempDir()
			mount(t, "tmpfs", dir, "tmpfs", 0)
			if err := unix.Mount("", dir, "", unix.MS_PRIVATE|unix.MS_REC, ""); err != nil {
				t.Fatal(err)
			}
			root, home := filepath.Join(dir, "root"), filepath.Join(dir, "home")
			writeFile(t, filepath.Join(root, "0", ".claude/.credentials.json"), "home's own")
			writeFile(t, filepath.Join(root, "0", "other"), "other")
			writeFile(t, filepath.Join(root, "1"), "added login")
			mounts := []guest.Mount{
				{Volume: guest.VolumeHome, Source: "0", Target: home},
				{Volume: guest.VolumeHome, Source: "1", Target: filepath.Join(home, ".claude/.credentials.json")},
			}
			for _, m := range mounts {
				if err := os.MkdirAll(home, 0o755); err != nil {
					t.Fatal(err)
				}
				mount(t, filepath.Join(root, m.Source), m.Target, "", unix.MS_BIND)
			}
			if c.state {
				mounts = append(mounts, guest.Mount{Volume: guest.VolumeState, Source: "claude", Target: filepath.Join(home, ".claude")})
			}
			c.after(t, home, root)
			err := checkHomeBinds(root, "/proc/self/mountinfo", mounts)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("checkHomeBinds = %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("checkHomeBinds = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

func mount(t *testing.T, source, target, fstype string, flags uintptr) {
	t.Helper()
	if err := unix.Mount(source, target, fstype, flags, ""); err != nil {
		t.Fatalf("mount %s at %s: %v", source, target, err)
	}
	t.Cleanup(func() { _ = unix.Unmount(target, unix.MNT_DETACH) })
}

func unmount(t *testing.T, target string) {
	t.Helper()
	if err := unix.Unmount(target, 0); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
