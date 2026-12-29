package store

import (
	"crypto/rand"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// writeBlobs creates a WAL database at path holding megabytes of random
// rows, and returns it open.
func writeBlobs(t *testing.T, path string, megabytes int) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE blobs (id INTEGER PRIMARY KEY, body BLOB NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 1<<20)
	for range megabytes {
		if _, err = rand.Read(body); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`INSERT INTO blobs (body) VALUES (?)`, body); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func countBlobs(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // read-only
	var n int
	if err = db.QueryRow(`SELECT COUNT(*) FROM blobs`).Scan(&n); err != nil {
		t.Fatalf("read the snapshot: %v", err)
	}
	return n
}

func freeBytes(t *testing.T, dir string) int64 {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	return int64(st.Bfree) * st.Bsize
}

// The server is down while an update copies the database, so the copy must
// not take the time to write the database again where files can be cloned.
// CLOUDFIELD_SNAPSHOT_TEST_MB sets the database's size, to time a large one.
func TestSnapshotFileSharesTheDatabasesBlocks(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "--reflink=always", "--", probe, probe+".clone").CombinedOutput(); err != nil {
		t.Skipf("%s does not clone files: %v: %s", dir, err, out)
	}
	megabytes := 64
	if v := os.Getenv("CLOUDFIELD_SNAPSHOT_TEST_MB"); v != "" {
		var err error
		if megabytes, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "cloudfield.db")
	if err := writeBlobs(t, path, megabytes).Close(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("sync", "--file-system", dir).Run(); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(dir, "cloudfield.db.pre-update")
	before := freeBytes(t, dir)
	start := time.Now()
	if err := SnapshotFile(path, snap); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	if err := exec.Command("sync", "--file-system", dir).Run(); err != nil {
		t.Fatal(err)
	}
	used := max(before-freeBytes(t, dir), 0)
	t.Logf("snapshot of a %d MB database took %s and %d MB of disk", megabytes, took.Round(time.Millisecond), used>>20)
	if used > int64(megabytes)<<19 {
		t.Fatalf("the snapshot of a %d MB database took %d MB of disk, so it was written again, in %s", megabytes, used>>20, took)
	}
	if got := countBlobs(t, snap); got != megabytes {
		t.Fatalf("the snapshot holds %d rows, want %d", got, megabytes)
	}
}

// A killed server leaves committed rows in the write-ahead log beside the
// database file. A snapshot of the file alone would lose them.
func TestSnapshotFileHoldsWhatAKilledServerLeftInTheLog(t *testing.T) {
	t.Parallel()
	live := filepath.Join(t.TempDir(), "cloudfield.db")
	writeBlobs(t, live, 3)
	dir := t.TempDir()
	path := filepath.Join(dir, "cloudfield.db")
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(live + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("the killed server left no write-ahead log to test with: %v", err)
	}
	snap := filepath.Join(dir, "cloudfield.db.pre-update")
	if err := SnapshotFile(path, snap); err != nil {
		t.Fatal(err)
	}
	if got := countBlobs(t, snap); got != 3 {
		t.Fatalf("the snapshot holds %d rows, want the 3 the killed server committed", got)
	}
}

// A snapshot taken while a server still has the database open, as when a
// stop was cut short, holds every committed row.
func TestSnapshotFileOfADatabaseStillOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "cloudfield.db")
	writeBlobs(t, path, 3)
	snap := filepath.Join(dir, "cloudfield.db.pre-update")
	if err := SnapshotFile(path, snap); err != nil {
		t.Fatal(err)
	}
	if got := countBlobs(t, snap); got != 3 {
		t.Fatalf("the snapshot holds %d rows, want 3", got)
	}
}
