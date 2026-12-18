package teamslice

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func stepNames(steps []DiskStep) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		switch s.Kind {
		case Reclaim:
			out[i] = s.Item.ID
		case PauseWriters:
			out[i] = "pause " + s.Team.String()
		case OverOwnReserve:
			out[i] = "over own reserve"
		}
	}
	return out
}

func TestDiskOrder(t *testing.T) {
	// Team A holds 3 times its protected bytes, team C 1.5 times, team B
	// is inside.
	teams := []TeamDisk{
		{Key: teamC, UsedBytes: 12 * gib, ProtectedBytes: 8 * gib},
		{Key: teamB, UsedBytes: 8 * gib, ProtectedBytes: 8 * gib},
		{Key: teamA, UsedBytes: 24 * gib, ProtectedBytes: 8 * gib},
	}
	items := []DiskItem{
		{Team: teamB, Kind: CacheCopy, ID: "b-cache"},
		{Team: teamB, Kind: SleepingSandbox, ID: "b-sandbox", Receipt: true},
		{Team: teamA, Kind: SleepingSandbox, ID: "a-light-member-large", Bytes: 9 * gib, MemberHeldBytes: 9 * gib, Receipt: true},
		{Team: teamA, Kind: SleepingSandbox, ID: "a-heavy-member-small", Bytes: 2 * gib, MemberHeldBytes: 12 * gib, Receipt: true},
		{Team: teamA, Kind: SleepingSandbox, ID: "a-heavy-member-large", Bytes: 6 * gib, MemberHeldBytes: 12 * gib, Receipt: true},
		{Team: teamA, Kind: SleepingSandbox, ID: "a-no-receipt", Bytes: 30 * gib, MemberHeldBytes: 30 * gib},
		{Team: teamA, Kind: MemoryImage, ID: "a-image"},
		{Team: teamA, Kind: SleepingCacheLayer, ID: "a-layer"},
		{Team: teamA, Kind: CacheCopy, ID: "a-cache"},
		{Team: teamC, Kind: CacheCopy, ID: "c-cache"},
		{Kind: OwnBytes, ID: "spare"},
		{Kind: OwnBytes, ID: "environment-cache"},
	}
	want := []string{
		"spare", "environment-cache",
		"a-cache", "a-layer", "a-image", "a-heavy-member-large", "a-heavy-member-small", "a-light-member-large", "pause taaaaaaaaaaaa",
		"c-cache", "pause tcccccccccccc",
	}
	if got := stepNames(DiskOrder(items, teams)); !slices.Equal(got, want) {
		t.Fatalf("order = %q\nwant    %q", got, want)
	}
}

// On a short machine nothing of a team inside its protected bytes is a
// step, whatever its neighbour holds.
func TestDiskOrderSparesATeamInsideItsProtectedBytes(t *testing.T) {
	teams := []TeamDisk{
		{Key: teamA, UsedBytes: 500 * gib, ProtectedBytes: 8 * gib},
		{Key: teamB, UsedBytes: 8 * gib, ProtectedBytes: 8 * gib},
	}
	items := []DiskItem{
		{Team: teamB, Kind: CacheCopy, ID: "b-cache"},
		{Team: teamB, Kind: SleepingCacheLayer, ID: "b-layer"},
		{Team: teamB, Kind: MemoryImage, ID: "b-image"},
		{Team: teamB, Kind: SleepingSandbox, ID: "b-sandbox", Receipt: true},
		{Team: teamA, Kind: CacheCopy, ID: "a-cache"},
	}
	for _, step := range DiskOrder(items, teams) {
		if step.Team == teamB || step.Item.Team == teamB {
			t.Fatalf("a step touches team B: %+v", step)
		}
	}
}

// With no team above its protected bytes the machine is short by its own
// doing: its own bytes go, then it alerts, and no team gives anything.
func TestDiskOrderOverOwnReserve(t *testing.T) {
	teams := []TeamDisk{{Key: teamA, UsedBytes: 8 * gib, ProtectedBytes: 8 * gib}}
	items := []DiskItem{
		{Team: teamA, Kind: CacheCopy, ID: "a-cache"},
		{Kind: OwnBytes, ID: "spare"},
	}
	if got := stepNames(DiskOrder(items, teams)); !slices.Equal(got, []string{"spare", "over own reserve"}) {
		t.Fatalf("order = %q", got)
	}
}

// A team with bytes here and no sandbox left has no protected bytes: it
// is above them and goes first.
func TestDiskOrderWithNoProtectedBytes(t *testing.T) {
	teams := []TeamDisk{
		{Key: teamA, UsedBytes: 24 * gib, ProtectedBytes: 8 * gib},
		{Key: teamB, UsedBytes: gib},
	}
	items := []DiskItem{
		{Team: teamA, Kind: CacheCopy, ID: "a-cache"},
		{Team: teamB, Kind: CacheCopy, ID: "b-cache"},
	}
	want := []string{"b-cache", "pause tbbbbbbbbbbbb", "a-cache", "pause taaaaaaaaaaaa"}
	if got := stepNames(DiskOrder(items, teams)); !slices.Equal(got, want) {
		t.Fatalf("order = %q\nwant    %q", got, want)
	}
}

func TestWriteCap(t *testing.T) {
	got, err := WriteCapProperty("/dev/nvme1n1", 50<<20)
	if err != nil || got != "IOWriteBandwidthMax=/dev/nvme1n1 52428800" {
		t.Fatalf("WriteCapProperty = %q, %v", got, err)
	}
	for _, device := range []string{"", "nvme1n1", "/dev/sda 1\nCPUWeight=10000", "/dev/sd a", "/sys/x"} {
		if got, err := WriteCapProperty(device, 1); err == nil {
			t.Errorf("WriteCapProperty(%q) = %q", device, got)
		}
	}
	if got, err := WriteCapProperty("/dev/sda", 0); err == nil {
		t.Errorf("a rate of 0 = %q", got)
	}
	// 20 GiB of reserve over 40 writers and one 5 s interval.
	if got := MaxWriteRate(20*gib, 40); got != 20*gib/200 {
		t.Fatalf("MaxWriteRate = %d", got)
	}
	if got := MaxWriteRate(20*gib, 0); got != 20*gib/5 {
		t.Fatalf("MaxWriteRate with no writer = %d", got)
	}
}

func TestAccountCountsOneTeam(t *testing.T) {
	data := t.TempDir()
	write := func(path string, size int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dirA, _ := Dir(data, teamA)
	dirB, _ := Dir(data, teamB)
	write(filepath.Join(dirA, "s1", "disk.img"), 3000)
	write(filepath.Join(dirA, "s1", "layers", "0"), 500)
	write(filepath.Join(dirA, "s2", "disk.img"), 70)
	write(filepath.Join(dirB, "s1", "disk.img"), 1<<20)
	// A link out of the folder is a name, not the bytes it points at.
	if err := os.Symlink(filepath.Join(dirB, "s1"), filepath.Join(dirA, "s3")); err != nil {
		t.Fatal(err)
	}
	sizes, uncounted, err := Account(data, teamA)
	if err != nil || uncounted {
		t.Fatalf("Account: %v, uncounted %v", err, uncounted)
	}
	if sizes["s1"] != 3500 || sizes["s2"] != 70 || sizes["s3"] >= 1<<20 {
		t.Fatalf("sizes = %v", sizes)
	}
	sizes, _, err = Account(data, teamC)
	if err != nil || len(sizes) != 0 {
		t.Fatalf("a team with no folder: %v, %v", sizes, err)
	}
	if _, _, err := Account(data, "../teams"); err == nil {
		t.Fatal("an invalid key: no error")
	}
}
