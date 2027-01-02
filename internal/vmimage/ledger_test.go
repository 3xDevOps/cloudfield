package vmimage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// bandStore is a store on a 100 GiB filesystem of a 32 GiB host: it keeps
// 5 GiB, launches stop at 15 GiB free and optional writes at 19 GiB.
func bandStore(t *testing.T) (*Store, *atomic.Uint64) {
	t.Helper()
	s := openStore(t, nil)
	free := new(atomic.Uint64)
	s.ledger = disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free.Load()}, nil
	}, 0, 32<<30)
	return s, free
}

func TestWarmBuildsABaseOnlyWithRoomToSpare(t *testing.T) {
	needTools(t, "mkfs.ext4")
	s, free := bandStore(t)
	ref, _, _ := push(t, testImage(t, goruntime.GOARCH, standardLayers(t)...))
	free.Store(23 << 30)
	var short *disk.Shortage
	if err := s.Warm(t.Context(), ref); !errors.As(err, &short) {
		t.Fatalf("Warm without room = %v, want the ledger's refusal", err)
	}
	if _, err := s.LookupBase(ref); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("a refused Warm left a base: %v", err)
	}
	free.Store(25 << 30)
	if err := s.Warm(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupBase(ref); err != nil {
		t.Fatal(err)
	}
	free.Store(0)
	if err := s.Warm(t.Context(), ref); err != nil || s.ledger.Booked() != 0 {
		t.Fatalf("Warm of a built base = %v with %d bytes booked, want nothing left to do", err, s.ledger.Booked())
	}
}

func TestBuildsBookTheirRoomAndStopAtTheirOwnLines(t *testing.T) {
	needTools(t, "mkfs.ext4")
	s, free := bandStore(t)
	home := t.TempDir()
	const unit = ".local/bin/agent"
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, unit), []byte("agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	var filled atomic.Int32
	fill := func(_ context.Context, dir string) error {
		filled.Add(1)
		return os.WriteFile(filepath.Join(dir, "f"), []byte("checkout"), 0o644)
	}
	need := func(context.Context) (uint64, error) { return 1 << 30, nil }
	prepared := func(class disk.Class, key string) error {
		pin := filepath.Join(t.TempDir(), "pin")
		_, err := s.pinPrepared(t.Context(), class, key, 64<<20, need, fill, func(string) string { return pin })
		return err
	}
	helper := filepath.Join(t.TempDir(), "cloudfield-internal")
	if err := os.WriteFile(helper, []byte("helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	refused := func(what string, err error) {
		t.Helper()
		var short *disk.Shortage
		if !errors.As(err, &short) || !strings.Contains(short.What, what) {
			t.Errorf("%s without room = %v, want it refused with the ledger's figures", what, err)
		}
	}

	// Between the lines of a launch and of an optional write. A checkout
	// disk books the clone and its copy into the disk, 1 GiB each, before
	// the clone is written.
	free.Store(17 << 30)
	refused("an agent program's disk", s.BuildProgram(home, "agent", unit))
	refused("a prepared checkout disk", s.KeepCheckoutDisk(t.Context(), "ws", "1000-1000", "kept", 64<<20, need, fill))
	if filled.Load() != 0 {
		t.Error("a checkout disk built ahead wrote its clone before it was refused")
	}
	if err := prepared(disk.Growth, "launch"); err != nil {
		t.Errorf("a launch's prepared disk above the growth line: %v", err)
	}
	free.Store(17<<30 - 1)
	refused("a prepared checkout disk", prepared(disk.Growth, "short"))

	// In the room kept for memory saves, and then below the reserve.
	free.Store(10 << 30)
	refused("a prepared checkout disk", prepared(disk.Growth, "second"))
	if filled.Load() != 1 {
		t.Errorf("%d clones were written, want only that of the build with room", filled.Load())
	}
	free.Store(1 << 30)
	if _, err := s.HelperDisk(t.Context(), helper, filepath.Join(t.TempDir(), "helper.raw")); err != nil {
		t.Errorf("the helper disk no VM starts without, below the reserve: %v", err)
	}

	free.Store(80 << 30)
	if err := s.BuildProgram(home, "agent", unit); err != nil {
		t.Errorf("a program disk with room: %v", err)
	}
	if err := s.KeepCheckoutDisk(t.Context(), "ws", "1000-1000", "kept", 64<<20, need, fill); err != nil {
		t.Errorf("a kept prepared disk with room: %v", err)
	}
	if booked := s.ledger.Booked(); booked != 0 {
		t.Errorf("finished and refused builds left %d bytes booked", booked)
	}
	if left, _ := os.ReadDir(s.tmpDir()); len(left) != 0 {
		t.Errorf("finished and refused builds left %d entries in the store's work directory", len(left))
	}
}

// A launch that joins a build a checkout disk built ahead started must not
// take that build's refusal: it has its own, lower line.
func TestALaunchIsNotRefusedAtTheLineOfTheBuildAheadItJoined(t *testing.T) {
	needTools(t, "mkfs.ext4")
	s, free := bandStore(t)
	// The fallback from XFS would measure a third time.
	ext4Only(s)
	free.Store(18 << 30)
	measuring, measured := make(chan struct{}, 2), make(chan struct{})
	need := func(ctx context.Context) (uint64, error) {
		measuring <- struct{}{}
		select {
		case <-measured:
			return 1 << 20, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	fill := func(_ context.Context, dir string) error {
		return os.WriteFile(filepath.Join(dir, "f"), []byte("checkout"), 0o644)
	}
	ahead, launch := make(chan error, 1), make(chan error, 1)
	go func() { ahead <- s.KeepCheckoutDisk(context.Background(), "ws", "1000-1000", "k", 64<<20, need, fill) }()
	<-measuring
	pin := filepath.Join(t.TempDir(), "pin")
	go func() {
		_, err := s.pinPrepared(context.Background(), disk.Growth, "k", 64<<20, need, fill, func(string) string { return pin })
		launch <- err
	}()
	// Long enough for the launch to join the build, which nothing signals.
	time.Sleep(200 * time.Millisecond)
	close(measured)
	var short *disk.Shortage
	if err := <-ahead; !errors.As(err, &short) || short.Class != disk.Optional {
		t.Fatalf("a build ahead under its line = %v, want it refused", err)
	}
	if err := <-launch; err != nil {
		t.Fatalf("a launch above its own line: %v", err)
	}
	if _, err := os.Stat(pin); err != nil {
		t.Fatalf("the launch got no disk: %v", err)
	}
}

func TestACacheDiskCopiedForAStartMayUseTheSaveBandAndNotTheReserve(t *testing.T) {
	needTools(t, "cp")
	s, free := bandStore(t)
	cache := Disk{Path: filepath.Join(t.TempDir(), "cache.img"), Format: FormatRaw}
	if err := os.WriteFile(cache.Path, []byte(strings.Repeat("c", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(cache.Path, cache.Path+".promoting"); err != nil {
		t.Fatal(err)
	}

	free.Store(5 << 30)
	err := s.UnshareCache(t.Context(), cache)
	var short *disk.Shortage
	if !errors.As(err, &short) || short.Class != disk.Save {
		t.Fatalf("a copy at the reserve = %v, want it refused", err)
	}
	if linked, _ := linkedElsewhere(cache.Path); !linked {
		t.Fatal("a refused copy replaced the disk")
	}

	free.Store(10 << 30)
	if err = s.UnshareCache(t.Context(), cache); err != nil {
		t.Fatalf("a copy in the room kept for memory saves: %v", err)
	}
	if linked, _ := linkedElsewhere(cache.Path); linked {
		t.Fatal("the disk still shares the file a promotion reads")
	}
	if booked := s.ledger.Booked(); booked != 0 {
		t.Fatalf("the copy left %d bytes booked", booked)
	}
}

// A person asked for the save, so it has a launch's line and not that of the
// work the server can skip.
func TestSavingAnEnvironmentStopsAtTheLineOfALaunch(t *testing.T) {
	s, free := bandStore(t)
	root := Disk{Path: filepath.Join(t.TempDir(), "root.raw"), Format: FormatRaw}
	if err := os.WriteFile(root.Path, []byte(strings.Repeat("r", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}

	free.Store(17 << 30)
	release, err := s.BookSave(root, Base{})
	if err != nil {
		t.Fatalf("a save with the room a launch needs: %v", err)
	}
	release()

	free.Store(15 << 30)
	var short *disk.Shortage
	if _, err = s.BookSave(root, Base{}); !errors.As(err, &short) || short.Class != disk.Growth {
		t.Fatalf("a save into the room kept for memory saves = %v, want it refused", err)
	}
}
