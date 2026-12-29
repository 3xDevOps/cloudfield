package artifact

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecoverySizes(t *testing.T) {
	ctx := t.Context()
	folder, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := folder.SaveState(ctx, Capture{Run: "session", At: time.Now()}, []string{"state"}, strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	path := folder.path(p.Disk)
	if err = os.Link(path, filepath.Join(t.TempDir(), "retained")); err != nil {
		t.Fatal(err)
	}
	objects, err := folder.RecoverySizes(ctx, p.Manifest)
	if err != nil || len(objects) != 2 || objects[p.Disk] != 0 {
		t.Fatalf("linked object has %d bytes: %v", objects[p.Disk], err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = folder.RecoverySizes(ctx, p.Manifest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing block: %v", err)
	}
	if err = os.Symlink(folder.path(p.Manifest), path); err != nil {
		t.Fatal(err)
	}
	if _, err = folder.RecoverySizes(ctx, p.Manifest); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("nonregular block: %v", err)
	}
}
