package gitengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// An untracked path whose lines cannot be counted, here because the read
// ran out of time, is still listed, and the stat set says it is not whole.
func TestUntrackedStatsListEveryPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "db", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db", "migrations", "0003.sql"), []byte("ALTER TABLE x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	files, truncated := statUntracked(ctx, root, "db/migrations/0003.sql\x00")
	if !truncated || len(files) != 1 || files[0].Path != "db/migrations/0003.sql" {
		t.Fatalf("stats = %+v, truncated %v; want the path listed and truncated", files, truncated)
	}
	files, truncated = statUntracked(t.Context(), root, "db/migrations/0003.sql\x00")
	if truncated || len(files) != 1 || files[0].Additions != 1 {
		t.Fatalf("stats = %+v, truncated %v; want one line counted", files, truncated)
	}
}

// An untracked path that is not a regular file, such as a cloned
// repository, or one gone before it is read, is listed at zero lines and
// leaves the stat set whole.
func TestUntrackedPathThatIsNotAFileIsListedWhole(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "ref", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	files, truncated := statUntracked(t.Context(), root, "ref/\x00gone.txt\x00")
	if truncated || len(files) != 2 || files[0].Path != "ref/" || files[1].Path != "gone.txt" {
		t.Fatalf("stats = %+v, truncated %v; want both paths listed and the set whole", files, truncated)
	}
}
