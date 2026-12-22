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
	"maps"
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
	// unkeptTimeout bounds the search for what a keep would lose.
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

// ListForKeep is ListUncarried with what a keep of the checkout would lose.
func (e *Engine) ListForKeep(ctx context.Context, key domain.RunID) (guest.UncarriedList, error) {
	work, err := e.ListUncarried(ctx, key)
	if err != nil {
		return guest.UncarriedList{}, err
	}
	return guest.UncarriedList{Work: work, Unkept: e.listUnkept(ctx, key, work), UnkeptRead: true}, nil
}

// listUnkept lists what branches of work, the checkout's uncarried work,
// and of its HEAD would not hold (guest.Unkept). A search that fails or
// runs out of time is an entry that names only what was searched.
func (e *Engine) listUnkept(ctx context.Context, key domain.RunID, work []UncarriedWork) []guest.Unkept {
	budget := unkeptTimeout
	if end, ok := ctx.Deadline(); ok {
		// A copy for a keep goes on after it, on the same time.
		budget = min(budget, time.Until(end)/4)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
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
	if _, s.head, err = s.e.checkoutHEADRef(s.checkout); err != nil {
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
		if err = errors.Join(s.record(ctx, admin, label), s.worktree(ctx, w, admin, label)); err != nil {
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
		filled, filledErr := s.filledGitlinks(ctx, w, admin)
		if filledErr != nil {
			return filledErr
		}
		nested = append(nested, filled...)
	}
	slices.Sort(nested)
	for _, p := range slices.Compact(nested) {
		s.found = append(s.found, guest.Unkept{Kind: uncarriedWorktree, Name: label, Nested: p})
	}
	return nil
}

// filledGitlinks are the paths where a commit of the linked worktree w has
// a nested repository and its folder has files, which git leaves out of a
// commit and of its status, whether or not one is checked out there.
func (s *unkeptSearch) filledGitlinks(ctx context.Context, w linkedWorktree, admin string) ([]string, error) {
	_, head, err := resolveHEAD(worktreeGitReader(s.gitDir, admin))
	if err != nil {
		return nil, err
	}
	var filled []string
	var readErr error
	err = s.e.eachRecord(ctx, s.store, 0, func(record []byte) bool {
		if !bytes.HasPrefix(record, []byte("160000 ")) {
			return true
		}
		_, name, _ := strings.Cut(string(record), "\t")
		var files []string
		if files, readErr = rootNames(s.tree.root, path.Join(w.dir, name)); len(files) > 0 {
			filled = append(filled, name)
		}
		return readErr == nil && len(filled) < maxUnkept
	}, "ls-tree", "-r", "-z", head)
	return filled, cmp.Or(readErr, err)
}

// worktreeRecordFiles are what git keeps in the record of a linked worktree
// that is nothing beside its commit, files and index. Its modules, refs and
// ORIG_HEAD are read, and an unfinished operation is uncarried work.
var worktreeRecordFiles = []string{"HEAD", "index", "commondir", "gitdir", "logs", "locked", "COMMIT_EDITMSG", "FETCH_HEAD", "modules", "refs", "ORIG_HEAD"}

// record lists what git keeps in admin, the record of the linked worktree
// label, that no keep saves: refs of its own and a commit it was reset from,
// unless its HEAD holds them, and any other state, such as a bisect's.
func (s *unkeptSearch) record(ctx context.Context, admin, label string) error {
	state := func(name, commit string) {
		s.found = append(s.found, guest.Unkept{Kind: uncarriedWorktree, Name: label, State: name, Commit: commit})
	}
	names, err := rootNames(s.gitDir, admin)
	if err != nil {
		return err
	}
	if len(names) == maxUnkept {
		return errors.New("too many files")
	}
	slices.Sort(names)
	for _, name := range names {
		if !slices.Contains(worktreeRecordFiles, name) && !strings.HasPrefix(name, "sharedindex.") &&
			!slices.ContainsFunc(checkoutOperations, func(op struct{ file, name string }) bool { return op.file == name }) {
			state(name, "")
		}
	}
	_, head, err := resolveHEAD(worktreeGitReader(s.gitDir, admin))
	if err != nil {
		return err
	}
	refs, err := checkoutRefsWithin(s.gitDir, admin+"refs", maxUnkept, nil)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		if !s.e.isAncestor(ctx, s.store, refs[name], head) {
			state("refs/"+name, refs[name])
		}
	}
	data, err := readGitFile(s.gitDir, admin+"ORIG_HEAD", maxCheckoutHeadBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if id := strings.TrimSpace(string(data)); !s.e.isAncestor(ctx, s.store, id, head) {
		state("ORIG_HEAD", id)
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

const (
	// maxSearched and maxSearchDepth bound the entries below one linked
	// worktree that are looked at, and how deep, and searchBatch how many
	// names are read at a time.
	maxSearched    = 1 << 18
	maxSearchDepth = 128
	searchBatch    = 256
)

// nestedUnder lists up to maxUnkept folders below dir, a folder of the
// checkout, that have a .git entry, ignored ones too.
func nestedUnder(ctx context.Context, tree checkoutTree, dir string) ([]string, error) {
	root, err := rootfs.OpenRoot(tree.root, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var nested []string
	seen := 0
	var search func(folder *os.Root, at string, depth int) error
	search = func(folder *os.Root, at string, depth int) error {
		if depth > maxSearchDepth {
			return fmt.Errorf("folders more than %d deep", maxSearchDepth)
		}
		list, openErr := folder.Open(".")
		if openErr != nil {
			return openErr
		}
		defer func() { _ = list.Close() }()
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			entries, readErr := list.ReadDir(searchBatch)
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if readErr != nil {
				return readErr
			}
			if seen += len(entries); seen > maxSearched {
				return fmt.Errorf("more than %d files and folders", maxSearched)
			}
			for _, entry := range entries {
				if entry.Name() == ".git" {
					if depth > 0 {
						nested = append(nested, at)
					}
					continue
				}
				if !entry.IsDir() {
					continue
				}
				if len(nested) >= maxUnkept {
					return nil
				}
				below, belowErr := rootfs.OpenRoot(folder, entry.Name())
				if belowErr != nil {
					return belowErr
				}
				belowErr = search(below, path.Join(at, entry.Name()), depth+1)
				_ = below.Close()
				if belowErr != nil {
					return belowErr
				}
			}
		}
	}
	err = search(root, "", 0)
	return nested[:min(len(nested), maxUnkept)], err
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
	args := []string{"--format=", "--raw", "-r", "-c", "--no-renames", "--ignore-submodules=none"}
	args = append(args, tips...)
	for _, id := range held {
		args = append(args, "^"+id)
	}
	var moved string
	err := e.eachRecord(ctx, repo, '\n', func(line []byte) bool {
		if !bytes.Contains(line, []byte("160000 ")) {
			return true
		}
		// "<a colon for each parent><mode at each parent> <mode> ...\t<path>"
		modes, p, _ := strings.Cut(string(line), "\t")
		fields := strings.Fields(strings.TrimLeft(modes, ":"))
		if parents := len(modes) - len(strings.TrimLeft(modes, ":")); parents > 0 && len(fields) > parents && fields[parents] == "160000" {
			moved = p
		}
		return moved == ""
	}, append([]string{"log"}, append(args, "--")...)...)
	return moved, err
}

// maxRecordsRead and maxRecordRead bound the output of one git that
// eachRecord reads, and one record of it: a few objects can list any number
// of paths, each of any length.
const (
	maxRecordsRead = 64 << 20
	maxRecordRead  = 64 << 10
)

// eachRecord runs git in repo, whose objects a session can have made, and
// gives each its output, one record ending in end at a time and valid for
// that call, until it returns false. Output over the bounds is an error.
func (e *Engine) eachRecord(ctx context.Context, repo string, end byte, each func([]byte) bool, args ...string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := e.repoCommand(ctx, repo, append([]string{"-C", repo, "-c", "safe.directory=*", "-c", "core.quotePath=false", "-c", "core.commitGraph=false",
		"-c", "core.multiPackIndex=false", "-c", "log.showRoot=true", "--no-replace-objects"}, args...)...)
	if err != nil {
		return err
	}
	cmd.Env = e.gitEnv()
	stderr := &boundedBuffer{limit: domain.PublishErrorLimit}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	stop := func(err error) error {
		cancel()
		_ = cmd.Wait()
		return err
	}
	out := bufio.NewReaderSize(stdout, maxRecordRead)
	for read := 0; ; {
		record, readErr := out.ReadSlice(end)
		if read += len(record); errors.Is(readErr, bufio.ErrBufferFull) || read > maxRecordsRead {
			return stop(fmt.Errorf("gitengine: git %s lists more than is read of it", args[0]))
		}
		if len(record) > 0 && !each(bytes.TrimSuffix(record, []byte{end})) {
			return stop(nil)
		}
		if readErr != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return fmt.Errorf("gitengine: git %s: %w: %s", args[0], err, strings.TrimSpace(string(stderr.buf)))
	}
	return ctx.Err()
}
