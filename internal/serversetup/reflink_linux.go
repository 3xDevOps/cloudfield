package serversetup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// CheckReflink reports a data directory session VMs cannot keep their
// memory files in: it clones a file in dataDir/vm, where they go, and asks
// which filesystem holds it. Only XFS made with reflink=1 passes. A woken
// VM's memory is mapped from its memory file and the next save starts from
// a clone of it; without clones every save writes all of the guest's
// memory. Before the server made dataDir/vm, the check runs in the nearest
// directory above it that exists.
func CheckReflink(dataDir string) error {
	dir := filepath.Join(dataDir, "vm")
	const need = "session VMs need the data directory on XFS with reflink"
	const fix = "use XFS with reflink=1 for a new server. Stop if the directory contains data (docs/server-admin.md#make-the-data-disk)"
	for {
		if _, err := os.Stat(dir); err == nil || dir == filepath.Dir(dir) {
			break
		}
		dir = filepath.Dir(dir)
	}
	var files [2]*os.File
	for i := range files {
		f, err := os.CreateTemp(dir, ".reflink-check.*")
		if err != nil {
			return fmt.Errorf("%s: %w", need, err)
		}
		defer func() { _ = errors.Join(f.Close(), os.Remove(f.Name())) }()
		files[i] = f
	}
	if _, err := files[0].Write(make([]byte, 4096)); err != nil {
		return fmt.Errorf("%s: %w", need, err)
	}
	if err := unix.IoctlFileClone(int(files[1].Fd()), int(files[0].Fd())); err != nil {
		return fmt.Errorf("%s: clone a file in %s: %w; %s", need, dir, err, fix)
	}
	out, err := exec.Command("stat", "--file-system", "--format=%T", dir).Output()
	if err != nil {
		return fmt.Errorf("%s: name the filesystem of %s: %w", need, dir, err)
	}
	if name := strings.TrimSpace(string(out)); name != "xfs" {
		return fmt.Errorf("%s: %s is on %s, which is not supported; %s", need, dir, name, fix)
	}
	return nil
}
