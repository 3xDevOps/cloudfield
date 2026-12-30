package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/store"
	"golang.org/x/sys/unix"
)

func TestWorkerCut(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	live, err := store.OpenDurable(filepath.Join(data, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	if err = live.SetMaxLiveSessionsPerMember(ctx, "", 23); err != nil {
		t.Fatal(err)
	}
	parent, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = parent.Close() }()
	root, err := OpenCutRoot(fmt.Sprintf("/proc/self/fd/%d/data", parent.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if info, statErr := os.Stat(filepath.Join(data, databaseName+"-wal")); statErr != nil || info.Size() == 0 {
		t.Fatalf("missing WAL: %v", statErr)
	}
	db, done, err := OpenCutDB(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err = live.SetMaxLiveSessionsPerMember(ctx, "", 31); err != nil {
		t.Fatal(err)
	}
	if got, readErr := db.MaxLiveSessionsPerMember(ctx); readErr != nil || got != 23 {
		t.Fatalf("volume limit %d: %v", got, readErr)
	}
	if err = db.SetMaxLiveSessionsPerMember(ctx, "", 25); err == nil {
		t.Fatal("copy accepted write")
	}
	if err = os.Symlink(databaseName, filepath.Join(data, "alias")); err != nil {
		t.Fatal(err)
	}
	if err = unix.Mkfifo(filepath.Join(data, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "pipe", "..", "../data/" + databaseName, "/", "./" + databaseName} {
		if f, openErr := OpenCutFile(root, name); openErr == nil {
			_ = f.Close()
			t.Fatalf("accepted %q", name)
		}
	}
}
