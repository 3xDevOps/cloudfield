package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CarryRepo is what the carried git endpoint reads of a workspace
// repository: its path, its object directory and its push bound.
type CarryRepo struct {
	Path, Objects string
	Bound         int64
}

func (e *Engine) CarryRepo(ctx context.Context, ws domain.WorkspaceID) (CarryRepo, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return CarryRepo{}, err
	}
	bound, err := e.workspaceBound(ctx, repo, defaultPushBound)
	if err != nil {
		return CarryRepo{}, err
	}
	return CarryRepo{Path: repo, Objects: filepath.Join(repo, "objects"), Bound: bound}, nil
}

// UsesLFS reports whether the .gitattributes at the root of commit in ws
// sets filter=lfs.
func (e *Engine) UsesLFS(ctx context.Context, ws domain.WorkspaceID, commit string) (bool, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return false, err
	}
	spec := commit + ":.gitattributes"
	_, err = e.git(ctx, repo, "rev-parse", "--verify", "--quiet", spec)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("gitengine: find .gitattributes of %s at %s: %w", ws, commit, err)
	}
	out, err := e.git(ctx, repo, "cat-file", "blob", spec)
	if err != nil {
		return false, fmt.Errorf("gitengine: read .gitattributes of %s at %s: %w", ws, commit, err)
	}
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) > 1 && !strings.HasPrefix(fields[0], "#") && slices.Contains(fields[1:], "filter=lfs") {
			return true, nil
		}
	}
	return false, nil
}
