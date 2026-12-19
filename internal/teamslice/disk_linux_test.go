package teamslice

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// A VM's disk is a file as long as the disk's capacity that holds only
// what the guest has written. A team is charged what is stored.
func TestAccountCountsWhatADiskStores(t *testing.T) {
	const capacity, protected = 16 << 20, 4 << 20
	data := t.TempDir()
	dir, _ := Dir(data, teamA)
	path := filepath.Join(dir, "s1", "data.img")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	disk, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	write := func(at int64, size int) {
		t.Helper()
		if _, err := disk.WriteAt(slices.Repeat([]byte{1}, size), at); err != nil {
			t.Fatal(err)
		}
		if err := disk.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() int64 {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != capacity {
			t.Fatalf("the disk is %d bytes long, want %d", info.Size(), capacity)
		}
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	held := func() int64 {
		t.Helper()
		sizes, uncounted, err := Account(data, teamA)
		if err != nil || uncounted {
			t.Fatalf("Account: %v, uncounted %v", err, uncounted)
		}
		return sizes["s1"]
	}
	if err := disk.Truncate(capacity); err != nil {
		t.Fatal(err)
	}
	write(0, 1<<20)
	first := stored()
	if first >= capacity/2 {
		t.Skipf("this filesystem stores %d bytes for 1 MiB written to a %d-byte file: it keeps no holes", first, capacity)
	}
	if got := held(); got != first || got < 1<<20 {
		t.Fatalf("Account = %d for a disk that stores %d of its %d bytes", got, first, capacity)
	}
	// Inside its protected bytes the team gives nothing, its sleeping
	// sandbox with a receipt included.
	order := func() []string {
		return stepNames(DiskOrder(
			[]DiskItem{{Team: teamA, Kind: SleepingSandbox, ID: "s1", Bytes: held(), Receipt: true}},
			[]TeamDisk{{Key: teamA, UsedBytes: held(), ProtectedBytes: protected}},
		))
	}
	if got := order(); !slices.Equal(got, []string{"over own reserve"}) {
		t.Fatalf("order = %q for a team that stores %d of %d protected bytes", got, held(), protected)
	}
	// Writing into a hole raises the reading and not the length.
	write(8<<20, 4<<20)
	second := stored()
	if got := held(); got != second || second < first+4<<20 {
		t.Fatalf("Account = %d after 4 MiB more, the disk stores %d, it stored %d", got, second, first)
	}
	if got := order(); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("control: order = %q for a team that stores %d of %d protected bytes", got, held(), protected)
	}
}
