package draft

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInventoryTree(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "item")
	if err := os.WriteFile(file, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"dir-link": "sub", "file-link": "sub/item"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Mkfifo(filepath.Join(sub, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}

	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if got, collectErr := CollectInventory(dir); collectErr != errInvalid || got.RootMount != 0 || got.Files != nil {
		t.Fatalf("writable tree returned %+v, %v", got, collectErr)
	}

	mount, _, err := entryInfo(dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	inv := Inventory{RootMount: mount}
	got, err := inv.finish(inv.walk(dir, "", make(linkRanges)))
	if err != nil {
		t.Fatal(err)
	}
	var shared *FileRange
	want := map[string]uint64{"alias": 2, "sub/item": 2, "empty": 1}
	for _, f := range got.Files {
		links, ok := want[f.Path]
		if !ok {
			t.Fatalf("unexpected entry %q", f.Path)
		}
		delete(want, f.Path)
		info, statErr := os.Stat(filepath.Join(root, f.Path))
		if statErr != nil {
			t.Fatal(statErr)
		}
		st := info.Sys().(*syscall.Stat_t)
		var ranges []FileRange
		if f.Path != "empty" {
			ranges = []FileRange{{0, 3, "data"}}
		}
		if f.Mount != mount || f.Device != statUint64(st.Dev) || f.Inode != st.Ino || f.Links != links ||
			f.Mode != info.Mode() || f.Size != info.Size() || !slices.Equal(f.Ranges, ranges) {
			t.Fatalf("unexpected metadata %+v", f)
		}
		if links == 2 {
			if shared != nil && shared != &f.Ranges[0] {
				t.Fatal("hard links did not share ranges")
			}
			shared = &f.Ranges[0]
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing entries %v", want)
	}

	child, err := openEntry(dir, "sub", unix.O_DIRECTORY)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()
	partial := Inventory{RootMount: mount}
	if err := partial.walk(child, "", make(linkRanges)); err != nil {
		t.Fatal(err)
	}
	if got, err := partial.finish(nil); err != errInvalid || got.RootMount != 0 || got.Files != nil {
		t.Fatalf("subtree returned %+v, %v", got, err)
	}
}
