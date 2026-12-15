package credscan

import (
	"errors"
	"os"
	"path"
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
		"store told its file": {
			files: map[string]string{".gitconfig": "[credential]\n\thelper = store --file ~/.made-up-credentials\n"},
			want:  []string{".made-up-credentials"},
		},
		"store told its file after an equals sign": {
			files: map[string]string{".gitconfig": "[credential]\n\thelper = \"store --file=~/.made-up-credentials\"\n"},
			want:  []string{".made-up-credentials"},
		},
		"cache told its socket and timeout": {
			files: map[string]string{".gitconfig": "[credential]\n\thelper = cache --timeout 3600 --socket ~/.made-up/socket\n"},
			want:  []string{".made-up/socket"},
		},
		"cache told only its timeout": {
			files: map[string]string{".gitconfig": "[credential]\n\thelper = cache --timeout=3600\n"},
		},
		"store file a shell expands": {
			files:      map[string]string{".gitconfig": "[credential]\n\thelper = store --file $HOME/.made-up-credentials\n"},
			unreadable: true,
		},
		"store file outside the tree": {
			files:      map[string]string{".gitconfig": "[credential]\n\thelper = store --file /etc/made-up-credentials\n"},
			unreadable: true,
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

// An include path is read as git reads it, comments and quoting included;
// one that cannot be read, or names no file, is Unreadable.
func TestGitConfigsIncludeWithTrailingComment(t *testing.T) {
	header := "[http]\n\textraHeader = AUTHORIZATION: basic bWFkZS11cA==\n"
	for _, root := range []struct {
		name, config string
		tildeIsRoot  bool
	}{
		{"home", ".gitconfig", true},
		{"checkout", ".git/config", false},
	} {
		dir := path.Dir(root.config)
		for name, tc := range map[string]struct {
			include    string
			want       []string
			unreadable bool
		}{
			"hash comment":      {include: "work.inc # work", want: []string{path.Join(dir, "work.inc")}},
			"semicolon comment": {include: "work.inc;work", want: []string{path.Join(dir, "work.inc")}},
			"quoted":            {include: "\"work.inc\" # work", want: []string{path.Join(dir, "work.inc")}},
			"open quote":        {include: "\"work.inc", unreadable: true},
			"unknown escape":    {include: "work\\.inc", unreadable: true},
			"next line":         {include: "work.inc \\", unreadable: true},
			"missing file":      {include: "other.inc", unreadable: true},
		} {
			t.Run(root.name+"/"+name, func(t *testing.T) {
				top := t.TempDir()
				for rel, content := range map[string]string{
					root.config:                "[include]\n\tpath = " + tc.include + "\n",
					path.Join(dir, "work.inc"): header,
				} {
					if err := os.MkdirAll(filepath.Join(top, filepath.Dir(rel)), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(top, rel), []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				tree, err := os.OpenRoot(top)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tree.Close() }()
				got, err := GitConfigs(tree, []string{root.config}, root.tildeIsRoot)
				if tc.unreadable {
					if _, ok := errors.AsType[*Unreadable](err); !ok {
						t.Fatalf("GitConfigs = %v, %v; want unreadable", got, err)
					}
					return
				}
				if err != nil || !slices.Equal(got, tc.want) {
					t.Errorf("GitConfigs = %v, %v; want %v", got, err, tc.want)
				}
			})
		}
	}
}

func TestCheckoutConfigRedirects(t *testing.T) {
	for name, tc := range map[string]struct {
		config    string
		redirects bool
	}{
		"plain":                  {config: "[remote \"origin\"]\n\turl = https://example.invalid/made-up.git\n"},
		"push URL":               {config: "[remote \"origin\"]\n\tpushUrl = https://example.invalid/other.git\n", redirects: true},
		"URL rewrite":            {config: "[url \"https://example.invalid/\"]\n\tinsteadOf = http://git.cloudfield.internal/\n", redirects: true},
		"push URL rewrite":       {config: "[url \"https://example.invalid/\"]\n\tpushInsteadOf = http://git.cloudfield.internal/\n", redirects: true},
		"push URL in an include": {config: "[include]\n\tpath = more\n", redirects: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			for rel, content := range map[string]string{".git/config": tc.config, ".git/more": "[remote \"origin\"]\n\tpushurl = https://example.invalid/other.git\n"} {
				if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			found, redirects, err := CheckoutConfig(root)
			if err != nil || len(found) != 0 || redirects != tc.redirects {
				t.Errorf("CheckoutConfig = %v, %v, %v; want no credential and redirects %v", found, redirects, err, tc.redirects)
			}
		})
	}
}
