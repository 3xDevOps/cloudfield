package helper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestACheckoutDiskMountsAsTheFilesystemItsSuperblockNames(t *testing.T) {
	ext4 := make([]byte, 2048)
	ext4[1080], ext4[1081] = 0x53, 0xef
	for name, c := range map[string]struct {
		disk          []byte
		fstype, flags string
	}{
		"XFS":              {append([]byte("XFSB"), make([]byte, 2044)...), "xfs", "discard,nouuid"},
		"ext4":             {ext4, "ext4", "discard"},
		"a cleared disk":   {make([]byte, 2048), "ext4", "discard"},
		"a disk too short": {[]byte("XF"), "ext4", "discard"},
	} {
		disk := filepath.Join(t.TempDir(), "disk")
		if err := os.WriteFile(disk, c.disk, 0o600); err != nil {
			t.Fatal(err)
		}
		if fstype, flags := checkoutFS(disk); fstype != c.fstype || flags != c.flags {
			t.Errorf("%s mounts as %s with %q, want %s with %q", name, fstype, flags, c.fstype, c.flags)
		}
	}
	if fstype, _ := checkoutFS(filepath.Join(t.TempDir(), "missing")); fstype != "ext4" {
		t.Errorf("a disk that cannot be read mounts as %s, want ext4, whose mount reports why", fstype)
	}
}
