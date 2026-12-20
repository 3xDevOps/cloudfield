// Package hostproc reads this host's processes from /proc and the cgroup v2
// tree. Every function takes the root of /proc, so tests can point it at a
// fake tree.
package hostproc

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Cgroup returns the cgroup v2 path of pid from its "0::<path>" line.
func Cgroup(proc string, pid int) (string, error) {
	f, err := os.Open(filepath.Join(proc, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if path, ok := strings.CutPrefix(sc.Text(), "0::"); ok {
			return path, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read cgroup of pid %d: %w", pid, err)
	}
	return "", fmt.Errorf("pid %d has no cgroup v2 entry: %w", pid, fs.ErrNotExist)
}
