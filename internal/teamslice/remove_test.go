package teamslice

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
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
	if !slices.Equal(done.Deleted, []string{"s1", "s3"}) || !slices.Equal(done.Quarantined, []string{"s2", "unknown"}) {
		t.Fatalf("removal = %+v", done)
	}
	if got := names(t, dirA); !slices.Equal(got, []string{"quarantine"}) {
		t.Fatalf("team A's folder holds %q", got)
	}
	quarantined, err := Quarantined(data, teamA)
	if err != nil || !slices.Equal(quarantined, []string{"s2", "unknown"}) {
		t.Fatalf("Quarantined = %q, %v", quarantined, err)
	}
	if b, err := os.ReadFile(filepath.Join(dirA, "quarantine", "s2", "disk.img")); err != nil || string(b) != "s2" {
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
// quarantined, whatever receipt is claimed for its name.
func TestRemoveTeamLeavesTheQuarantineAlone(t *testing.T) {
	data := t.TempDir()
	dir := plant(t, data, teamA, "s1")
	never := func(string) bool { return false }
	if _, err := RemoveTeam(data, teamA, never); err != nil {
		t.Fatal(err)
	}
	plant(t, data, teamA, "s1", "s4")
	if err := os.WriteFile(filepath.Join(dir, "s1", "disk.img"), []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveTeam(data, teamA, func(entry string) bool { return entry == "quarantine" }); err == nil {
		t.Fatal("a second source named like a quarantined one: no error")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "quarantine", "s1", "disk.img")); string(b) != "s1" {
		t.Fatalf("the quarantined source now holds %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "s1", "disk.img")); string(b) != "second" {
		t.Fatalf("the refused source now holds %q", b)
	}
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
	if _, err := RemoveTeam(data, teamA, func(entry string) bool { return entry == "with-receipt" }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dirB, "s1", "disk.img")); err != nil || string(b) != "s1" {
		t.Fatalf("team B's source after team A's removal: %q, %v", b, err)
	}
	if err := DeleteQuarantined(data, teamA, "without"); err != nil {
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
	if _, err := RemoveTeam(data, teamA, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"s9", "", ".", "..", "../../" + teamB.String() + "/s1", "s1/disk.img"} {
		if err := DeleteQuarantined(data, teamA, entry); err == nil {
			t.Errorf("DeleteQuarantined(%q): no error", entry)
		}
	}
	if err := DeleteQuarantined(data, teamA, "s1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Quarantined(data, teamA); !slices.Equal(got, []string{"s2"}) {
		t.Fatalf("Quarantined = %q", got)
	}
	// The team comes back to the machine before its last receipt.
	plant(t, data, teamA, "s5")
	if err := DeleteQuarantined(data, teamA, "s2"); err != nil {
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
	if _, err := RemoveTeam(data, teamA, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if err := DeleteQuarantined(data, teamA, "s1"); err != nil {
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
