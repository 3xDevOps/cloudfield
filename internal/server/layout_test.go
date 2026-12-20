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

// The data directory's database and host key are each present, absent or
// unknown, and each cell needs only some other lookups: guard (a) the other
// name's database while the database is not present, guard (e) the set-aside
// keys while the key is not present, and the split-name refusal the other
// name's key while the key is not present and the database is not absent.
// Each cell has a case where every lookup it does not need fails, and one
// where a lookup it needs fails. aether is the data directory, cloudfield the
// other name and cloudfield.before-restore a set-aside directory.
func TestCheckDataDirCountsOnlyTheLookupsAGuardNeeds(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without search permission")
	}
	const (
		live  = "var/lib/aether/"
		other = "var/lib/cloudfield/"
		aside = "var/lib/cloudfield.before-restore/"
		key   = "ssh/host_ed25519_key"
	)
	denied := func(path string) string { return "check data-dir: stat ROOT/" + path + ": permission denied" }
	for _, tc := range []struct {
		name    string
		dataDir string
		files   []string
		// lockedDatabase names directories whose aether.db is a link into a
		// directory this process may not search.
		lockedDatabase []string
		locked         []string
		// want is empty for a start, "refusal" for the refusal that lists
		// what it found, and otherwise the error.
		want string
	}{
		{"database and key present: every other lookup fails", live,
			[]string{live + "aether.db", live + key, other + "ssh/", aside + "cloudfield.db"}, []string{other}, []string{other + "ssh", aside}, ""},
		{"database and key present: round 2 finding 2, set-aside directory not searchable", live,
			[]string{live + "aether.db", live + key, aside + "cloudfield.db"}, nil, []string{aside}, ""},

		{"database present, key absent: other's and set-aside databases fail", live,
			[]string{live + "aether.db", aside}, []string{other, aside}, nil, ""},
		{"database present, key absent: other's key fails", live,
			[]string{live + "aether.db", other + "ssh/"}, nil, []string{other + "ssh"}, denied(other + key)},
		{"database present, key absent: set-aside key fails", live,
			[]string{live + "aether.db", aside + "ssh/"}, nil, []string{aside + "ssh"}, denied(aside + key)},

		{"database present, key unknown: other's and set-aside databases fail", live,
			[]string{live + "aether.db", live + "ssh/", aside}, []string{other, aside}, []string{live + "ssh"}, ""},
		{"database present, key unknown: key under the other name", live,
			[]string{live + "aether.db", live + "ssh/", other + key}, nil, []string{live + "ssh"}, denied(live + key)},

		{"database absent, key present: round 3 finding 4, set-aside directory not searchable", live,
			[]string{live + key, aside + "cloudfield.db"}, nil, []string{aside}, ""},
		{"database absent, key present: other's key and every set-aside lookup fail", live,
			[]string{live + key, other + "ssh/", aside + "cloudfield.db"}, nil, []string{other + "ssh", aside}, ""},
		{"database absent, key present: database under the other name, set-aside directory not searchable", live,
			[]string{live + key, other + "cloudfield.db", aside + "cloudfield.db"}, nil, []string{aside}, "refusal"},
		{"database absent, key present: other's database fails", live,
			[]string{live + key}, []string{other}, nil, denied(other + "aether.db")},

		{"database and key absent: other's key and set-aside database fail", live,
			[]string{live, other + "ssh/", aside}, []string{aside}, []string{other + "ssh"}, ""},
		{"database and key absent: other's database fails", live,
			[]string{live}, []string{other}, nil, denied(other + "aether.db")},
		{"database and key absent: set-aside key fails", live,
			[]string{live, aside + "ssh/"}, nil, []string{aside + "ssh"}, denied(aside + key)},

		{"database absent, key unknown: other's key and set-aside database fail", live,
			[]string{live + "ssh/", other + "ssh/", aside}, []string{aside}, []string{live + "ssh", other + "ssh"}, ""},
		{"database absent, key unknown: round 2 finding 1, database under the other name", "/var/lib/cloudfield",
			[]string{live + "aether.db", other + "ssh/"}, nil, []string{other + "ssh"}, denied(other + key)},
		{"database absent, key unknown: key set aside", live,
			[]string{live + "ssh/", aside + key}, nil, []string{live + "ssh"}, denied(live + key)},

		{"database unknown, key present: other's key and every set-aside lookup fail", live,
			[]string{live + key, other + "ssh/", aside + "cloudfield.db"}, []string{live}, []string{other + "ssh", aside}, ""},
		{"database unknown, key present: database under the other name", live,
			[]string{live + key, other + "cloudfield.db"}, []string{live}, nil, denied(live + "aether.db")},

		{"database unknown, key absent: set-aside database fails", live,
			[]string{live + "ssh/", aside}, []string{live, aside}, nil, ""},
		{"database unknown, key absent: round 2 finding 1, key set aside", live,
			[]string{live + "ssh/", aside + key}, []string{live}, nil, denied(live + "aether.db")},
		{"database unknown, key absent: key under the other name", live,
			[]string{live, other + key}, []string{live}, nil, denied(live + "aether.db")},

		{"database and key unknown: set-aside database fails", live,
			[]string{live + "ssh/", aside}, []string{live, aside}, []string{live + "ssh"}, ""},
		{"database and key unknown: database under the other name", live,
			[]string{live + "ssh/", other + "cloudfield.db"}, []string{live}, []string{live + "ssh"}, denied(live + "aether.db")},

		{"data directory not searchable on a plain host", live,
			[]string{live + "aether.db", live + key}, nil, []string{live}, ""},
		{"data directory and a set-aside directory not searchable", live,
			[]string{live + "aether.db", live + key, aside + "cloudfield.db"}, nil, []string{live, aside}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			mkLayout(t, root, tc.files...)
			locked := tc.locked
			if tc.lockedDatabase != nil {
				mkLayout(t, root, "locked/aether.db")
				locked = append(locked, "locked")
			}
			for _, dir := range tc.lockedDatabase {
				mkLayout(t, root, dir)
				linkLayout(t, root, filepath.Join(root, "locked/aether.db"), dir+"aether.db")
			}
			for _, p := range locked {
				dir := filepath.Join(root, p)
				if err := os.Chmod(dir, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			}
			err := CheckDataDir(root, filepath.Join(root, tc.dataDir), "/etc/aether/server.conf")
			switch want := strings.ReplaceAll(tc.want, "ROOT", root); {
			case want == "":
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
			case want == "refusal":
				if err == nil || !strings.HasPrefix(err.Error(), "refusing to start: ") {
					t.Fatalf("got %v, want the refusal that lists what it found", err)
				}
			case err == nil || err.Error() != want:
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
