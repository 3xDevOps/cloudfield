package home

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"
)

func scratchVersion(n int) []byte {
	return fmt.Appendf(nil, `{"version":%d,"pad":"%s"}`, n, strings.Repeat("x", scratchPad(n)))
}

func scratchPad(n int) int { return 100 + n%7*1000 }

func scratchOf(data []byte) int {
	var v struct {
		Version int    `json:"version"`
		Pad     string `json:"pad"`
	}
	if json.Unmarshal(data, &v) != nil || len(v.Pad) != scratchPad(v.Version) {
		return -1
	}
	return v.Version
}

func scratchRead(p string) ([]byte, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if info.Size() == 0 {
		b, err := io.ReadAll(f)
		return b, 0, err
	}
	buf := make([]byte, info.Size())
	n, err := io.ReadFull(f, buf)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return buf[:n], info.Size(), err
}

func TestScratchTornLogin(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "s")
	for _, d := range []string{share, mnt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"a.json", "b.json"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(share, n), scratchVersion(0), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() { _ = Serve(l, Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1}) }()
	if err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	const last = 3000
	var done atomic.Bool
	go func() {
		defer done.Store(true)
		for n := 1; n <= last; n++ {
			for _, name := range names {
				p := filepath.Join(share, name)
				if err := os.WriteFile(p+".new", scratchVersion(n), 0o600); err != nil {
					panic(err)
				}
				if err := os.Rename(p+".new", p); err != nil {
					panic(err)
				}
			}
		}
	}()
	reads, torn := 0, 0
	for !done.Load() {
		for _, name := range names {
			data, size, err := scratchRead(filepath.Join(mnt, "0", name))
			if err != nil {
				t.Fatal(err)
			}
			reads++
			if scratchOf(data) < 0 {
				torn++
				if torn <= 3 {
					t.Logf("torn: fstat size %d, read %d bytes, began %q", size, len(data), data[:min(len(data), 30)])
				}
			}
		}
	}
	t.Logf("reads=%d torn=%d", reads, torn)
	if torn > 0 {
		t.Errorf("%d torn reads of %d", torn, reads)
	}
}
