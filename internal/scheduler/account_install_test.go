package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// installAgent places an executable at rel in home, linked from
// ~/.local/bin/<name> by link when link is not empty.
func installAgent(t *testing.T, home, name, rel, link string) {
	t.Helper()
	file := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if link == "" {
		return
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultModeIsEnhancedOnceItsAdapterIsInstalled(t *testing.T) {
	t.Parallel()
	e := newAccountEnv(t, func(cfg *Config) {
		cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"claude", "{task}"}, ACPArgs: []string{"claude-agent-acp"}}
	})
	installAgent(t, e.adaHome, "claude", ".local/bin/claude", "")
	defaultMode := func() domain.LaunchMode {
		t.Helper()
		mode, err := e.sched.DefaultMode(t.Context(), e.member.ID, e.member.ID, "claude")
		if err != nil {
			t.Fatalf("DefaultMode: %v", err)
		}
		return mode
	}
	if mode := defaultMode(); mode != domain.LaunchTUI {
		t.Fatalf("default mode without the adapter = %q, want tui", mode)
	}
	installAgent(t, e.adaHome, "claude-agent-acp", ".local/bin/claude-agent-acp", "")
	if mode := defaultMode(); mode != domain.LaunchACP {
		t.Fatalf("default mode with the adapter = %q, want acp", mode)
	}
}
