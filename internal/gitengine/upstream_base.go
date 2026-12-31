package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const snapshotUpstreamRef = "refs/cloudfield/upstream"

// effectiveBase is the commit a run's current diff is measured against: the
// newest upstream commit the run's HEAD contains, found as the merge base of
// HEAD and the checkout's origin/<baseBranch>. A run that merged or rebased
// onto newer upstream work is then charged only for its own changes. The
// result never precedes forkPoint: whenever the merge base is not a
// descendant of it, or the tracking ref is missing or invalid, forkPoint is used.
//
// head is the checkout's validated HEAD commit, empty when it could not be
// read. The tracking ref is read as inert data and validated in the
// server-owned scratch store; Git never reads the checkout's own repository.
func (e *Engine) effectiveBase(ctx context.Context, run domain.RunID, checkout, head, forkPoint, baseBranch string) (string, error) {
	tip := e.upstreamTip(checkout, baseBranch)
	if tip == "" || head == "" {
		return forkPoint, nil
	}
	store, err := e.checkedStore(ctx, run)
	if err != nil {
		return "", err
	}
	base, found, err := e.baseQuery(ctx, store, "merge-base", head, tip)
	if err == nil && found {
		if !validObjectID(base) {
			return "", fmt.Errorf("gitengine: git merge-base returned %q, not a commit id", base)
		}
		_, found, err = e.baseQuery(ctx, store, "merge-base", "--is-ancestor", forkPoint, base)
	}
	if err != nil {
		// The checked store does not carry the checkout's shallow boundary.
		if _, exited := errors.AsType[*exec.ExitError](err); exited && ctx.Err() == nil {
			if dir, openErr := e.openCheckoutGit(checkout); openErr == nil {
				shallow, readErr := checkoutShallow(dir)
				_ = dir.Close()
				if readErr == nil && len(shallow) > 0 {
					return forkPoint, nil
				}
			}
		}
		return "", err
	}
	if !found {
		return forkPoint, nil
	}
	return base, nil
}

// A silent exit 1 means no match. Git also exits 1 with a diagnostic
// when it cannot read a commit during a merge-base walk.
func (e *Engine) baseQuery(ctx context.Context, store string, args ...string) (string, bool, error) {
	cmd, err := e.repoCommand(ctx, store, append([]string{"-C", store, "-c", "safe.directory=*"}, args...)...)
	if err != nil {
		return "", false, err
	}
	cmd.Env = e.gitEnv()
	out, err := cmd.Output()
	if err != nil {
		var detail string
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			detail = strings.TrimSpace(string(exit.Stderr))
			if exit.ExitCode() == 1 && detail == "" {
				return "", false, nil
			}
		}
		return "", false, fmt.Errorf("gitengine: git %s: %w: %s", strings.Join(args, " "), err, detail)
	}
	return strings.TrimSpace(string(out)), true, nil
}

// upstreamTip is the commit the checkout's origin/<baseBranch> names, read as
// inert data; empty when it is missing or invalid.
func (e *Engine) upstreamTip(checkout, baseBranch string) string {
	ref := "refs/remotes/origin/" + baseBranch
	if baseBranch == "" || !validCheckoutRef(ref) {
		return ""
	}
	tip, err := e.resolveCheckoutRef(checkout, ref)
	if err != nil || !validObjectID(tip) {
		return ""
	}
	return tip
}

// publishedBaseTree is the tree of the base the published snapshot's stats
// were measured against: refs/cloudfield/upstream, or the fork-point tree for a
// store written before it was recorded. Empty when nothing is published.
func (e *Engine) publishedBaseTree(ctx context.Context, run domain.RunID) (string, error) {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	store, err := e.checkedStore(ctx, run)
	if err != nil {
		return "", err
	}
	if _, err = os.Stat(filepath.Join(store, "HEAD")); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	for _, ref := range []string{snapshotUpstreamRef, "refs/cloudfield/base"} {
		tree, found, err := e.baseQuery(ctx, store, "rev-parse", "--verify", "--quiet", ref)
		if err != nil {
			return "", err
		}
		if found {
			if _, err = e.git(ctx, store, "cat-file", "-e", tree+"^{tree}"); err != nil {
				return "", err
			}
			return tree, nil
		}
	}
	return "", nil
}

// maxHeadSubjectBytes bounds the commit subject a run.diff event carries.
const maxHeadSubjectBytes = 200

// headSubject reads the subject line of a validated commit in the run's
// snapshot store, cut to maxHeadSubjectBytes on a rune boundary.
func (e *Engine) headSubject(ctx context.Context, run domain.RunID, head string) (string, error) {
	store, err := e.checkedStore(ctx, run)
	if err != nil {
		return "", err
	}
	subject, err := e.git(ctx, store, "log", "-1", "--format=%s", head)
	if err != nil {
		return "", err
	}
	if len(subject) <= maxHeadSubjectBytes {
		return subject, nil
	}
	cut := maxHeadSubjectBytes
	for cut > 0 && !utf8.RuneStart(subject[cut]) {
		cut--
	}
	return subject[:cut], nil
}
