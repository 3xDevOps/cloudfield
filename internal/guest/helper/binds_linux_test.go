package helper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMountPointsDecodesEscapes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mountinfo")
	info := "36 25 0:32 /1 /root/my\\040dir/a\\134b\u00a0c rw,nosuid shared:1 - fuse home rw\n" +
		"37 25 0:32 /0 /root rw - fuse home rw\n"
	if err := os.WriteFile(path, []byte(info), 0o600); err != nil {
		t.Fatal(err)
	}
	points, err := mountPoints(path)
	if err != nil {
		t.Fatal(err)
	}
	if !points["/root/my dir/a\\b\u00a0c"] || !points["/root"] || len(points) != 2 {
		t.Fatalf("mountPoints = %v", points)
	}
	if _, err := unescapeMountinfo(`/a\04`); err == nil {
		t.Fatal("a truncated escape was accepted")
	}
}
