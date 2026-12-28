package main

import (
	"os/exec"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/syncd"
)

func TestDaemonRemoteResolvesAtStart(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	for _, tc := range []struct {
		name, url, flag, want string
		refuse                bool
	}{
		{"linked", "ssh://cloudfield@host:2222/ws_1.git", "", "cloudfield", false},
		{"foreign", "git@github.com:acme/app.git", "", "", true},
		{"missing", "", "", "", true},
		{"explicit", "", "origin", "origin", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			if tc.url != "" {
				if out, err := exec.Command("git", "-C", repo, "remote", "add", "cloudfield", tc.url).CombinedOutput(); err != nil {
					t.Fatalf("git remote add: %v: %s", err, out)
				}
			}
			cfg := syncd.Config{Server: "host:2222", RepoPath: repo, Remote: tc.flag}
			if err := daemonRemote(&cfg); (err != nil) != tc.refuse || cfg.Remote != tc.want {
				t.Fatalf("remote = %q, %v; want %q, refused %v", cfg.Remote, err, tc.want, tc.refuse)
			}
		})
	}
}
