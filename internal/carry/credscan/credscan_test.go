package credscan

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func writeCheckout(t *testing.T, files map[string]string) *os.Root {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		file := filepath.Join(dir, ".git", rel)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestCheckoutConfigReadsIncludesAndCredentials(t *testing.T) {
	for name, tc := range map[string]struct {
		files      map[string]string
		want       []string
		unreadable bool
	}{
		"include on the header's line": {
			files: map[string]string{
				"config": "[include] path = more\n",
				"more":   "[credential]\n\thelper = \"!f() { echo password=made-up; }; f\"\n",
			},
			want: []string{".git/more"},
		},
		"includeIf": {
			files: map[string]string{
				"config": "[includeIf \"gitdir:~/work/\"]\n\tpath = work\n",
				"work":   "[url \"https://made-up:made-up@example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n",
			},
			want: []string{".git/work"},
		},
		"HTTP extra header": {
			files: map[string]string{"config": "[http \"https://example.invalid/\"]\n\textraHeader = Authorization: Basic bWFkZS11cA==\n"},
			want:  []string{".git/config"},
		},
		"git's own helper and a submodule path": {
			files: map[string]string{"config": "[credential]\n\thelper = store\n[submodule \"lib\"]\n\tpath = /elsewhere\n"},
		},
		"cache told only its timeout": {
			files: map[string]string{"config": "[credential]\n\thelper = cache --timeout=3600\n"},
		},
		"store told its file": {
			files:      map[string]string{"config": "[credential]\n\thelper = store --file ~/.made-up-credentials\n"},
			unreadable: true,
		},
		"cache told its socket": {
			files:      map[string]string{"config": "[credential]\n\thelper = cache --timeout 3600 --socket=/made-up/socket\n"},
			unreadable: true,
		},
		"helper past the first 64 KiB": {
			files: map[string]string{"config": strings.Repeat("# made-up\n", 8000) + "[credential]\n\thelper = !made-up\n"},
			want:  []string{".git/config"},
		},
		"too large to read whole": {
			files:      map[string]string{"config": strings.Repeat("# made-up\n", MaxGitConfigSize/10+1)},
			unreadable: true,
		},
		"include outside the tree": {
			files:      map[string]string{"config": "[include]\n\tpath = ../../outside\n"},
			unreadable: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := CheckoutConfig(writeCheckout(t, tc.files))
			if tc.unreadable {
				if _, ok := errors.AsType[*Unreadable](err); !ok {
					t.Fatalf("CheckoutConfig = %v, %v; want unreadable", got, err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("CheckoutConfig = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// An include path is read as git reads it, comments and quoting included;
// one that cannot be read, or names no file, is Unreadable.
func TestCheckoutConfigIncludeWithTrailingComment(t *testing.T) {
	for name, tc := range map[string]struct {
		include    string
		unreadable bool
	}{
		"hash comment":      {include: "work.inc # work"},
		"semicolon comment": {include: "work.inc;work"},
		"quoted":            {include: "\"work.inc\" # work"},
		"open quote":        {include: "\"work.inc", unreadable: true},
		"unknown escape":    {include: "work\\.inc", unreadable: true},
		"next line":         {include: "work.inc \\", unreadable: true},
		"missing file":      {include: "other.inc", unreadable: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := CheckoutConfig(writeCheckout(t, map[string]string{
				"config":   "[include]\n\tpath = " + tc.include + "\n",
				"work.inc": "[http]\n\textraHeader = AUTHORIZATION: basic bWFkZS11cA==\n",
			}))
			if tc.unreadable {
				if _, ok := errors.AsType[*Unreadable](err); !ok {
					t.Fatalf("CheckoutConfig = %v, %v; want unreadable", got, err)
				}
				return
			}
			if want := []string{".git/work.inc"}; err != nil || !slices.Equal(got, want) {
				t.Errorf("CheckoutConfig = %v, %v; want %v", got, err, want)
			}
		})
	}
}

// CheckoutConfig names each file a redirect is in: .git/config, a file it
// includes with or without a condition, .git/config.worktree, and the
// config and config.worktree of a submodule's git directory, its name
// holding a slash or nested in another's.
func TestCheckoutConfigRedirects(t *testing.T) {
	const push = "[remote \"origin\"]\n\tpushurl = https://example.invalid/other.git\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"plain":               {files: map[string]string{"config": "[remote \"origin\"]\n\turl = https://example.invalid/made-up.git\n"}},
		"remote group":        {files: map[string]string{"config": "[remotes]\n\tpushurl = origin\n"}},
		"push URL":            {files: map[string]string{"config": "[remote \"origin\"]\n\tpushUrl = https://example.invalid/other.git\n"}, want: []string{".git/config"}},
		"older section":       {files: map[string]string{"config": "[remote.origin]\n\tpushurl = https://example.invalid/other.git\n"}, want: []string{".git/config"}},
		"URL rewrite":         {files: map[string]string{"config": "[url \"https://example.invalid/\"]\n\tinsteadOf = http://git.cloudfield.internal/\n"}, want: []string{".git/config"}},
		"push URL rewrite":    {files: map[string]string{"config": "[url \"https://example.invalid/\"]\n\tpushInsteadOf = http://git.cloudfield.internal/\n"}, want: []string{".git/config"}},
		"include":             {files: map[string]string{"config": "[include]\n\tpath = more\n", "more": push}, want: []string{".git/more"}},
		"conditional include": {files: map[string]string{"config": "[includeIf \"onbranch:main\"]\n\tpath = more\n", "more": push}, want: []string{".git/more"}},
		"worktree config":     {files: map[string]string{"config": "[extensions]\n\tworktreeConfig = true\n", "config.worktree": push}, want: []string{".git/config.worktree"}},
		"submodule":           {files: map[string]string{"modules/lib/a/HEAD": "ref: refs/heads/main\n", "modules/lib/a/config": push}, want: []string{".git/modules/lib/a/config"}},
		"submodule worktree":  {files: map[string]string{"modules/a/HEAD": "ref: refs/heads/main\n", "modules/a/config.worktree": push}, want: []string{".git/modules/a/config.worktree"}},
		"nested submodule": {files: map[string]string{
			"modules/a/HEAD": "ref: refs/heads/main\n", "modules/a/modules/b/HEAD": "ref: refs/heads/main\n",
			"modules/a/modules/b/config": "[include]\n\tpath = more\n", "modules/a/modules/b/more": push,
		}, want: []string{".git/modules/a/modules/b/more"}},
	} {
		t.Run(name, func(t *testing.T) {
			found, redirected, err := CheckoutConfig(writeCheckout(t, tc.files))
			if err != nil || len(found) != 0 || !slices.Equal(redirected, tc.want) {
				t.Errorf("CheckoutConfig = %v, %v, %v; want no credential and redirects in %v", found, redirected, err, tc.want)
			}
		})
	}
}

// A symlink under .git/modules, or more submodule directories than a scan
// visits, cannot be shown to hold no credential.
func TestCheckoutConfigModulesUnreadable(t *testing.T) {
	root := writeCheckout(t, map[string]string{"modules/a/HEAD": "ref: refs/heads/main\n"})
	if err := root.Symlink("/", ".git/modules/b"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CheckoutConfig(root); !errors.As(err, new(*Unreadable)) {
		t.Errorf("CheckoutConfig with a linked module = %v, want unreadable", err)
	}
	many := map[string]string{}
	for i := range maxModuleDirs {
		many[filepath.Join("modules", "group", strconv.Itoa(i), "x")] = ""
	}
	if _, _, err := CheckoutConfig(writeCheckout(t, many)); !errors.As(err, new(*Unreadable)) {
		t.Errorf("CheckoutConfig with %d module directories = %v, want unreadable", maxModuleDirs, err)
	}
}

// The bound counts configuration files that are there: sixteen initialized
// submodules with no worktree configuration are read, and so are 32 files
// in all; a 33rd is one too many.
func TestCheckoutConfigCountsFilesThatAreThere(t *testing.T) {
	modules := map[string]string{"config": "[core]\n\tbare = false\n"}
	for i := range 16 {
		dir := filepath.Join("modules", "m"+strconv.Itoa(i))
		modules[filepath.Join(dir, "HEAD")] = "ref: refs/heads/main\n"
		modules[filepath.Join(dir, "config")] = "[core]\n\tbare = false\n"
	}
	if _, _, err := CheckoutConfig(writeCheckout(t, modules)); err != nil {
		t.Errorf("CheckoutConfig with 16 submodules = %v, want them read", err)
	}
	includes := func(n int) map[string]string {
		files := map[string]string{}
		last := "config"
		for i := 1; i < n; i++ {
			next := "inc" + strconv.Itoa(i)
			files[last] = "[include]\n\tpath = " + next + "\n"
			last = next
		}
		files[last] = "[core]\n\tbare = false\n"
		return files
	}
	if _, _, err := CheckoutConfig(writeCheckout(t, includes(MaxGitConfigs))); err != nil {
		t.Errorf("CheckoutConfig with %d files = %v, want them read", MaxGitConfigs, err)
	}
	if _, _, err := CheckoutConfig(writeCheckout(t, includes(MaxGitConfigs+1))); !errors.As(err, new(*Unreadable)) {
		t.Errorf("CheckoutConfig with %d files = %v, want unreadable", MaxGitConfigs+1, err)
	}
}
