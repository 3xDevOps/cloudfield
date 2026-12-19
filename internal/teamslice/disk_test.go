package teamslice

import (
	"maps"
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
	// Team A holds over 3 times its protected bytes and is still above
	// them after every step, team C holds 1.5 times, team B is inside.
	teams := []TeamDisk{
		{Key: teamC, UsedBytes: 12 * gib, ProtectedBytes: 8 * gib},
		{Key: teamB, UsedBytes: 8 * gib, ProtectedBytes: 8 * gib},
		{Key: teamA, UsedBytes: 26 * gib, ProtectedBytes: 8 * gib},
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

// A team gives only down to its protected bytes: what the steps before
// free is counted off what it held, and once that is at or under its
// protected bytes nothing more of it is a step and its writers run on.
func TestDiskOrderStopsAtProtectedBytes(t *testing.T) {
	items := func(cache int64, receipt bool) []DiskItem {
		return []DiskItem{
			{Team: teamB, Kind: SleepingSandbox, ID: "b-sandbox", Bytes: 2000, Receipt: receipt},
			{Team: teamB, Kind: CacheCopy, ID: "b-cache", Bytes: cache},
		}
	}
	for name, c := range map[string]struct {
		protected int64
		items     []DiskItem
		want      []string
	}{
		"over by one byte":                    {5999, items(3000, true), []string{"b-cache"}},
		"at its protected bytes after a step": {3000, items(3000, true), []string{"b-cache"}},
		"a byte over after a step":            {2999, items(3000, true), []string{"b-cache", "b-sandbox"}},
		"still over after every step":         {999, items(3000, true), []string{"b-cache", "b-sandbox", "pause tbbbbbbbbbbbb"}},
		"over with no receipt":                {2999, items(3000, false), []string{"b-cache", "pause tbbbbbbbbbbbb"}},
		"a step larger than all it holds":     {5999, items(9000, true), []string{"b-cache"}},
		"a step of a size below zero":         {5999, items(-9000, true), []string{"b-cache", "b-sandbox"}},
	} {
		teams := []TeamDisk{{Key: teamB, UsedBytes: 6000, ProtectedBytes: c.protected}}
		if got := stepNames(DiskOrder(c.items, teams)); !slices.Equal(got, c.want) {
			t.Errorf("%s: order = %q, want %q", name, got, c.want)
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

// What a removal quarantined is kept for its receipt and is no longer the
// team's use: a team that comes back is charged for what it holds now.
func TestAccountLeavesQuarantineOut(t *testing.T) {
	data := t.TempDir()
	write := func(entry string, size int) {
		t.Helper()
		dir, _ := Dir(data, teamA)
		if err := os.MkdirAll(filepath.Join(dir, entry), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry, "disk.img"), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("s1", 9000)
	write("s2", 8000)
	sizes, _, err := Account(data, teamA)
	if err != nil || !maps.Equal(sizes, map[string]int64{"s1": 9000, "s2": 8000}) {
		t.Fatalf("control: before the removal Account = %v, %v", sizes, err)
	}
	removed, err := RemoveTeam(data, teamA, func(string) bool { return false })
	if err != nil || len(removed.Quarantined) != 2 {
		t.Fatalf("RemoveTeam = %+v, %v", removed, err)
	}
	write("s3", 2000)
	sizes, uncounted, err := Account(data, teamA)
	if err != nil || uncounted || !maps.Equal(sizes, map[string]int64{"s3": 2000}) {
		t.Fatalf("Account = %v, uncounted %v, %v; want only what the team holds now", sizes, uncounted, err)
	}
	var used int64
	for _, size := range sizes {
		used += size
	}
	steps := DiskOrder(
		[]DiskItem{{Team: teamA, Kind: SleepingSandbox, ID: "s3", Bytes: sizes["s3"], Receipt: true}},
		[]TeamDisk{{Key: teamA, UsedBytes: used, ProtectedBytes: 4000}},
	)
	if got := stepNames(steps); !slices.Equal(got, []string{"over own reserve"}) {
		t.Fatalf("order = %q for a team inside its protected bytes", got)
	}
	// A folder of that name inside an entry is the entry's own.
	write(filepath.Join("s3", "quarantine"), 500)
	if sizes, _, err = Account(data, teamA); err != nil || sizes["s3"] != 2500 {
		t.Fatalf("Account = %v, %v with a folder named quarantine inside an entry", sizes, err)
	}
	// A file the team still holds under another name is the team's, though
	// quarantine has it too.
	dir, _ := Dir(data, teamA)
	kept := filepath.Join(dir, "quarantine", filepath.FromSlash(removed.Quarantined[0]), "disk.img")
	if err = os.Link(kept, filepath.Join(dir, "s3", "linked.img")); err != nil {
		t.Fatal(err)
	}
	if sizes, _, err = Account(data, teamA); err != nil || !maps.Equal(sizes, map[string]int64{"s3": 2500 + 9000}) {
		t.Fatalf("Account = %v, %v with a file linked from quarantine", sizes, err)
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
