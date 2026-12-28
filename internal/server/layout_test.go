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
	const ownDisk = "refusing to start: ROOT/var/lib/cloudfield is a link to ROOT/srv/disk, and ROOT/var/lib/cloudfield/cloudfield.db does not exist; " +
		"a start would make a new database and host key. Check that the data disk is mounted: findmnt ROOT/srv/disk. " +
		"To start a new server in ROOT/srv/disk on purpose, set data-dir to it: sudo cloudfield-server config set data-dir ROOT/srv/disk --config /etc/cloudfield/server.conf"
	const see = ". See docs/install.md"
	const newKey = ", and every member's client would report a host key change. Found: "
	const setAsideWhole = "refusing to start: a start would make a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds cloudfield.db (modified " + modified + ") and no ssh/host_ed25519_key; " +
		"ROOT/var/lib/cloudfield.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see
	const setAsideMount = "refusing to start: a start would make a new host key in ROOT/var/lib/cloudfield" + newKey +
		"data-dir ROOT/var/lib/cloudfield holds cloudfield.db (modified " + modified + ") and no ssh/host_ed25519_key; " +
		"ROOT/var/lib/cloudfield/.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see
	for _, tc := range []struct {
		name    string
		dataDir string
		setup   func(t *testing.T, root string)
		refusal string
	}{
		{"fresh host", "/var/lib/cloudfield", func(*testing.T, string) {}, ""},
		{"plain host", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key)
		}, ""},
		{"missing data directory with a set-aside key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield.before-restore/"+key)
		}, "a start would make a new, empty database and a new host key"},
		{"restore without the host key, data set aside whole", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/cloudfield.db", "var/lib/cloudfield.before-restore/"+key)
		}, setAsideWhole},
		{"restore without the host key, data set aside in the mount", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/ssh/",
				"var/lib/cloudfield/.before-restore/cloudfield.db", "var/lib/cloudfield/.before-restore/"+key)
		}, setAsideMount},
		{"restore without the host key, both places hold one", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/"+key,
				"var/lib/cloudfield/.before-restore/cloudfield.db", "var/lib/cloudfield/.before-restore/"+key)
		}, "; ROOT/var/lib/cloudfield.before-restore holds ssh/host_ed25519_key and no database, set aside by a restore; " +
			"ROOT/var/lib/cloudfield/.before-restore holds cloudfield.db (modified " + modified + ") and ssh/host_ed25519_key, set aside by a restore" + see},
		{"set-aside host key on a plain host", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/"+key)
		}, "a start would make a new host key in ROOT/var/lib/cloudfield"},
		{"restore with the host key copied back", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield/"+key,
				"var/lib/cloudfield.before-restore/"+key, "var/lib/cloudfield/.before-restore/"+key)
		}, ""},
		{"set-aside directory without a host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield/cloudfield.db", "var/lib/cloudfield.before-restore/edge/", "var/lib/cloudfield/.before-restore/push/")
		}, ""},
		{"other data-dir", "/srv/data", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/cloudfield.before-restore/"+key)
		}, ""},
		{"link, database without a host key", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/data/cloudfield.db")
			linkLayout(t, root, "data", "var/lib/cloudfield")
		}, ""},
		{"link, host key without a database", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/data/"+key)
			linkLayout(t, root, "data", "var/lib/cloudfield")
		}, ""},
		{"link, database on another disk", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/data/", "srv/vol/cloudfield.db")
			linkLayout(t, root, "data", "var/lib/cloudfield")
			linkLayout(t, root, filepath.Join(root, "srv/vol/cloudfield.db"), "var/lib/cloudfield/cloudfield.db")
		}, ""},
		{"operator's link, data disk not mounted", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/", "var/lib/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/cloudfield")
		}, ownDisk},
		{"operator's link, data-dir set to its target", "/srv/disk", func(t *testing.T, root string) {
			mkLayout(t, root, "srv/disk/", "var/lib/")
			linkLayout(t, root, filepath.Join(root, "srv/disk"), "var/lib/cloudfield")
		}, ""},
		{"dangling link", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/")
			linkLayout(t, root, "data", "var/lib/cloudfield")
		}, "ROOT/var/lib/cloudfield/cloudfield.db does not exist"},
		{"link to itself", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/")
			linkLayout(t, root, "cloudfield", "var/lib/cloudfield")
		}, "ROOT/var/lib/cloudfield is a link to cloudfield, and ROOT/var/lib/cloudfield/cloudfield.db does not exist"},
		{"link to a file", "/var/lib/cloudfield", func(t *testing.T, root string) {
			mkLayout(t, root, "var/lib/file")
			linkLayout(t, root, "file", "var/lib/cloudfield")
		}, "check data-dir: stat ROOT/var/lib/cloudfield/cloudfield.db: not a directory"},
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
			err = CheckDataDir(root, filepath.Join(root, tc.dataDir), "/etc/cloudfield/server.conf")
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
	mkLayout(t, root, "var/lib/data/cloudfield.db")
	linkLayout(t, root, "data", "var/lib/cloudfield")
	dir := filepath.Join(root, "var/lib/cloudfield")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	want := "check data-dir: stat " + filepath.Join(root, "var/lib/cloudfield/cloudfield.db") + ": permission denied"
	if err := CheckDataDir(root, filepath.Join(root, "var/lib/cloudfield"), "/etc/cloudfield/server.conf"); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestCheckDataDirCountsOnlyTheLookupsAGuardNeeds(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without search permission")
	}
	const (
		live  = "var/lib/cloudfield/"
		aside = "var/lib/cloudfield.before-restore/"
		key   = "ssh/host_ed25519_key"
	)
	denied := func(path string) string { return "check data-dir: stat ROOT/" + path + ": permission denied" }
	for _, tc := range []struct {
		name  string
		files []string
		// lockedDatabase names directories whose cloudfield.db is a link into a
		// directory this process may not search.
		lockedDatabase []string
		locked         []string
		want           string
	}{
		{"database and key present, set-aside directory inaccessible",
			[]string{live + "cloudfield.db", live + key, aside}, nil, []string{aside}, ""},
		{"database absent, key present, set-aside directory inaccessible",
			[]string{live + key, aside}, nil, []string{aside}, ""},
		{"database present, key absent, set-aside key inaccessible",
			[]string{live + "cloudfield.db", aside + "ssh/"}, nil, []string{aside + "ssh"}, denied(aside + key)},
		{"database and key absent, set-aside key inaccessible",
			[]string{live, aside + "ssh/"}, nil, []string{aside + "ssh"}, denied(aside + key)},
		{"database absent, key inaccessible, key set aside",
			[]string{live + "ssh/", aside + key}, nil, []string{live + "ssh"}, denied(live + key)},
		{"database inaccessible, key absent, key set aside",
			[]string{live + "ssh/", aside + key}, []string{live}, nil, denied(live + "cloudfield.db")},
		{"database inaccessible, key absent, no key set aside",
			[]string{live + "ssh/", aside}, []string{live, aside}, nil, ""},
		{"database and key inaccessible, no key set aside",
			[]string{live + "ssh/", aside}, []string{live, aside}, []string{live + "ssh"}, ""},
		{"data directory not searchable on a plain host",
			[]string{live + "cloudfield.db", live + key}, nil, []string{live}, ""},
		{"data directory and a set-aside directory not searchable",
			[]string{live + "cloudfield.db", live + key, aside + "cloudfield.db"}, nil, []string{live, aside}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			mkLayout(t, root, tc.files...)
			locked := tc.locked
			if tc.lockedDatabase != nil {
				mkLayout(t, root, "locked/cloudfield.db")
				locked = append(locked, "locked")
			}
			for _, dir := range tc.lockedDatabase {
				mkLayout(t, root, dir)
				linkLayout(t, root, filepath.Join(root, "locked/cloudfield.db"), dir+"cloudfield.db")
			}
			for _, p := range locked {
				dir := filepath.Join(root, p)
				if err := os.Chmod(dir, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			}
			err := CheckDataDir(root, filepath.Join(root, live), "/etc/cloudfield/server.conf")
			switch want := strings.ReplaceAll(tc.want, "ROOT", root); {
			case want == "":
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
			case err == nil || err.Error() != want:
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
}

func TestCheckDataDirChecksARelativeOrEmptyDataDir(t *testing.T) {
	root := t.TempDir()
	mkLayout(t, root, "var/lib/data/")
	linkLayout(t, root, "data", "var/lib/cloudfield")
	t.Chdir(filepath.Join(root, "var/lib"))
	for _, dataDir := range []string{"cloudfield", "./cloudfield/", "../lib/cloudfield", ""} {
		want := filepath.Join(root, "var/lib/cloudfield") + " is a link to data (" + filepath.Join(root, "var/lib/data") + "), and " + filepath.Join(root, "var/lib/cloudfield/cloudfield.db") + " does not exist"
		if err := CheckDataDir(root, dataDir, "/etc/cloudfield/server.conf"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("data-dir %q: got %v, want a refusal containing %q", dataDir, err, want)
		}
	}
}
