//go:build unix

package disk

import (
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// MeasureTree counts a file's length and MeasureStoredTree the blocks it
// holds, and only the second leaves an entry out.
func TestMeasureStoredTree(t *testing.T) {
	const length = 16 << 20
	parent := t.TempDir()
	sparse := filepath.Join(parent, "t1", "s1", "data.img")
	for path, content := range map[string]string{sparse: "written", filepath.Join(parent, "t1", "kept", "old.img"): "kept"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(sparse, length); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sparse)
	if err != nil {
		t.Fatal(err)
	}
	blocks := info.Sys().(*syscall.Stat_t).Blocks * 512
	if blocks >= length/2 {
		t.Skipf("this filesystem stores %d bytes for a few written to a %d-byte file: it keeps no holes", blocks, length)
	}

	sizes, uncounted, err := MeasureTree(parent, "t1")
	if want := map[string]int64{"s1": length, "kept": 4}; err != nil || uncounted || !maps.Equal(sizes, want) {
		t.Fatalf("MeasureTree = %v, uncounted %v, %v; want %v", sizes, uncounted, err, want)
	}
	sizes, uncounted, err = MeasureStoredTree(parent, "t1", "kept")
	if want := map[string]int64{"s1": blocks}; err != nil || uncounted || !maps.Equal(sizes, want) {
		t.Fatalf("MeasureStoredTree = %v, uncounted %v, %v; want %v", sizes, uncounted, err, want)
	}

	// A file linked from the entry left out counts for the entry that is
	// measured, though the one left out comes first by name.
	if err = os.Link(filepath.Join(parent, "t1", "kept", "old.img"), filepath.Join(parent, "t1", "s1", "linked.img")); err != nil {
		t.Fatal(err)
	}
	sizes, _, err = MeasureStoredTree(parent, "t1", "kept")
	if want := map[string]int64{"s1": blocks + 4}; err != nil || !maps.Equal(sizes, want) {
		t.Fatalf("MeasureStoredTree with a file linked from the entry left out = %v, %v; want %v", sizes, err, want)
	}
	sizes, _, err = MeasureTree(parent, "t1")
	if want := map[string]int64{"s1": length, "kept": 4}; err != nil || !maps.Equal(sizes, want) {
		t.Fatalf("MeasureTree with the linked file = %v, %v; want %v", sizes, err, want)
	}
	sizes, _, err = MeasureStoredTree(parent, "t1", "")
	if err != nil || len(sizes) != 2 || sizes["s1"] != blocks || sizes["kept"] != 4 {
		t.Fatalf("MeasureStoredTree with nothing left out = %v, %v", sizes, err)
	}
}
