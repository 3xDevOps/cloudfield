//go:build unix

package disk

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestUsageSocket(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(dir, "usage.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if err = os.WriteFile(filepath.Join(dir, databaseFile), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	controller, sessions, partial, err := UsageBytes(dir, nil)
	if err != nil || partial || controller != 4 || sessions != 0 {
		t.Fatalf("usage with socket: controller %d, sessions %d, error %v", controller, sessions, err)
	}
}
