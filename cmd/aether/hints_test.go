package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestHintedCommandsParse(t *testing.T) {
	hint := regexp.MustCompile("cloudfield (?:link|close|sync) [^`\"),]*")
	subst := strings.NewReplacer(
		"<server-address-or-id>", "127.0.0.1:1",
		"<path>", t.TempDir(),
		"<local-dir>", t.TempDir(),
		"<name-or-id>", "myws",
		"<session-id>", "run-x",
		"<merged|abandoned>", "merged",
	)
	files := []struct {
		path string
		want int
	}{
		{"internal/localgw/local.go", 5},
		{"internal/localops/push.go", 1},
		{"internal/sshd/workspace_access.go", 1},
		{"internal/store/merge.go", 1},
		{"internal/overlay/conflict.go", 1},
	}
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(f.path)))
		if err != nil {
			t.Fatal(err)
		}
		hints := hint.FindAllString(string(src), -1)
		if len(hints) != f.want {
			t.Errorf("%s: found %d hinted commands %q, want %d", f.path, len(hints), hints, f.want)
		}
		for _, h := range hints {
			unlinked(t)
			args := strings.Fields(h)[1:]
			for i, a := range args {
				args[i] = subst.Replace(a)
			}
			if args[0] == "link" {
				opts, err := parseLinkArgs(args[1:])
				if err != nil || opts.addr != "127.0.0.1:1" || strings.HasPrefix(opts.repo, "-") || (strings.Contains(h, "--repo") && (opts.repo == "" || opts.workspace == "")) {
					t.Errorf("%s: %q does not parse as a link: %+v, %v", f.path, h, opts, err)
				}
				continue
			}
			err := dispatch(args)
			if err != nil && (strings.Contains(err.Error(), "usage:") || strings.Contains(err.Error(), "flag needs an argument")) {
				t.Errorf("%s: %q is refused as incomplete: %v", f.path, h, err)
			}
		}
	}
}
