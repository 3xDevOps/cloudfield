//go:build kvm

package scheduler

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestCarryMountedHomeHasNoForgeCredential mounts a confined home as each
// runtime does and reads every file in it. Docker: the home is the lower
// layer of an overlay whose upper layer holds the placeholders. VM: the
// host's file service serves the home read-only over FUSE and the guest's
// overlay lies over it.
func TestCarryMountedHomeHasNoForgeCredential(t *testing.T) {
	check := func(t *testing.T, merged string) {
		v := walkDir(t, merged)
		for _, s := range forgeStores {
			if at := v.shows(s.canary); len(at) > 0 {
				t.Errorf("%s: the view shows %s at %v", s.name, s.canary, at)
			}
		}
		if len(v.sockets) > 0 {
			t.Errorf("the view holds sockets %v", v.sockets)
		}
		if v.files[agentLogin] != agentLoginContent || v.files["notes.txt"] != "kept\n" {
			t.Errorf("agent login %q, notes %q", v.files[agentLogin], v.files["notes.txt"])
		}
	}
	canaryHome := func(t *testing.T) (string, []string) {
		h := filepath.Join(t.TempDir(), "home")
		writeCanaryHome(t, h)
		hidden, err := carry.HiddenHomePaths(h, "", []string{agentLogin})
		if err != nil {
			t.Fatal(err)
		}
		return h, hidden
	}

	t.Run("docker", func(t *testing.T) {
		h, hidden := canaryHome(t)
		dir := t.TempDir()
		overlay, merged := filepath.Join(dir, "overlay"), filepath.Join(dir, "merged")
		for _, d := range []string{filepath.Join(overlay, "upper"), filepath.Join(overlay, "work"), merged} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := runtime.WriteHidden(runtime.Mount{HostPath: h, ContainerPath: "/root", Overlay: overlay, Hidden: strings.Join(hidden, "\n")}); err != nil {
			t.Fatal(err)
		}
		options := "lowerdir=" + h + ",upperdir=" + filepath.Join(overlay, "upper") + ",workdir=" + filepath.Join(overlay, "work")
		if err := unix.Mount("overlay", merged, "overlay", unix.MS_NOSUID|unix.MS_NODEV, options); err != nil {
			t.Fatalf("mount the home overlay: %v", err)
		}
		t.Cleanup(func() { _ = unix.Unmount(merged, unix.MNT_DETACH) })
		check(t, merged)
		// A placeholder the session deletes leaves a whiteout, not the
		// lower file.
		for _, s := range forgeStores {
			if err := os.Remove(filepath.Join(merged, s.rel)); err != nil {
				t.Fatalf("%s: remove the placeholder: %v", s.name, err)
			}
			if _, err := os.Lstat(filepath.Join(merged, s.rel)); !os.IsNotExist(err) {
				t.Errorf("%s: %s after removing the placeholder: %v", s.name, s.rel, err)
			}
		}
	})

	t.Run("vm", func(t *testing.T) {
		h, hidden := canaryHome(t)
		dir := t.TempDir()
		mnt, socket, merged := filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock"), filepath.Join(dir, "merged")
		upper, work := filepath.Join(dir, "disk/upper"), filepath.Join(dir, "disk/work")
		for _, d := range []string{mnt, merged, upper, work} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		l, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			_ = home.Serve(l, home.Config{Shares: []home.Share{{Source: h, ReadOnly: true, Hidden: hidden}}}, home.Reserve{MinFree: -1}, "")
		}()
		if err := home.Mount(mnt, func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}, nil); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
		options := "lowerdir=" + filepath.Join(mnt, "0") + ",upperdir=" + upper + ",workdir=" + work
		if err := unix.Mount("overlay", merged, "overlay", unix.MS_NOSUID|unix.MS_NODEV, options); err != nil {
			t.Fatalf("mount the home overlay: %v", err)
		}
		t.Cleanup(func() { _ = unix.Unmount(merged, unix.MNT_DETACH) })
		check(t, merged)
	})
}
