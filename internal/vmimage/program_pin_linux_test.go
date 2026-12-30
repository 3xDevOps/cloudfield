package vmimage

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProgramDiskSelection(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	dir := filepath.Join(root, "session")
	ctx := t.Context()
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(source+".tmp", []byte(data), 0400); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(source+".tmp", source); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	first := ProgramVersion{"team", "member", 3, 1, 1, fmt.Sprintf("%x", sha256.Sum256([]byte("one")))}
	next := first
	next.Generation++
	for _, v := range []ProgramVersion{{}, {"team", "member", 3, 2, 1, first.Digest}, {"team", "member", 3, 1, 0, first.Digest}, {"team", "member", 4, 1, 1, first.Digest}} {
		if _, err := PinProgramDisk(ctx, dir, source, v, v); err == nil {
			t.Fatal(v)
		}
	}
	if _, err := PinProgramDisk(ctx, dir, source, first, next); err == nil {
		t.Fatal("different generation accepted")
	}
	results := make(chan error, 2)
	for _, v := range []ProgramVersion{first, next} {
		go func() { _, err := PinProgramDisk(ctx, dir, source, v, v); results <- err }()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatalf("launches: %v, %v", a, b)
	}
	write("two")
	replacement := filepath.Join(root, "replacement")
	if _, err := PinProgramDisk(ctx, replacement, source, first, first); err == nil {
		t.Fatal("unexpected replacement")
	}
	write("one")
	if _, err := PinProgramDisk(ctx, replacement, source, first, first); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	other := first
	other.Member = "other"
	if _, err := PinProgramDisk(ctx, replacement, source, other, other); err == nil {
		t.Fatal("different member accepted")
	}
	if _, err := PinProgramDisk(ctx, filepath.Join(root, "missing"), source, first, first); err == nil {
		t.Fatal("missing source accepted")
	}
	wins := 0
	for _, v := range []ProgramVersion{first, next} {
		disk, err := PinProgramDisk(ctx, dir, source, v, v)
		if err == nil {
			wins++
			data, err := os.ReadFile(disk.Path)
			if err != nil || string(data) != "one" {
				t.Fatalf("read: %q %v", data, err)
			}
		}
	}
	if wins != 1 {
		t.Fatalf("retries: %d", wins)
	}
}
