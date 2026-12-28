package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// host status of a removed machine counts the copies that are left, and
// host discard-sessions deletes them.
func TestCopiesLeftOnARemovedMachineAreToldAndDeleted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	status := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := removedStatus(&out, dir); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if said := status(); strings.Contains(said, "saved environment") {
		t.Errorf("with no copy: %q", said)
	}
	for _, digest := range []string{strings.Repeat("ab", 32), strings.Repeat("cd", 32)} {
		base := filepath.Join(imagesDir(dir), "bases", "local-"+digest)
		if err := os.MkdirAll(base, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "disk.raw"), []byte("disk"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if said := status(); !strings.Contains(said, "it still holds 2 copies of saved environments, which hold no unsaved work") {
		t.Errorf("with two copies: %q", said)
	}
	if err := discardEnvironments(dir); err != nil {
		t.Fatal(err)
	}
	if n, err := vmimage.SavedBases(imagesDir(dir)); err != nil || n != 0 {
		t.Errorf("%d copies are left (%v), want none", n, err)
	}
}
