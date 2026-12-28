package gitengine

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ownedRefRoot holds a hidden marker beside each session branch the server
// makes in a workspace repository: the update hook refuses a client's
// rewrite of refs/heads/<b> while refs/cloudfield/owned/heads/<b> exists, so
// the protection does not depend on the branch's name. Pushes cannot write
// refs/cloudfield and fetches do not see it (configureWorkspaceRepo, updateHook).
const ownedRefRoot = "refs/cloudfield/owned/"

func ownedRef(ref string) string {
	return ownedRefRoot + strings.TrimPrefix(ref, "refs/")
}

// isSessionBranch reports whether branch of repo is a session's: it has an
// owned marker, or a name every session branch made before markers had. A
// marker that cannot be read counts as none.
func (e *Engine) isSessionBranch(ctx context.Context, repo, branch string) bool {
	if strings.HasPrefix(branch, idRunBranchPrefix) || strings.HasPrefix(branch, legacyRunBranchPrefix) {
		return true
	}
	marked, err := e.refExists(ctx, repo, ownedRef("refs/heads/"+branch))
	return err == nil && marked
}

func isBranchRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/heads/")
}

// markerObject returns the object a marker names, the empty tree, writing
// it to repo: a marker pins no commit, so it changes nothing a prune, a
// --contains or a size check of repo sees. Like the transaction it goes
// into, it is not stopped by the caller's cancel.
func (e *Engine) markerObject(ctx context.Context, repo string) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refTransactionTimeout)
	defer cancel()
	return e.git(ctx, repo, "hash-object", "-t", "tree", "-w", os.DevNull)
}

// createRefLines create ref at commit, failing when it exists, and mark it
// owned with marker when it is a branch. A marker left by an earlier
// branch of the name is overwritten.
func createRefLines(ref, commit, marker string) []string {
	lines := []string{"create " + ref + " " + commit}
	if isBranchRef(ref) {
		lines = append(lines, "update "+ownedRef(ref)+" "+marker)
	}
	return lines
}

// deleteRefLines delete ref, only while it is at old when old is set, and
// its marker.
func deleteRefLines(ref, old string) []string {
	line := "delete " + ref
	if old != "" {
		line += " " + old
	}
	lines := []string{line}
	if isBranchRef(ref) {
		lines = append(lines, "delete "+ownedRef(ref))
	}
	return lines
}

// DeleteBranch deletes branch of workspace ws, only while it is at commit
// when commit is set, and its owned marker, in one transaction. It names
// only what is there, so a marker whose branch is gone goes alone, and a
// branch that nests with the name is not in its way.
func (e *Engine) DeleteBranch(ctx context.Context, ws domain.WorkspaceID, branch, commit string) error {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	var lines []string
	for _, line := range deleteRefLines("refs/heads/"+branch, commit) {
		there, existsErr := e.refExists(ctx, repo, strings.Fields(line)[1])
		if existsErr != nil {
			return existsErr
		}
		if there {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return e.updateRefs(ctx, repo, "", lines...)
}

// refTransactionTimeout bounds a ref transaction, which a cancelled
// caller does not stop.
const refTransactionTimeout = time.Minute

// updateRefs applies lines to repo as one ref transaction: git takes every
// ref's lock before it writes any, so a failed check changes nothing. Its
// commit writes the refs one by one, so a git killed there can leave a
// branch without its marker and a stale lock: the caller's cancel does not
// kill it.
func (e *Engine) updateRefs(ctx context.Context, repo, message string, lines ...string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refTransactionTimeout)
	defer cancel()
	args := []string{"update-ref"}
	if message != "" {
		args = append(args, "-m", message)
	}
	input := "start\n" + strings.Join(lines, "\n") + "\nprepare\ncommit\n"
	_, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(input), append(args, "--stdin")...)
	return err
}
