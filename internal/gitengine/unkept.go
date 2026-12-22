package gitengine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

const (
	// unkeptTimeout bounds the search for what a keep would lose, which is
	// part of every check of a checkout and never fails one.
	unkeptTimeout = 10 * time.Second
	// maxUnkept is how many findings end that search: one refuses a keep.
	maxUnkept = 64
)

// unkeptSearch collects what a keep of a checkout would lose.
type unkeptSearch struct {
	e          *Engine
	key        domain.RunID
	checkout   string
	gitDir     *os.Root
	tree       checkoutTree
	store      string
	head, base string
	found      []guest.Unkept
}

// listUnkept lists what branches of work, the checkout's uncarried work,
// and of its HEAD would not hold (guest.Unkept). A search that fails or
// runs out of time is an entry that names only what was searched.
func (e *Engine) listUnkept(ctx context.Context, key domain.RunID, work []UncarriedWork) []guest.Unkept {
	ctx, cancel := context.WithTimeout(ctx, unkeptTimeout)
	defer cancel()
	s := unkeptSearch{e: e, key: key}
	if err := s.run(ctx, work); err != nil {
		s.found = append(s.found, guest.Unkept{})
	}
	return s.found
}

func (s *unkeptSearch) run(ctx context.Context, work []UncarriedWork) error {
	meta, err := s.e.readRunMeta(s.key)
	if err != nil {
		return err
	}
	s.base = meta.Base
	if s.checkout, err = s.e.existingCheckoutPath(s.key); err != nil {
		return err
	}
	if s.store, err = s.e.snapshotStorePath(s.key); err != nil {
		return err
	}
	if s.head, err = s.e.checkoutHead(ctx, s.key, s.checkout); err != nil {
		return err
	}
	if s.gitDir, err = s.e.openCheckoutGit(s.checkout); err != nil {
		return err
	}
	defer func() { _ = s.gitDir.Close() }()
	if s.tree, err = s.e.openCheckoutTree(s.checkout); err != nil {
		return err
	}
	defer func() { _ = s.tree.root.Close() }()
	worktrees, err := s.e.linkedWorktrees(s.checkout)
	if err != nil {
		return err
	}
	for _, w := range worktrees {
		admin := "worktrees/" + w.name + "/"
		if _, statErr := s.gitDir.Lstat(admin + "HEAD"); errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		label := cmp.Or(w.dir, w.name)
		if err = s.worktree(ctx, w, admin, label); err != nil {
			s.found = append(s.found, guest.Unkept{Kind: uncarriedWorktree, Name: label})
		}
		if len(s.found) >= maxUnkept {
			return nil
		}
	}
	return s.moved(ctx, work)
}

// worktree searches the linked worktree w, whose record is admin, for
// nested repositories: below it, and among the git folders git keeps for
// its submodules, which can hold commits and stashes though the worktree no
// longer shows them or is outside the checkout.
func (s *unkeptSearch) worktree(ctx context.Context, w linkedWorktree, admin, label string) error {
	nested, err := rootNames(s.gitDir, admin+"modules")
	if err != nil {
		return err
	}
	if w.dir != "" {
		below, belowErr := nestedUnder(ctx, s.tree, w.dir)
		if belowErr != nil {
			return belowErr
		}
		nested = append(nested, below...)
	}
	slices.Sort(nested)
	for _, p := range slices.Compact(nested) {
		s.found = append(s.found, guest.Unkept{Kind: uncarriedWorktree, Name: label, Nested: p})
	}
	return nil
}

// rootNames lists up to maxUnkept entries of the folder name of root, none
// when it is not there.
func rootNames(root *os.Root, name string) ([]string, error) {
	dir, err := rootfs.OpenRoot(root, path.Clean(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	list, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = list.Close() }()
	names, err := list.Readdirnames(maxUnkept)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return names, err
}

// nestedUnder lists up to maxUnkept folders below dir, a folder of the
// checkout, that have a .git entry, ignored ones too.
func nestedUnder(ctx context.Context, tree checkoutTree, dir string) ([]string, error) {
	root, err := rootfs.OpenRoot(tree.root, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var nested []string
	err = fs.WalkDir(root.FS(), ".", func(p string, entry fs.DirEntry, walkErr error) error {
		if err := cmp.Or(ctx.Err(), walkErr); err != nil {
			return err
		}
		if entry.Name() != ".git" {
			return nil
		}
		if p != ".git" {
			if nested = append(nested, path.Dir(p)); len(nested) == maxUnkept {
				return fs.SkipAll
			}
		}
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	return nested, err
}

// moved lists each work whose commits, down to the fork point and HEAD,
// move a nested repository: a commit names it by id alone, and that
// repository can hold it in the checkout alone.
func (s *unkeptSearch) moved(ctx context.Context, work []UncarriedWork) error {
	held := []string{s.base, s.head}
	var tips []string
	for _, w := range work {
		if validObjectID(w.Commit) && !slices.Contains(tips, w.Commit) {
			tips = append(tips, w.Commit)
		}
	}
	if len(tips) == 0 {
		return nil
	}
	// One walk answers for them all where none moves any.
	if p, err := s.e.movesGitlink(ctx, s.store, tips, held); err == nil && p == "" {
		return nil
	}
	for _, w := range work {
		if len(s.found) >= maxUnkept {
			return nil
		}
		if !validObjectID(w.Commit) {
			continue
		}
		p, err := s.e.movesGitlink(ctx, s.store, []string{w.Commit}, held)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || p != "" {
			s.found = append(s.found, guest.Unkept{Kind: w.Kind, Name: w.Name, Nested: p, Commit: w.Commit})
		}
	}
	return nil
}

// movesGitlink is the path of a nested repository that a commit of tips,
// down to those of held, adds or moves, or "".
func (e *Engine) movesGitlink(ctx context.Context, repo string, tips, held []string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{"-C", repo, "-c", "safe.directory=*", "-c", "core.quotePath=false", "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false",
		"-c", "log.showRoot=true", "--no-replace-objects", "log", "--format=", "--raw", "-r", "-c", "--no-renames", "--ignore-submodules=none"}
	args = append(args, tips...)
	for _, id := range held {
		args = append(args, "^"+id)
	}
	cmd, err := e.repoCommand(ctx, repo, append(args, "--")...)
	if err != nil {
		return "", err
	}
	cmd.Env = e.gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	lines := bufio.NewReader(stdout)
	for {
		line, readErr := lines.ReadString('\n')
		// "<a colon for each parent><mode at each parent> <mode> ...\t<path>"
		modes, p, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		fields := strings.Fields(strings.TrimLeft(modes, ":"))
		if parents := len(modes) - len(strings.TrimLeft(modes, ":")); parents > 0 && len(fields) > parents && fields[parents] == "160000" {
			cancel()
			_ = cmd.Wait()
			return p, nil
		}
		if readErr != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return "", fmt.Errorf("gitengine: read what commits move of nested repositories: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return "", nil
}
