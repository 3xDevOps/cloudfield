package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const snapshotUpstreamRef = "refs/aether/upstream"

// effectiveBase is the commit a run's current diff is measured against: the
// newest upstream commit the run's HEAD contains, found as the merge base of
// HEAD and the checkout's origin/<baseBranch>. A run that merged or rebased
// onto newer upstream work is then charged only for its own changes. The
// result never precedes forkPoint: whenever the merge base is not a
// descendant of it, there is none, the ref is missing or invalid, or a
// shallow checkout's history ends before it, forkPoint is used. Any other
// failure is returned.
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
	// merge-base exits 1 with nothing on stderr for no answer; a commit it
	// cannot read also exits 1, saying so on stderr.
	var answered bool
	mergeBase := func(args ...string) (string, error) {
		cmd, cmdErr := e.repoCommand(ctx, store, append([]string{"-C", store, "-c", "safe.directory=*", "merge-base"}, args...)...)
		if cmdErr != nil {
			return "", cmdErr
		}
		cmd.Env = e.gitEnv()
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		runErr := cmd.Run()
		var exit *exec.ExitError
		answered = runErr == nil || errors.As(runErr, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0
		if runErr != nil {
			return "", fmt.Errorf("gitengine: git merge-base %s: %w: %s", strings.Join(args, " "), runErr, strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(stdout.String()), nil
	}
	base, err := mergeBase(head, tip)
	if err == nil && validObjectID(base) {
		if _, err = mergeBase("--is-ancestor", forkPoint, base); err == nil {
			return base, nil
		}
	}
	if answered {
		return forkPoint, nil
	}
	if gitDir, openErr := e.openCheckoutGit(checkout); openErr == nil {
		shallow, _ := checkoutShallow(gitDir)
		_ = gitDir.Close()
		if shallow != nil {
			return forkPoint, nil
		}
	}
	return "", err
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
// were measured against: refs/aether/upstream, or the fork-point tree for a
// store written before it was recorded. Empty when nothing is published.
func (e *Engine) publishedBaseTree(ctx context.Context, run domain.RunID) (string, error) {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	store, err := e.checkedStore(ctx, run)
	if err != nil {
		return "", err
	}
	for _, ref := range []string{snapshotUpstreamRef, "refs/aether/base"} {
		if tree, refErr := e.refTip(ctx, store, ref); refErr != nil || tree != "" {
			return tree, refErr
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
