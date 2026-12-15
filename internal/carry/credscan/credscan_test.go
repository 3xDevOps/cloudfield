package credscan

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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
		if err := os.WriteFile(filepath.Join(dir, ".git", rel), []byte(content), 0o600); err != nil {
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
			root := writeCheckout(t, map[string]string{"config": tc.config, "more": "[remote \"origin\"]\n\tpushurl = https://example.invalid/other.git\n"})
			found, redirects, err := CheckoutConfig(root)
			if err != nil || len(found) != 0 || redirects != tc.redirects {
				t.Errorf("CheckoutConfig = %v, %v, %v; want no credential and redirects %v", found, redirects, err, tc.redirects)
			}
		})
	}
}
