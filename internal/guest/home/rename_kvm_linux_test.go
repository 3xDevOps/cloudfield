//go:build kvm

package home

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A reader opens a file another process in the same VM keeps replacing by
// write and rename, and never gets ENOENT or part of a file: an open that
// finds the name's old node answers ESTALE, so the kernel walks the path
// again. The kernel retries once, so a second rename inside that open still
// returns ESTALE, allowed below 1% of reads. It needs no VM, only root for
// the FUSE mount, so it runs in make test-kvm.
func TestKVMReaderOpensAFileReplacedInTheSameMount(t *testing.T) {
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() { _ = Serve(l, Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1}) }()
	err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	target := filepath.Join(mnt, "0", "state.json")
	version := fmt.Sprintf("version %06d %s\n", 0, strings.Repeat("x", 4000))
	if err = os.WriteFile(target, []byte(version), 0o644); err != nil {
		t.Fatal(err)
	}

	// The writer is a shell, as an agent's tools are other programs: the Go
	// runtime's preemption signals interrupt a Go writer's own calls (#1509).
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	writer := exec.CommandContext(ctx, "sh", "-c", `x=$(printf '%4000s' | tr ' ' x); i=1
while printf 'version %06d %s\n' "$i" "$x" >"$1.tmp" && mv -f "$1.tmp" "$1"; do i=$((i + 1)); sleep 0.003; done
exit 1`, "sh", target)
	var stderr strings.Builder
	writer.Stderr = &stderr
	if err = writer.Start(); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- writer.Wait() }()
	reads, stale, bad, seen := 0, 0, map[string]int{}, map[string]bool{}
	for ctx.Err() == nil {
		reads++
		data, readErr := os.ReadFile(target)
		switch {
		case errors.Is(readErr, unix.ESTALE):
			stale++
		case readErr != nil:
			bad[errors.Unwrap(readErr).Error()]++
		case len(data) != len(version) || !strings.HasPrefix(string(data), "version "):
			bad[fmt.Sprintf("a read of %d bytes", len(data))]++
		default:
			seen[string(data[:len("version 000000")])] = true
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err = <-written; err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("replace the file: %v: %s", err, stderr.String())
	}
	if len(bad) > 0 || stale*100 > reads {
		t.Fatalf("%v and %d ESTALE of %d reads were not a whole version", bad, stale, reads)
	}
	if len(seen) < 2 {
		t.Fatalf("%d reads saw only %v, so no read followed a replacement", reads, slices.Collect(maps.Keys(seen)))
	}
	t.Logf("%d reads of %d versions, %d ESTALE", reads, len(seen), stale)
}
