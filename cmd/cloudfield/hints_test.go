package main

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
)

func TestHintedCommandsParse(t *testing.T) {
	hint := regexp.MustCompile("(?:cloudfield|%s) (?:link|close|sync) [^`\"),]*")
	subst := strings.NewReplacer(
		"<server-id>", strings.Repeat("a", 26),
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
				if err != nil || opts.addr != strings.Repeat("a", 26) || strings.HasPrefix(opts.repo, "-") || (strings.Contains(h, "--repo") && (opts.repo == "" || opts.workspace == "")) {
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

// A link command built from a saved link names the profile it was saved
// under and, for an edge link, the edge whenever a link by server id alone
// would pick another one.
func TestLinkRepoCommandNamesTheProfileAndItsEdge(t *testing.T) {
	const selfHosted = "https://edge.example.com"
	id := strings.Repeat("a", 26)
	cases := []struct {
		cfg      cli.Config
		signedIn []string
		edge     string
		direct   string
	}{
		{cfg: cli.Config{Addr: "devbox.example.com:2222"}},
		{cfg: cli.Config{Addr: "devbox.example.com:2222", Active: "prod"}},
		{cfg: cli.Config{ServerID: id, EdgeURL: selfHosted}, signedIn: []string{selfHosted}},
		{cfg: cli.Config{ServerID: id, EdgeURL: selfHosted, Active: "prod"}, signedIn: []string{edgeclient.DefaultURL, selfHosted}, edge: selfHosted},
		{cfg: cli.Config{ServerID: id, EdgeURL: edgeclient.DefaultURL}, signedIn: []string{edgeclient.DefaultURL, selfHosted}},
		{cfg: cli.Config{ServerID: id, EdgeURL: selfHosted, Addr: "lanhost:2222", Active: "prod"}, signedIn: []string{selfHosted}, direct: "lanhost:2222"},
	}
	repo, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		unlinked(t)
		dir, err := cli.Dir()
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		edges := map[string]struct{}{}
		for _, origin := range c.signedIn {
			edges[origin] = struct{}{}
		}
		raw, err := json.Marshal(map[string]any{"edges": edges})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, edgeclient.TokensFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		hint := linkRepoCommand("cloudfield", c.cfg, "wsp_1", ".")
		opts, err := parseLinkArgs(strings.Fields(hint)[2:])
		if err != nil || opts.addr != cmp.Or(c.cfg.ServerID, c.cfg.Addr) || opts.name != c.cfg.Active || opts.edge != c.edge || opts.direct != c.direct || opts.repo != repo || opts.workspace != "wsp_1" {
			t.Errorf("signed in to %q: %q parses as %+v, %v; want profile %q, edge %q and direct address %q", c.signedIn, hint, opts, err, c.cfg.Active, c.edge, c.direct)
		}
	}
}
