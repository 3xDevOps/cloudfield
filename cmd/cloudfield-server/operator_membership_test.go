package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serverupdate"
)

func TestOperatorMembershipNeedsOperatorFile(t *testing.T) {
	root := t.TempDir()
	conf := filepath.Join(root, "server.conf")
	if err := os.WriteFile(conf, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	hostProcess = func() serverupdate.Host { return serverupdate.Host{UnderSystemd: func() bool { return false }} }
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	t.Setenv(selfupdate.OptOutEnv, "1")
	want := "-operator-membership needs -operator-file: the lookup answers only for the operator file's team"
	if err := serve([]string{"--config", conf, "--data-dir", dataDir, "--operator-membership"}); err == nil || err.Error() != want {
		t.Fatalf("serve -operator-membership = %v, want %q", err, want)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("the refused start made %s: %v", dataDir, err)
	}
}

func TestOperatorFirstOwnerNeedsBothFiles(t *testing.T) {
	root := t.TempDir()
	conf := filepath.Join(root, "server.conf")
	if err := os.WriteFile(conf, nil, 0600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	hostProcess = func() serverupdate.Host { return serverupdate.Host{UnderSystemd: func() bool { return false }} }
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	t.Setenv(selfupdate.OptOutEnv, "1")
	for _, flag := range []string{"--operator-file", "--provisioning-file"} {
		err := serve([]string{"--config", conf, "--data-dir", dataDir, "--operator-first-owner", flag, filepath.Join(root, "file")})
		if err == nil || err.Error() != "-operator-first-owner needs -operator-file and -provisioning-file" {
			t.Fatalf("with %s alone: %v", flag, err)
		}
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("the refused start made %s: %v", dataDir, err)
	}
}
