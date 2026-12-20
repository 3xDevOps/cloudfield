package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// nestedWork lists what the copy at dir holds that neither a commit of it
// nor a keep of its refs carries, as the checkout's own check finds it
// there (gitengine.ListUncarried): each linked worktree at a commit no
// branch, tag or remote-tracking ref of the copy holds, each linked
// worktree inside the copy with uncommitted files, and each repository at
// a gitlink path of its index, such as a submodule, with commits its
// remote does not have or changes no commit holds. homes are where the
// copy lived when git recorded its linked worktrees' paths.
func nestedWork(ctx context.Context, main, dir string, homes []string) ([]string, error) {
	if !hasRepo(dir) {
		return nil, errNoRepo
	}
	found, err := worktreeWork(ctx, dir, homes)
	if err != nil {
		return nil, err
	}
	staged, err := ownerGitOutput(ctx, dir, nil, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	for record := range strings.SplitSeq(staged, "\x00") {
		entry, path, _ := strings.Cut(record, "\t")
		if !strings.HasPrefix(entry, "160000 ") {
			continue
		}
		work, subErr := submoduleWork(ctx, main, filepath.Join(dir, path), path)
		if subErr != nil {
			return nil, fmt.Errorf("read nested repository %q: %w", path, subErr)
		}
		found = append(found, work...)
	}
	return found, nil
}

func worktreeWork(ctx context.Context, dir string, homes []string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(dir, ".git", "worktrees"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		gitDir := "--git-dir=.git/worktrees/" + e.Name()
		head, headErr := ownerGitOutput(ctx, dir, nil, gitDir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if headErr != nil {
			found = append(found, fmt.Sprintf("linked worktree %q, whose HEAD git cannot read", e.Name()))
			continue
		}
		head = strings.TrimSpace(head)
		if _, onBranch := ownerGitOutput(ctx, dir, nil, gitDir, "symbolic-ref", "--quiet", "HEAD"); onBranch != nil {
			out, listErr := ownerGitOutput(ctx, dir, nil, "rev-list", "-n1", head, "--not", "--branches", "--tags", "--remotes")
			if listErr != nil || strings.TrimSpace(out) != "" {
				found = append(found, fmt.Sprintf("linked worktree %q at %s, which no branch or tag holds", e.Name(), head))
			}
		}
		at := worktreeIn(dir, e.Name(), homes)
		if at == "" {
			continue
		}
		changed, statusErr := ownerGitOutput(ctx, dir, nil, gitDir, "--work-tree="+at, "status", "--porcelain", "--untracked-files=normal")
		if statusErr != nil || changed != "" {
			found = append(found, fmt.Sprintf("linked worktree %q has uncommitted files", e.Name()))
		}
	}
	return found, nil
}

// worktreeIn is where the copy at dir now has its linked worktree id, or
// "" for one git recorded outside the copy, below none of homes.
func worktreeIn(dir, id string, homes []string) string {
	recorded, err := os.ReadFile(filepath.Join(dir, ".git", "worktrees", id, "gitdir"))
	if err != nil {
		return ""
	}
	path := strings.TrimSuffix(strings.TrimSpace(string(recorded)), "/.git")
	for _, home := range homes {
		if rest, ok := strings.CutPrefix(path, home+"/"); ok {
			if at := filepath.Join(dir, rest); strings.HasPrefix(at, dir+"/") {
				return at
			}
		}
	}
	return ""
}

// submoduleWork is what the repository at sub, at the gitlink path of the
// copy's index, holds that no commit of the copy carries: commits neither
// its remote-tracking refs nor the commit the checkout at main records
// there hold, and changes no commit holds, its stash among them. A path
// with no repository holds nothing.
func submoduleWork(ctx context.Context, main, sub, path string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
		return nil, nil
	}
	var found []string
	changed, err := ownerGitOutput(ctx, sub, nil, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}
	if _, stashErr := ownerGitOutput(ctx, sub, nil, "rev-parse", "--quiet", "--verify", "refs/stash"); changed != "" || stashErr == nil {
		found = append(found, fmt.Sprintf("nested repository %q holds uncommitted changes", path))
	}
	exclude := []string{"--not", "--remotes"}
	if recorded, recErr := ownerGitOutput(ctx, main, nil, "rev-parse", "--quiet", "--verify", "HEAD:"+path); recErr == nil {
		if commit := strings.TrimSpace(recorded); ownerGit(ctx, sub, nil, "cat-file", "-e", commit+"^{commit}") == nil {
			exclude = append(exclude, commit)
		}
	}
	commits, err := ownerGitOutput(ctx, sub, nil, append([]string{"rev-list", "-n1", "HEAD", "--branches"}, exclude...)...)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(commits) != "" {
		found = append(found, fmt.Sprintf("nested repository %q holds commits its remote does not have", path))
	}
	return found, nil
}
