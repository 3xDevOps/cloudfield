package teamslice

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func plant(t *testing.T, data string, key teamkey.Key, entries ...string) string {
	t.Helper()
	dir, err := Dir(data, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.MkdirAll(filepath.Join(dir, e), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e, "disk.img"), []byte(e), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}

// kept is the names of what a removal quarantined, which it returns each
// under the removal's own folder, and that folder.
func kept(t *testing.T, quarantined []string) (generation string, entries []string) {
	t.Helper()
	for _, q := range quarantined {
		dir, entry := path.Split(q)
		dir = path.Clean(dir)
		if dir == "." || dir == ".." || strings.Contains(dir, "/") || generation != "" && dir != generation {
			t.Fatalf("quarantined %q: not one removal's folder and a name", quarantined)
		}
		generation = dir
		entries = append(entries, entry)
	}
	return generation, entries
}

// After a team is removed from a machine its folder holds only the
// sources that had no receipt, in quarantine, and its neighbour's folder
// is as it was.
func TestRemoveTeamKeepsOnlySourcesWithNoReceipt(t *testing.T) {
	data := t.TempDir()
	dirA := plant(t, data, teamA, "s1", "s2", "s3", "unknown")
	dirB := plant(t, data, teamB, "s1", "s2")
	receipts := map[string]bool{"s1": true, "s3": true}

	done, err := RemoveTeam(data, teamA, func(entry string) bool { return receipts[entry] })
	if err != nil {
		t.Fatal(err)
	}
	generation, entries := kept(t, done.Quarantined)
	if !slices.Equal(done.Deleted, []string{"s1", "s3"}) || !slices.Equal(entries, []string{"s2", "unknown"}) {
		t.Fatalf("removal = %+v", done)
	}
	if got := names(t, dirA); !slices.Equal(got, []string{"quarantine"}) {
		t.Fatalf("team A's folder holds %q", got)
	}
	quarantined, err := Quarantined(data, teamA)
	if err != nil || !slices.Equal(quarantined, done.Quarantined) {
		t.Fatalf("Quarantined = %q, %v; the removal returned %q", quarantined, err, done.Quarantined)
	}
	if b, err := os.ReadFile(filepath.Join(dirA, "quarantine", generation, "s2", "disk.img")); err != nil || string(b) != "s2" {
		t.Fatalf("quarantined source: %q, %v", b, err)
	}
	if got := names(t, dirB); !slices.Equal(got, []string{"s1", "s2"}) {
		t.Fatalf("team B's folder holds %q after team A's removal", got)
	}
}

func TestRemoveTeamWithEveryReceiptRemovesTheFolder(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1", "s2")
	done, err := RemoveTeam(data, teamA, func(string) bool { return true })
	if err != nil || len(done.Deleted) != 2 || len(done.Quarantined) != 0 {
		t.Fatalf("removal = %+v, %v", done, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if done, err := RemoveTeam(data, teamA, func(string) bool { return true }); err != nil || len(done.Deleted) != 0 {
		t.Fatalf("a second removal = %+v, %v", done, err)
	}
}

// A later removal neither deletes nor replaces what an earlier one
// quarantined, whatever receipt is claimed for its name: each removal
// keeps what it found under a folder of its own, so a source named like
// an earlier one is kept beside it and each waits for its own receipt.
func TestRemoveTeamKeepsEachRemovalApart(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1")
	never := func(string) bool { return false }
	first, err := RemoveTeam(data, teamA, never)
	if _, entries := kept(t, first.Quarantined); err != nil || !slices.Equal(entries, []string{"s1"}) {
		t.Fatalf("the first removal: %+v, %v", first, err)
	}
	plant(t, data, teamA, "s1", "s4")
	if err = os.WriteFile(filepath.Join(dir, "s1", "disk.img"), []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := RemoveTeam(data, teamA, func(entry string) bool { return entry == "quarantine" })
	if _, entries := kept(t, second.Quarantined); err != nil || !slices.Equal(entries, []string{"s1", "s4"}) || len(second.Deleted) != 0 {
		t.Fatalf("the second removal: %+v, %v", second, err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"quarantine"}) {
		t.Fatalf("the team's folder holds %q after its second removal", got)
	}
	held := func() map[string]string {
		t.Helper()
		listed, qerr := Quarantined(data, teamA)
		if qerr != nil {
			t.Fatal(qerr)
		}
		out := map[string]string{}
		for _, entry := range listed {
			b, rerr := os.ReadFile(filepath.Join(dir, "quarantine", filepath.FromSlash(entry), "disk.img"))
			if rerr != nil {
				t.Fatal(rerr)
			}
			out[entry] = string(b)
		}
		return out
	}
	both := map[string]string{first.Quarantined[0]: "s1", second.Quarantined[0]: "second", second.Quarantined[1]: "s4"}
	if got := held(); len(both) != 3 || !maps.Equal(got, both) {
		t.Fatalf("quarantine holds %q, want %q", got, both)
	}
	again, err := RemoveTeam(data, teamA, never)
	if err != nil || len(again.Quarantined)+len(again.Deleted) != 0 {
		t.Fatalf("the removal again: %+v, %v", again, err)
	}
	if got := held(); !maps.Equal(got, both) {
		t.Fatalf("quarantine holds %q after the removal again, want %q", got, both)
	}

	// A receipt for the first s1 deletes that one and no other.
	if err = DeleteQuarantined(data, teamA, first.Quarantined[0]); err != nil {
		t.Fatal(err)
	}
	delete(both, first.Quarantined[0])
	if got := held(); !maps.Equal(got, both) {
		t.Fatalf("quarantine holds %q after the first s1 went, want %q", got, both)
	}
	generation, _ := kept(t, second.Quarantined)
	for _, entry := range []string{"s1", first.Quarantined[0], generation, generation + "/../" + generation + "/s1", "/" + second.Quarantined[0], second.Quarantined[0] + "/disk.img"} {
		if DeleteQuarantined(data, teamA, entry) == nil {
			t.Errorf("DeleteQuarantined(%q): no error", entry)
		}
	}
	if got := held(); !maps.Equal(got, both) {
		t.Fatalf("quarantine holds %q after the refusals, want %q", got, both)
	}
}

// A receipt can come late, and twice. The name it was given for is never
// given again, so it cannot act on what a later removal kept: not after
// everything before was cleared, and not after the newest went.
func TestAnOldReceiptNeverActsOnALaterRemoval(t *testing.T) {
	data := t.TempDir()
	never := func(string) bool { return false }
	remove := func(content string) string {
		t.Helper()
		dir := plant(t, data, teamA, "s1")
		if err := os.WriteFile(filepath.Join(dir, "s1", "disk.img"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		done, err := RemoveTeam(data, teamA, never)
		if err != nil || len(done.Quarantined) != 1 {
			t.Fatalf("RemoveTeam = %+v, %v", done, err)
		}
		return done.Quarantined[0]
	}
	holds := func(entry, content string) {
		t.Helper()
		dir, _ := Dir(data, teamA)
		b, err := os.ReadFile(filepath.Join(dir, "quarantine", filepath.FromSlash(entry), "disk.img"))
		if err != nil || string(b) != content {
			t.Fatalf("quarantined %s holds %q, %v; want %q", entry, b, err, content)
		}
	}

	// Everything before was cleared, the team's folder with it.
	first := remove("first")
	if err := DeleteQuarantined(data, teamA, first); err != nil {
		t.Fatal(err)
	}
	second := remove("second")
	if second == first {
		t.Fatalf("a later removal reuses the name %q", first)
	}
	if DeleteQuarantined(data, teamA, first) == nil {
		t.Fatalf("the receipt for %q came again and was acted on", first)
	}
	holds(second, "second")

	// The newest went while an older one is held.
	third := remove("third")
	if err := DeleteQuarantined(data, teamA, third); err != nil {
		t.Fatal(err)
	}
	fourth := remove("fourth")
	if fourth == third || fourth == second || fourth == first {
		t.Fatalf("a later removal reuses a name: %q after %q, %q, %q", fourth, first, second, third)
	}
	if DeleteQuarantined(data, teamA, third) == nil {
		t.Fatalf("the receipt for %q came again and was acted on", third)
	}
	holds(second, "second")
	holds(fourth, "fourth")
}

// A removal that cannot move its first entry leaves no empty folder of
// its own in quarantine.
func TestRemoveTeamLeavesNoEmptyRemovalBehind(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root moves an entry out of a folder it may not write")
	}
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1")
	if err := os.Mkdir(filepath.Join(dir, "quarantine"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if done, err := RemoveTeam(data, teamA, func(string) bool { return false }); err == nil {
		t.Fatalf("RemoveTeam = %+v with a folder it may not write", done)
	}
	if got := names(t, filepath.Join(dir, "quarantine")); len(got) != 0 {
		t.Fatalf("quarantine holds %q after a removal that moved nothing", got)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"quarantine", "s1"}) {
		t.Fatalf("the team's folder holds %q", got)
	}
}

// A removal stopped between making its folder and its first move leaves
// that folder empty. It is cleared with the team's last receipt, and with
// a removal that keeps nothing, so the team's folder goes. Nothing that
// holds anything is touched.
func TestAnEmptyRemovalFolderDoesNotKeepTheTeamsFolder(t *testing.T) {
	never := func(string) bool { return false }
	leftover := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "quarantine", "LEFTOVER"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(t *testing.T, dir string) {
		t.Helper()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("the team's folder is still there: %v, holding %q", err, names(t, dir))
		}
	}
	remove := func(t *testing.T, data string) string {
		t.Helper()
		done, err := RemoveTeam(data, teamA, never)
		if err != nil || len(done.Quarantined) != 1 {
			t.Fatalf("RemoveTeam = %+v, %v", done, err)
		}
		return done.Quarantined[0]
	}

	t.Run("the last receipt", func(t *testing.T) {
		data := t.TempDir()
		dir := plant(t, data, teamA, "s1")
		leftover(t, dir)
		if err := DeleteQuarantined(data, teamA, remove(t, data)); err != nil {
			t.Fatal(err)
		}
		gone(t, dir)
	})
	t.Run("a removal with every receipt", func(t *testing.T) {
		data := t.TempDir()
		dir := plant(t, data, teamA, "s1")
		leftover(t, dir)
		if _, err := RemoveTeam(data, teamA, func(string) bool { return true }); err != nil {
			t.Fatal(err)
		}
		gone(t, dir)
	})
	t.Run("an earlier removal still held", func(t *testing.T) {
		data := t.TempDir()
		dir := plant(t, data, teamA, "s1")
		first := remove(t, data)
		plant(t, data, teamA, "s2")
		leftover(t, dir)
		if err := DeleteQuarantined(data, teamA, remove(t, data)); err != nil {
			t.Fatal(err)
		}
		if got, err := Quarantined(data, teamA); err != nil || !slices.Equal(got, []string{first}) {
			t.Fatalf("Quarantined = %q, %v; want %q", got, err, first)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "quarantine", filepath.FromSlash(first), "disk.img")); err != nil || string(b) != "s1" {
			t.Fatalf("the earlier removal's source: %q, %v", b, err)
		}
	})
	t.Run("the team is back", func(t *testing.T) {
		data := t.TempDir()
		dir := plant(t, data, teamA, "s1")
		leftover(t, dir)
		kept := remove(t, data)
		plant(t, data, teamA, "s5")
		if err := DeleteQuarantined(data, teamA, kept); err != nil {
			t.Fatal(err)
		}
		if got := names(t, dir); !slices.Equal(got, []string{"s5"}) {
			t.Fatalf("the team's folder holds %q", got)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "s5", "disk.img")); err != nil || string(b) != "s5" {
			t.Fatalf("the source of the team that is back: %q, %v", b, err)
		}
	})
}

// A link in a team's folder is removed as a link: what it points at
// outside the folder stays.
func TestRemoveTeamDoesNotFollowLinks(t *testing.T) {
	data := t.TempDir()
	dirA := plant(t, data, teamA)
	dirB := plant(t, data, teamB, "s1")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dirB, "s1"), filepath.Join(dirA, "with-receipt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirB, filepath.Join(dirA, "without")); err != nil {
		t.Fatal(err)
	}
	done, err := RemoveTeam(data, teamA, func(entry string) bool { return entry == "with-receipt" })
	if _, entries := kept(t, done.Quarantined); err != nil || !slices.Equal(entries, []string{"without"}) {
		t.Fatalf("RemoveTeam = %+v, %v", done, err)
	}
	if b, err := os.ReadFile(filepath.Join(dirB, "s1", "disk.img")); err != nil || string(b) != "s1" {
		t.Fatalf("team B's source after team A's removal: %q, %v", b, err)
	}
	if err := DeleteQuarantined(data, teamA, done.Quarantined[0]); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dirB); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("team B's folder holds %q", got)
	}
}

func TestDeleteQuarantined(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1", "s2")
	plant(t, data, teamB, "s1")
	done, err := RemoveTeam(data, teamA, func(string) bool { return false })
	generation, entries := kept(t, done.Quarantined)
	if err != nil || !slices.Equal(entries, []string{"s1", "s2"}) {
		t.Fatalf("RemoveTeam = %+v, %v", done, err)
	}
	for _, entry := range []string{"s1", generation + "/s9", "", ".", "..", generation, generation + "/..", "../../" + teamB.String() + "/s1", generation + "/s1/disk.img"} {
		if DeleteQuarantined(data, teamA, entry) == nil {
			t.Errorf("DeleteQuarantined(%q): no error", entry)
		}
	}
	if err = DeleteQuarantined(data, teamA, done.Quarantined[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := Quarantined(data, teamA); !slices.Equal(got, done.Quarantined[1:]) {
		t.Fatalf("Quarantined = %q", got)
	}
	// The team comes back to the machine before its last receipt.
	plant(t, data, teamA, "s5")
	if err = DeleteQuarantined(data, teamA, done.Quarantined[1]); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"s5"}) {
		t.Fatalf("the folder holds %q", got)
	}
	dirB, _ := Dir(data, teamB)
	if got := names(t, dirB); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("team B's folder holds %q", got)
	}
}

func TestDeleteQuarantinedRemovesAnEmptyFolder(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1")
	done, err := RemoveTeam(data, teamA, func(string) bool { return false })
	if err != nil || len(done.Quarantined) != 1 {
		t.Fatalf("RemoveTeam = %+v, %v", done, err)
	}
	if err := DeleteQuarantined(data, teamA, done.Quarantined[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
}

func TestDeleteTeam(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1", "s2")
	dirB := plant(t, data, teamB, "s1")
	if _, err := RemoveTeam(data, teamA, func(entry string) bool { return entry == "s1" }); err != nil {
		t.Fatal(err)
	}
	if err := DeleteTeam(data, teamA); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if got := names(t, dirB); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("team B's folder holds %q", got)
	}
	for _, key := range []teamkey.Key{"", "..", "../" + teamB} {
		if err := DeleteTeam(data, key); err == nil {
			t.Errorf("DeleteTeam(%q): no error", key)
		}
		if _, err := RemoveTeam(data, key, func(string) bool { return true }); err == nil {
			t.Errorf("RemoveTeam(%q): no error", key)
		}
	}
	if got := names(t, dirB); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("team B's folder holds %q", got)
	}
}
