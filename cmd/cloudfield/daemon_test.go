package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/syncd"
)

// A unit an earlier release installed for a link with a chosen key keeps
// starting: --key is read and ignored.
func TestDaemonRunTakesTheKeyOfAnEarlierUnit(t *testing.T) {
	fs := newFlagSet("daemon run")
	cfg := daemonFlags(fs)
	if err := fs.Parse([]string{"--server", "host:2222", "--key", "/home/dana/.ssh/work", "--repo", "/src/app"}); err != nil || cfg.Server != "host:2222" || cfg.RepoPath != "/src/app" {
		t.Fatalf("daemon run flags of an earlier unit = %+v, %v", cfg, err)
	}
}

// A daemon unit installed with no --remote, as every unit is, syncs through
// the clone's remote for its server: never a cloudfield remote that points
// elsewhere, and an explicit name the clone lacks falls back once.
func TestDaemonRemoteResolvesAtStart(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	onHost := "ssh://cloudfield@host:2222/ws_1.git"
	upstream := "git@github.com:acme/cloudfield.git"
	for _, tc := range []struct {
		name    string
		flag    string
		remotes [][2]string
		want    string
		logged  bool
	}{
		{"no flag, cloudfield", "", [][2]string{{"cloudfield", onHost}}, "cloudfield", false},
		{"no flag, cloudfield", "", [][2]string{{"cloudfield", onHost}}, "cloudfield", false},
		{"no flag, both, one URL", "", [][2]string{{"cloudfield", onHost}, {"cloudfield", onHost}}, "cloudfield", false},
		{"no flag, both, two workspaces", "", [][2]string{{"cloudfield", onHost}, {"cloudfield", "ssh://cloudfield@host:2222/ws_2.git"}}, "cloudfield", false},
		{"no flag, foreign cloudfield", "", [][2]string{{"cloudfield", onHost}, {"cloudfield", upstream}}, "cloudfield", false},
		{"no flag, only a foreign cloudfield", "", [][2]string{{"cloudfield", upstream}}, "cloudfield", false},
		{"no flag, no remote", "", nil, "cloudfield", false},
		{"cloudfield missing", "cloudfield", [][2]string{{"cloudfield", onHost}}, "cloudfield", true},
		{"cloudfield present", "cloudfield", [][2]string{{"cloudfield", onHost}, {"cloudfield", onHost}}, "cloudfield", false},
		{"cloudfield missing", "cloudfield", [][2]string{{"cloudfield", onHost}}, "cloudfield", true},
		{"foreign cloudfield asked for", "cloudfield", [][2]string{{"cloudfield", onHost}, {"cloudfield", upstream}}, "cloudfield", false},
		{"another name", "origin", [][2]string{{"cloudfield", onHost}}, "origin", false},
	} {
		repo := t.TempDir()
		args := [][]string{{"init", "-q"}}
		for _, r := range tc.remotes {
			args = append(args, []string{"remote", "add", r[0], r[1]})
		}
		for _, a := range args {
			if out, err := exec.Command("git", append([]string{"-C", repo}, a...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", a, err, out)
			}
		}
		cfg := syncd.Config{Server: "host:2222", RepoPath: repo, Remote: tc.flag}
		var log strings.Builder
		daemonRemote(&cfg, &log)
		if cfg.Remote != tc.want || (log.Len() > 0) != tc.logged {
			t.Errorf("%s: remote %q, log %q; want %q, logged %v", tc.name, cfg.Remote, log.String(), tc.want, tc.logged)
		}
	}
}
