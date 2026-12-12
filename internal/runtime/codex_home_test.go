//go:build linux

package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNamedCodexHomeProbe(t *testing.T) {
	dir := t.TempDir()
	if err := (&Docker{}).checkCodexHome(t.Context(), "missing", dir, "/root/.codex", nil); err == nil {
		t.Fatal("missing mount accepted")
	}
	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("requires util-linux flock")
	}
	noRename := t.TempDir()
	if err = os.Symlink(flock, filepath.Join(noRename, "flock")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target, home, tools string
		extraEnv                  []string
		wantErr                   bool
	}{
		{"rename and lock", dir, dir, "/usr/bin:/bin", nil, false},
		{"conflicting runtime variable", dir, dir, "/usr/bin:/bin", []string{"OPENAI_API_KEY=conflict"}, true},
		{"wrong environment", dir, t.TempDir(), "/usr/bin:/bin", nil, true},
		{"missing mount", t.TempDir(), "", "/usr/bin:/bin", nil, true},
		{"no flock", dir, dir, t.TempDir(), nil, true},
		{"no rename", dir, dir, noRename, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.home == "" {
				tc.home = tc.target
			}
			err := probeCodexHome(dir, tc.target, func(argv []string) error {
				cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
				cmd.Dir = dir
				cmd.Env = append([]string{"PATH=" + tc.tools, "CODEX_HOME=" + tc.home}, tc.extraEnv...)
				return cmd.Run()
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("probe error = %v", err)
			}
			if names, err := filepath.Glob(filepath.Join(dir, ".probe-*")); err != nil || len(names) > 0 {
				t.Fatal("probe left files")
			}
		})
	}
}
