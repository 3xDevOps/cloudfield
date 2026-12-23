package workerdisks

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/iotest"
)

// An image is kept with its runs of zeros as holes, and reads back as the
// bytes it was sent with, a hole at its end included.
func TestAStagedImageKeepsItsZerosAsHoles(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 3)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	const size = 64 << 20
	data := make([]byte, size)
	copy(data[5<<20+17:], "in the middle of a megabyte")
	copy(data[40<<20:], bytes.Repeat([]byte("a megabyte of data "), 1<<20/19))
	if err = p.StageState(t.Context(), b, []string{"var/lib/state"}, Image{Data: bytes.NewReader(data), Size: size, Digest: sha256.Sum256(data)}); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(statePath(root, b.Run, b.Generation), stateDisk)
	kept, err := os.ReadFile(disk)
	if err != nil || !bytes.Equal(kept, data) {
		t.Fatalf("the staged image: %d bytes, %v", len(kept), err)
	}
	info, err := os.Stat(disk)
	if err != nil {
		t.Fatal(err)
	}
	// Two megabytes hold data: the rest takes no blocks.
	if held := info.Sys().(*syscall.Stat_t).Blocks * 512; held > 4<<20 {
		t.Fatalf("an image of %d bytes with 2 MiB of data takes %d bytes on disk", size, held)
	}

	// An image that ends in zeros is as long as it was sent, and one
	// that is a byte longer than it says is not kept.
	if err = p.Discard(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	tail := make([]byte, 3<<20+5)
	tail[0] = 1
	longer := Image{Data: bytes.NewReader(append(bytes.Clone(tail), 0)), Size: int64(len(tail)), Digest: sha256.Sum256(tail)}
	if err = p.StageState(t.Context(), b, []string{"var/lib/state"}, longer); err == nil {
		t.Fatal("an image with a zero past its length was kept")
	}
	if err = p.StageState(t.Context(), b, []string{"var/lib/state"}, Image{Data: bytes.NewReader(tail), Size: int64(len(tail)), Digest: sha256.Sum256(tail)}); err != nil {
		t.Fatal(err)
	}
	if kept, err = os.ReadFile(disk); err != nil || !bytes.Equal(kept, tail) {
		t.Fatalf("the staged image that ends in zeros: %d bytes, %v", len(kept), err)
	}
}

// A file its caller checked and gives away is moved: it is not read again,
// and is no longer where it was.
func TestAStagedFileThatIsGivenAwayIsMoved(t *testing.T) {
	dir := t.TempDir()
	p := New(dir, nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 3)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("the session's state disk")
	given := filepath.Join(dir, "received")
	if err = os.WriteFile(given, data, 0o600); err != nil {
		t.Fatal(err)
	}
	image := Image{File: given, Data: iotest.ErrReader(errors.New("read again")), Size: int64(len(data)), Digest: sha256.Sum256(data)}
	if err = p.StageState(t.Context(), b, []string{"var/lib/state"}, image); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(filepath.Join(statePath(root, b.Run, b.Generation), stateDisk))
	if _, left := os.Lstat(given); err != nil || !bytes.Equal(kept, data) || !errors.Is(left, fs.ErrNotExist) {
		t.Fatalf("the staged file holds %q, %v, and the one given away: %v", kept, err, left)
	}
}
