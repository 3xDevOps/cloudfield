package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// boundaryKind is why git must not read a folder of the worktree.
type boundaryKind int

const (
	linkedWorktree boundaryKind = iota
	gitlinkBoundary
	// repoBoundary is a folder the walk takes as a repository of its own,
	// tracked or not.
	repoBoundary
)

type boundary struct {
	dir     string
	kind    boundaryKind
	ignored bool
}

// nestedPlan is how git add stays out of every folder git could read as
// a repository of its own: the outermost such folders, the index and the
// untracked paths the walk found, and the index records written before
// git add runs and after.
type nestedPlan struct {
	boundaries    []boundary
	index         indexPaths
	untracked     []string
	before, after []string
}

// planNested finds the boundaries of workTree: its linked worktrees, the
// gitlinks of the index, and each folder walkCheckout does not walk into
// because it may be a repository. Only the outermost are kept, each noted
// as git ignores it or not.
func (e *Engine) planNested(ctx context.Context, workTree string, argv, env []string) (*nestedPlan, error) {
	worktrees, err := e.linkedWorktreeDirs(workTree)
	if err != nil {
		return nil, err
	}
	w, err := e.walkCheckout(ctx, workTree, argv, env, worktrees, ".")
	if errors.Is(err, fs.ErrNotExist) {
		return &nestedPlan{}, nil
	}
	if err != nil {
		return nil, err
	}
	var found []boundary
	var ask []string
	for _, dir := range worktrees {
		found = append(found, boundary{dir: dir, kind: linkedWorktree})
		ask = append(ask, dir)
	}
	for dir := range w.idx.gitlinks {
		found = append(found, boundary{dir: dir, kind: gitlinkBoundary})
		ask = append(ask, dir)
	}
	for _, dir := range w.boundaries {
		found = append(found, boundary{dir: dir, kind: repoBoundary, ignored: w.ignoredDirs[dir]})
	}
	checks := e.ignoreChecks(ctx, argv, env)
	ignored, err := checks.ask(false, ask)
	if closeErr := checks.close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].ignored = found[i].ignored || ignored[found[i].dir]
	}
	return &nestedPlan{boundaries: outermost(found), index: w.idx, untracked: w.listing.untracked}, nil
}

// outermost sorts found and drops each boundary inside another, and a
// second kind at the same path.
func outermost(found []boundary) []boundary {
	slices.SortFunc(found, func(a, b boundary) int {
		return cmp.Or(strings.Compare(a.dir, b.dir), cmp.Compare(a.kind, b.kind))
	})
	kept := make(map[string]bool)
	return slices.DeleteFunc(found, func(b boundary) bool {
		for dir := b.dir; dir != "."; dir = path.Dir(dir) {
			if kept[dir] {
				return true
			}
		}
		kept[b.dir] = true
		return false
	})
}

// pathspec is the boundaries git add leaves out by pathspec, which no
// ignore rule in the checkout can negate: all but those git ignores, since
// git add refuses a pathspec naming an ignored path.
func (p *nestedPlan) pathspec() []string {
	var dirs []string
	for _, b := range p.boundaries {
		if !b.ignored {
			dirs = append(dirs, b.dir)
		}
	}
	return dirs
}

// inside reports whether name is inside a boundary whose content staging
// leaves alone: any but a linked worktree git ignores, where git add still
// reads tracked files.
func (p *nestedPlan) inside(name string) bool {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		i, found := slices.BinarySearchFunc(p.boundaries, dir, func(b boundary, dir string) int { return strings.Compare(b.dir, dir) })
		if found && (p.boundaries[i].kind != linkedWorktree || !p.boundaries[i].ignored) {
			return true
		}
	}
	return false
}

// within returns the index's paths that are name or inside the folder
// name.
func (idx indexPaths) within(name string) []string {
	var names []string
	if idx.tracked[name] {
		names = append(names, name)
	}
	i, _ := slices.BinarySearch(idx.paths, name+"/")
	for ; i < len(idx.paths) && strings.HasPrefix(idx.paths[i], name+"/"); i++ {
		names = append(names, idx.paths[i])
	}
	return names
}

// stageRecords fills p's records for git add. A gitlink's is
// gitlinkRecord's, and none for one the index marks assume-unchanged or
// skip-worktree. In any other boundary each unmarked tracked path is
// removed, and a gitlink is added where the commit its .git names is read
// through the root and no marked path is kept there. A boundary git
// ignores is not left out by pathspec: what the index tracks there is
// removed before git add, which then neither reads nor walks into it, and
// written back after.
func (e *Engine) stageRecords(ctx context.Context, workTree string, argv, env []string, p *nestedPlan) error {
	gitlinks, err := e.indexGitlinks(ctx, argv, env)
	if err != nil {
		return err
	}
	byPath := make(map[string]indexGitlink, len(gitlinks))
	for _, gitlink := range gitlinks {
		if !canonicalPath(gitlink.path) {
			return fmt.Errorf("gitengine: the index holds a gitlink at %q, which is not a canonical path", gitlink.path)
		}
		if gitlink.staged && gitlink.conflicted {
			return fmt.Errorf("gitengine: the index holds %q at stage 0 and in conflict", gitlink.path)
		}
		byPath[gitlink.path] = gitlink
	}
	if len(p.boundaries) == 0 {
		return nil
	}
	tree, err := e.openCheckoutTree(workTree)
	if err != nil {
		return fmt.Errorf("gitengine: open checkout for nested repositories: %w", err)
	}
	defer func() { _ = tree.root.Close() }()
	for _, b := range p.boundaries {
		switch b.kind {
		case gitlinkBoundary:
			gitlink := byPath[b.dir]
			if gitlink.flagged {
				continue
			}
			record, recordErr := e.gitlinkRecord(ctx, tree, argv, env, gitlink)
			if recordErr != nil {
				return recordErr
			}
			if b.ignored {
				if gitlink.conflicted && record == "" {
					return fmt.Errorf("gitengine: the index holds the ignored gitlink %q in conflict", gitlink.path)
				}
				p.before = append(p.before, removalRecord(gitlink.path, len(gitlink.id)))
				record = cmp.Or(record, "160000 "+gitlink.id+"\t"+gitlink.path+"\x00")
			}
			if record != "" {
				p.after = append(p.after, record)
			}
		case repoBoundary:
			kept := false
			for _, name := range p.index.within(b.dir) {
				if p.index.flagged[name] {
					kept = true
				} else {
					p.before = append(p.before, removalRecord(name, p.index.idLen))
				}
			}
			if gitDir, repo := tree.repoAt(b.dir); !kept && repo && gitDir != "" {
				if head := tree.nestedHead(gitDir); head != "" {
					p.after = append(p.after, "160000 "+head+"\t"+b.dir+"\x00")
				}
			}
		}
	}
	return nil
}

// settleGitlinks writes p's records after git add, and undoes any other
// gitlink git add wrote: a .git made after planNested looked may be read
// by git, but no commit it names is kept.
func (e *Engine) settleGitlinks(ctx context.Context, argv, env []string, p *nestedPlan) error {
	after, err := e.readIndexPaths(ctx, argv, env)
	if err != nil {
		return err
	}
	records := slices.Clone(p.after)
	planned := make(map[string]bool)
	for _, record := range p.after {
		_, name, _ := strings.Cut(strings.TrimSuffix(record, "\x00"), "\t")
		planned[name] = true
	}
	for dir, id := range after.gitlinks {
		switch before := p.index.gitlinks[dir]; {
		case planned[dir] || before == id:
		case before != "":
			records = append(records, "160000 "+before+"\t"+dir+"\x00")
		default:
			records = append(records, removalRecord(dir, len(id)))
		}
	}
	return e.updateIndex(ctx, argv, env, records)
}

// updateIndex writes records into the index, from standard input, so no
// count of them can pass the argument limit.
func (e *Engine) updateIndex(ctx context.Context, argv, env, records []string) error {
	if len(records) == 0 {
		return nil
	}
	_, _, err := e.runGitWith(ctx, argv, env, []byte(strings.Join(records, "")), 0, "update-index", "-z", "--index-info")
	return err
}
