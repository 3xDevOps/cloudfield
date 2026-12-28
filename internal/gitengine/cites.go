package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CitedBlobs returns the object id of each path as a regular file in
// commit of the workspace's repository, "" where the repository, the
// commit or the file is missing. A cited path is looked up cleaned and
// literally, so ./a.go is a.go; one naming a directory (a trailing / or
// /.) or with a .. component is not resolved. An error means the
// repository or git could not answer, and the citation should be retried.
func (e *Engine) CitedBlobs(ctx context.Context, ws domain.WorkspaceID, commit string, paths []string) ([]string, error) {
	blobs := make([]string, len(paths))
	if !validObjectID(commit) {
		return blobs, nil
	}
	repo, err := e.repoPath(ws)
	if err != nil {
		return nil, err
	}
	if _, err = os.Lstat(filepath.Join(repo, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return blobs, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open repository of workspace %s: %w", ws, err)
	}
	if _, err = e.existingRepoPath(ws); err != nil {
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
		if name == "." || strings.HasSuffix(cited, "/") || strings.HasSuffix(cited, "/.") || slices.Contains(strings.Split(cited, "/"), "..") || ValidatePath(name) != nil {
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
