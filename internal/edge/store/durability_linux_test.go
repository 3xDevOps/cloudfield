package edgestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	xunix "golang.org/x/sys/unix"
)

// dirtyPages counts path's page-cache pages not yet written to disk.
func dirtyPages(t *testing.T, path string) uint64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read-only
	var cs xunix.Cachestat_t
	if err := xunix.Cachestat(uint(f.Fd()), &xunix.CachestatRange{}, &cs, 0); err != nil {
		if errors.Is(err, xunix.ENOSYS) {
			t.Skip("cachestat(2) needs Linux 6.5")
		}
		if errors.Is(err, xunix.EPERM) {
			t.Skip("cachestat(2) is refused here (a seccomp profile): ", err)
		}
		t.Fatal(err)
	}
	return cs.Dirty
}

func fsync(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read-only
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

// durabilityStore opens a store and returns it with its WAL's path, in a
// directory whose filesystem reports a write's pages dirty until an fsync.
func durabilityStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dirtyPages(t, probe) == 0 {
		t.Skip("the filesystem under", dir, "reports no dirty pages")
	}
	fsync(t, probe)
	if dirtyPages(t, probe) != 0 {
		t.Skip("the filesystem under", dir, "reports dirty pages after an fsync")
	}
	s, err := Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() }) //nolint:errcheck // test cleanup
	return s, filepath.Join(dir, "edge.db-wal")
}

// A write at synchronous FULL fsyncs the WAL, and with it the ordinary
// writes before it. Background writeback can only clean pages early, so
// the test skips when it already cleaned the ordinary write's, and the
// check after the full write cannot fail for it.
func TestFullWriteSyncsTheWAL(t *testing.T) {
	s, wal := durabilityStore(t)
	ctx := context.Background()
	a := owner()
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	addDevice(t, s, id, "device", "device-token")
	if err := s.CreateDeviceAuth(ctx, DeviceAuth{CodeHash: "code", UserCodeHash: "user", Label: "laptop",
		Key: "ssh-ed25519 AAAA", CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if dirtyPages(t, wal) == 0 {
		t.Skip("writeback cleaned the WAL before the full write")
	}
	if err := s.DeleteDevice(ctx, id, "device"); err != nil {
		t.Fatal(err)
	}
	if n := dirtyPages(t, wal); n != 0 {
		t.Errorf("DeleteDevice left %d WAL pages unsynced, want the WAL on disk", n)
	}
}
