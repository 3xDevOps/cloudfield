package gitengine

import (
	"context"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// MaxLaunchBranchLen caps, in bytes, a branch name a person gives at launch.
const MaxLaunchBranchLen = 200

// shellSpecial is the first character of s that a shell gives a meaning
// to, or "".
func shellSpecial(s string) string {
	if i := strings.IndexAny(s, "$`;|&<>()'\"!#{}"); i >= 0 {
		return s[i : i+1]
	}
	return ""
}

// launchBranchName is the branch name a person gave at launch, with the
// space around it trimmed and its case kept, or why it cannot be one.
func (e *Engine) launchBranchName(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	var why string
	switch {
	case name == "":
		why = "it is empty"
	case len(name) > MaxLaunchBranchLen:
		why = fmt.Sprintf("it is longer than %d bytes", MaxLaunchBranchLen)
	case strings.HasPrefix(name, "refs/"):
		why = "it starts with refs/; give the branch name without it"
	case strings.HasPrefix(name, "-"):
		why = "it starts with -"
	case shellSpecial(name) != "":
		why = fmt.Sprintf("it contains %s, which is not allowed in a session branch name", shellSpecial(name))
	case e.checkBranchName(ctx, name) != nil:
		why = "git check-ref-format refuses it as a branch name"
	}
	if why != "" {
		return "", fmt.Errorf("%w %q: %s", ErrBranchName, name, why)
	}
	return name, nil
}

// runBranchNames are the names a new session's branch in repo may take, in
// the order it tries them: named alone when a person gave one at launch,
// else the names of task under prefix (branchNames), the first left out
// when it is reserved, as main is with no prefix.
func (e *Engine) runBranchNames(ctx context.Context, repo, baseBranch, prefix string, run domain.RunID, task, named string) ([]string, error) {
	if named == "" {
		usable, err := e.runPrefix(ctx, repo, prefix)
		if err != nil {
			return nil, err
		}
		names := branchNames(usable, task, run)
		if e.reservedBranch(ctx, repo, names[0], baseBranch) != "" {
			names = names[1:]
		}
		return names, nil
	}
	name, err := e.launchBranchName(ctx, named)
	if err != nil {
		return nil, err
	}
	if why := e.reservedBranch(ctx, repo, name, baseBranch); why != "" {
		return nil, fmt.Errorf("%w %q: %s", ErrBranchName, name, why)
	}
	return []string{name}, nil
}

// launchBranchTaken is why repo cannot create the branch name, or nil.
func (e *Engine) launchBranchTaken(ctx context.Context, repo, name string) error {
	taken, err := e.branchExists(ctx, repo, name)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("%w %q: a branch of that name already exists", ErrBranchName, name)
	}
	if other := e.nestingBranch(ctx, repo, name); other != "" {
		return fmt.Errorf("%w %q: it nests with the branch %s, and git cannot hold both", ErrBranchName, name, other)
	}
	return nil
}

// CheckLaunchBranch returns name as a launch on baseBranch in ws would
// take it for its session's branch, or why it would refuse it, wrapping
// ErrBranchName. The launch's reservation is what holds the name.
func (e *Engine) CheckLaunchBranch(ctx context.Context, ws domain.WorkspaceID, baseBranch, name string) (string, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", err
	}
	names, err := e.runBranchNames(ctx, repo, baseBranch, "", "", "", name)
	if err != nil {
		return "", err
	}
	return names[0], e.launchBranchTaken(ctx, repo, names[0])
}

// CreateNamedRunCheckoutAt is CreateRunCheckoutAt with the branch named
// branch, as a person gave it at launch: exactly that name, or an error
// wrapping ErrBranchName that says why not.
func (e *Engine) CreateNamedRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, branch, origin string, copyObjects bool) (checkoutPath, made string, err error) {
	return e.createRunCheckout(ctx, ws, run, baseCommit, baseBranch, "", "", branch, origin, copyObjects, false)
}
