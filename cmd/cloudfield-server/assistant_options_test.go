package main

import (
	"flag"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/serverupdate"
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

// A start with assistant-sandbox, assistant-memory or both on passes the
// Assistant's option checks: it stops at the next option, which is broken
// on purpose.
func TestServerStartsWithSandboxAndMemory(t *testing.T) {
	hostProcess = func() serverupdate.Host {
		return serverupdate.Host{UnderSystemd: func() bool { return false }}
	}
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	t.Setenv(selfupdate.OptOutEnv, "1")
	const want = "invalid --agent-definitions JSON: unexpected end of JSON input"

	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.conf")
	if err := serversetup.WriteConfig(empty, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	for name, keys := range map[string][]string{
		"both":         {"assistant-sandbox", "assistant-memory"},
		"sandbox only": {"assistant-sandbox"},
		"memory only":  {"assistant-memory"},
	} {
		conf := map[string]string{}
		flags := []string{"--config", empty, "--data-dir", dataDir, "--agent-definitions", "{"}
		for _, k := range keys {
			conf[k] = "true"
			flags = append(flags, "--"+k)
		}
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".conf")
		if err := serversetup.WriteConfig(path, conf); err != nil {
			t.Fatal(err)
		}
		for how, args := range map[string][]string{
			"flags":            flags,
			"config file keys": {"--config", path, "--data-dir", dataDir, "--agent-definitions", "{"},
		} {
			if err := serve(args); err == nil || err.Error() != want {
				t.Errorf("%s, %s: serve = %v, want %q", name, how, err, want)
			}
		}
	}
}

// A start with assistant-wake and assistant-actions both on passes the
// Assistant's option checks: it stops at the next option, which is broken
// on purpose.
func TestServerStartsWithWakeAndActions(t *testing.T) {
	hostProcess = func() serverupdate.Host {
		return serverupdate.Host{UnderSystemd: func() bool { return false }}
	}
	t.Cleanup(func() { hostProcess = serverupdate.HostProcess })
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	t.Setenv(selfupdate.OptOutEnv, "1")
	const want = "invalid --agent-definitions JSON: unexpected end of JSON input"

	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.conf")
	if err := serversetup.WriteConfig(empty, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	both := filepath.Join(dir, "both.conf")
	if err := serversetup.WriteConfig(both, map[string]string{
		"assistant-sandbox": "true", "assistant-wake": "true", "assistant-access": "true", "assistant-actions": "true",
	}); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	for name, args := range map[string][]string{
		"flags":            {"--config", empty, "--data-dir", dataDir, "--agent-definitions", "{", "--assistant-sandbox", "--assistant-wake", "--assistant-access", "--assistant-actions"},
		"config file keys": {"--config", both, "--data-dir", dataDir, "--agent-definitions", "{"},
	} {
		if err := serve(args); err == nil || err.Error() != want {
			t.Errorf("%s: serve = %v, want %q", name, err, want)
		}
	}
}
