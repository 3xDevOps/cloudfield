package home

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// heldUnder lists the paths of this process's descriptors under any of
// roots, leaving out O_PATH ones, which send no FLUSH when closed. A
// directory's descriptor is listed too: its flags in fdinfo do not tell it
// from a file's.
func heldUnder(roots []string) ([]string, error) {
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil, err
	}
	var held []string
	for _, fd := range fds {
		var p string
		var info []byte
		var flags int
		p, err = os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(roots, func(r string) bool { return p == r || strings.HasPrefix(p, r+"/") }) {
			continue
		}
		info, err = os.ReadFile(filepath.Join("/proc/self/fdinfo", fd.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if flags, err = fdFlags(string(info)); err != nil {
			return nil, err
		}
		if flags&unix.O_PATH == 0 {
			held = append(held, p)
		}
	}
	return held, nil
}

func fdFlags(info string) (int, error) {
	for line := range strings.Lines(info) {
		if v, ok := strings.CutPrefix(line, "flags:"); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 8, 64)
			return int(n), err
		}
	}
	return 0, errors.New("fdinfo has no flags line")
}

func TestHeldUnderNamesWhatSendsAFlush(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, d := range []string{root, outside} {
		if err := os.WriteFile(filepath.Join(d, "a.txt"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	open := func(p string, flags int) {
		fd, err := unix.Open(p, flags|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(fd) })
	}
	open(filepath.Join(outside, "a.txt"), unix.O_RDWR)
	open(filepath.Join(root, "a.txt"), unix.O_PATH)
	open(root, unix.O_PATH)
	if held, err := heldUnder([]string{root}); err != nil || len(held) != 0 {
		t.Fatalf("with only O_PATH descriptors and a file outside open, heldUnder = %q, %v; want none", held, err)
	}
	open(filepath.Join(root, "a.txt"), unix.O_RDONLY)
	open(root, unix.O_RDONLY|unix.O_DIRECTORY)
	held, err := heldUnder([]string{root})
	if want := []string{root, filepath.Join(root, "a.txt")}; err != nil || !slices.Equal(slices.Sorted(slices.Values(held)), want) {
		t.Errorf("heldUnder = %q, %v; want %q", held, err, want)
	}
}
