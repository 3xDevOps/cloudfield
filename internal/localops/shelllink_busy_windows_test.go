//go:build windows

package localops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Windows refuses to truncate a file while any process has a mapped view
// of it, which is how the save over an existing shortcut fails.
func TestShellLinkSaveWaitsForAMappedShortcutToBeReleased(t *testing.T) {
	dir := t.TempDir()
	shortcut := filepath.Join(dir, "Cloudfield.lnk")
	target := filepath.Join(dir, desktopExe)
	if err := writeShellLink(shortcut, target, dir); err != nil {
		t.Fatalf("writeShellLink: %v", err)
	}
	file, err := os.Open(shortcut)
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := windows.CreateFileMapping(windows.Handle(file.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		t.Fatalf("CreateFileMapping: %v", err)
	}
	view, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		t.Fatalf("MapViewOfFile: %v", err)
	}
	mapped := true
	unmap := func() {
		if mapped {
			_ = windows.UnmapViewOfFile(view)
			mapped = false
		}
	}
	t.Cleanup(unmap)
	// The view alone keeps the section; the handles would add a sharing
	// refusal of their own.
	_ = windows.CloseHandle(mapping)
	_ = file.Close()

	var refused error
	err = retryWhileBusy(func() error {
		err := writeShellLink(shortcut, target, dir)
		if mapped {
			refused = err
			unmap()
		}
		return err
	}, 10*time.Second)
	if !errors.Is(refused, windows.ERROR_USER_MAPPED_FILE) {
		t.Fatalf("save over a mapped shortcut = %v, want ERROR_USER_MAPPED_FILE", refused)
	}
	if err != nil {
		t.Fatalf("save once the shortcut was released: %v", err)
	}
}
