package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpdateRefusesUnwritableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory modes are not enforced on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := CheckWritable(dir)
	if err == nil {
		t.Fatal("expected a permission error")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want one wrapping os.ErrPermission", err)
	}
	if !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "sudo cloudfield update") {
		t.Fatalf("err = %v, want it to name %s and sudo cloudfield update", err, dir)
	}

	// A binary whose cfd link PATH finds is updated as cfd.
	bin := t.TempDir()
	self := filepath.Join(bin, "cloudfield")
	if err = os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = Link(bin); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	executable = func() (string, error) { return self, nil }
	t.Cleanup(func() { executable = os.Executable })
	if err = CheckWritable(dir); err == nil || !strings.HasSuffix(err.Error(), "re-run as `sudo cfd update`") {
		t.Fatalf("err = %v, want it to end with sudo cfd update", err)
	}
}
