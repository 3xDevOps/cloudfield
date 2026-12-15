package credscan

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitConfigsReadIncludesAndCredentials(t *testing.T) {
	for name, tc := range map[string]struct {
		files      map[string]string
		want       []string
		unreadable bool
	}{
		"include on the header's line": {
			files: map[string]string{
				".gitconfig": "[include] path = more\n",
				"more":       "[credential]\n\thelper = \"!f() { echo password=made-up; }; f\"\n",
			},
			want: []string{"more"},
		},
		"includeIf": {
			files: map[string]string{
				".gitconfig": "[includeIf \"gitdir:~/work/\"]\n\tpath = work\n",
				"work":       "[url \"https://made-up:made-up@example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n",
			},
			want: []string{"work"},
		},
		"HTTP extra header": {
			files: map[string]string{".gitconfig": "[http \"https://example.invalid/\"]\n\textraHeader = Authorization: Basic bWFkZS11cA==\n"},
			want:  []string{".gitconfig"},
		},
		"git's own helper and a submodule path": {
			files: map[string]string{".gitconfig": "[credential]\n\thelper = store\n[submodule \"lib\"]\n\tpath = /elsewhere\n"},
		},
		"helper past the first 64 KiB": {
			files: map[string]string{".gitconfig": strings.Repeat("# made-up\n", 8000) + "[credential]\n\thelper = !made-up\n"},
			want:  []string{".gitconfig"},
		},
		"too large to read whole": {
			files:      map[string]string{".gitconfig": strings.Repeat("# made-up\n", MaxGitConfigSize/10+1)},
			unreadable: true,
		},
		"include outside the tree": {
			files:      map[string]string{".gitconfig": "[include]\n\tpath = ../outside\n"},
			unreadable: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			got, err := GitConfigs(root, []string{".gitconfig"}, true)
			var u *Unreadable
			if tc.unreadable {
				if !errors.As(err, &u) {
					t.Fatalf("err = %v, want unreadable", err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("GitConfigs = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
