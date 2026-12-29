package home

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The walk answers each path as openat2 does: the same file, or the same
// error, inside and outside the directory.
func TestTheWalkOpensWhatOpenat2Opens(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	root := filepath.Join(top, "root")
	for _, dir := range []string{"a/b/c", "other"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"root/a/b/file", "root/top", "outside"} {
		if err := os.WriteFile(filepath.Join(top, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"a/up": "../top", "a/b/deep": "c/../file", "dir": "a/b", "dirslash": "a/b/", "chain": "dir/deep", "self": "self", "dot": ".",
		"out": "../outside", "a/out": "../../outside", "abs": filepath.Join(top, "outside"), "absin": filepath.Join(root, "top"),
		"dangling": "nowhere", "through": "a/../../root/top", "back": "other/../a/b/file",
	}
	for link, target := range links {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	paths := []string{"a", "a/b", "a/b/file", "a/b/c", "top", "top/x", "missing", "a/missing/x", "..", "../outside", "a/../top", "a/../..", "a/../../outside", "."}
	for link := range links {
		paths = append(paths, link, link+"/file", link+"/c")
	}
	kernel := func(rel string, flags int, noSymlinks bool) (int, error) {
		resolve := uint64(unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS)
		if noSymlinks {
			resolve |= unix.RESOLVE_NO_SYMLINKS
		}
		return unix.Openat2(fd, rel, &unix.OpenHow{Flags: uint64(unix.O_PATH | unix.O_CLOEXEC | flags), Resolve: resolve})
	}
	if probe, probeErr := kernel("a", 0, false); errors.Is(probeErr, unix.ENOSYS) {
		t.Skip("this kernel, or what confines this test, has no openat2 to compare with")
	} else if probeErr == nil {
		_ = unix.Close(probe)
	}
	opened := 0
	for _, rel := range paths {
		for _, flags := range []int{0, unix.O_DIRECTORY} {
			for _, noSymlinks := range []bool{false, true} {
				want, wantErr := kernel(rel, flags, noSymlinks)
				got, gotErr := walkBeneath(fd, rel, flags, noSymlinks)
				if !errors.Is(gotErr, wantErr) {
					t.Errorf("%q, directory %v, no symlinks %v: %v; openat2 answers %v", rel, flags != 0, noSymlinks, gotErr, wantErr)
				}
				if wantErr == nil && gotErr == nil {
					opened++
					var a, b unix.Stat_t
					if err := errors.Join(unix.Fstat(want, &a), unix.Fstat(got, &b)); err != nil || a.Dev != b.Dev || a.Ino != b.Ino {
						t.Errorf("%q: the walk opened inode %d, openat2 inode %d, %v", rel, b.Ino, a.Ino, err)
					}
				}
				for _, f := range []int{want, got} {
					if f >= 0 {
						_ = unix.Close(f)
					}
				}
			}
		}
	}
	if opened < 20 {
		t.Fatalf("only %d paths were opened by both: %s", opened, strings.Join(paths, " "))
	}
}
