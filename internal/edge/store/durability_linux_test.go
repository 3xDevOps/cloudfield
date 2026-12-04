package edgestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	xunix "golang.org/x/sys/unix"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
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

// An ordinary write commits without an fsync: its WAL pages stay dirty.
func TestOrdinaryWriteDoesNotSync(t *testing.T) {
	s, wal := durabilityStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	writes := []struct {
		name  string
		write func() error
	}{
		{"CreateDeviceAuth", func() error {
			return s.CreateDeviceAuth(ctx, DeviceAuth{CodeHash: "code", UserCodeHash: "user", Label: "laptop",
				Key: "ssh-ed25519 AAAA", CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour)})
		}},
		{"EnrollServer with a new name", func() error {
			_, _, err := s.EnrollServer(ctx, serverA, "renamed", edgeproto.PolicyAccount, testEnrollment)
			return err
		}},
	}
	for _, w := range writes {
		fsync(t, wal)
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if dirtyPages(t, wal) == 0 {
			t.Errorf("%s synced the WAL to disk, want an ordinary write left unsynced", w.name)
		}
	}
}

// A write that takes access away fsyncs the WAL, and with it every
// ordinary write before it.
func TestAccessRemovingWriteSyncs(t *testing.T) {
	s, wal := durabilityStore(t)
	ctx := context.Background()
	a := owner()
	claim(t, s, serverA, "alpha", a)
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	addDevice(t, s, id, "device", "device-token")
	if err := s.CreateSession(ctx, "session", "session-token", id, "", testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	writes := []struct {
		name  string
		write func() error
	}{
		{"SignIn", func() error { _, err := s.SignIn(ctx, a, testNow.Add(time.Minute)); return err }},
		{"DeleteSession", func() error { return s.DeleteSession(ctx, "session") }},
		{"DeleteDevice", func() error { return s.DeleteDevice(ctx, id, "device") }},
		{"EnrollServer with a new access policy", func() error {
			_, _, err := s.EnrollServer(ctx, serverA, "alpha", edgeproto.PolicyApprovedDevices, testEnrollment)
			return err
		}},
		{"RecordReach", func() error { return s.RecordReach(ctx, serverA, a) }},
		{"BlockServer", func() error { return s.BlockServer(ctx, serverB, testNow) }},
		{"UnblockServer", func() error { return s.UnblockServer(ctx, serverB) }},
		{"DropOwner", func() error { return s.DropOwner(ctx, serverA) }},
		{"DeleteServer", func() error { return s.DeleteServer(ctx, serverA) }},
	}
	for i, w := range writes {
		if err := s.CreateDeviceAuth(ctx, DeviceAuth{CodeHash: "code" + strconv.Itoa(i), UserCodeHash: "user" + strconv.Itoa(i),
			Label: "laptop", Key: "ssh-ed25519 AAAA", CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if dirtyPages(t, wal) == 0 {
			t.Fatalf("before %s: an ordinary write left no dirty WAL page", w.name)
		}
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if n := dirtyPages(t, wal); n != 0 {
			t.Errorf("%s left %d WAL pages unsynced, want the WAL on disk", w.name, n)
		}
	}
}
