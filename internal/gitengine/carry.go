package gitengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// carriedRef is one name a checkout gave an object.
type carriedRef struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// carryManifest is the git work of one checkout that a commit of its files
// does not hold. Refs are named below refs/, without the stash, the
// workspace's remote-tracking refs, the server's own refs/aether/ and what
// the workspace repository holds under the same name. Stashes are newest first. Worktrees are named by
// their records, and Operations by the file that holds each head.
type carryManifest struct {
	Run        domain.RunID `json:"run"`
	Base       string       `json:"base"`
	Head       carriedRef   `json:"head"`
	Refs       []carriedRef `json:"refs,omitempty"`
	Stashes    []string     `json:"stashes,omitempty"`
	Worktrees  []carriedRef `json:"worktrees,omitempty"`
	Operations []carriedRef `json:"operations,omitempty"`
}

const (
	// carryPins, in a session's private archive, holds one ref per object
	// a carry names, under the carry's digest.
	carryPins = "refs/aether/carry/"
	// carriedRoot, in a checkout, holds what a restore could not put back
	// under its own name, below the start of the carry's digest: what an
	// earlier restore left there is carried again under its own name.
	carriedRoot = "refs/carried/"
	// carryLatest names the digest of the checkout's newest verified carry.
	carryLatest          = "latest"
	maxCarryManifest     = 4 << 20
	maxOperationHeadFile = 64 << 10
)

// operationHeads are the files of a git folder that name the commits of a
// merge, rebase, cherry-pick or revert in progress.
var operationHeads = []string{
	"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD",
	"rebase-merge/orig-head", "rebase-merge/onto", "rebase-merge/stopped-sha",
	"rebase-apply/orig-head", "rebase-apply/onto", "rebase-apply/original-commit",
}

func (m carryManifest) empty() bool {
	return len(m.Refs)+len(m.Stashes)+len(m.Worktrees)+len(m.Operations) == 0
}

// ids are the objects m names, each once, in the manifest's order.
func (m carryManifest) ids() []string {
	ids := []string{m.Head.ID}
	for _, refs := range [][]carriedRef{m.Refs, m.Worktrees, m.Operations} {
		for _, r := range refs {
			ids = append(ids, r.ID)
		}
	}
	ids = append(ids, m.Stashes...)
	seen := make(map[string]bool, len(ids))
	return slices.DeleteFunc(ids, func(id string) bool {
		dup := seen[id]
		seen[id] = true
		return dup
	})
}

// carriableName reports whether name can be written back as part of a ref
// name: what git check-ref-format takes, read strictly.
func carriableName(name string) bool {
	if name == "" || strings.HasSuffix(name, "/") || strings.Contains(name, "@{") || strings.Contains(name, "..") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "@" || part[0] == '.' || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r < 0x21 || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
	})
}

// carryDir is where archive keeps key's manifests.
func carryDir(archive string, key domain.RunID) string {
	return filepath.Join(archive, "carry", string(key))
}

// listCarry reads, as inert data, the git work of key's checkout, a folder
// on this machine. held are the refs of the workspace repository by full
// name. A name that could not be written back fails the listing.
func (e *Engine) listCarry(key domain.RunID, base string, held map[string]string) (carryManifest, error) {
	m := carryManifest{Run: key, Base: base}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return m, err
	}
	gitDir, err := e.openCheckoutGit(checkout)
	if err != nil {
		return m, err
	}
	defer func() { _ = gitDir.Close() }()
	if m.Head.Name, m.Head.ID, err = resolveHEAD(func(name string, limit int64) ([]byte, error) {
		return readGitFile(gitDir, name, limit)
	}); err != nil {
		return m, err
	}
	refs, err := checkoutRefs(gitDir, "refs", "stash", "remotes/origin", "aether")
	if err != nil {
		return m, err
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		if held["refs/"+name] == refs[name] {
			continue
		}
		if !carriableName(name) {
			return m, fmt.Errorf("gitengine: session %s has a ref whose name cannot be carried: %q", key, name)
		}
		m.Refs = append(m.Refs, carriedRef{name, refs[name]})
	}
	stashes, err := checkoutStashes(gitDir)
	if err != nil {
		return m, err
	}
	for _, s := range stashes {
		m.Stashes = append(m.Stashes, s.Commit)
	}
	if m.Operations, err = operationHeadsIn(gitDir, ""); err != nil {
		return m, err
	}
	worktrees, err := e.linkedWorktrees(checkout)
	if err != nil {
		return m, err
	}
	for _, w := range worktrees {
		admin := "worktrees/" + w.name + "/"
		if _, statErr := gitDir.Lstat(admin + "HEAD"); errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if !carriableName(w.name) {
			return m, fmt.Errorf("gitengine: session %s has a linked worktree whose name cannot be carried: %q", key, w.name)
		}
		_, head, headErr := resolveHEAD(worktreeGitReader(gitDir, admin))
		if headErr != nil {
			return m, fmt.Errorf("gitengine: read linked worktree %q of session %s: %w", w.name, key, headErr)
		}
		m.Worktrees = append(m.Worktrees, carriedRef{w.name, head})
		ops, opsErr := operationHeadsIn(gitDir, admin)
		if opsErr != nil {
			return m, opsErr
		}
		m.Operations = append(m.Operations, ops...)
	}
	return m, nil
}

// operationHeadsIn reads the heads of the operations in progress in the git
// folder dir of gitDir, each named by its file.
func operationHeadsIn(gitDir *os.Root, dir string) ([]carriedRef, error) {
	var heads []carriedRef
	for _, file := range operationHeads {
		data, err := readGitFile(gitDir, dir+file, maxOperationHeadFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for id := range strings.FieldsSeq(string(data)) {
			if validObjectID(id) {
				heads = append(heads, carriedRef{dir + file, id})
			}
		}
	}
	return heads, nil
}

// carryCheckout copies the git work of key's checkout that a commit does
// not hold into the session's private archive beside repo, and makes it
// the checkout's carry once a reader that borrows only the archive resolves
// every object it names. A checkout with no such work forgets its carry.
// It reports whether the checkout has a carry now. Nothing a carry holds
// enters repo under any ref.
func (e *Engine) carryCheckout(ctx context.Context, key domain.RunID, meta runMeta, repo string) (bool, error) {
	run, _ := domain.ParentRun(key)
	archive := savedRepo(repo, run)
	dir := carryDir(archive, key)
	list := func() (carryManifest, error) {
		held, err := e.repoRefs(ctx, repo)
		if err != nil {
			return carryManifest{}, err
		}
		return e.listCarry(key, meta.Base, held)
	}
	m, err := list()
	if err != nil {
		return false, err
	}
	if m.empty() {
		if err = os.Remove(filepath.Join(dir, carryLatest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("gitengine: forget the carry of session %s: %w", key, err)
		}
		return false, nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	if len(data) > maxCarryManifest {
		return false, fmt.Errorf("gitengine: the git work of session %s lists more than %d bytes of names", key, maxCarryManifest)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		return false, err
	}
	lock := e.repoLock(meta.Workspace)
	lock.RLock()
	defer lock.RUnlock()
	if err = e.openSavedRepo(ctx, key, run, meta, repo, archive); err != nil {
		return false, err
	}
	// What the archive already holds of this session is left out of the
	// pack, as the fork point is.
	haves := []string{meta.Base}
	saved, err := e.git(ctx, archive, "for-each-ref", "--format=%(objectname) %(objecttype)", savedRoot)
	if err != nil {
		return false, err
	}
	for line := range strings.SplitSeq(saved, "\n") {
		if id, kind, _ := strings.Cut(line, " "); kind == "commit" && !slices.Contains(haves, id) {
			haves = append(haves, id)
		}
	}
	ids := m.ids()
	if err = e.saveBranchPack(ctx, key, meta, archive, ids, haves, bound, false); err != nil {
		return false, err
	}
	var pins strings.Builder
	for i, id := range ids {
		pins.WriteString("update " + carryPins + digest + "/" + strconv.Itoa(i) + "\x00" + id + "\x00\x00")
	}
	if _, err = e.gitInput(ctx, archive, e.gitEnv(), []byte(pins.String()), "update-ref", "--stdin", "-z"); err != nil {
		return false, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	if err = writeDurable(filepath.Join(dir, digest+".json"), data); err != nil {
		return false, err
	}
	if _, err = e.verifiedCarry(ctx, key, archive, digest); err != nil {
		return false, err
	}
	// The pack can take long enough for the session's processes to move a
	// ref or leave more work. Never retire the checkout on the earlier
	// listing.
	again, err := list()
	if err != nil {
		return false, err
	}
	if after, marshalErr := json.Marshal(again); marshalErr != nil || string(after) != string(data) {
		return false, errors.New("gitengine: the checkout changed while its git work was carried")
	}
	return true, writeDurable(filepath.Join(dir, carryLatest), []byte(digest))
}

// writeDurable replaces path with data and returns once both the file and
// its name are on disk.
func writeDurable(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// repoRefs are the branches and tags of repo by full name.
func (e *Engine) repoRefs(ctx context.Context, repo string) (map[string]string, error) {
	out, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/")
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for line := range strings.SplitSeq(out, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			refs[name] = id
		}
	}
	return refs, nil
}

// verifiedCarry reads key's carry digest from archive and returns it once a
// new reader, which borrows the archive alone, finds that the manifest is
// the one the digest names, that the archive pins each of its objects and
// that each is whole down to the fork point.
func (e *Engine) verifiedCarry(ctx context.Context, key domain.RunID, archive, digest string) (carryManifest, error) {
	var m carryManifest
	fail := func(err error) (carryManifest, error) {
		return m, fmt.Errorf("gitengine: verify the carry %s of session %s: %w", digest, key, err)
	}
	data, err := os.ReadFile(filepath.Join(carryDir(archive, key), digest+".json"))
	if err != nil {
		return fail(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return fail(errors.New("its manifest does not hash to its digest"))
	}
	if err = json.Unmarshal(data, &m); err != nil {
		return fail(err)
	}
	if m.Run != key {
		return fail(fmt.Errorf("its manifest is of session %s", m.Run))
	}
	ids := m.ids()
	pinned, err := e.git(ctx, archive, "for-each-ref", "--format=%(objectname) %(refname)", carryPins+digest+"/")
	if err != nil {
		return fail(err)
	}
	pins := make(map[string]string, len(ids))
	for line := range strings.SplitSeq(pinned, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			pins[name] = id
		}
	}
	for i, id := range ids {
		if !validObjectID(id) || pins[carryPins+digest+"/"+strconv.Itoa(i)] != id {
			return fail(fmt.Errorf("the archive does not hold object %q under the carry", id))
		}
	}
	reader, err := os.MkdirTemp(filepath.Dir(archive), "carry-reader-")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.RemoveAll(reader) }()
	format, err := e.git(ctx, archive, "rev-parse", "--show-object-format")
	if err != nil {
		return fail(err)
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, reader); err != nil {
		return fail(err)
	}
	if _, err = borrowObjects(reader, filepath.Join(archive, "objects"), key); err != nil {
		return fail(err)
	}
	walk := strings.Join(ids, "\n") + "\n"
	if validObjectID(m.Base) {
		walk += "^" + m.Base + "\n"
	}
	if _, err = e.gitInput(ctx, reader, append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1"), []byte(walk), "rev-list", "--objects", "--quiet", "--stdin"); err != nil {
		return fail(err)
	}
	return m, nil
}

// restoreCarry puts key's carry, when it has one, into checkout, a clone
// the server made that no session has written: its objects, then each ref
// under its own name, or under carriedRoot when the name is taken by
// another object or the object cannot go under it, each worktree and
// operation head under carriedRoot, and the stashes in their order.
func (e *Engine) restoreCarry(ctx context.Context, key domain.RunID, repo, checkout string) error {
	run, _ := domain.ParentRun(key)
	archive := savedRepo(repo, run)
	latest, err := os.ReadFile(filepath.Join(carryDir(archive, key), carryLatest))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("gitengine: read the carry of session %s: %w", key, err)
	}
	digest := strings.TrimSpace(string(latest))
	if sum, hexErr := hex.DecodeString(digest); hexErr != nil || len(sum) != sha256.Size {
		return fmt.Errorf("gitengine: session %s names no carry: %q", key, digest)
	}
	m, err := e.verifiedCarry(ctx, key, archive, digest)
	if err != nil {
		return err
	}
	pins := carryPins + digest + "/"
	if _, err = e.git(ctx, checkout, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", archive, "+"+pins+"*:"+pins+"*"); err != nil {
		return fmt.Errorf("gitengine: restore the carry of session %s: %w", key, err)
	}
	listed, err := e.git(ctx, checkout, "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return err
	}
	existing := make(map[string]string)
	for line := range strings.SplitSeq(listed, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			existing[name] = id
		}
	}
	ids := m.ids()
	types, err := e.gitInput(ctx, checkout, e.gitEnv(), []byte(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return err
	}
	kinds := strings.Split(types, "\n")
	if len(kinds) != len(ids) {
		return fmt.Errorf("gitengine: restore the carry of session %s: the checkout lacks objects after the fetch", key)
	}
	commit := func(id string) bool { return kinds[slices.Index(ids, id)] == "commit" }
	carried := carriedRoot + digest[:12] + "/"
	var updates strings.Builder
	set := func(name, id string) {
		updates.WriteString("update " + name + "\x00" + id + "\x00\x00")
	}
	for _, r := range m.Refs {
		name := "refs/" + r.Name
		switch held, taken := existing[name]; {
		case held == r.ID:
		case !taken && (commit(r.ID) || !strings.HasPrefix(name, "refs/heads/")):
			set(name, r.ID)
		default:
			set(carried+r.Name, r.ID)
		}
	}
	head, err := e.git(ctx, checkout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if head != m.Head.ID {
		set(carried+"HEAD", m.Head.ID)
	}
	for _, w := range m.Worktrees {
		set(carried+"worktrees/"+w.Name, w.ID)
	}
	for i, op := range m.Operations {
		set(carried+"operations/"+strconv.Itoa(i)+"/"+op.Name, op.ID)
	}
	for i := len(m.Stashes) - 1; i >= 0; i-- {
		id := m.Stashes[i]
		subject, logErr := e.git(ctx, checkout, "log", "-1", "--format=%s", id)
		if logErr == nil {
			_, logErr = e.git(ctx, checkout, "stash", "store", "--quiet", "--message", subject, id)
		}
		if logErr != nil {
			// Not a commit git stash made: kept by its place in the order.
			set(carried+"stash/"+strconv.Itoa(i), id)
		}
	}
	for i := range ids {
		updates.WriteString("delete " + pins + strconv.Itoa(i) + "\x00\x00")
	}
	if _, err = e.gitInput(ctx, checkout, e.gitEnv(), []byte(updates.String()), "update-ref", "--stdin", "-z"); err != nil {
		return fmt.Errorf("gitengine: restore the carry of session %s: %w", key, err)
	}
	return nil
}
