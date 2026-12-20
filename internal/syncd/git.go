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

// runBranchRefspec mirrors every server branch into the remote-tracking
// namespace, as the refspec `git remote add` writes does: a session branch
// may have any name. Forced (+) because these refs are the server's to
// move; and remote-tracking refs only - the local working tree and local
// branches are never touched.
func runBranchRefspec(remote string) string {
	return "+refs/heads/*:refs/remotes/" + remote + "/*"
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

// fetchRuns fetches every branch from the server remote into
// refs/remotes/<remote>/ under the same name. --prune drops the
// remote-tracking ref of a branch the server no longer has, such as the
// name a branch had before it was renamed, which would otherwise block a
// later branch named under it. --refmap= keeps the remote's configured
// fetch mapping, which could write a local branch, from also applying.
func (d *Daemon) fetchRuns(ctx context.Context) error {
	_, err := d.git(ctx, "fetch", "--quiet", "--no-tags", "--prune", "--refmap=", d.cfg.Remote, runBranchRefspec(d.cfg.Remote))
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
