package gitengine

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// sessionObjects is what the objects a session names are checked against
// before they enter the workspace repository, a checkout or an evidence ref:
// the session's history store and checkout, "" once removed, and the
// workspace repository with what the session was given in it.
type sessionObjects struct {
	run             domain.RunID
	store, checkout string
	repo            string
	given           []string
}

// refuseUnheld refuses the first object unheld returns.
func (e *Engine) refuseUnheld(ctx context.Context, s sessionObjects, dir string, env []string, tips []string, sent map[string]bool, own ...string) error {
	rest, err := e.unheld(ctx, s, dir, env, tips, sent, nil, own...)
	if err != nil || len(rest) == 0 {
		return err
	}
	return unheldError(s.run, rest[0])
}

// unheld lists every object tips reach that the shared set, what s.given
// reaches, does not, and returns those that are none of: in sent, indexed
// from the session's bytes; in one of own, object folders the server's git
// wrote from the session's bytes; held by the session under its own content
// (sessionHolds); dropped by holds, when given; a tree whose entries are
// all held (listedTrees). The objects tips reach in dir, read with env, are
// indexed by their content into a scratch repository that borrows only the
// workspace repository, and the listing is made there, so it reads no
// object under an id its content does not hash to. An object neither holds
// fails the listing.
func (e *Engine) unheld(ctx context.Context, s sessionObjects, dir string, env []string, tips []string, sent map[string]bool, holds func([]string) ([]string, error), own ...string) ([]string, error) {
	scratch, err := e.scratchBeside(s.run, "reach")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	format, err := e.git(ctx, s.repo, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, scratch); err != nil {
		return nil, err
	}
	if _, err = borrowObjects(scratch, filepath.Join(s.repo, "objects"), s.run); err != nil {
		return nil, err
	}
	// A shallow dir's history ends where its shallow file says; the listing
	// ends there too.
	if shallow, readErr := os.ReadFile(filepath.Join(dir, "shallow")); readErr == nil {
		if err = os.WriteFile(filepath.Join(scratch, "shallow"), shallow, 0o600); err != nil {
			return nil, fmt.Errorf("gitengine: copy shallow: %w", err)
		}
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("gitengine: read shallow: %w", readErr)
	}
	gone, err := e.missingObjects(ctx, s.repo, s.given)
	if err != nil {
		return nil, err
	}
	revs := slices.Clone(tips)
	for _, id := range s.given {
		if !gone[id] {
			revs = append(revs, "^"+id)
		}
	}
	var reached []string
	if err = e.eachObject(ctx, dir, env, revs, func(id string) { reached = append(reached, id) }, "--ignore-missing"); err != nil {
		return nil, err
	}
	if _, _, err = e.packOwn(ctx, dir, env, scratch, reached); err != nil {
		return nil, err
	}
	var rest []string
	if err = e.eachObject(ctx, scratch, e.gitEnv(), revs, func(id string) {
		if !sent[id] {
			rest = append(rest, id)
		}
	}); err != nil {
		return nil, err
	}
	held := make(map[string]bool)
	for _, dir := range own {
		if err = ownObjects(ctx, e.cfg.GitPath, dir, rest, held); err != nil {
			return nil, err
		}
	}
	rest = slices.DeleteFunc(rest, func(id string) bool { return held[id] })
	if held, err = e.sessionHolds(ctx, s.run, s.store, s.checkout, rest); err != nil {
		return nil, err
	}
	rest = slices.DeleteFunc(rest, func(id string) bool { return held[id] })
	if holds != nil {
		if rest, err = holds(rest); err != nil {
			return nil, err
		}
	}
	return e.listedTrees(ctx, scratch, rest)
}

// listedTrees drops from rest, until none is left to drop, each tree none
// of whose entries, as scratch reads them, is in rest. A tree is only the
// names, modes and ids of its entries, so a session that holds every entry
// of one could write it itself, as git write-tree skips a tree the
// workspace repository already holds.
func (e *Engine) listedTrees(ctx context.Context, scratch string, rest []string) ([]string, error) {
	if len(rest) == 0 {
		return rest, nil
	}
	types, err := e.gitInput(ctx, scratch, e.gitEnv(), []byte(strings.Join(rest, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	entries := make(map[string][]string)
	for line := range strings.SplitSeq(types, "\n") {
		id, kind, _ := strings.Cut(line, " ")
		if kind != "tree" {
			continue
		}
		listing, err := e.git(ctx, scratch, "ls-tree", "-z", id)
		if err != nil {
			return nil, err
		}
		entries[id] = []string{}
		for entry := range strings.SplitSeq(listing, "\x00") {
			meta, _, _ := strings.Cut(entry, "\t")
			if fields := strings.Fields(meta); len(fields) == 3 && fields[1] != "commit" {
				entries[id] = append(entries[id], fields[2])
			}
		}
	}
	left := make(map[string]bool, len(rest))
	for _, id := range rest {
		left[id] = true
	}
	for dropped := true; dropped; {
		dropped = false
		for tree, ids := range entries {
			if left[tree] && !slices.ContainsFunc(ids, func(id string) bool { return left[id] }) {
				delete(left, tree)
				dropped = true
			}
		}
	}
	return slices.DeleteFunc(rest, func(id string) bool { return !left[id] }), nil
}

// sharedObjects calls each with every object given reaches in repo, listed
// by repo itself with nothing it borrows, so no object a session wrote is
// read. A tip repo lacks is left out.
func (e *Engine) sharedObjects(ctx context.Context, repo string, given []string, each func(id string)) error {
	if repo == "" || len(given) == 0 {
		return nil
	}
	return e.eachObject(ctx, repo, e.gitEnv(), given, each, "--ignore-missing")
}

// eachObject calls each with every object rev-list --objects lists for revs
// in dir, read with env; with --missing=print in flags, an object dir lacks
// comes as ?<id>.
func (e *Engine) eachObject(ctx context.Context, dir string, env, revs []string, each func(id string), flags ...string) error {
	args := append([]string{"rev-list", "--objects", "--stdin"}, flags...)
	cmd, err := e.repoCommand(ctx, dir, append([]string{"-C", dir, "-c", "safe.directory=*"}, args...)...)
	if err != nil {
		return err
	}
	cmd.Env = append(slices.Clone(env), "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Stdin = strings.NewReader(strings.Join(revs, "\n") + "\n")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("gitengine: git %s: %w", strings.Join(args, " "), err)
	}
	out := bufio.NewReader(stdout)
	var readErr error
	for {
		line, lineErr := out.ReadString('\n')
		if id, _, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " "); validObjectID(strings.TrimPrefix(id, "?")) {
			each(strings.Clone(id))
		}
		if lineErr != nil {
			if !errors.Is(lineErr, io.EOF) {
				readErr = lineErr
				_ = cmd.Process.Kill()
			}
			break
		}
	}
	if err = errors.Join(readErr, cmd.Wait()); err != nil {
		return fmt.Errorf("gitengine: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// givenTips is what run was given in repo: its fork point, more, and each
// tip of repo's refs that from holds and the session holds under its own
// content.
func (e *Engine) givenTips(ctx context.Context, run domain.RunID, repo, from, store, checkout string, more ...string) ([]string, error) {
	meta, err := e.readRunMeta(run)
	if err != nil && !errors.Is(err, ErrRunMetadataNotFound) {
		return nil, err
	}
	tips, err := e.sharedTips(ctx, repo, from)
	if err != nil {
		return nil, err
	}
	held, err := e.sessionHolds(ctx, run, store, checkout, tips)
	if err != nil {
		return nil, err
	}
	given := slices.DeleteFunc(tips, func(id string) bool { return !held[id] })
	for _, id := range append([]string{meta.Base}, more...) {
		if validObjectID(id) && !slices.Contains(given, id) {
			given = append(given, id)
		}
	}
	return given, nil
}

// refuseCommitUnheld refuses a session-end commit that reaches, in work, an
// object the session does not hold. reader holds the checkout's objects;
// work and source hold what the server's git wrote from them. Without a
// view, git add writes no blob work already reads from the workspace
// repository, so such a blob is the session's when the file or link the
// index names it for hashes to it.
func (e *Engine) refuseCommitUnheld(ctx context.Context, run domain.RunID, checkout, repo, reader, work, source, index, commit string) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	given, err := e.givenTips(ctx, run, repo, reader, store, checkout)
	if err != nil {
		return err
	}
	s := sessionObjects{run: run, store: store, checkout: checkout, repo: repo, given: given}
	holds := func(ids []string) ([]string, error) { return e.workTreeHolds(ctx, checkout, work, index, ids) }
	rest, err := e.unheld(ctx, s, work, e.gitEnv(), []string{commit}, nil, holds, filepath.Join(work, "objects"), filepath.Join(source, "objects"))
	if err != nil || len(rest) == 0 {
		return err
	}
	return unheldError(run, rest[0])
}

func unheldError(run domain.RunID, id string) error {
	return fmt.Errorf("gitengine: session %s names object %s, which it does not hold under that id", run, id)
}

// workTreeHolds drops from ids the blobs that what checkout's work tree
// holds, at a path index names the blob at, hashes to as git add does: a
// regular file's content, or a link's target. Nothing is opened through a
// link.
func (e *Engine) workTreeHolds(ctx context.Context, checkout, work, index string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	staged, _, err := e.gitWorktree(ctx, checkout, work, index, -1, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	type entry struct{ mode, path string }
	entries := make(map[string]entry)
	for line := range strings.SplitSeq(staged, "\x00") {
		meta, name, _ := strings.Cut(line, "\t")
		if fields := strings.Fields(meta); len(fields) == 3 && slices.Contains([]string{"100644", "100755", "120000"}, fields[0]) && slices.Contains(ids, fields[1]) {
			entries[fields[1]] = entry{fields[0], name}
		}
	}
	if len(entries) == 0 {
		return ids, nil
	}
	call, err := e.worktreeGit(ctx, checkout, work, index, filepath.Join(work, "objects"))
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(checkout)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	hash := func(id string) (string, error) {
		entry, ok := entries[id]
		if !ok {
			return "", nil
		}
		dir, name := path.Split(entry.path)
		dir = strings.TrimSuffix(dir, "/")
		if dir == "" {
			dir = "."
		}
		parent, openErr := rootfs.OpenRoot(root, dir)
		if openErr != nil {
			return "", nil
		}
		defer func() { _ = parent.Close() }()
		if entry.mode == "120000" {
			target, linkErr := parent.Readlink(name)
			if linkErr != nil {
				return "", nil
			}
			return e.hashBlob(ctx, call, strings.NewReader(target), "--no-filters")
		}
		file, openErr := rootfs.Open(parent, name)
		if openErr != nil {
			return "", nil
		}
		defer func() { _ = file.Close() }()
		return e.hashBlob(ctx, call, file, "--path="+entry.path)
	}
	var rest []string
	for _, id := range ids {
		hashed, hashErr := hash(id)
		if hashErr != nil {
			return nil, hashErr
		}
		if hashed != id {
			rest = append(rest, id)
		}
	}
	return rest, nil
}

// sessionHolds reports which of ids run holds under their own content: in
// its store's own object files or in checkout's, when there is one, with
// content that hashes to the id. Neither reads a folder the store borrows.
func (e *Engine) sessionHolds(ctx context.Context, run domain.RunID, store, checkout string, ids []string) (map[string]bool, error) {
	held := make(map[string]bool)
	if len(ids) == 0 {
		return held, nil
	}
	scratch, err := e.ownObjectsScratch(ctx, run, store, checkout, len(ids[0]))
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	return held, e.hashObjects(ctx, scratch, ids, held)
}

// ownObjectsScratch is a new scratch repository, which the caller removes,
// of the object files of store and of checkout, when there is one, linked
// in without what either borrows, for ids of idLength hex digits.
func (e *Engine) ownObjectsScratch(ctx context.Context, run domain.RunID, store, checkout string, idLength int) (string, error) {
	scratch, err := e.scratchBeside(run, "held")
	if err != nil {
		return "", err
	}
	format := "sha1"
	if idLength == 64 {
		format = "sha256"
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, scratch); err == nil {
		err = e.linkOwnObjects(ctx, store, checkout, filepath.Join(scratch, "objects"))
	}
	if err != nil {
		_ = os.RemoveAll(scratch)
		return "", err
	}
	return scratch, nil
}

func (e *Engine) linkOwnObjects(ctx context.Context, store, checkout, dst string) error {
	stored, err := os.OpenRoot(filepath.Join(store, "objects"))
	if err == nil {
		err = linkCheckoutObjects(ctx, stored, dst, &objectCopies{})
		_ = stored.Close()
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: link the history's objects: %w", err)
	}
	if checkout == "" {
		return nil
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	return linkCheckoutObjects(ctx, objects, dst, &objectCopies{})
}

// ownObjects marks in held the ids found in objects itself, as loose files
// or in its packs, without following its alternates.
func ownObjects(ctx context.Context, gitPath, objects string, ids []string, held map[string]bool) error {
	for _, id := range ids {
		if info, err := os.Lstat(filepath.Join(objects, id[:2], id[2:])); err == nil && info.Mode().IsRegular() {
			held[id] = true
		}
	}
	if !slices.ContainsFunc(ids, func(id string) bool { return !held[id] }) {
		return nil
	}
	indexes, err := filepath.Glob(filepath.Join(objects, "pack", "*.idx"))
	if err != nil {
		return err
	}
	format := "sha1"
	if len(ids[0]) == 64 {
		format = "sha256"
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	for _, index := range indexes {
		if err = packHolds(ctx, gitPath, index, format, wanted, held); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// packHolds marks in held the ids of wanted that the pack index at index
// lists.
func packHolds(ctx context.Context, gitPath, index, format string, wanted, held map[string]bool) error {
	in, err := os.Open(index)
	if err != nil {
		return fmt.Errorf("gitengine: read pack index: %w", err)
	}
	defer func() { _ = in.Close() }()
	cmd := exec.CommandContext(ctx, gitPath, "show-index", "--object-format="+format)
	cmd.Stdin = in
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("gitengine: read pack index %s: %w", index, err)
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && wanted[fields[1]] {
			held[fields[1]] = true
		}
	}
	return nil
}

// hashObjects marks in held the ids whose content in repo hashes to them.
// One git cannot read, as a damaged pack entry, is not held, and the rest
// are read after it.
func (e *Engine) hashObjects(ctx context.Context, repo string, ids []string, held map[string]bool) error {
	for len(ids) > 0 {
		answered, err := e.hashBatch(ctx, repo, ids, held)
		if err == nil || ctx.Err() != nil {
			return err
		}
		ids = ids[min(answered+1, len(ids)):]
	}
	return nil
}

// hashBatch is one cat-file --batch over ids for hashObjects; answered
// counts the ids it read to the end.
func (e *Engine) hashBatch(ctx context.Context, repo string, ids []string, held map[string]bool) (answered int, err error) {
	cmd, err := e.repoCommand(ctx, repo, "-C", repo, "-c", "safe.directory=*", "cat-file", "--batch")
	if err != nil {
		return 0, err
	}
	cmd.Env = append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err = cmd.Start(); err != nil {
		return 0, fmt.Errorf("gitengine: read objects: %w", err)
	}
	readErr := readHashes(bufio.NewReader(stdout), held, &answered)
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	if err = errors.Join(readErr, cmd.Wait()); err != nil {
		return answered, fmt.Errorf("gitengine: read objects: %w", err)
	}
	return answered, nil
}

// readHashes reads cat-file --batch output, marks each object whose
// content hashes to its id and counts in answered the objects read.
func readHashes(out *bufio.Reader, held map[string]bool, answered *int) error {
	for {
		header, err := out.ReadString('\n')
		if errors.Is(err, io.EOF) && header == "" {
			return nil
		}
		if err != nil {
			return err
		}
		fields := strings.Fields(header)
		if len(fields) == 2 && fields[1] == "missing" {
			*answered++
			continue
		}
		if len(fields) != 3 {
			return fmt.Errorf("unexpected object header %q", header)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return fmt.Errorf("object size %q: %w", fields[2], err)
		}
		h := sha1.New()
		if len(fields[0]) == 64 {
			h = sha256.New()
		}
		_, _ = fmt.Fprintf(h, "%s %d\x00", fields[1], size)
		if _, err = io.CopyN(h, out, size); err != nil {
			return err
		}
		if _, err = out.Discard(1); err != nil {
			return err
		}
		*answered++
		if hex.EncodeToString(h.Sum(nil)) == fields[0] {
			held[fields[0]] = true
		}
	}
}

// sharedChecked, in a history store, marks one that borrows a workspace
// repository's objects as checked: shared by shareHistory, or passed by
// checkSharedStore.
const sharedChecked = "shared-checked"

// sharedCheckPause spaces the checks of CheckSharedHistory, which runs
// beside the sessions the server serves.
const sharedCheckPause = 200 * time.Millisecond

// CheckSharedHistory checks, once each, the diff histories that borrow a
// workspace repository's objects and carry no sharedChecked mark, one at a
// time with sharedCheckPause between them (checkSharedStore), and logs how
// many it checked, kept shared and gave their own copy.
func (e *Engine) CheckSharedHistory(ctx context.Context) error {
	stores, err := os.ReadDir(e.cfg.CheckoutsDir)
	if err != nil {
		return fmt.Errorf("gitengine: list diff history: %w", err)
	}
	var errs []error
	var checked, unshared int
	for _, entry := range stores {
		key, ok := strings.CutSuffix(entry.Name(), snapshotStoreSuffix)
		if !ok || !entry.IsDir() {
			continue
		}
		did, borrows, checkErr := e.checkSharedStore(ctx, domain.RunID(key))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if checkErr != nil {
			errs = append(errs, fmt.Errorf("gitengine: check the history of session %s: %w", key, checkErr))
		}
		if !did {
			continue
		}
		checked++
		if !borrows {
			unshared++
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sharedCheckPause):
		}
	}
	slog.Info("gitengine: checked the diff histories that borrow a workspace repository", "checked", checked, "kept_shared", checked-unshared, "unshared", unshared)
	return errors.Join(errs...)
}

// checkSharedStore checks the store of key when its checkout is gone, it
// borrows a workspace repository's objects and it is not marked checked:
// every object its refs reach beyond the fork-point tree must be in its own
// objects (unheld). When one is not, or the check fails, shareHistory
// gives the store its own copy of what it holds and of the fork-point tree,
// and it borrows nothing; when that fails too, keepOwnHistory does.
// The store is then marked checked. A store whose checkout is still there
// is shared again when the checkout is removed.
func (e *Engine) checkSharedStore(ctx context.Context, key domain.RunID) (checked, borrows bool, err error) {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return false, false, err
	}
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	checkout, err := e.checkoutPath(key)
	if err != nil {
		return false, false, err
	}
	mark := filepath.Join(store, sharedChecked)
	for _, path := range []string{mark, checkout} {
		if _, err = os.Stat(path); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return false, false, err
		}
	}
	repo, err := e.borrowedRepo(store)
	if err != nil || repo == "" {
		return false, false, err
	}
	base, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/aether/base")
	if err != nil {
		return false, false, err
	}
	roots, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/aether/")
	if err != nil {
		return false, false, err
	}
	s := sessionObjects{run: key, store: store, repo: repo, given: []string{strings.TrimSpace(base)}}
	rest, err := e.unheld(ctx, s, store, e.gitEnv(), strings.Fields(roots), nil, nil)
	if ctx.Err() != nil {
		return false, false, ctx.Err()
	}
	if err != nil || len(rest) > 0 {
		release, reserveErr := e.reserveShare(ctx, store, "")
		err = reserveErr
		if err == nil {
			err = e.shareHistory(ctx, key, store, repo, true)
			release()
		}
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		if err != nil {
			e.keepOwnHistory(ctx, key, store, "", repo, err)
		}
		if repo, err = e.borrowedRepo(store); err != nil {
			return false, false, err
		}
	}
	return true, repo != "", os.WriteFile(mark, nil, 0o600)
}
