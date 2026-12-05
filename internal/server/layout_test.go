package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDataDirRefusesAStartThatWouldMakeANewDatabase(t *testing.T) {
	mk := func(t *testing.T, root string, paths ...string) {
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
	link := func(t *testing.T, root, target, path string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
	}
	shut := func(t *testing.T, root, dir string) {
		t.Helper()
		if os.Geteuid() == 0 {
			t.Skip("root reads a directory without search permission")
		}
		dir = filepath.Join(root, dir)
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	}
	const key = "ssh/host_ed25519_key"
	for _, tc := range []struct {
		name    string
		dataDir string
		setup   func(t *testing.T, root string)
		refusal string
	}{
		{"fresh host", "/var/lib/aether", func(*testing.T, string) {}, ""},
		{"plain host", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key)
		}, ""},
		{"plain host with an empty new directory", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield/")
		}, ""},
		{"other data-dir", "/srv/data", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db")
		}, ""},
		{"moved host", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
			link(t, root, "cloudfield", "var/lib/aether")
			link(t, root, "cloudfield.db", "var/lib/cloudfield/aether.db")
		}, ""},
		{"moved host by its new name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
			link(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"(a) data-dir new, data under the old name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield/")
		}, "data-dir ROOT/var/lib/cloudfield has no database, and ROOT/var/lib/aether holds ROOT/var/lib/aether/aether.db (modified "},
		{"(a) data-dir old, data under the new name", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/aether/")
		}, "data-dir ROOT/var/lib/aether has no database, and ROOT/var/lib/cloudfield holds ROOT/var/lib/cloudfield/cloudfield.db (modified "},
		{"(c) link, data disk not mounted", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/")
			link(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/aether is a link to cloudfield, and ROOT/var/lib/aether/aether.db does not exist; a start would make a new database and host key. Check that the data disk is mounted: findmnt /var/lib/cloudfield"},
		{"(c) link, data-dir by the new name, no host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/cloudfield.db")
			link(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/aether is a link to cloudfield, and ROOT/var/lib/cloudfield/ssh/host_ed25519_key does not exist; a start would make a new host key"},
		{"(c) link, host key kept, no database", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/"+key)
			link(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/aether/aether.db does not exist; a start would make a new database. Check that the data disk is mounted"},
		{"(a) data-dir new, data behind an operator's link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "srv/disk/aether.db", "srv/disk/"+key, "var/lib/cloudfield/")
			link(t, root, filepath.Join(root, "srv/disk"), "var/lib/aether")
		}, "data-dir ROOT/var/lib/cloudfield has no database, and ROOT/var/lib/aether holds ROOT/var/lib/aether/aether.db (modified "},
		{"data directory that cannot be read", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield")
			link(t, root, "cloudfield", "var/lib/aether")
		}, "check data-dir: lstat ROOT/var/lib/aether/cloudfield.db: not a directory"},
		{"(c) dangling link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "var/lib/")
			link(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/cloudfield/aether.db does not exist"},
		{"(e) whole directory set aside", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield.before-restore/"+key)
		}, "ROOT/var/lib/aether/ssh/host_ed25519_key does not exist, and ROOT/var/lib/cloudfield.before-restore/ssh/host_ed25519_key holds the host key set aside before a restore; " +
			"a start would make a new one. Copy back what the backup lacks: sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ]"},
		{"(e) mount contents set aside", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield/aether.db", "var/lib/cloudfield/.before-restore/"+key)
			link(t, root, "cloudfield", "var/lib/aether")
		}, "ROOT/var/lib/cloudfield/.before-restore/ssh/host_ed25519_key holds the host key set aside before a restore; " +
			"a start would make a new one. Copy back what the backup lacks: sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ]"},
		{"(a) other directory that cannot be searched", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/aether.db")
			shut(t, root, "var/lib/cloudfield")
		}, "data-dir ROOT/var/lib/aether has no database, and looking for one in ROOT/var/lib/cloudfield failed: stat ROOT/var/lib/cloudfield/cloudfield.db: permission denied; " +
			"a start would make a new database. Check what it holds: sudo ls -la ROOT/var/lib/cloudfield"},
		{"(a) other database a link into a directory that cannot be searched", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/", "srv/vol/aether.db")
			link(t, root, filepath.Join(root, "srv/vol/aether.db"), "var/lib/cloudfield/aether.db")
			shut(t, root, "srv/vol")
		}, "data-dir ROOT/var/lib/aether has no database, and looking for one in ROOT/var/lib/cloudfield failed: stat ROOT/var/lib/cloudfield/aether.db: permission denied"},
		{"other database a link under a file", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/", "srv/file")
			link(t, root, filepath.Join(root, "srv/file/aether.db"), "var/lib/cloudfield/aether.db")
		}, ""},
		{"(e) first set-aside cannot be searched, second holds the key", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield.before-restore/"+key, "var/lib/cloudfield/.before-restore/"+key)
			shut(t, root, "var/lib/cloudfield.before-restore")
		}, "ROOT/var/lib/cloudfield/.before-restore/ssh/host_ed25519_key holds the host key set aside before a restore; " +
			"a start would make a new one. Copy back what the backup lacks: sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ]"},
		{"(e) set-aside directory that cannot be searched", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield.before-restore/"+key)
			shut(t, root, "var/lib/cloudfield.before-restore")
		}, "ROOT/var/lib/aether/ssh/host_ed25519_key does not exist, and looking for a host key set aside before a restore failed: " +
			"stat ROOT/var/lib/cloudfield.before-restore/ssh/host_ed25519_key: permission denied; a start would make a new one. " +
			"Check what it holds: sudo ls -la ROOT/var/lib/cloudfield.before-restore/ssh"},
		{"plain host with a new name that is a file", "/var/lib/aether", func(t *testing.T, root string) {
			mk(t, root, "var/lib/cloudfield")
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			err := checkDataDir(root, filepath.Join(root, tc.dataDir))
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			want := strings.ReplaceAll(tc.refusal, "ROOT", root)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want a refusal containing %q", err, want)
			}
		})
	}
}

func TestCheckDataDirChecksARelativeOrEmptyDataDir(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"var/lib/aether", "var/lib/cloudfield"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "var/lib/cloudfield/cloudfield.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "var/lib"))
	for _, dataDir := range []string{"aether", "./aether/", ""} {
		want := "data-dir " + filepath.Join(root, "var/lib/aether") + " has no database"
		if err := checkDataDir(root, dataDir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("data-dir %q: got %v, want a refusal containing %q", dataDir, err, want)
		}
	}
}
