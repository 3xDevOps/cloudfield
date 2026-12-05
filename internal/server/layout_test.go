package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkLayout(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(filepath.Join(root, p), 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func linkLayout(t *testing.T, root, target, path string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(root, path)); err != nil {
		t.Fatal(err)
	}
}

func TestCheckDataDirRefusesOnlyALinkWithNothingBehindIt(t *testing.T) {
	const key = "ssh/host_ed25519_key"
	const unmounted = "refusing to start: ROOT/var/lib/aether is a link to cloudfield (ROOT/var/lib/cloudfield), and ROOT/var/lib/aether/aether.db does not exist; " +
		"a start would make a new database and host key. Check that the data disk is mounted: findmnt ROOT/var/lib/cloudfield"
	const ownDisk = "refusing to start: ROOT/var/lib/aether is a link to ROOT/srv/disk, and ROOT/var/lib/aether/aether.db does not exist; " +
		"a start would make a new database and host key. Check that the data disk is mounted: findmnt ROOT/srv/disk. " +
		"To start a new server in ROOT/srv/disk on purpose, set data-dir to it: sudo cloudfield-server config set data-dir ROOT/srv/disk --config /etc/aether/server.conf"
	for _, tc := range []struct {
		name    string
		dataDir string
		setup   func(t *testing.T, root string)
		refusal string
	}{
		{"fresh host", "/var/lib/aether", func(*testing.T, string) {}, ""},
		{"plain host", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key)
		}, ""},
		{"plain host with an empty new directory", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield/")
		}, ""},
		{"plain host, data-dir by the new name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield/")
		}, ""},
		{"other data-dir", "/srv/data", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"moved host", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
			linkLayout(t, root, "cloudfield.db", "var/lib/cloudfield/aether.db")
		}, ""},
		{"moved host by its new name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"link, database without a host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"link, host key without a database", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"link, database a link to a file on another disk", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/", "srv/vol/aether.db")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
			linkLayout(t, root, filepath.Join(root, "srv/vol/aether.db"), "var/lib/cloudfield/aether.db")
		}, ""},
		{"data-dir new, data behind an operator's link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/aether.db", "srv/disk/"+key, "var/lib/cloudfield/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/aether")
		}, ""},
		{"data-dir new, only a host key behind an operator's link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/"+key, "var/lib/cloudfield/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/aether")
		}, ""},
		{"data-dir with the database, link that cannot be followed", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "srv/file")
			linkLayout(t, root, filepath.Join(root, "srv/file"), "var/lib/aether")
		}, ""},
		{"link, data disk not mounted", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, unmounted},
		{"operator's link, data disk not mounted", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/", "var/lib/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/aether")
		}, ownDisk},
		{"operator's link, data-dir set to its target", "/srv/disk", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/", "var/lib/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/aether")
		}, ""},
		{"link, data disk not mounted, data-dir by the new name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/aether is a link to cloudfield (ROOT/var/lib/cloudfield), and ROOT/var/lib/cloudfield/aether.db does not exist; a start would make a new database and host key"},
		{"dangling link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/cloudfield/aether.db does not exist"},
		{"link to itself", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/")
			linkLayout(t, root, "aether", "var/lib/aether")
		}, "ROOT/var/lib/aether is a link to aether, and ROOT/var/lib/cloudfield/aether.db does not exist"},
		{"link to a file", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, "check data-dir: stat ROOT/var/lib/aether/cloudfield.db: not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			err := CheckDataDir(root, filepath.Join(root, tc.dataDir), "/etc/aether/server.conf")
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			want := strings.ReplaceAll(tc.refusal, "ROOT", root)
			whole := strings.HasPrefix(want, "refusing to start: ")
			if err == nil || whole && err.Error() != want || !whole && !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want a refusal containing %q", err, want)
			}
		})
	}
}

func TestCheckDataDirReportsALookupThatFailed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without search permission")
	}
	root := t.TempDir()
	mkLayout(t, root, "var/lib/cloudfield/cloudfield.db")
	linkLayout(t, root, "cloudfield", "var/lib/aether")
	dir := filepath.Join(root, "var/lib/cloudfield")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	want := "check data-dir: stat " + filepath.Join(root, "var/lib/aether/cloudfield.db") + ": permission denied"
	if err := CheckDataDir(root, filepath.Join(root, "var/lib/aether"), "/etc/aether/server.conf"); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestCheckDataDirChecksARelativeOrEmptyDataDir(t *testing.T) {
	root := t.TempDir()
	mkLayout(t, root, "var/lib/cloudfield/")
	linkLayout(t, root, "cloudfield", "var/lib/aether")
	t.Chdir(filepath.Join(root, "var/lib"))
	for dataDir, missing := range map[string]string{
		"aether":            "var/lib/aether/aether.db",
		"./aether/":         "var/lib/aether/aether.db",
		"../lib/aether":     "var/lib/aether/aether.db",
		"":                  "var/lib/aether/aether.db",
		"cloudfield":        "var/lib/cloudfield/aether.db",
		"./cloudfield//":    "var/lib/cloudfield/aether.db",
		"../lib/cloudfield": "var/lib/cloudfield/aether.db",
	} {
		want := filepath.Join(root, "var/lib/aether") + " is a link to cloudfield (" + filepath.Join(root, "var/lib/cloudfield") + "), and " + filepath.Join(root, missing) + " does not exist"
		if err := CheckDataDir(root, dataDir, "/etc/aether/server.conf"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("data-dir %q: got %v, want a refusal containing %q", dataDir, err, want)
		}
	}
}
