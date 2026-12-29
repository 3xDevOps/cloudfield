package sharedhost

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func TestStageDirIsPerTeam(t *testing.T) {
	const (
		teamA teamkey.Key = "taaaaaaaaaaaa"
		teamB teamkey.Key = "tbbbbbbbbbbbb"
	)
	a, err := StageDir("/data", teamA)
	if err != nil || a != "/data/teams/taaaaaaaaaaaa/stage" {
		t.Fatalf("StageDir = %q, %v", a, err)
	}
	b, _ := StageDir("/data", teamB)
	if strings.HasPrefix(b, a) || strings.HasPrefix(a, b) {
		t.Fatalf("%s and %s share a path", a, b)
	}
	if dir, err := StageDir("/data", "../"+teamB); err == nil {
		t.Fatalf("an invalid key gave %q", dir)
	}
}

func TestByDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	if err := ByDigest(digest, []string{digest}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "ubuntu:24.04", "latest", strings.Repeat("ab", 32), "sha256:" + strings.Repeat("AB", 32), "sha256:abc", digest + "\n", "../" + digest} {
		if err := ByDigest(name, nil); err == nil {
			t.Errorf("image %q: no error", name)
		}
		if err := ByDigest(digest, []string{digest, name}); err == nil {
			t.Errorf("staged %q: no error", name)
		}
	}
}

// A planted value is found wherever it rests outside the paths skipped,
// also across the edge of a read.
func TestFindSecret(t *testing.T) {
	root := t.TempDir()
	secret := []byte("planted-value-0123456789")
	write := func(rel string, content []byte) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The first read takes a block and the longest value's length: the
	// value starts 7 bytes before that read ends.
	edge := append(bytes.Repeat([]byte{'x'}, 1<<20+len(secret)-7), secret...)
	write("teams/taaaaaaaaaaaa/vms/s1/disks/data.raw", secret)
	write("teams/taaaaaaaaaaaa/vms/s1/record.json", append([]byte(`{"env":["TOKEN=`), append(secret, `"]}`...)...))
	write("teams/taaaaaaaaaaaa/vms/s1/console.log", edge)
	write("teams/taaaaaaaaaaaa/vms/s1/clean.log", bytes.Repeat([]byte("planted-value-"), 1000))
	write("teams/tbbbbbbbbbbbb/vms/s1/record.json", []byte(`{"env":[]}`))
	if err := os.Symlink(filepath.Join(root, "teams/taaaaaaaaaaaa/vms/s1/disks/data.raw"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	disks := func(rel string) bool { return filepath.Base(rel) == "disks" }
	found, err := FindSecret(root, [][]byte{[]byte("another-value"), secret}, disks)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"teams/taaaaaaaaaaaa/vms/s1/console.log", "teams/taaaaaaaaaaaa/vms/s1/record.json"}
	if !slices.Equal(found, want) {
		t.Fatalf("found %q\nwant  %q", found, want)
	}
	if _, err := FindSecret(root, [][]byte{{}}, disks); err == nil {
		t.Fatal("an empty value: no error")
	}
}

func TestKeyAtRest(t *testing.T) {
	served := "# <name> <device> <key> <options>\n\narray UUID=0000 none luks,noauto\nscratch /dev/sdb -\nold /dev/sdc\n"
	if err := KeyAtRest(served); err != nil {
		t.Fatal(err)
	}
	for _, crypttab := range []string{
		"array UUID=0000 /etc/keys/array.key luks\n",
		served + "second /dev/sdd /root/key\n",
		"array UUID=0000 /dev/urandom swap",
	} {
		if err := KeyAtRest(crypttab); err == nil {
			t.Errorf("no error for:\n%s", crypttab)
		}
	}
}
