//go:build kvm

package scheduler

import (
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestKVMCarriedHomeMountedAsDockerMountsIt mounts a carried home as Docker
// does, an overlay over its empty lower layer with each listed path bound
// over it, and reads it: it holds only the listed paths, its copy of the
// member's instructions and its install cannot be written, and a socket
// another session holds open in the member home cannot be reached through
// it.
func TestKVMCarriedHomeMountedAsDockerMountsIt(t *testing.T) {
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	for _, rel := range socketPlaces {
		if err = os.Remove(filepath.Join(h, rel)); err != nil {
			t.Fatal(err)
		}
	}
	short, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	n := 0
	at := func(dir, name string) string {
		n++
		link := filepath.Join(short, string(rune('a'+n)))
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(link, name)
	}
	for _, rel := range socketPlaces {
		l, err := net.Listen("unix", at(filepath.Join(h, path.Dir(rel)), path.Base(rel)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	writeHomeFile(t, h, ".claude/CLAUDE.md", "Be brief.\n")
	writeHomeFile(t, h, ".claude/rules/tabs.md", "Use tabs.\n")
	plan := carriedClaudePlan(t, e)

	merged := filepath.Join(t.TempDir(), "merged")
	if err := os.MkdirAll(merged, 0o755); err != nil {
		t.Fatal(err)
	}
	homeMount := plan.Mounts[0]
	options := "lowerdir=" + homeMount.HostPath + ",upperdir=" + filepath.Join(homeMount.Overlay, "upper") + ",workdir=" + filepath.Join(homeMount.Overlay, "work")
	if err := unix.Mount("overlay", merged, "overlay", unix.MS_NOSUID|unix.MS_NODEV, options); err != nil {
		t.Fatalf("mount the home overlay: %v", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(merged, unix.MNT_DETACH) })
	for _, m := range plan.Mounts[1:] {
		rel, ok := strings.CutPrefix(m.ContainerPath, plan.Home+"/")
		if !ok {
			continue
		}
		source := filepath.Join(m.HostPath, m.Subpath)
		target := filepath.Join(merged, rel)
		info, err := os.Stat(source)
		if err != nil {
			t.Fatal(err)
		}
		if info.IsDir() {
			err = os.MkdirAll(target, 0o755)
		} else if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
			err = os.WriteFile(target, nil, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
			t.Fatalf("bind %s at %s: %v", source, target, err)
		}
		t.Cleanup(func() { _ = unix.Unmount(target, unix.MNT_DETACH) })
		if m.ReadOnly {
			if err := unix.Mount("", target, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
				t.Fatalf("make %s read-only: %v", target, err)
			}
		}
	}
	v := homeView{files: map[string]string{}, links: map[string]string{}}.add(t, ".", merged)
	for _, s := range forgeStores {
		if found := v.shows(s.canary); len(found) > 0 {
			t.Errorf("%s: the mounted home shows %s at %v", s.name, s.canary, found)
		}
	}
	if len(v.sockets) > 0 {
		t.Errorf("the mounted home holds sockets %v", v.sockets)
	}
	if v.files[agentLogin] != agentLoginContent {
		t.Errorf("agent login = %q", v.files[agentLogin])
	}
	for rel, content := range map[string]string{".claude/CLAUDE.md": "Be brief.\n", ".claude/rules/tabs.md": "Use tabs.\n"} {
		if v.files[rel] != content {
			t.Errorf("~/%s = %q, want %q", rel, v.files[rel], content)
		}
		if err := os.WriteFile(filepath.Join(merged, rel), []byte("changed\n"), 0o644); err == nil {
			t.Errorf("~/%s of the mounted home is writable", rel)
		}
	}
	if err := os.WriteFile(filepath.Join(merged, claudeVersion), []byte("changed\n"), 0o755); err == nil {
		t.Errorf("the install at ~/%s of the mounted home is writable", claudeVersion)
	}
	for _, rel := range socketPlaces {
		if c, err := net.Dial("unix", at(filepath.Join(merged, path.Dir(rel)), path.Base(rel))); err == nil {
			_ = c.Close()
			t.Errorf("the mounted carried home reaches the socket at ~/%s", rel)
		}
	}
}
