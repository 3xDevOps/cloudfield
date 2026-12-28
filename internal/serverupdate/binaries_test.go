package serverupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func assertHostLayout(t *testing.T, dir, cli, server string) {
	t.Helper()
	for path, want := range map[string]string{filepath.Join(dir, "cloudfield"): cli, filepath.Join(dir, "cloudfield-server"): server} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s = %v, %v; want a regular file", path, info, err)
		}
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Fatalf("%s = %q, want %q", path, got, want)
		}
	}
}

func TestServerUpdateRollsBackBothBinaries(t *testing.T) {
	e := newEnv(t, false)
	_, restart, err := e.svc.Update(t.Context(), "mem_admin",
		protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateNow})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	assertHostLayout(t, e.dir, newCLIBinary, newServerBinary)
	rec, err := loadRecord(e.state)
	if err != nil || rec == nil || len(rec.Binaries) != 2 || rec.Binaries[0] != e.self || rec.Binaries[1] != e.sibling {
		t.Fatalf("swap record = %+v, %v; want the real files", rec, err)
	}

	restart()
	assertHostLayout(t, e.dir, "the old binary", "the old binary")
}

func TestTrialRollbackRestoresBothBinaries(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{Boots: maxTrialBoots})
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("the start past the limit did not roll back")
	}
	assertHostLayout(t, e.dir, "old cli", "old server")
	for _, name := range []string{"cloudfield", "cloudfield-server"} {
		if _, err := os.Lstat(filepath.Join(e.dir, name) + ".prev"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s.prev: %v, want the previous binary restored", name, err)
		}
	}
}
