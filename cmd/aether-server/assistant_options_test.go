package main

import (
	"flag"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/serverupdate"
)

func TestAssistantSandboxOptionDefaultsOff(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if *o.assistantSandbox {
		t.Error("assistant-sandbox is on by default, want off")
	}
}

func TestAssistantWakeOptionDefaultsOff(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if *o.assistantWake {
		t.Error("assistant-wake is on by default, want off")
	}
}

func TestServerRefusesWakeWithoutSandbox(t *testing.T) {
	hostProcess = func() serverupdate.Host {
		return serverupdate.Host{UnderSystemd: func() bool { return false }}
	}
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	// serve installs its log ring as the default logger; a later test that
	// restores that logger would point the log package back into it.
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	t.Setenv(selfupdate.OptOutEnv, "1")
	const want = "assistant-wake needs assistant-sandbox: the Assistant's own turns run only in its sandbox; set assistant-sandbox=true or assistant-wake=false"

	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.conf")
	if err := serversetup.WriteConfig(empty, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	wake := filepath.Join(dir, "wake.conf")
	if err := serversetup.WriteConfig(wake, map[string]string{"assistant-wake": "true"}); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	for name, args := range map[string][]string{
		"flag":            {"--config", empty, "--data-dir", dataDir, "--assistant-wake"},
		"config file key": {"--config", wake, "--data-dir", dataDir},
	} {
		if err := serve(args); err == nil || err.Error() != want {
			t.Errorf("%s: serve = %v, want %q", name, err, want)
		}
	}
}
