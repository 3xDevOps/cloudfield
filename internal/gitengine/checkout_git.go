package gitengine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// openCheckoutGit opens a run checkout's .git through rootfs, so no component
// is a symlink leading out of the checkout, and checks the parts of it git
// reads: .git, .git/info, .git/objects, .git/objects/info, .git/objects/pack
// and every two-hex object folder must be real directories, and .git/commondir
// and .git/objects/info/alternates must not exist (git follows both to another
// repository; a run checkout is a clone --local and has neither). It returns
// the open .git root, which the caller closes.
func (e *Engine) openCheckoutGit(checkout string) (_ *os.Root, err error) {
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if errors.Is(err, rootfs.ErrWrongType) {
		return nil, fmt.Errorf("%w: open %s/.git: %v", ErrInvalidPath, checkout, err)
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open %s/.git: %w", checkout, err)
	}
	defer func() {
		if err != nil {
			_ = gitRoot.Close()
		}
	}()
	if info, lerr := gitRoot.Lstat("info"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("%w: %s/.git/info is not a directory", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return nil, fmt.Errorf("gitengine: inspect %s/.git/info: %w", checkout, lerr)
	}
	objectsRoot, err := rootfs.OpenRoot(gitRoot, "objects")
	if errors.Is(err, rootfs.ErrWrongType) {
		return nil, fmt.Errorf("%w: open %s/.git/objects: %v", ErrInvalidPath, checkout, err)
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open %s/.git/objects: %w", checkout, err)
	}
	defer func() { _ = objectsRoot.Close() }()
	for _, name := range append([]string{"info", "pack"}, looseFolders...) {
		info, lerr := objectsRoot.Lstat(name)
		if errors.Is(lerr, fs.ErrNotExist) {
			continue
		} else if lerr != nil {
			return nil, fmt.Errorf("gitengine: inspect %s/.git/objects/%s: %w", checkout, name, lerr)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: %s/.git/objects/%s is not a directory", ErrInvalidPath, checkout, name)
		}
	}
	for _, name := range []string{"commondir", "objects/info/alternates"} {
		shown := checkout + "/.git/" + name
		if _, lerr := gitRoot.Lstat(name); lerr == nil {
			return nil, fmt.Errorf("%w: %s exists", ErrInvalidPath, shown)
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return nil, fmt.Errorf("gitengine: inspect %s: %w", shown, lerr)
		}
	}
	return gitRoot, nil
}

// checkoutGitFiles checks a run checkout's .git as openCheckoutGitIndex does.
// A missing index is allowed, as a fresh checkout has none.
func (e *Engine) checkoutGitFiles(checkout string) error {
	gitRoot, err := e.openCheckoutGitIndex(checkout)
	if err != nil {
		return err
	}
	_ = gitRoot.Close()
	return nil
}

// openCheckoutGitIndex is openCheckoutGit that also refuses a .git/index
// that is a symlink or not a regular file.
func (e *Engine) openCheckoutGitIndex(checkout string) (_ *os.Root, err error) {
	gitRoot, err := e.openCheckoutGit(checkout)
	if err != nil {
		return nil, err
	}
	if info, lerr := gitRoot.Lstat("index"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			err = fmt.Errorf("%w: %s/.git/index is not a regular file", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		err = fmt.Errorf("gitengine: inspect %s/.git/index: %w", checkout, lerr)
	}
	if err != nil {
		_ = gitRoot.Close()
		return nil, err
	}
	return gitRoot, nil
}

// checkoutIndex is a checkout's .git/index, its modification time and, for a
// split index, the name and bytes of the .git/sharedindex.<id> it names. data
// is nil when the checkout has no index.
type checkoutIndex struct {
	data       []byte
	mtime      time.Time
	sharedName string
	shared     []byte
}

// readCheckoutIndex checks a run checkout's .git as openCheckoutGit does and
// reads .git/index, and a split index's shared index, through rootfs, so the
// bytes checked are the bytes git reads.
func (e *Engine) readCheckoutIndex(checkout string) (index checkoutIndex, err error) {
	gitRoot, err := e.openCheckoutGit(checkout)
	if err != nil {
		return checkoutIndex{}, err
	}
	defer func() { _ = gitRoot.Close() }()
	index.data, index.mtime, err = readIndexFile(gitRoot, checkout, "index")
	if errors.Is(err, fs.ErrNotExist) {
		return checkoutIndex{}, nil
	}
	if err != nil {
		return checkoutIndex{}, err
	}
	hashSize, err := e.indexHashSize(checkout)
	if err != nil {
		return checkoutIndex{}, err
	}
	if index.sharedName = sharedIndexName(index.data, hashSize); index.sharedName != "" {
		if index.shared, _, err = readIndexFile(gitRoot, checkout, index.sharedName); err != nil {
			return checkoutIndex{}, err
		}
	}
	return index, nil
}

// indexHashSize is the object-id length in the checkout's index.
func (e *Engine) indexHashSize(checkout string) (int, error) {
	format, err := e.checkoutObjectFormat(checkout)
	if format == "sha256" {
		return 32, err
	}
	return 20, err
}

// writeIndexCopy writes index to dst with its modification time, and a split
// index's shared index beside it, where git looks for it. A checkout without
// an index writes nothing.
func writeIndexCopy(index checkoutIndex, dst string) error {
	if index.data == nil {
		return nil
	}
	if err := os.WriteFile(dst, index.data, 0o600); err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	// git compares the entries' times with the index's own to find racily
	// clean ones, so the copy keeps it.
	if err := os.Chtimes(dst, index.mtime, index.mtime); err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	if index.sharedName == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(dst), index.sharedName), index.shared, 0o600); err != nil {
		return fmt.Errorf("gitengine: copy a checkout's shared index: %w", err)
	}
	return nil
}

// checkoutIndexPrefix names the snapshot store's copy directories of the
// checkout's index, each followed by "checked-" and the SHA-256 of the
// checkout index it was seeded from and holding index. A copy
// is reused until the checkout's index changes, so the stat refresh git
// writes into it carries over from one read to the next.
const checkoutIndexPrefix = "checkout-index-"

// storeLocks are one run's snapshot store locks. alternates makes the
// store's alternates check and rewrite one step, so a checkout read cannot
// undo the switch that shares the store, and covers seeding an index copy
// until it is read-locked. copies is held for reading by every git that
// reads one of the run's index copies; older copies go under a write lock
// that TryLock got, and every other removal of a copy or of the store takes
// alternates and then copies (holdIndexCopies). No reader takes alternates
// while it holds copies, and no lock a checkout read takes is held while
// waiting for either; a removal also holds repoMaintenanceMu, which can
// delay another run's capture by one git.
type storeLocks struct {
	alternates ctxMutex
	copies     sync.RWMutex
}

// ctxMutex is a mutex whose waiter can give up when its context ends.
type ctxMutex chan struct{}

func (m ctxMutex) Lock() { m <- struct{}{} }

func (m ctxMutex) Unlock() { <-m }

func (m ctxMutex) TryLock() bool {
	select {
	case m <- struct{}{}:
		return true
	default:
		return false
	}
}

// LockContext takes m, or returns ctx's error once ctx ends first.
func (m ctxMutex) LockContext(ctx context.Context) error {
	select {
	case m <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) storeLocksOf(run domain.RunID) *storeLocks {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runStoreLocks == nil {
		e.runStoreLocks = make(map[domain.RunID]*storeLocks)
	}
	locks := e.runStoreLocks[run]
	if locks == nil {
		locks = &storeLocks{alternates: make(ctxMutex, 1)}
		e.runStoreLocks[run] = locks
	}
	return locks
}

// checkoutIndexCopy returns a server-owned copy of the checkout's index for
// git to read and write its stat refresh into, the indexSum of the checkout
// index it copies, and release, which ends the use
// of the copy. It is the store's copy while the store reads the checkout's
// objects, and a temporary one before the store exists or once it borrows
// a workspace repository.
func (e *Engine) checkoutIndexCopy(ctx context.Context, run domain.RunID, checkout string) (index, sum string, release func(), err error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", "", nil, err
	}
	read, err := e.readCheckoutIndex(checkout)
	if err != nil {
		return "", "", nil, err
	}
	sum = indexSum(read)
	locks := e.storeLocksOf(run)
	if err = locks.alternates.LockContext(ctx); err != nil {
		return "", "", nil, fmt.Errorf("gitengine: wait for the index copy of session %s: %w", run, err)
	}
	defer locks.alternates.Unlock()
	borrowed, err := e.borrowedRepo(store)
	if err != nil {
		return "", "", nil, err
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); statErr != nil || borrowed != "" {
		dir, tempErr := os.MkdirTemp("", "cloudfield-checkout-index-")
		if tempErr != nil {
			return "", "", nil, fmt.Errorf("gitengine: copy the index of %s: %w", run, tempErr)
		}
		release = func() { _ = os.RemoveAll(dir) }
		if _, err = e.borrowCheckoutReader(ctx, dir, checkout, run); err == nil {
			err = e.writeCheckedIndexCopy(ctx, checkout, dir, read, filepath.Join(dir, "index"))
		}
		if err != nil {
			release()
			return "", "", nil, err
		}
		return filepath.Join(dir, "index"), sum, release, nil
	}
	dir := filepath.Join(store, checkoutIndexPrefix+"checked-"+sum)
	if _, err = os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if _, err = e.borrowCheckoutReader(ctx, store, checkout, run); err == nil {
			err = e.seedIndexCopy(ctx, checkout, store, read, dir)
		}
		if err != nil {
			return "", "", nil, err
		}
	} else if err != nil {
		return "", "", nil, fmt.Errorf("gitengine: inspect the index copy of %s: %w", run, err)
	}
	if locks.copies.TryLock() {
		err = removeOlderIndexCopies(store, dir)
		locks.copies.Unlock()
		if err != nil {
			return "", "", nil, err
		}
	}
	locks.copies.RLock()
	return filepath.Join(dir, "index"), sum, locks.copies.RUnlock, nil
}

// indexSum names the checkout index read: its SHA-256, with a split index's
// shared index name and bytes after it, or "none" for a checkout without
// one.
func indexSum(read checkoutIndex) string {
	if read.data == nil {
		return "none"
	}
	hash := sha256.New()
	hash.Write(read.data)
	if read.sharedName != "" {
		hash.Write([]byte(read.sharedName + "\x00"))
		hash.Write(read.shared)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// seedIndexCopy writes read into a new directory and renames it to dir, so
// a git never finds dir part written.
func (e *Engine) seedIndexCopy(ctx context.Context, checkout, store string, read checkoutIndex, dir string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".tmp-")
	if err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err = e.writeCheckedIndexCopy(ctx, checkout, store, read, filepath.Join(tmp, "index")); err != nil {
		return err
	}
	if err = os.Rename(tmp, dir); err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	return nil
}

// removeOlderIndexCopies removes every index copy directory of store but
// keep, and, in keep, a git lock file older than snapshotTimeout: a git
// killed while writing its refresh left it, and it would refuse every
// later refresh. An empty keep removes every copy and sweeps no lock file.
// The caller holds the run's index copy write lock.
func removeOlderIndexCopies(store, keep string) error {
	copies, err := os.ReadDir(store)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: list index copies: %w", err)
	}
	for _, entry := range copies {
		dir := filepath.Join(store, entry.Name())
		if strings.HasPrefix(entry.Name(), checkoutIndexPrefix) && dir != keep {
			if err = os.RemoveAll(dir); err != nil {
				return fmt.Errorf("gitengine: remove an older index copy: %w", err)
			}
		}
	}
	if keep == "" {
		return nil
	}
	locks, err := os.ReadDir(keep)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: list an index copy's lock files: %w", err)
	}
	for _, entry := range locks {
		if !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		name := filepath.Join(keep, entry.Name())
		if info, statErr := os.Stat(name); statErr == nil && time.Since(info.ModTime()) > snapshotTimeout {
			if err = os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("gitengine: remove a stale index lock: %w", err)
			}
		}
	}
	return nil
}

// removeIndexCopies removes all of store's index copy directories once no
// git reads them.
func (e *Engine) removeIndexCopies(ctx context.Context, run domain.RunID, store string) error {
	unlock, err := e.holdIndexCopies(ctx, run)
	if err != nil {
		return err
	}
	defer unlock()
	return removeOlderIndexCopies(store, "")
}

// holdIndexCopies keeps every git off run's index copies until unlock, for
// removing them, the store that holds them or the checkout they copy. It
// takes the run's alternates lock first, which checkoutIndexCopy holds from
// seeding a copy to read-locking it, then the copies write lock, which waits
// for the gits reading a copy. Both waits end with ctx, and then nothing is
// held.
func (e *Engine) holdIndexCopies(ctx context.Context, run domain.RunID) (unlock func(), err error) {
	locks := e.storeLocksOf(run)
	if err = locks.alternates.LockContext(ctx); err != nil {
		return nil, fmt.Errorf("gitengine: wait for the checkout reader of session %s: %w", run, err)
	}
	// No git takes a read lock on copies without alternates, so polling
	// under alternates waits only for the reads already started.
	for !locks.copies.TryLock() {
		select {
		case <-ctx.Done():
			locks.alternates.Unlock()
			return nil, fmt.Errorf("gitengine: wait for the reads of the index copies of session %s: %w", run, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	return func() {
		locks.copies.Unlock()
		locks.alternates.Unlock()
	}, nil
}

// seedCheckoutIndex copies the checkout's index, by way of its copy that
// git keeps refreshed, to dst: it is staged in a temporary directory beside
// dst and renamed to dst, so nothing else is left beside dst. A checkout
// without an index leaves no dst. It returns the indexSum of the checkout
// index the copy was made from.
func (e *Engine) seedCheckoutIndex(ctx context.Context, run domain.RunID, checkout, dst string) (string, error) {
	src, sum, release, err := e.checkoutIndexCopy(ctx, run, checkout)
	if err != nil {
		return "", err
	}
	defer release()
	info, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) && sum == indexSum(checkoutIndex{}) {
		if err = os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("gitengine: seed the index of %s: %w", run, err)
		}
		return sum, nil
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: read the index copy of %s: %w", run, err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("gitengine: read the index copy of %s: %w", run, err)
	}
	index := checkoutIndex{data: data, mtime: info.ModTime()}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), "seed-index-")
	if err != nil {
		return "", fmt.Errorf("gitengine: seed the index of %s: %w", run, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	staged := filepath.Join(tmp, "index")
	if err = writeIndexCopy(index, staged); err != nil {
		return "", err
	}
	if err = os.Rename(staged, dst); err != nil {
		return "", fmt.Errorf("gitengine: seed the index of %s: %w", run, err)
	}
	return sum, nil
}

// readIndexFile reads the regular file name under .git through rootfs, and
// returns it with its modification time, refusing it before any read when it
// is larger than MaxSnapshotInputBytes.
func readIndexFile(gitRoot *os.Root, checkout, name string) ([]byte, time.Time, error) {
	file, err := rootfs.Open(gitRoot, name)
	if errors.Is(err, rootfs.ErrWrongType) {
		return nil, time.Time{}, fmt.Errorf("%w: read %s/.git/%s: %v", ErrInvalidPath, checkout, name, err)
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("gitengine: read %s/.git/%s: %w", checkout, name, err)
	}
	defer func() { _ = file.Close() }()
	tooLarge := fmt.Errorf("%w: %s/.git/%s is larger than %d bytes", ErrSnapshotStorageLimit, checkout, name, MaxSnapshotInputBytes)
	info, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("gitengine: stat %s/.git/%s: %w", checkout, name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, time.Time{}, fmt.Errorf("%w: %s/.git/%s is not a regular file", ErrInvalidPath, checkout, name)
	}
	if info.Size() > MaxSnapshotInputBytes {
		return nil, time.Time{}, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxSnapshotInputBytes+1))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("gitengine: read %s/.git/%s: %w", checkout, name, err)
	}
	if len(data) > MaxSnapshotInputBytes {
		return nil, time.Time{}, tooLarge
	}
	return data, info.ModTime(), nil
}

// sharedIndexName returns "sharedindex.<id>" when the index in data has a
// split-index link extension naming a shared index, and "" otherwise. An
// index it cannot walk is left for git to report.
func sharedIndexName(data []byte, hashSize int) string {
	at := walkIndexEntries(data, hashSize, func(int) {})
	if at < 0 {
		return ""
	}
	end := len(data) - hashSize
	for at+8 <= end {
		size := int(binary.BigEndian.Uint32(data[at+4 : at+8]))
		if string(data[at:at+4]) == "link" && size >= hashSize && at+8+hashSize <= end {
			id := hex.EncodeToString(data[at+8 : at+8+hashSize])
			if strings.Trim(id, "0") == "" {
				return ""
			}
			return "sharedindex." + id
		}
		at += 8 + size
	}
	return ""
}

// walkIndexEntries calls entry with the offset of each entry of the index
// in data and returns the offset its extensions start at, or -1 for an
// index it cannot walk.
func walkIndexEntries(data []byte, hashSize int, entry func(at int)) int {
	if len(data) < 12+hashSize || string(data[:4]) != "DIRC" {
		return -1
	}
	version := binary.BigEndian.Uint32(data[4:8])
	count := binary.BigEndian.Uint32(data[8:12])
	end := len(data) - hashSize
	at := 12
	for range count {
		fixed := 40 + hashSize + 2
		if at+fixed > end {
			return -1
		}
		entry(at)
		if version >= 3 && binary.BigEndian.Uint16(data[at+fixed-2:])&0x4000 != 0 {
			fixed += 2
		}
		name := at + fixed
		if version == 4 {
			for name < end && data[name]&0x80 != 0 {
				name++
			}
			name++
		}
		nul := bytes.IndexByte(data[min(name, end):end], 0)
		if nul < 0 {
			return -1
		}
		at = name + nul + 1
		if version != 4 {
			at = name - fixed + (fixed+nul+8)&^7
		}
	}
	return at
}

// writeCheckedIndexCopy writes read to index, a copy git checks every
// entry of against its file once, whatever stat data the checkout's index
// holds: the copy is unsplit, its entries' stat data but their mode is
// zeroed, as read-tree leaves it, and git refreshes it in gitDir, keeping
// assume-unchanged and skip-worktree entries as they are.
func (e *Engine) writeCheckedIndexCopy(ctx context.Context, checkout, gitDir string, read checkoutIndex, index string) error {
	if err := writeIndexCopy(read, index); err != nil || read.data == nil {
		return err
	}
	if read.sharedName != "" {
		if err := e.gitCheckingIndex(ctx, checkout, gitDir, index, "update-index", "--no-split-index"); err != nil {
			return err
		}
	}
	hashSize, err := e.indexHashSize(checkout)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(index)
	if err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	at := walkIndexEntries(data, hashSize, func(at int) {
		clear(data[at : at+24])
		clear(data[at+28 : at+40])
	})
	unreadable := fmt.Errorf("gitengine: copy a checkout's index: %s/.git/index is not an index git writes", checkout)
	if at < 0 {
		return unreadable
	}
	// The cache tree and the untracked cache are left out: git would take
	// them for the trees and the untracked files they name.
	end := len(data) - hashSize
	checked := slices.Clone(data[:at])
	for at < end {
		if at+8 > end || int(binary.BigEndian.Uint32(data[at+4:at+8])) > end-at-8 {
			return unreadable
		}
		next := at + 8 + int(binary.BigEndian.Uint32(data[at+4:at+8]))
		if name := string(data[at : at+4]); name != "TREE" && name != "UNTR" {
			checked = append(checked, data[at:next]...)
		}
		at = next
	}
	// An index written with index.skipHash has a zero checksum.
	sum := make([]byte, hashSize)
	if slices.ContainsFunc(data[end:], func(b byte) bool { return b != 0 }) {
		if hashSize == sha1.Size {
			hash := sha1.Sum(checked)
			sum = hash[:]
		} else {
			hash := sha256.Sum256(checked)
			sum = hash[:]
		}
	}
	if err = os.WriteFile(index, append(checked, sum...), 0o600); err != nil {
		return fmt.Errorf("gitengine: copy a checkout's index: %w", err)
	}
	return e.gitCheckingIndex(ctx, checkout, gitDir, index, "update-index", "-q", "--unmerged", "--refresh")
}

// gitCheckingIndex runs git over the index copy at index and fails when git
// reports an error, as it does with status 0 for a tree it cannot read
// and then leaves out.
func (e *Engine) gitCheckingIndex(ctx context.Context, checkout, gitDir, index string, args ...string) error {
	call, err := e.worktreeGit(ctx, checkout, gitDir, index, filepath.Join(gitDir, "objects"))
	if err != nil {
		return err
	}
	cmd := e.gitCommand(ctx, call.view, slices.Concat(call.argv, args)...)
	cmd.Env = call.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Run(); err == nil && bytes.Contains(stderr.Bytes(), []byte("error: ")) {
		err = errors.New("git reported an error")
	}
	if err != nil {
		return fmt.Errorf("gitengine: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// checkedStore returns run's snapshot store, for a reader that resolves
// objects through the store's alternate, after scratchObjects brought the
// store's checkout reader up to date and pointed the store at it. A store
// detached onto the workspace repository, a VM session's store and a store
// whose checkout is gone read no checkout; a store that does not exist is
// not made.
func (e *Engine) checkedStore(ctx context.Context, run domain.RunID) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if repo, borrowErr := e.borrowedRepo(store); borrowErr != nil || repo != "" {
		return store, borrowErr
	}
	checkout, err := e.existingCheckoutPath(run)
	if errors.Is(err, ErrCheckoutNotFound) || err == nil && e.IsVMCheckout(run) {
		return store, nil
	}
	if err != nil {
		return "", err
	}
	if _, err = os.Stat(store); errors.Is(err, fs.ErrNotExist) {
		return store, e.checkoutGitFiles(checkout)
	}
	if _, err = e.scratchObjects(ctx, store, checkout, run); err != nil {
		return "", err
	}
	return store, nil
}
