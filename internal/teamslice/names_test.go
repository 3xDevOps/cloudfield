package teamslice

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func TestNames(t *testing.T) {
	const teamA teamkey.Key = "taaaaaaaaaaaa"
	name, err := Name(teamA)
	if err != nil || name != "cloudfield-t-taaaaaaaaaaaa.slice" {
		t.Fatalf("Name = %q, %v", name, err)
	}
	path, err := Path("/sys/fs/cgroup", teamkey.Local)
	if err != nil || path != "/sys/fs/cgroup/cloudfield.slice/cloudfield-t.slice/cloudfield-t-tlocal.slice" {
		t.Fatalf("Path = %q, %v", path, err)
	}
	dir, err := Dir("/data", teamA)
	if err != nil || dir != "/data/teams/taaaaaaaaaaaa" {
		t.Fatalf("Dir = %q, %v", dir, err)
	}
	// systemd nests a slice by the dashes in its name: each name must
	// extend its parent's, or the tree is not the one Path gives.
	if !strings.HasPrefix(Parent, strings.TrimSuffix(runtime.SessionSlice, ".slice")+"-") ||
		!strings.HasPrefix(System, strings.TrimSuffix(runtime.SessionSlice, ".slice")+"-") ||
		!strings.HasPrefix(name, strings.TrimSuffix(Parent, ".slice")+"-") {
		t.Fatalf("%s, %s and %s do not nest under %s", Parent, System, name, runtime.SessionSlice)
	}
}

func TestNamesRefuseAnInvalidKey(t *testing.T) {
	for _, key := range []teamkey.Key{"", "../../etc", "taaaaaaaaaaa-x", "tlocal/x"} {
		if name, err := Name(key); err == nil {
			t.Errorf("Name(%q) = %q", key, name)
		}
		if path, err := Path("/sys/fs/cgroup", key); err == nil {
			t.Errorf("Path(%q) = %q", key, path)
		}
		if dir, err := Dir("/data", key); err == nil {
			t.Errorf("Dir(%q) = %q", key, dir)
		}
	}
}
