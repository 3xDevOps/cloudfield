package main

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/reachability"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/serverupdate"
)

// TestRefusedStartWritesNothing starts serve under systemd, a command
// that opens the store, and setup and install with the edge on, on a host
// whose /var/lib/aether is a link to an empty directory: each refuses
// before it writes anything, so the unit keeps one name, no binary gains
// one, and no file, database, host key or directory appears. With a database behind the link, setup and install
// write as before.
func TestRefusedStartWritesNothing(t *testing.T) {
	root := t.TempDir()
	unitDir := filepath.Join(root, "etc/systemd/system")
	conf := filepath.Join(root, "etc/aether/server.conf")
	for _, dir := range []string{unitDir, filepath.Dir(conf), filepath.Join(root, "var/lib/cloudfield")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(unitDir, filepath.Base(serversetup.UnitPath)), conf} {
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("cloudfield", filepath.Join(root, "var/lib/aether")); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		t.Fatal(err)
	}
	hostRoot = root
	hostProcess = func() serverupdate.Host {
		return serverupdate.Host{UnderSystemd: func() bool { return true }, UnitDir: unitDir}
	}
	t.Cleanup(func() { hostRoot, hostProcess = "/", serverupdate.HostProcess })
	t.Setenv(selfupdate.OptOutEnv, "1")

	dataDir := filepath.Join(root, "var/lib/aether")
	want := "refusing to start: " + dataDir + " is a link to cloudfield (" + filepath.Join(root, "var/lib/cloudfield") + ")"
	values := map[string]string{"data-dir": dataDir, "edge-url": edgeagent.DefaultURL, "edge-access": string(edgeproto.PolicyApprovedDevices)}
	unit := filepath.Join(unitDir, filepath.Base(serversetup.UnitPath))
	setup := func() error {
		return writeSetup(io.Discard, unit, conf, values, true, false, false, reachability.Node{})
	}
	install := func() error { return writeInstall(io.Discard, unit, conf, values, true, false, reachability.Node{}) }
	for name, start := range map[string]func() error{
		"serve": func() error { return serve([]string{"--config", conf, "--data-dir", dataDir}) },
		"member role": func() error {
			return memberCmd([]string{"role", "m-1", "admin", "--config", conf, "--data-dir", dataDir})
		},
		"setup, edge on": setup,
		"install":        install,
	} {
		before := append(listTree(t, root), listTree(t, filepath.Dir(self))...)
		if err := start(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v, want a refusal containing %q", name, err, want)
		}
		if after := append(listTree(t, root), listTree(t, filepath.Dir(self))...); !slices.Equal(before, after) {
			t.Fatalf("%s refused, but changed the host:\nbefore %q\nafter  %q", name, before, after)
		}
	}

	if err := os.WriteFile(filepath.Join(root, "var/lib/cloudfield/aether.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, write := range map[string]func() error{"setup, edge on": setup, "install": install} {
		key := filepath.Join(root, "var/lib/cloudfield/ssh/host_ed25519_key")
		if err := os.RemoveAll(filepath.Dir(key)); err != nil {
			t.Fatal(err)
		}
		if err := write(); err != nil {
			t.Fatalf("%s with the database behind the link: %v", name, err)
		}
		if _, err := os.Stat(key); err != nil {
			t.Fatalf("%s with the database behind the link made no host key: %v", name, err)
		}
	}
}

func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var tree []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entry := path + " " + d.Type().String()
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			entry += " -> " + target
		}
		tree = append(tree, entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
