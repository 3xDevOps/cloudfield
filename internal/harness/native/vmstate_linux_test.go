package native

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func vmStateDisk(t *testing.T, source string) *os.File {
	t.Helper()
	mkfs, err := exec.LookPath("mke2fs")
	if err != nil {
		t.Skip("requires mke2fs")
	}
	name := filepath.Join(t.TempDir(), "state.raw")
	cmd := exec.CommandContext(t.Context(), mkfs, "-q", "-F", "-t", "ext4", "-b", "4096", "-I", "256", "-d", source, name, "8192")
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("mke2fs: %v: %s", runErr, out)
	}
	disk, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	return disk
}

func TestReadVM(t *testing.T) {
	for _, mode := range []string{"database", "wal"} {
		t.Run(mode, func(t *testing.T) {
			src, db := codexFixture(t, "0")
			if _, err := db.Exec("INSERT INTO thread_dynamic_tools VALUES ('sample')"); err != nil {
				t.Fatal(err)
			}
			want := 3
			if mode == "database" {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				want = 1
			}
			if err := src.WriteFile("0/other", []byte("other"), 0600); err != nil {
				t.Fatal(err)
			}
			disk := vmStateDisk(t, src.Name())
			stop := errors.New("consumer finished")
			for range 2 {
				var tmp string
				err := ReadVM(t.Context(), disk, func(root *os.Root) error {
					tmp = root.Name()
					info, err := root.Stat(".")
					if err != nil || info.Mode().Perm() != 0700 {
						t.Fatalf("directory: %v, %v", info, err)
					}
					entries, err := fs.ReadDir(root.FS(), ".")
					if err != nil || len(entries) != want {
						t.Fatalf("files: %v, %v", entries, err)
					}
					for _, e := range entries {
						info, infoErr := e.Info()
						if infoErr != nil || info.Mode() != 0600 {
							t.Fatalf("staged file: %v, %v", info, infoErr)
						}
					}
					c := Codex{id, "/tmp", "/home/member", true}
					copied, err := c.database(t.Context(), Profile{VM: root}, false)
					if err != nil {
						t.Fatal(err)
					}
					var value string
					err = copied.QueryRowContext(t.Context(), "SELECT thread_id FROM thread_dynamic_tools").Scan(&value)
					if err = errors.Join(err, copied.Close()); err != nil || value != "sample" {
						t.Fatalf("query: %q, %v", value, err)
					}
					if err = root.WriteFile(codexState, nil, 0600); err != nil {
						t.Fatal(err)
					}
					return stop
				})
				if !errors.Is(err, stop) {
					t.Fatalf("ReadVM: %v", err)
				}
				if _, err = os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("temporary database survived: %v", err)
				}
			}
		})
	}
}

func TestReadVMRejectsInvalidState(t *testing.T) {
	reject := func(*os.Root) error {
		t.Fatal("invalid disk reached consumer")
		return nil
	}
	for _, layout := range []string{"directory link", "file link", "hard link", "orphan wal", "extra database", "total size"} {
		t.Run(layout, func(t *testing.T) {
			src := t.TempDir()
			dir := filepath.Join(src, "0")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			main := filepath.Join(dir, codexState)
			if err := os.WriteFile(main, []byte("sample"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch layout {
			case "directory link":
				if err = os.Rename(dir, filepath.Join(src, "data")); err == nil {
					err = os.Symlink("data", dir)
				}
			case "file link":
				if err = os.Rename(main, filepath.Join(dir, "data")); err == nil {
					err = os.Symlink("data", main)
				}
			case "hard link":
				err = os.Link(main, filepath.Join(dir, "other"))
			case "orphan wal":
				err = os.WriteFile(main+"-wal", nil, 0600)
			case "extra database":
				err = os.WriteFile(filepath.Join(dir, "state_6.sqlite"), nil, 0600)
			case "total size":
				err = errors.Join(os.WriteFile(main+"-wal", nil, 0600), os.WriteFile(main+"-shm", nil, 0600))
				if err == nil {
					err = os.Truncate(main+"-wal", maxHistory)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = ReadVM(t.Context(), vmStateDisk(t, src), reject); !errors.Is(err, errCodex) {
				t.Fatalf("ReadVM: %v", err)
			}
		})
	}
	disk, err := os.CreateTemp(t.TempDir(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	if err = ReadVM(t.Context(), disk, reject); err == nil {
		t.Fatal("accepted empty image")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = ReadVM(ctx, disk, reject); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}
