package memberhome

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

func TestListCachesReportsAnUnsafeMemberEntryAndListsTheRest(t *testing.T) {
	manager := newCacheManager(t, nil)
	if _, err := manager.CachePath("good", CachePoolRuns); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CachePath("good", disk.CarriedCachePrefix+"ws-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(manager.CacheRoot(), "bad")); err != nil {
		t.Fatal(err)
	}
	entries, err := manager.ListCaches()
	if err != nil {
		t.Fatalf("ListCaches = %v", err)
	}
	pools := map[string]CacheInfo{}
	for _, e := range entries {
		pools[string(e.Member)+"/"+e.Pool] = e
	}
	for _, key := range []string{"good/" + CachePoolRuns, "good/" + disk.CarriedCachePrefix + "ws-1"} {
		if e, ok := pools[key]; !ok || e.MetadataError != "" {
			t.Errorf("%s = %+v, %v; want listed and readable", key, e, ok)
		}
	}
	if e := pools["bad/"+disk.CarriedCachePrefix]; e.MetadataError == "" {
		t.Errorf("the unsafe member's carried pools are not reported: %v", entries)
	}
}
