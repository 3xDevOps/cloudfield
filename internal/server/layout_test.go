package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const modified = "2026-12-05T15:58:32Z"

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

func TestCheckDataDirRefusesAStartThatWouldMakeNewData(t *testing.T) {
	const key = "ssh/host_ed25519_key"
	const unmounted = "refusing to start: ROOT/var/lib/aether is a link to cloudfield (ROOT/var/lib/cloudfield), and ROOT/var/lib/aether/aether.db does not exist; " +
		"a start would make a new database and host key. Check that the data disk is mounted: findmnt ROOT/var/lib/cloudfield"
	const ownDisk = "refusing to start: ROOT/var/lib/aether is a link to ROOT/srv/disk, and ROOT/var/lib/aether/aether.db does not exist; " +
		"a start would make a new database and host key. Check that the data disk is mounted: findmnt ROOT/srv/disk. " +
		"To start a new server in ROOT/srv/disk on purpose, set data-dir to it: sudo cloudfield-server config set data-dir ROOT/srv/disk --config /etc/aether/server.conf"
	const see = `. See "Data under the other name or set aside" in docs/install.md`
	const newKey = ", and every member's client would report a host key change. Found: "
	const setAsideWhole = "refusing to start: a start would make a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds cloudfield.db (modified " + modified + ") and no ssh/host_ed25519_key; " +
		"ROOT/var/lib/cloudfield.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see
	const setAsideMount = "refusing to start: a start would make a new host key in ROOT/var/lib/aether" + newKey +
		"data-dir ROOT/var/lib/aether holds aether.db (modified " + modified + ") and no ssh/host_ed25519_key; " +
		"ROOT/var/lib/cloudfield/.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see
	const otherName = "refusing to start: a start would make a new, empty database and a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds neither a database nor ssh/host_ed25519_key; " +
		"ROOT/var/lib/aether holds aether.db (modified " + modified + ") and ssh/host_ed25519_key" + see
	const keyLeftBehind = "refusing to start: a start would make a new, empty database in ROOT/var/lib/aether. Found: " +
		"data-dir ROOT/var/lib/aether holds ssh/host_ed25519_key and no database; " +
		"ROOT/var/lib/cloudfield holds aether.db (modified " + modified + ") and no ssh/host_ed25519_key. " +
		"A start on ROOT/var/lib/cloudfield would make a new host key, and every member's client would report a host key change" + see
	const keyUnderOtherName = "refusing to start: a start would make a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds aether.db (modified " + modified + ") and no ssh/host_ed25519_key; " +
		"ROOT/var/lib/aether holds ssh/host_ed25519_key and no database" + see
	const preMoveArchive = "refusing to start: a start would make a new, empty database and a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds neither a database nor ssh/host_ed25519_key; " +
		"ROOT/var/lib/aether holds aether.db (modified " + modified + ") and ssh/host_ed25519_key; " +
		"ROOT/var/lib/cloudfield.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see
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
		}, "data-dir ROOT/var/lib/cloudfield holds neither a database nor ssh/host_ed25519_key; ROOT/var/lib/aether holds aether.db (modified " + modified + ") and no ssh/host_ed25519_key"},
		{"plain host, data-dir by the new name not made yet", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key)
		}, "Found: data-dir ROOT/var/lib/cloudfield does not exist; ROOT/var/lib/aether holds aether.db"},
		{"plain host, data-dir by the new name made empty", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield/")
		}, otherName},
		{"new name holds the database, empty old directory", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/", "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
		}, "data-dir ROOT/var/lib/aether holds neither a database nor ssh/host_ed25519_key; ROOT/var/lib/cloudfield holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key" + see},
		{"database under the new name without its key, the key under the old", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/aether.db")
		}, keyLeftBehind},
		{"data-dir set to that database, the key under the other name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/aether.db")
		}, keyUnderOtherName},
		{"database by the old name without its key, the key under the new", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield/"+key)
		}, "a start would make a new host key in ROOT/var/lib/aether"},
		{"pre-move archive restored whole, data-dir by the new name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield/",
				"var/lib/cloudfield.before-restore/cloudfield.db", "var/lib/cloudfield.before-restore/"+key)
		}, preMoveArchive},
		{"database a dangling link, other name holds one", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/", "var/lib/cloudfield/cloudfield.db")
			linkLayout(t, root, "gone.db", "var/lib/aether/aether.db")
		}, "data-dir ROOT/var/lib/aether holds neither a database"},
		{"data-dir a file, other name holds a database", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield")
		}, "check data-dir: stat ROOT/var/lib/cloudfield/cloudfield.db: not a directory"},
		{"other name holds only a host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/"+key, "var/lib/cloudfield/")
		}, ""},
		{"other name's database a directory", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db/", "var/lib/cloudfield/")
		}, ""},
		{"restore without the host key, data set aside whole", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/cloudfield.db", "var/lib/cloudfield.before-restore/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, setAsideWhole},
		{"restore without the host key, data set aside in the mount", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/aether.db", "var/lib/cloudfield/ssh/",
				"var/lib/cloudfield/.before-restore/cloudfield.db", "var/lib/cloudfield/.before-restore/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, setAsideMount},
		{"restore without the host key, both places hold one", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/"+key,
				"var/lib/cloudfield/.before-restore/cloudfield.db", "var/lib/cloudfield/.before-restore/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, "; ROOT/var/lib/cloudfield.before-restore holds ssh/host_ed25519_key and no database, set aside by a restore; " +
			"ROOT/var/lib/cloudfield/.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see},
		{"set-aside host key on a plain host", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield.before-restore/"+key)
		}, "a start would make a new host key in ROOT/var/lib/aether"},
		{"restore with the host key copied back", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key,
				"var/lib/cloudfield.before-restore/"+key, "var/lib/cloudfield/.before-restore/"+key)
			linkLayout(t, root, "cloudfield", "var/lib/aether")
		}, ""},
		{"set-aside directory without a host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/edge/", "var/lib/cloudfield/.before-restore/push/")
			linkLayout(t, root, "cloudfield", "var/lib/aether")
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
		}, "data-dir ROOT/var/lib/cloudfield holds neither a database nor ssh/host_ed25519_key; ROOT/var/lib/aether holds aether.db"},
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
			at, err := time.Parse(time.RFC3339, modified)
			if err != nil {
				t.Fatal(err)
			}
			if err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return err
				}
				return os.Chtimes(path, at, at)
			}); err != nil {
				t.Fatal(err)
			}
			err = CheckDataDir(root, filepath.Join(root, tc.dataDir), "/etc/aether/server.conf")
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

func TestCheckDataDirRefusesWhereALookupLeavesAGuardUnanswered(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without search permission")
	}
	const key = "ssh/host_ed25519_key"
	for _, tc := range []struct {
		name    string
		dataDir string
		setup   func(t *testing.T, root string)
		locked  []string
		refusal string
	}{
		{"key directory not searchable, database under the other name", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/cloudfield/ssh/")
		}, []string{"var/lib/cloudfield/ssh"}, "check data-dir: stat ROOT/var/lib/cloudfield/" + key + ": permission denied"},
		{"database a link into a directory not searchable, key set aside", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "locked/aether.db", "var/lib/aether/ssh/", "var/lib/cloudfield.before-restore/"+key)
			linkLayout(t, root, filepath.Join(root, "locked/aether.db"), "var/lib/aether/aether.db")
		}, []string{"locked"}, "check data-dir: stat ROOT/var/lib/aether/aether.db: permission denied"},
		{"data directory not searchable on a plain host", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key)
		}, []string{"var/lib/aether"}, ""},
		{"data directory and a set-aside directory not searchable", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield.before-restore/cloudfield.db")
		}, []string{"var/lib/aether", "var/lib/cloudfield.before-restore"}, ""},
		{"live data whole, set-aside directory not searchable", "/var/lib/aether", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/aether/aether.db", "var/lib/aether/"+key, "var/lib/cloudfield.before-restore/cloudfield.db")
		}, []string{"var/lib/cloudfield.before-restore"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			for _, p := range tc.locked {
				locked := filepath.Join(root, p)
				if err := os.Chmod(locked, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
			}
			err := CheckDataDir(root, filepath.Join(root, tc.dataDir), "/etc/aether/server.conf")
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if want := strings.ReplaceAll(tc.refusal, "ROOT", root); err == nil || err.Error() != want {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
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
