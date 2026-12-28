package gitengine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// MaxBranchPrefixLen caps, in bytes, a workspace's session branch prefix.
const MaxBranchPrefixLen = 32

// ErrBranchPrefix refuses a prefix a workspace's session branches may not take.
var ErrBranchPrefix = errors.New("gitengine: invalid session branch prefix")

// CheckBranchPrefix returns why prefix cannot start the branch names of
// ws's new sessions, wrapping ErrBranchPrefix, or nil when it can.
func (e *Engine) CheckBranchPrefix(ctx context.Context, ws domain.WorkspaceID, prefix string) error {
	var why string
	switch {
	case prefix == "":
		return nil
	case len(prefix) > MaxBranchPrefixLen:
		why = fmt.Sprintf("it is longer than %d bytes", MaxBranchPrefixLen)
	case !strings.HasSuffix(prefix, "/") && !strings.HasSuffix(prefix, "-"):
		why = "it must end in / or -"
	case strings.HasPrefix(prefix, "-"):
		why = "it starts with -"
	case strings.HasPrefix(prefix, "refs/"):
		why = "it starts with refs/"
	case reservedStart(prefix) != "":
		why = reservedStart(prefix)
	case shellSpecial(prefix) != "":
		why = fmt.Sprintf("it contains %s, which is not allowed in a session branch prefix", shellSpecial(prefix))
	case e.checkBranchName(ctx, prefix+"x") != nil:
		why = "git check-ref-format refuses names under it"
	default:
		repo, err := e.existingRepoPath(ws)
		if errors.Is(err, ErrRepoNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		blocker, err := e.prefixBlocker(ctx, repo, prefix)
		if err != nil || blocker == "" {
			return err
		}
		why = fmt.Sprintf("the branch %s is in the way; git cannot hold it and branches under %s/", blocker, blocker)
	}
	return fmt.Errorf("%w %q: %s", ErrBranchPrefix, prefix, why)
}

// prefixBlocker is the branch of repo whose name is a directory of prefix,
// team for team/ or team/x-, which leaves git no room for names under it,
// or "".
func (e *Engine) prefixBlocker(ctx context.Context, repo, prefix string) (string, error) {
	for i := range len(prefix) {
		if prefix[i] != '/' {
			continue
		}
		if held, err := e.branchExists(ctx, repo, prefix[:i]); err != nil || held {
			return prefix[:i], err
		}
	}
	return "", nil
}

const fallbackBranchPrefix = "cloudfield/run-"

// runPrefix is prefix, or fallbackBranchPrefix when repo can no longer
// hold names under prefix: a branch took its directory's name after the
// prefix was set. When it cannot hold names under either, it is "".
func (e *Engine) runPrefix(ctx context.Context, repo, prefix string) (string, error) {
	for _, p := range []string{prefix, fallbackBranchPrefix} {
		blocker, err := e.prefixBlocker(ctx, repo, p)
		if err != nil || blocker == "" {
			return p, err
		}
	}
	return "", nil
}
