package localops

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
)

// ErrPushPrecondition marks a push the repository cannot even attempt:
// no commits, no such local branch, no `aether` remote. Callers map it to
// an invalid-state refusal the user fixes locally, as opposed to a push
// git tried and the server rejected.
var ErrPushPrecondition = errors.New("the repository is not ready to push")

// pushRefusal carries one precondition failure. Its own message is the
// whole user-facing sentence, so nothing prefixes it; errors.Is still
// matches ErrPushPrecondition for the caller's status mapping.
type pushRefusal struct{ msg string }

func (e pushRefusal) Error() string { return e.msg }

func (e pushRefusal) Is(target error) bool { return target == ErrPushPrecondition }

// ErrNoAetherRemote marks the precondition refusal of a repository with
// no `aether` remote, so a caller that knows the link can name the
// command that adds it.
var ErrNoAetherRemote = errors.New("the repository has no aether remote")

type noRemoteRefusal struct{ pushRefusal }

func (e noRemoteRefusal) Is(target error) bool {
	return target == ErrNoAetherRemote || e.pushRefusal.Is(target)
}

// ErrPushRejected marks a push git ran and the workspace refused as a
// non-fast-forward. The compare that ran first found the push safe, so
// this is the workspace branch moving in between: the caller compares
// again rather than reporting a failure the compare exists to replace.
var ErrPushRejected = errors.New("the workspace branch moved on since the compare")

// pushRejection keeps git's own words as the message and matches
// ErrPushRejected for the caller's re-compare.
type pushRejection struct{ err error }

func (e pushRejection) Error() string { return e.err.Error() }

func (e pushRejection) Unwrap() error { return e.err }

func (e pushRejection) Is(target error) bool { return target == ErrPushRejected }

// pushTimeout bounds the seeding push. The first push of a real
// repository uploads every object over SSH, so the bound is generous;
// without one a stalled connection would hold the gateway request open
// forever.
const pushTimeout = 10 * time.Minute

// queryTimeout bounds the local git queries around the push. They read
// this machine's repository and answer at once, so a repository on a
// stalled network mount is the only way to exceed it.
const queryTimeout = 10 * time.Second

// Push seeds the workspace by running one `git push -u <remote>
// refs/heads/<branch>:refs/heads/<branch>` in repo. The refspec is
// fully qualified so the push can carry nothing but that one branch: it
// cannot be read as a force refspec, and it stays unambiguous when a tag
// shares the branch's name. `--no-follow-tags` holds even for a user
// whose `push.followTags` would otherwise send tags along.
//
// The branch must already exist locally and the remote CheckoutRemote
// picks for cfg must already be set (link.repo writes it).
//
// It returns everything git printed. On failure the output is folded
// into the error too, so the caller can show git's own words.
func Push(cfg cli.Config, repo, branch string) (string, error) {
	if repo == "" {
		return "", errors.New("localops: repo path is required")
	}
	if !usableBranch(branch) {
		return "", fmt.Errorf("localops: %q is not a usable branch name", branch)
	}
	remote, err := pushPreflight(cfg, repo, branch)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
	defer cancel()
	refspec := "refs/heads/" + branch + ":refs/heads/" + branch
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "push", "--no-follow-tags", "-u", remote.Name, refspec)
	// Nothing here can answer git's own credential prompt. This does not
	// reach ssh, which asks for a key passphrase on its own terminal; the
	// push timeout is what bounds that case.
	env, err := remoteEnv(remote)
	if err != nil {
		return "", err
	}
	cmd.Env = append(cmd.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	output := string(out)
	if err != nil {
		if ctx.Err() != nil {
			return output, fmt.Errorf("git push: gave up after %s: %s", pushTimeout, strings.TrimSpace(output))
		}
		failure := fmt.Errorf("git push: %w: %s", err, strings.TrimSpace(output))
		if nonFastForward(output) {
			return output, pushRejection{failure}
		}
		return output, failure
	}
	return output, nil
}

// nonFastForward reports whether git refused the push because what the
// workspace already carries is not an ancestor of what was pushed. The
// reason is on the ref status line; the "Updates were rejected because"
// hint under it is not read, because `advice.push*` switches those off.
func nonFastForward(output string) bool {
	if !strings.Contains(output, "[rejected]") {
		return false
	}
	return strings.Contains(output, "(fetch first)") || strings.Contains(output, "(non-fast-forward)")
}

// usableBranch rejects the names that would change what the refspec
// means rather than name a branch: `+` forces, `:` splits source from
// destination, `-` reads as a flag, and whitespace splits arguments. Git
// itself accepts a `+`-prefixed branch, so the check is not redundant.
func usableBranch(branch string) bool {
	if branch == "" || strings.ContainsAny(branch, "+:\t\n\r ") {
		return false
	}
	return !strings.HasPrefix(branch, "-")
}

// Remote is a clone's git remote for a linked server. URL is where a push
// to it lands, so it carries the workspace id the clone is wired to.
type Remote struct {
	Name string
	URL  string
}

// CheckoutRemote picks repo's remote for the server cfg links: of the
// remotes cloudfield and aether, the one whose push URL is on cfg's git
// host, cloudfield when both are. A cloudfield remote elsewhere is the
// person's own and is never picked; an aether remote elsewhere still is, as
// before, so a caller's workspace check names it. The zero Remote is a
// repository with neither.
func CheckoutRemote(cfg cli.Config, repo string) (Remote, error) {
	aliases, err := serverRemotes(repo)
	if err != nil {
		return Remote{}, err
	}
	return pickRemote(cfg, aliases), nil
}

func pickRemote(cfg cli.Config, aliases []Remote) Remote {
	var aether Remote
	for _, r := range aliases {
		if _, ok := cfg.GitURLWorkspace(r.URL); ok {
			return r
		}
		if r.Name == "aether" {
			aether = r
		}
	}
	return aether
}

// serverRemotes lists repo's cloudfield and aether remotes, in that order,
// with their push URLs.
func serverRemotes(repo string) ([]Remote, error) {
	names, err := remotes(repo)
	if err != nil {
		return nil, err
	}
	var found []Remote
	for _, name := range []string{"cloudfield", "aether"} {
		if !slices.Contains(names, name) {
			continue
		}
		url, err := pushURL(repo, name)
		if err != nil {
			return nil, err
		}
		found = append(found, Remote{Name: name, URL: url})
	}
	return found, nil
}

// pushURL is where a push to repo's remote name lands. `--push` is what
// makes the answer the push destination: a hand-set pushurl overrides the
// fetch URL, and without it git reports the fetch URL anyway.
func pushURL(repo, name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", repo, "remote", "get-url", "--push", name).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git remote get-url --push %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// PushURLs lists every URL a push to repo's remote name goes to: a remote
// can carry several pushurl entries, and git pushes to each.
func PushURLs(repo, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", repo, "remote", "get-url", "--push", "--all", name).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git remote get-url --push --all %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return strings.Fields(string(out)), nil
}

// remoteEnv is the environment of a git command that dials remote: no
// credential prompt, since nothing here can answer one, and edge-ssh when
// the remote is an edge link.
func remoteEnv(remote Remote) ([]string, error) {
	ssh, err := cli.GitSSHEnv(remote.URL)
	if err != nil {
		return nil, err
	}
	return append([]string{"GIT_TERMINAL_PROMPT=0"}, ssh...), nil
}

// pushPreflight refuses, before git dials anything, the states a user
// can only fix in their own repository. Each refusal says what to do
// next. It returns the remote CheckoutRemote picks for cfg.
func pushPreflight(cfg cli.Config, repo, branch string) (Remote, error) {
	if err := gitQuiet(repo, "rev-parse", "--git-dir"); err != nil {
		return Remote{}, pushRefusal{repo + " is not a git repository"}
	}
	if err := gitQuiet(repo, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return Remote{}, pushRefusal{repo + " has no commits yet; make your first commit, then push"}
	}
	if err := gitQuiet(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return Remote{}, pushRefusal{missingBranchMessage(repo, branch)}
	}
	remote, err := CheckoutRemote(cfg, repo)
	if err != nil {
		return Remote{}, fmt.Errorf("localops: read git remotes: %w", err)
	}
	if remote.Name == "" {
		return Remote{}, noRemoteRefusal{pushRefusal{repo + " has no aether remote yet; add it first with the Add remote button or `cloudfield link <server-address-or-id> --repo <path> --workspace <name-or-id>`"}}
	}
	return remote, nil
}

// missingBranchMessage names the branch the workspace expects and, when
// the repository is on a different one, the branch that is actually
// checked out - the fix is almost always one of the two names.
func missingBranchMessage(repo, branch string) string {
	msg := "there is no local branch named " + branch
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", repo, "branch", "--show-current").Output()
	if current := strings.TrimSpace(string(out)); err == nil && current != "" && current != branch {
		msg += ", but " + current + " is checked out; rename it or create " + branch
		return msg
	}
	return msg + "; create it, or set the workspace base branch to the one you use"
}

// remotes lists the names of repo's git remotes. A failure carries git's
// own words - a moved or deleted repository folder is the common one, and
// "fatal: not a git repository" says far more than an exit status.
func remotes(repo string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", repo, "remote").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git remote: %w: %s", err, strings.TrimSpace(string(out)))
	}
	listed := strings.TrimSpace(string(out))
	if listed == "" {
		return nil, nil
	}
	names := strings.Split(listed, "\n")
	for i, name := range names {
		names[i] = strings.TrimSpace(name)
	}
	return names, nil
}

// gitQuiet runs a read-only git query, reporting only whether it
// succeeded; the callers turn a failure into their own message.
func gitQuiet(repo string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...).Run()
}
