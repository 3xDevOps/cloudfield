package gitengine

import (
	"context"
	"errors"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CitedBlobs returns the object id of each path as a regular file in
// commit of the workspace's repository, "" where the repository, the
// commit or the file is missing. A cited path is looked up cleaned, so
// ./a.go is a.go and docs/ is the directory docs, never a file; one with
// a .. component is not resolved. An error means git could not answer.
func (e *Engine) CitedBlobs(ctx context.Context, ws domain.WorkspaceID, commit string, paths []string) ([]string, error) {
	blobs := make([]string, len(paths))
	if !validObjectID(commit) {
		return blobs, nil
	}
	repo, err := e.existingRepoPath(ws)
	if errors.Is(err, ErrRepoNotFound) {
		return blobs, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = e.git(ctx, repo, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return blobs, nil
		}
		return nil, err
	}
	for i, cited := range paths {
		name := path.Clean(cited)
		if name == "." || slices.Contains(strings.Split(cited, "/"), "..") || ValidatePath(name) != nil {
			continue
		}
		entry, err := e.fileEntryAt(ctx, repo, commit, name)
		if errors.Is(err, ErrInvalidPath) {
			continue
		}
		if err != nil {
			return nil, err
		}
		blobs[i] = entry.oid
	}
	return blobs, nil
}
