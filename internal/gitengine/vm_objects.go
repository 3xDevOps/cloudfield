package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// maxVMPackBytes bounds one pack of a snapshot, whose input is bounded by
// MaxSnapshotInputBytes; maxVMHistoryBytes one copy of new commits from a VM,
// into the session's store or on into the workspace repository, whatever
// the workspace's bound. Each copy reserves its cap of the free disk up
// front, so a bound of its own, unlimited included, must not size it.
const (
	maxVMPackBytes    = MaxSnapshotInputBytes
	maxVMHistoryBytes = 4 << 30
)

// guestReceiveAllocLimit caps a single allocation in any git command that
// indexes objects a VM sent. index-pack streams a blob larger than it rather
// than allocating it whole, so a legitimate large file still indexes, but a
// delta whose claimed result is larger aborts that one command before the
// host memory is touched. It is git's default core.bigFileThreshold, pinned
// here and as that config so the two cannot drift. The cap does not depend on
// the pack-size budget: an operator can raise the publish bound far past what
// is safe for a few hostile pack bytes to command.
const guestReceiveAllocLimit = 512 << 20

// guestReceiveConfig is the -c run of every such command, and guestReceiveEnv
// its environment.
var guestReceiveConfig = []string{
	"-c", "pack.threads=1",
	"-c", "core.bigFileThreshold=" + strconv.Itoa(guestReceiveAllocLimit),
}

func guestReceiveEnv(base []string) []string {
	return append(base, "GIT_ALLOC_LIMIT="+strconv.Itoa(guestReceiveAllocLimit))
}

// guestReceiveIdleTimeout bounds how long a guest-object receive may make no
// progress before it is cancelled. It is an inactivity window, not a cap on
// the whole transfer, so a large but steady history still lands.
const guestReceiveIdleTimeout = 2 * time.Minute

// idleResetWriter resets an inactivity timer on each write of at least a
// byte, so a receive that keeps delivering bytes is never cancelled while
// a silent one is.
type idleResetWriter struct {
	w     io.Writer
	reset func()
	stop  func()
}

func (w *idleResetWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.reset()
	}
	return w.w.Write(p)
}

// answering stops the timer while held answers: the server's own answer,
// which may wait for a prune, is not the guest's silence.
func (w *idleResetWriter) answering(held guest.Held) guest.Held {
	return func(ctx context.Context, ids []string) ([]string, error) {
		w.stop()
		defer w.reset()
		return held(ctx, ids)
	}
}

// gitReceive runs a git command that indexes objects originating in a VM
// (such as a fetch from the run's store) under the guest-receive limits.
func (e *Engine) gitReceive(ctx context.Context, dir string, args ...string) error {
	argv := append([]string{"-C", dir, "-c", "safe.directory=*"}, guestReceiveConfig...)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, argv...)
	cmd.Env = guestReceiveEnv(e.gitEnv())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gitengine: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// vmStore returns the snapshot store of a checkout in a VM, creating it on
// first use. Its objects borrow the workspace repository's, which hold the
// fork point; everything else arrives from the VM.
func (e *Engine) vmStore(ctx context.Context, run domain.RunID, meta runMeta) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); statErr == nil {
		return store, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	format, err := e.git(ctx, repo, "rev-parse", "--show-object-format")
	if err != nil {
		return "", err
	}
	// The store counts as made once HEAD exists, so it is built aside and
	// moved in whole.
	tmp, err := os.MkdirTemp(filepath.Dir(store), filepath.Base(store)+".tmp-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, tmp); err != nil {
		return "", fmt.Errorf("gitengine: initialize snapshot store of session %s: %w", run, err)
	}
	if _, err = borrowObjects(tmp, filepath.Join(repo, "objects"), run); err != nil {
		return "", err
	}
	tree, _, err := e.gitBareBounded(ctx, tmp, 256, "rev-parse", "--verify", meta.Base+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("gitengine: fork point of session %s: %w", run, err)
	}
	if _, _, err = e.gitBareBounded(ctx, tmp, 0, "update-ref", "refs/aether/base", strings.TrimSpace(tree)); err != nil {
		return "", err
	}
	// Another caller that made the store first wins.
	if err = os.Rename(tmp, store); err != nil && !errors.Is(err, fs.ErrExist) && !errors.Is(err, syscall.ENOTEMPTY) {
		return "", fmt.Errorf("gitengine: initialize snapshot store of session %s: %w", run, err)
	}
	return store, nil
}

// fetchVMObjects copies from the VM every object reachable from wants that
// store lacks, in a pack of at most limit bytes and of no more than leaves
// the server's disk 128 MiB free; a pack over limit itself fails with
// errPackTooLarge. index-pack --strict checks every object it receives and
// that every object one names is in the pack or the store, so the store
// only ever holds whole histories, whatever the VM sends. What the store
// may then read from the workspace repository, a wanted tree or commit it
// has and a have commit it has, is pinned first, as receiveVMCounted pins
// it.
func (e *Engine) fetchVMObjects(ctx context.Context, run domain.RunID, meta runMeta, store string, wants, haves []string, limit int64) error {
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return err
	}
	if err = e.pinBorrowed(ctx, repo, run, meta, wants, haves); err != nil {
		return err
	}
	return e.receiveVMObjects(ctx, run, store, wants, haves, limit, nil, nil, nil)
}

// receiveVMCounted receives a counted snapshot or evidence tree of run into
// store: the guest packs only the blobs the workspace repository lacks, and
// check, given env and held, runs on the received objects in quarantine
// before they join the store. Whatever the store will read from the
// workspace repository instead is pinned there before the guest is told it
// is held, so no prune can take it from under the store. A guest older than
// Counted sends every object not in haves, and check counts every blob, as
// before; a refusal for size then names the cure.
func (e *Engine) receiveVMCounted(ctx context.Context, run domain.RunID, meta runMeta, store string, wants, haves []string, limitErr error, check func(env, sent []string, held heldContent) error) error {
	held, err := e.heldBy(meta)
	if err != nil {
		return err
	}
	if err = e.pinBorrowed(ctx, held.repo, run, meta, wants, haves); err != nil {
		return err
	}
	err = e.receiveVMObjects(ctx, run, store, wants, haves, maxVMPackBytes, e.pinnedHeld(run, meta, held.repo), limitErr, func(env, sent []string) error {
		return check(env, sent, held)
	})
	if errors.Is(err, guest.ErrGuestOutdated) {
		return outdatedGuest(e.receiveVMObjects(ctx, run, store, wants, haves, maxVMPackBytes, nil, limitErr, func(env, sent []string) error {
			return check(env, sent, heldContent{})
		}))
	}
	return err
}

// outdatedGuest names the cure on err when it refuses a guest older than
// Counted for size.
func outdatedGuest(err error) error {
	if (errors.Is(err, ErrEvidenceStorageLimit) || errors.Is(err, ErrSnapshotStorageLimit)) && !errors.Is(err, guest.ErrGuestOutdated) {
		return fmt.Errorf("%w; %w", err, guest.ErrGuestOutdated)
	}
	return err
}

// fenceRepo waits, until ctx ends, for repo's fence and returns its
// release; with repo empty there is nothing to fence.
func (e *Engine) fenceRepo(ctx context.Context, repo string) (func(), error) {
	if repo == "" {
		return func() {}, nil
	}
	key := filepath.Base(filepath.Clean(repo))
	e.mu.Lock()
	fence := e.repoFences[key]
	if fence == nil {
		fence = make(chan struct{}, 1)
		e.repoFences[key] = fence
	}
	e.mu.Unlock()
	select {
	case fence <- struct{}{}:
		return func() { <-fence }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("gitengine: wait for the maintenance of %s: %w", key, ctx.Err())
	}
}

// pinBorrowed pins the trees and commits among wants and the commits among
// haves that repo already has: the store then reads such a tree or commit,
// and all a wanted commit reaches, from repo instead of receiving it, and
// everything a have commit reaches, its ancestors' trees too, the guest
// leaves out. The last head publishVMHead staged in the store is not
// pinned, so the pin does not grow with every publish: that publish
// received it or pinned it before staging it. The workspace branch is no
// such proof, as a client may fast-forward it to a commit the store only
// borrows. The fork point is always pinned.
func (e *Engine) pinBorrowed(ctx context.Context, repo string, run domain.RunID, meta runMeta, wants, haves []string) error {
	release, err := e.fenceRepo(ctx, repo)
	if err != nil {
		return err
	}
	defer release()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	published, _ := e.git(ctx, store, "rev-parse", "--verify", "--quiet", "refs/heads/"+meta.Branch)
	// An id can be both: a session whose HEAD is still its fork point
	// wants and has the same commit.
	kinds := map[string]map[string]bool{"tree": {}, "commit": {}}
	var ids strings.Builder
	for _, id := range append(slices.Clone(wants), haves...) {
		if validObjectID(id) {
			ids.WriteString(id + "\n")
		}
	}
	for _, id := range wants {
		kinds["tree"][id] = true
		kinds["commit"][id] = id != published
	}
	for _, id := range haves {
		kinds["commit"][id] = id == meta.Base || id != published
	}
	listing, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return fmt.Errorf("gitengine: look up what session %s borrows: %w", run, err)
	}
	borrowed := make(map[string]string)
	for line := range strings.SplitSeq(listing, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && kinds[fields[1]][fields[0]] {
			borrowed[fields[0]] = fields[1]
		}
	}
	return e.pinHeld(ctx, repo, run, borrowed)
}

// pinnedHeld answers a receive's held queries as vmHeld does, pinning what
// it answers held before it answers. Both hold repo's fence, so its
// evidence prune cannot run between the lookup and the pin.
func (e *Engine) pinnedHeld(run domain.RunID, meta runMeta, repo string) guest.Held {
	answer := e.vmHeld(meta)
	return func(ctx context.Context, ids []string) ([]string, error) {
		release, err := e.fenceRepo(ctx, repo)
		if err != nil {
			return nil, err
		}
		defer release()
		missing, err := answer(ctx, ids)
		if err != nil {
			return nil, err
		}
		lacks := make(map[string]bool, len(missing))
		for _, id := range missing {
			lacks[id] = true
		}
		blobs := make(map[string]string)
		for _, id := range ids {
			if !lacks[id] {
				blobs[id] = "blob"
			}
		}
		return missing, e.pinHeld(ctx, repo, run, blobs)
	}
}

// heldPinRoot holds, in a workspace repository, one ref per session in a VM
// that keeps every blob the session's store left out as held: git gc there
// cannot see the store, and a blob held only under a ref that goes, such as
// an expired evidence packet, would otherwise be pruned from under it.
const heldPinRoot = "refs/aether/held/"

// pinHeld adds held, blobs, trees and commits repo holds by id, to key's
// held pin: a tree naming each blob and tree the pin does not keep yet,
// committed on the pin's last commit and, as further parents, on each such
// commit. mktree and commit-tree refuse an object repo no longer has, so a
// receive that relied on one fails rather than keeping a store that names
// it. The caller
// holds repo's fence, which removing the session's history takes too, so a
// pin never outlives that removal.
func (e *Engine) pinHeld(ctx context.Context, repo string, key domain.RunID, held map[string]string) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	if _, err = os.Stat(store); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: the diff history of session %s was removed", key)
	}
	ref := heldPinRoot + string(key)
	e.mu.Lock()
	kept := e.heldPins[key]
	e.mu.Unlock()
	if kept == nil {
		if kept, err = e.pinnedObjects(ctx, repo, ref); err != nil {
			return fmt.Errorf("gitengine: read the held pin of session %s: %w", key, err)
		}
		e.mu.Lock()
		e.heldPins[key] = kept
		e.mu.Unlock()
	}
	for id := range held {
		if kept[id] {
			delete(held, id)
		}
	}
	if len(held) == 0 {
		return nil
	}
	var entries strings.Builder
	var commits []string
	for _, id := range slices.Sorted(maps.Keys(held)) {
		mode := "100644"
		switch held[id] {
		case "commit":
			// A gitlink keeps nothing through gc; a parent keeps all it reaches.
			commits = append(commits, "-p", id)
			continue
		case "tree":
			mode = "040000"
		}
		entries.WriteString(mode + " " + held[id] + " " + id + "\t" + id + "\n")
	}
	tree, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(entries.String()), "mktree")
	if err != nil {
		return fmt.Errorf("gitengine: pin the held content of session %s: %w", key, err)
	}
	message := "held content of session " + string(key)
	env := append(e.gitEnv(), "GIT_AUTHOR_NAME=Cloudfield", "GIT_AUTHOR_EMAIL=aether@localhost",
		"GIT_COMMITTER_NAME=Cloudfield", "GIT_COMMITTER_EMAIL=aether@localhost")
	// Another server process may pin at once; update-ref takes the commit
	// only from the parent it was built on.
	for range 3 {
		parent, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
		first := parent
		if first == "" && len(commits) > 0 {
			// pinnedObjects walks first parents alone, so a pinned commit is
			// never the first.
			if first, err = e.gitIn(ctx, repo, env, "commit-tree", tree, "-m", message); err != nil {
				return fmt.Errorf("gitengine: pin the held content of session %s: %w", key, err)
			}
		}
		args := []string{"commit-tree", tree, "-m", message}
		if first != "" {
			args = append(args, "-p", first)
		}
		args = append(args, commits...)
		commit, commitErr := e.gitIn(ctx, repo, env, args...)
		if commitErr != nil {
			return fmt.Errorf("gitengine: pin the held content of session %s: %w", key, commitErr)
		}
		if _, err = e.git(ctx, repo, "update-ref", ref, commit, parent); err == nil {
			for id := range held {
				kept[id] = true
			}
			return nil
		}
	}
	return fmt.Errorf("gitengine: pin the held content of session %s: %w", key, err)
}

// forgetHeldPin drops what the cache knows of key's held pin.
func (e *Engine) forgetHeldPin(key domain.RunID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.heldPins, key)
}

// pinnedObjects lists what the trees of ref's commits name in repo, and
// the commits, their parents and trees themselves, none when ref is unset.
// Only the trees' own entries and the pinned commits: what they reach in
// turn is never pinned on its own.
func (e *Engine) pinnedObjects(ctx context.Context, repo, ref string) (map[string]bool, error) {
	kept := make(map[string]bool)
	if ok, err := e.refExists(ctx, repo, ref); err != nil || !ok {
		return kept, err
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*",
		"rev-list", "--objects", "--no-object-names", "--filter=tree:2", "--first-parent", "--parents", ref)
	cmd.Env = e.gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		for _, id := range strings.Fields(lines.Text()) {
			kept[id] = true
		}
	}
	if err = errors.Join(lines.Err(), cmd.Wait()); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return kept, nil
}

// receiveVMObjects receives from the VM the objects wants reach and the
// haves store holds do not, into a quarantine. With check nil every received
// object joins the store. Otherwise check runs on the quarantine's env and
// the ids of every object the VM sent, and only what wants reach joins the
// store; the rest goes with the quarantine.
func (e *Engine) receiveVMObjects(ctx context.Context, run domain.RunID, store string, wants, haves []string, limit int64, held guest.Held, limitErr error, check func(env, sent []string) error) error {
	var missing []string
	for _, id := range wants {
		if !validObjectID(id) {
			return fmt.Errorf("%w: %q", ErrInvalidObjectID, id)
		}
		if !e.hasObject(ctx, store, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		if check != nil {
			return check(nil, nil)
		}
		return nil
	}
	// Reserve the disk this receive may write so concurrent receives cannot
	// each spend the same free space and jointly cross the floor. The grant
	// also caps the pack size.
	grant, err := e.reserveVMReceive(store, limit)
	if err != nil {
		return fmt.Errorf("gitengine: %w for objects from session %s", err, run)
	}
	defer e.releaseVMReceive(grant)
	bounded := grant == limit
	limit = grant
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return err
	}
	present, err := e.presentObjects(ctx, store, haves)
	if err != nil {
		return err
	}
	// A receive cut short, at the limit or for any other reason, leaves
	// index-pack's partial pack in the quarantine, which goes with it.
	quarantine, err := os.MkdirTemp(filepath.Join(store, "objects"), "tmp_objdir-incoming-")
	if err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	if err = os.Mkdir(filepath.Join(quarantine, "pack"), 0o700); err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	// A file, not GIT_ALTERNATE_OBJECT_DIRECTORIES, which git splits on
	// ':', a character a data directory may hold.
	var objects string
	if objects, err = filepath.Abs(filepath.Join(store, "objects")); err == nil {
		if err = os.Mkdir(filepath.Join(quarantine, "info"), 0o700); err == nil {
			err = os.WriteFile(filepath.Join(quarantine, "info", "alternates"), []byte(objects+"\n"), 0o600)
		}
	}
	if err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	env := append(guestReceiveEnv(e.gitEnv()), "GIT_OBJECT_DIRECTORY="+quarantine)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// --max-input-size bounds the compressed pack, not what it expands to.
	argv := append([]string{"-C", store, "-c", "safe.directory=*"}, guestReceiveConfig...)
	argv = append(argv, "index-pack", "--strict", "--stdin", "--max-input-size="+strconv.FormatInt(limit, 10))
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, argv...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	// Fail the receive if the guest sends no pack bytes for the idle window: a
	// stalled VM, dead or merely silent, then loses only this one receive (no
	// lock is held across it), while a transfer that keeps delivering bytes
	// resets the timer and is never capped by a total deadline. index-pack
	// streams stdin to a temp pack as it arrives, so the window covers the
	// receive, not the delta resolution that follows once the timer is stopped.
	idle := time.AfterFunc(guestReceiveIdleTimeout, cancel)
	progress := &idleResetWriter{w: stdin, reset: func() { idle.Reset(guestReceiveIdleTimeout) }, stop: func() { idle.Stop() }}
	var sendErr error
	if held != nil {
		if sendErr = vmErr(g.CountedObjects(ctx, string(run), missing, present, progress.answering(held), progress, limit)); errors.Is(sendErr, guest.ErrPackTooLarge) {
			sendErr = fmt.Errorf("%w: %w", limitErr, sendErr)
		}
	} else {
		sendErr = g.Objects(ctx, string(run), missing, present, progress, limit)
	}
	idle.Stop()
	_ = stdin.Close()
	if sendErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	// Past the limit nothing reaches index-pack, so the idle window above
	// also bounds how long the rest of the pack is counted.
	var tooLarge *guest.PackTooLargeError
	if errors.As(sendErr, &tooLarge) {
		if !bounded {
			return fmt.Errorf("gitengine: receive objects of session %s: %w: the pack is over the %d bytes the server's free disk leaves: %v", run, ErrSnapshotStorageLimit, limit, sendErr)
		}
		return &packOverBound{size: tooLarge.Size, whole: tooLarge.Whole, detail: fmt.Sprintf("session %s: %v", run, sendErr)}
	}
	if sendErr != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, sendErr)
	}
	if waitErr != nil {
		return fmt.Errorf("gitengine: refuse objects of session %s: %w: %s", run, waitErr, strings.TrimSpace(stderr.String()))
	}
	for _, id := range missing {
		if _, _, err = e.gitBareBoundedEnv(ctx, store, env, 0, "cat-file", "-e", id+"^{object}"); err != nil {
			return fmt.Errorf("gitengine: session %s sent a pack without %s", run, id)
		}
	}
	if check == nil {
		return migrateQuarantine(quarantine, filepath.Join(store, "objects", "pack"))
	}
	sent, err := e.packedObjects(ctx, store, filepath.Join(quarantine, "pack"))
	if err != nil {
		return fmt.Errorf("gitengine: list objects of session %s: %w", run, err)
	}
	if err = check(env, sent); err != nil {
		return err
	}
	kept, err := e.keepReachable(ctx, store, env, quarantine, sent, missing, present)
	if err != nil {
		return fmt.Errorf("gitengine: keep the objects session %s named: %w", run, err)
	}
	return migrateQuarantine(kept, filepath.Join(store, "objects", "pack"))
}

// packedObjects lists the ids of the objects in the packs of dir, read in
// store for its object format.
func (e *Engine) packedObjects(ctx context.Context, store, dir string) ([]string, error) {
	indexes, err := filepath.Glob(filepath.Join(dir, "*.idx"))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, index := range indexes {
		data, err := os.ReadFile(index)
		if err != nil {
			return nil, err
		}
		out, err := e.gitInput(ctx, store, e.gitEnv(), data, "show-index")
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(out, "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 && validObjectID(fields[1]) {
				ids = append(ids, fields[1])
			}
		}
	}
	return ids, nil
}

// checkSentBounds refuses what a VM sent, read with env, when its objects
// together pass limit: every object, but no blob held's repository has, or
// every blob with no repository.
func (e *Engine) checkSentBounds(ctx context.Context, store string, env []string, held heldContent, sent []string, limit uint64, limitErr error) error {
	if len(sent) == 0 {
		return nil
	}
	out, err := e.gitInput(ctx, store, env, []byte(strings.Join(sent, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return err
	}
	var total uint64
	sizes := make(map[string]uint64)
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return fmt.Errorf("gitengine: size of a received object: unexpected %q", line)
		}
		size, parseErr := strconv.ParseUint(fields[2], 10, 64)
		if parseErr != nil {
			return fmt.Errorf("gitengine: size of a received object: %w", parseErr)
		}
		if fields[1] == "blob" {
			sizes[fields[0]] = size
		} else {
			total += size
		}
	}
	var lacks map[string]bool
	if !held.none() {
		if lacks, err = e.lacked(ctx, held, slices.Collect(maps.Keys(sizes))); err != nil {
			return unanswered(err, limitErr, limit)
		}
	}
	for id, size := range sizes {
		if held.none() || lacks[id] {
			total += size
		}
	}
	if total > limit {
		return fmt.Errorf("%w: the session's VM sent %d objects holding %d bytes the workspace repository does not have, over the limit of %d bytes", limitErr, len(sent), total, limit)
	}
	return nil
}

// keepReachable returns a directory whose pack directory holds, of sent,
// what wants reach and present does not, read with env, whose objects are
// quarantine's: quarantine itself when that is all of sent.
func (e *Engine) keepReachable(ctx context.Context, store string, env []string, quarantine string, sent, wants, present []string) (string, error) {
	var revs strings.Builder
	for _, id := range wants {
		revs.WriteString(id + "\n")
	}
	for _, id := range present {
		revs.WriteString("^" + id + "\n")
	}
	out, err := e.gitInput(ctx, store, env, []byte(revs.String()), "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return "", err
	}
	isSent := make(map[string]bool, len(sent))
	for _, id := range sent {
		isSent[id] = true
	}
	var keep strings.Builder
	kept := 0
	for id := range strings.SplitSeq(out, "\n") {
		if isSent[id] {
			keep.WriteString(id + "\n")
			kept++
		}
	}
	if kept == len(sent) {
		return quarantine, nil
	}
	dir := filepath.Join(quarantine, "kept")
	if err = os.MkdirAll(filepath.Join(dir, "pack"), 0o700); err != nil {
		return "", err
	}
	args := append(slices.Clone(guestReceiveConfig), "pack-objects", "-q", "--window=0", filepath.Join(dir, "pack", "pack"))
	if _, err = e.gitInput(ctx, store, env, []byte(keep.String()), args...); err != nil {
		return "", err
	}
	return dir, nil
}

// migrateQuarantine moves the packs index-pack wrote into quarantine to
// pack, each index last, so a reader never finds an index without its pack.
func migrateQuarantine(quarantine, pack string) error {
	entries, err := os.ReadDir(filepath.Join(quarantine, "pack"))
	if err != nil {
		return err
	}
	last := func(entry fs.DirEntry) int {
		if filepath.Ext(entry.Name()) == ".idx" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int { return last(a) - last(b) })
	for _, entry := range entries {
		if err = os.Rename(filepath.Join(quarantine, "pack", entry.Name()), filepath.Join(pack, entry.Name())); err != nil {
			return fmt.Errorf("gitengine: move received objects into the store: %w", err)
		}
	}
	return nil
}

// maxHeldIDs bounds the blob ids one call of a VM may ask about: no tree
// within a listing bound of MaxSnapshotInputBytes + 1 MiB names more.
const maxHeldIDs = 1 << 22

// vmHeld answers the held queries of one call of a VM whose checkout meta
// describes: of ids, the blobs the workspace repository's own object store
// lacks, asked of that repository alone.
func (e *Engine) vmHeld(meta runMeta) guest.Held {
	var asked int
	return func(ctx context.Context, ids []string) ([]string, error) {
		if asked += len(ids); asked > maxHeldIDs {
			return nil, fmt.Errorf("%w: the session VM asked about more than %d blobs", ErrSnapshotStorageLimit, maxHeldIDs)
		}
		for _, id := range ids {
			if !validObjectID(id) {
				return nil, fmt.Errorf("%w: %q", ErrInvalidObjectID, id)
			}
		}
		repo, err := e.existingRepoPath(meta.Workspace)
		if err != nil {
			return nil, err
		}
		missing, err := e.missingObjects(ctx, repo, ids)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(missing))
		for _, id := range ids {
			if missing[id] {
				out = append(out, id)
				delete(missing, id)
			}
		}
		return out, nil
	}
}

// reserveVMReceive grants the bytes a receive into path may write, keeping the
// disk's last maxVMPackBytes free and counting in-flight grants so concurrent
// receives share the headroom. Free space is read under the lock, or a receive
// released meanwhile would be missing from both. The caller releases the grant.
func (e *Engine) reserveVMReceive(path string, want int64) (int64, error) {
	e.vmReceiveMu.Lock()
	defer e.vmReceiveMu.Unlock()
	free, err := disk.Free(path)
	if err != nil {
		return 0, fmt.Errorf("%w: cannot inspect free disk", ErrSnapshotStorageLimit)
	}
	avail := int64(free) - e.vmReceiveReserved
	if avail <= 2*maxVMPackBytes {
		return 0, fmt.Errorf("%w: the server has too little free disk", ErrSnapshotStorageLimit)
	}
	grant := min(want, avail-maxVMPackBytes)
	e.vmReceiveReserved += grant
	return grant, nil
}

func (e *Engine) releaseVMReceive(grant int64) {
	e.vmReceiveMu.Lock()
	e.vmReceiveReserved -= grant
	e.vmReceiveMu.Unlock()
}

// presentObjects is the valid ids among ids that store holds, read with one
// git however many there are.
func (e *Engine) presentObjects(ctx context.Context, store string, ids []string) ([]string, error) {
	var input strings.Builder
	for _, id := range ids {
		if validObjectID(id) {
			input.WriteString(id + "\n")
		}
	}
	if input.Len() == 0 {
		return nil, nil
	}
	// A missing object prints "<id> missing", which is not an object id.
	out, err := e.gitInput(ctx, store, e.gitEnv(), []byte(input.String()), "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false", "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil, err
	}
	var present []string
	for _, line := range strings.Split(out, "\n") {
		if validObjectID(line) {
			present = append(present, line)
		}
	}
	return present, nil
}

func (e *Engine) hasObject(ctx context.Context, store, id string) bool {
	_, _, err := e.gitBareBounded(ctx, store, 0, "cat-file", "-e", id+"^{object}")
	return err == nil
}

// objectType is the type of an object store holds, "" when it holds none.
func (e *Engine) objectType(ctx context.Context, store, id string) string {
	return e.objectTypeIn(ctx, store, nil, id)
}

// objectTypeIn is objectType with env, the engine's own when nil.
func (e *Engine) objectTypeIn(ctx context.Context, store string, env []string, id string) string {
	if env == nil {
		env = e.gitEnv()
	}
	out, _, err := e.gitBareBoundedEnv(ctx, store, env, 64, "cat-file", "-t", id)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// PackObjects writes to w a pack of every object reachable from wants and
// from none of the haves the run's snapshot store can read. It is the git
// service's side of fetchVMObjects.
func (e *Engine) PackObjects(ctx context.Context, run domain.RunID, wants, haves []string, w io.Writer) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	if _, err = os.Stat(filepath.Join(store, "HEAD")); err != nil {
		return fmt.Errorf("%w: session %s has no snapshot store", ErrCheckoutNotFound, run)
	}
	for _, id := range wants {
		if !validObjectID(id) {
			return fmt.Errorf("%w: %q", ErrInvalidObjectID, id)
		}
	}
	present, err := e.presentObjects(ctx, store, haves)
	if err != nil {
		return err
	}
	return e.packObjects(ctx, store, wants, present, w)
}

// PackNewObjects is PackObjects for a counted call: of the blobs, the pack
// holds only those held says the workspace repository lacks. The object
// list streams from rev-list through cat-file into pack-objects, at most
// guest.MaxHeldQuery blobs waiting on held at a time; pack-objects writes
// nothing to w before its list ends.
func (e *Engine) PackNewObjects(ctx context.Context, run domain.RunID, wants, haves []string, held guest.Held, w io.Writer) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	if _, err = os.Stat(filepath.Join(store, "HEAD")); err != nil {
		return fmt.Errorf("%w: session %s has no snapshot store", ErrCheckoutNotFound, run)
	}
	var revs strings.Builder
	for _, id := range wants {
		if !validObjectID(id) {
			return fmt.Errorf("%w: %q", ErrInvalidObjectID, id)
		}
		revs.WriteString(id + "\n")
	}
	for _, id := range haves {
		if validObjectID(id) && e.hasObject(ctx, store, id) {
			revs.WriteString("^" + id + "\n")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	git := func(stderr *bytes.Buffer, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", store, "-c", "safe.directory=*"}, args...)...)
		cmd.Env = e.gitEnv()
		cmd.Stderr = stderr
		return cmd
	}
	var listErr, typeErr, packErr bytes.Buffer
	list := git(&listErr, "rev-list", "--objects", "--stdin")
	list.Stdin = strings.NewReader(revs.String())
	types := git(&typeErr, "cat-file", "--batch-check=%(objecttype) %(objectname) %(rest)")
	if types.Stdin, err = list.StdoutPipe(); err != nil {
		return err
	}
	typed, err := types.StdoutPipe()
	if err != nil {
		return err
	}
	pack := git(&packErr, "pack-objects", "--stdout", "-q")
	pack.Stdout = w
	input, err := pack.StdinPipe()
	if err != nil {
		return err
	}
	for _, cmd := range []*exec.Cmd{list, types, pack} {
		if err = cmd.Start(); err != nil {
			return fmt.Errorf("gitengine: pack new objects of session %s: %w", run, err)
		}
	}
	filterErr := e.filterHeld(ctx, typed, input, held)
	_ = input.Close()
	if filterErr != nil {
		cancel()
	}
	errs := []error{filterErr}
	for _, step := range []struct {
		cmd    *exec.Cmd
		stderr *bytes.Buffer
	}{{list, &listErr}, {types, &typeErr}, {pack, &packErr}} {
		if waitErr := step.cmd.Wait(); waitErr != nil && filterErr == nil {
			errs = append(errs, fmt.Errorf("gitengine: pack new objects: git %s: %w: %s", step.cmd.Args[5], waitErr, strings.TrimSpace(step.stderr.String())))
		}
	}
	return errors.Join(errs...)
}

// filterHeld copies cat-file's typed object list to pack-objects' input,
// keeping every object but the blobs held says are already held.
func (e *Engine) filterHeld(ctx context.Context, typed io.Reader, input io.Writer, held guest.Held) error {
	out := bufio.NewWriter(input)
	var blobs []string
	names := make(map[string]string)
	flush := func() error {
		if len(blobs) == 0 {
			return nil
		}
		missing, err := held(ctx, blobs)
		if err != nil {
			return err
		}
		for _, id := range missing {
			if name, ok := names[id]; ok {
				if _, err = out.WriteString(id + name + "\n"); err != nil {
					return err
				}
				delete(names, id)
			}
		}
		blobs = blobs[:0]
		clear(names)
		return nil
	}
	lines := bufio.NewScanner(typed)
	lines.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for lines.Scan() {
		kind, rest, _ := strings.Cut(lines.Text(), " ")
		id, name, _ := strings.Cut(rest, " ")
		if name != "" {
			name = " " + name
		}
		switch {
		case kind == "blob":
			if _, dup := names[id]; !dup {
				blobs = append(blobs, id)
				names[id] = name
			}
			if len(blobs) == guest.MaxHeldQuery {
				if err := flush(); err != nil {
					return err
				}
			}
		case id == "missing" || !validObjectID(id):
			return fmt.Errorf("gitengine: pack new objects: unexpected object %q", lines.Text())
		default:
			if _, err := out.WriteString(id + name + "\n"); err != nil {
				return err
			}
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	return out.Flush()
}

// vmOf names the VM a checkout lives in: its run's, for an extra
// repository's checkout too.
func vmOf(key domain.RunID) domain.RunID {
	run, _ := domain.ParentRun(key)
	return run
}

// vmGit returns the git service of the VM the checkout of run lives in. A
// server that runs no VMs treats every one as stopped, so what it shows of
// the session comes from the recorded history. A VM known not to run fails
// with guest.ErrVMNotRunning, never ErrCheckoutNotFound: its disk still
// holds the checkout, which cleanup must not take for gone.
func (e *Engine) vmGit(ctx context.Context, run domain.RunID) (*guest.Git, error) {
	if e.cfg.VM == nil {
		return nil, fmt.Errorf("gitengine: session %s has its checkout in a VM, and this server runs no VMs: %w", run, guest.ErrVMNotRunning)
	}
	g, err := e.cfg.VM.Guest(ctx, vmOf(run))
	if err != nil {
		return nil, fmt.Errorf("gitengine: session %s: %w", run, err)
	}
	return g, nil
}
