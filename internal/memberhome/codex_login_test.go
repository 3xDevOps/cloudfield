package memberhome

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCodexLoginInterrupted(t *testing.T) {
	const old = `{"auth_mode":"chatgpt"}`
	const staged = `{"auth_mode":"apikey","OPENAI_API_KEY":"fabricated-input"}`
	const vendorTemp = ".tmp-login"
	if phase := os.Getenv("TEST_CODEX_INTERRUPT"); phase != "" {
		m, err := New("homes", "caches", nil)
		if err != nil {
			t.Fatal(err)
		}
		if phase == "vendor" {
			_, err = m.StageCodexLogin("owner", func(rel string) error {
				writeHomeFile(t, "homes/owner", filepath.Join(rel, vendorTemp), staged)
				os.Exit(42)
				return nil
			})
		} else {
			beforeConfigRename = func() { os.Exit(42) }
			err = m.SaveCodexLogin("owner", []byte(old), []byte(staged))
		}
		t.Fatalf("did not reach interruption: %v", err)
	}
	for _, phase := range []string{"vendor", "publish"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			home := filepath.Join(dir, "homes", "owner")
			writeHomeFile(t, home, codexCredentialPath, old)
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCodexLoginInterrupted$")
			cmd.Dir = dir
			cmd.Env = []string{"TEST_CODEX_INTERRUPT=" + phase}
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 42 {
				t.Fatalf("helper did not stop during %s: %v", phase, err)
			}
			m, err := New(filepath.Join(dir, "homes"), filepath.Join(dir, "caches"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, readErr := m.ReadExistingCredential("owner", codexCredentialPath, 1024); readErr != nil || string(got) != old {
				t.Fatal("previous login changed")
			}
			pattern := ".codex/*"
			if phase == "vendor" {
				pattern = "*/" + vendorTemp
			}
			files, err := filepath.Glob(filepath.Join(home, pattern))
			if err != nil {
				t.Fatal(err)
			}
			var root, rel string
			for _, file := range files {
				if data, readErr := os.ReadFile(file); readErr == nil && string(data) == staged {
					root = filepath.Base(filepath.Dir(file))
					rel = filepath.Join(root, filepath.Base(file))
				}
			}
			if rel == "" {
				t.Fatal("no staged data found")
			}
			name := filepath.Base(rel)
			entries, err := m.HomeTree(ctx, "owner", root)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name == name && !entry.Locked {
					t.Error("home listed an unlocked staged file")
				}
			}
			if r, readErr := m.HomeRead(ctx, "owner", rel); !errors.Is(readErr, ErrConfigDenied) || len(r.Content) != 0 {
				t.Error("home read did not refuse the staged file")
			}
			if b, readErr := m.HomeDownload("owner", rel); !errors.Is(readErr, ErrConfigDenied) || len(b) != 0 {
				t.Error("home download did not refuse the staged file")
			}
			tree, err := m.ConfigTree(ctx, "owner", "codex", root, "", nil)
			if err != nil && !errors.Is(err, ErrConfigDenied) {
				t.Fatal(err)
			}
			for _, entry := range tree {
				if entry.Name == name {
					t.Error("config listed the staged file")
				}
			}
			if r, readErr := m.ConfigRead(ctx, "owner", "codex", root, name, nil); !errors.Is(readErr, ErrConfigDenied) || len(r.Content) != 0 {
				t.Error("config read did not refuse the staged file")
			}
			if phase == "vendor" && !errors.Is(m.HomeRename("owner", root, "ordinary-dir"), ErrConfigDenied) {
				t.Error("could move the temporary Codex directory out of protection")
			}
			if err = m.HomeRename("owner", rel, "ordinary"); !errors.Is(err, ErrConfigDenied) {
				t.Error("could move the staged file out of protection")
			}
		})
	}
}
