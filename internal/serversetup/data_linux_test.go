package serversetup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestStorageConsent(t *testing.T) {
	for _, tt := range []struct {
		input     string
		yes, fail bool
	}{
		{"y\n", true, false}, {"YES\n", true, false}, {"\n", false, false}, {"no\n", false, false},
		{"yes", false, true}, {"", false, true}, {"maybe\n", false, true},
	} {
		var w bytes.Buffer
		err := confirmNewStorage(t.Context(), &w, strings.NewReader(tt.input), &spareDisk{path: "/dev/sdb", bytes: 128 << 30}, 0)
		yes := err == nil
		if yes != tt.yes || (err != nil && !errors.Is(err, ErrInstallDeclined)) != tt.fail || w.String() != "Format /dev/sdb (128 GiB) for Cloudfield? [y/N] " {
			t.Errorf("reply %q: %v, %v, %q", tt.input, yes, err, w.String())
		}
	}
}

func TestStorageDeclineFile(t *testing.T) {
	var out bytes.Buffer
	err := confirmNewStorage(t.Context(), &out, strings.NewReader("no\n"), nil, 64)
	if !errors.Is(err, ErrInstallDeclined) || out.String() != "Reserve 64 GiB in /var/lib/cloudfield.xfs for Cloudfield? [y/N] " {
		t.Fatalf("decline file: %v, %q", err, out.String())
	}
}

func TestStorageFileSize(t *testing.T) {
	for _, tt := range []struct{ free, requested, want int64 }{
		{45, 0, 0}, {46, 0, 16}, {110, 0, 80}, {1024, 0, 100}, {130, 75, 75},
		{130, 101, 0}, {130, 15, 0}, {130, -1, 0}, {130, 1 << 60, 0},
	} {
		if n, err := fileGiB(tt.free, tt.requested); n != tt.want || (err != nil) != (tt.want == 0) {
			t.Errorf("%+v: %d, %v", tt, n, err)
		}
	}
}

func TestStorageRefusesUnknownMount(t *testing.T) {
	for _, file := range []bool{true, false} {
		m := dataMount{uuid.NewString(), file}
		if got, err := parseDataUnit(m.unit()); err != nil || got != m {
			t.Fatalf("parse unit: %v, %v", got, err)
		}
		for _, body := range []string{m.unit() + "# edited", strings.ReplaceAll(m.unit(), m.id, "bad"), "", m.unit()[:60]} {
			if _, err := parseDataUnit(body); err == nil {
				t.Fatalf("accepted %q", body)
			}
		}
		calls := []string{}
		stop := errors.New("failed mount")
		err := m.activate(t.Context(), func(ctx context.Context, args ...string) (string, error) {
			calls = append(calls, strings.Join(args, " "))
			if args[0] == "enable" {
				return "", stop
			}
			return "", nil
		})
		if !errors.Is(err, stop) || strings.Join(calls, ",") != "daemon-reload,enable --now cloudfield-data.service" {
			t.Errorf("mount failure: %v, %v", calls, err)
		}
	}
}

func TestStoragePreservesOtherDirectories(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "cloudfield.db")
	if err := os.WriteFile(f, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "absent"), link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, link, f} {
		if emptyTarget(path) == nil || requireAbsent(path) == nil {
			t.Fatalf("accepted existing %s", path)
		}
	}
	for _, mode := range []string{"auto", "file", "existing", "/dev/sdb"} {
		ctl := func(context.Context, ...string) (string, error) { t.Fatal("touched systemd"); return "", nil }
		var out bytes.Buffer
		got := (DataOptions{Mode: mode, Input: strings.NewReader("yes\n")}).Prepare(t.Context(), &out, dir, ctl, func() error { return nil })
		want := CheckReflink(dir)
		if (got == nil) != (want == nil) || out.Len() != 0 {
			t.Fatalf("%s: %v, %q", mode, got, out.String())
		}
	}
	if got, err := os.ReadFile(f); err != nil || string(got) != "keep" {
		t.Fatalf("changed data: %q %v", got, err)
	}
}

func TestStorageFailedMkfs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.xfs")
	if err := os.WriteFile(filepath.Join(dir, "mkfs.xfs"), []byte("#!/bin/sh\necho 'mkfs failed' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := createImage(t.Context(), path, 1<<20, uuid.NewString())
	if err == nil || !strings.Contains(err.Error(), "mkfs failed") {
		t.Fatalf("mkfs failure: %v", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Fatal(files)
	}
}

func TestStorageScriptNeedsExplicitChoice(t *testing.T) {
	for _, mode := range []string{"auto", "file"} {
		err := (DataOptions{Mode: mode}).Prepare(t.Context(), &bytes.Buffer{}, dataPath, nil, func() error { t.Fatal("changed the host"); return nil })
		if err == nil || err.Error() != MissingStorage {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestStorageInterruptedFormat(t *testing.T) {
	m := dataMount{id: uuid.NewString()}
	if err := m.checkDisk(); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "remove-data-mount") {
		t.Fatalf("missing disk recovery: %v", err)
	}
}

func TestStorageRemoveAfterFailure(t *testing.T) {
	for _, tt := range []struct {
		state, pid string
		allowed    bool
	}{
		{"failed", "0", true}, {"failed", "", false}, {"failed", "12", false},
		{"inactive", "0", true}, {"active", "0", false}, {"deactivating", "0", false},
	} {
		err := requireServerStopped(t.Context(), func(ctx context.Context, args ...string) (string, error) {
			if args[2] == "MainPID" {
				return tt.pid, nil
			}
			return tt.state, nil
		})
		if (err == nil) != tt.allowed {
			t.Errorf("%+v: %v", tt, err)
		}
	}
	m := dataMount{uuid.NewString(), true}
	path := filepath.Join(t.TempDir(), "image")
	if err := m.removeImage(t.Context(), path); err != nil {
		t.Fatalf("retry after unlink: %v", err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if err := m.removeImage(t.Context(), path); err == nil {
		t.Fatal("ignored replacement link")
	}
}

func TestStoragePrivateLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.lock")
	unlock, err := lockStorage(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("private lock: %v, %v", fi, err)
	}
	if release, err := lockStorage(path); err == nil {
		release()
		t.Fatal("second installer acquired lock")
	}
	unlock()
	if err := requireAbsent(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if release, err := lockStorage(path); err == nil {
		release()
		t.Fatal("accepted world-readable lock")
	}
}
