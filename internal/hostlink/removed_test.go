package hostlink

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

// A machine that lost its key cannot tell whether its server removed it,
// and makes no new key to ask with.
func TestAMachineWithoutItsKeyIsNotCalledRemoved(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := writeJSON(linkPath(dir), Link{Primary: "127.0.0.1:1", ServerID: "sid", HostID: "host-1"}); err != nil {
		t.Fatal(err)
	}
	if removed, err := Removed(t.Context(), dir); removed || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Removed = %v, %v; want an error that names the key", removed, err)
	}
	copies := &Copies{DataDir: dir}
	if _, err := copies.DialContext(t.Context(), "tcp", ""); IsRemoved(err) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("copy dial = %v, want the missing key", err)
	}
	if _, err := os.Stat(KeyPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a key was made: %v", err)
	}
}
