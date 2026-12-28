package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serverupdate"
)

// TestActionsNeedAccess: serve refuses -assistant-actions without
// -assistant-access, naming both, before it writes anything.
func TestActionsNeedAccess(t *testing.T) {
	root := t.TempDir()
	conf := filepath.Join(root, "server.conf")
	if err := os.WriteFile(conf, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	hostProcess = func() serverupdate.Host { return serverupdate.Host{UnderSystemd: func() bool { return false }} }
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	t.Setenv(selfupdate.OptOutEnv, "1")
	want := "-assistant-actions needs -assistant-access: turn both on, or neither"
	if err := serve([]string{"--config", conf, "--data-dir", dataDir, "--assistant-actions"}); err == nil || err.Error() != want {
		t.Fatalf("serve -assistant-actions = %v, want %q", err, want)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("the refused start made %s: %v", dataDir, err)
	}
}
