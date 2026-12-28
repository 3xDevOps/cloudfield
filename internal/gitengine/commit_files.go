package gitengine

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TreeAt lists the children of dir at commit, a full commit id, in ws's
// repository.
func (e *Engine) TreeAt(ctx context.Context, ws domain.WorkspaceID, commit, dir string) ([]TreeEntry, error) {
	repo, err := e.commitRepo(ws, commit, dir)
	if err != nil {
		return nil, err
	}
	return e.listTreeAt(ctx, repo, commit, dir, false)
}

// ReadAt reads the regular file name at commit, a full commit id, in ws's
// repository, up to maxBytes.
func (e *Engine) ReadAt(ctx context.Context, ws domain.WorkspaceID, commit, name string, maxBytes int) (FileRead, error) {
	repo, err := e.commitRepo(ws, commit, name)
	if err != nil {
		return FileRead{}, err
	}
	if maxBytes <= 0 {
		maxBytes = MaxFileBytes
	}
	entry, err := e.fileEntryAt(ctx, repo, commit, name)
	if err != nil {
		return FileRead{}, err
	}
	content, truncated, size, err := e.readEntry(ctx, repo, entry, maxBytes)
	if err != nil {
		return FileRead{}, err
	}
	return FileRead{Content: content, Truncated: truncated, Binary: isBinary(content) || !utf8.Valid(content), Size: size, Revision: commit}, nil
}

func (e *Engine) commitRepo(ws domain.WorkspaceID, commit, name string) (string, error) {
	if !isHex(commit, 40) && !isHex(commit, 64) {
		return "", fmt.Errorf("gitengine: %q is not a full commit id", commit)
	}
	if err := ValidatePath(name); err != nil {
		return "", err
	}
	return e.existingRepoPath(ws)
}
