package syncd

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const gitTimeout = 2 * time.Minute

// runBranchRefspecs mirror the session branches, every name under
// cloudfield/ and the older aether/run-*, into the remote-tracking
// namespace. Forced (+) because these refs are the server's to move; and
// remote-tracking refs only - the local working tree and local branches
// are never touched.
func runBranchRefspecs(remote string) []string {
	var specs []string
	for _, prefix := range []string{"aether/run-", "cloudfield/"} {
		specs = append(specs, "+refs/heads/"+prefix+"*:refs/remotes/"+remote+"/"+prefix+"*")
	}
	return specs
}

// git runs one git subcommand in the local repo and returns trimmed stdout.
func (d *Daemon) git(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.cfg.GitPath, append([]string{"-C", d.cfg.RepoPath}, args...)...)
	if d.gitEnv != nil {
		cmd.Env = append(cmd.Environ(), d.gitEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// fetchRuns fetches every session branch from the server remote into
// refs/remotes/<remote>/ under the same name. --prune drops the
// remote-tracking ref of a branch the server no longer has, such as the
// name a branch had before it was renamed, which would otherwise block a
// later branch named under it.
func (d *Daemon) fetchRuns(ctx context.Context) error {
	args := append([]string{"fetch", "--quiet", "--no-tags", "--prune", d.cfg.Remote}, runBranchRefspecs(d.cfg.Remote)...)
	_, err := d.git(ctx, args...)
	return err
}

// pushBase pushes the local base branch to the server when its tip moved
// since the last successful push. Not forced: the server refuses
// non-fast-forward pushes to run branches, and the base branch should
// never be rewritten silently either.
func (d *Daemon) pushBase(ctx context.Context) error {
	tip, err := d.git(ctx, "rev-parse", "--quiet", "--verify", "refs/heads/"+d.cfg.BaseBranch)
	if err != nil {
		// No local base branch - nothing to push.
		return nil
	}
	if tip == d.lastPushed {
		return nil
	}
	if _, err := d.git(ctx, "push", "--quiet", d.cfg.Remote,
		"refs/heads/"+d.cfg.BaseBranch+":refs/heads/"+d.cfg.BaseBranch); err != nil {
		return err
	}
	d.lastPushed = tip
	return nil
}
