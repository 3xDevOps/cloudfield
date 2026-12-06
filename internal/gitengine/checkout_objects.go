package gitengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// maxObjectPasses bounds how often linkCheckoutObjects lists the checkout's
// objects again after a file it listed went away.
const maxObjectPasses = 5

// objectLinked, when set, runs after each object file is linked.
var objectLinked func(name string)

// looseFolderOpened, when set, runs with a loose-object folder's destination
// after the folder is opened and before it is listed.
var looseFolderOpened func(dst string)

// errDeletedFile is linkOpenFile's error for a file no name leads to any more.
var errDeletedFile = errors.New("the file was deleted")

// errLeasedFile is linkObjectFile's error for a file another process holds
// a lease on, which a non-blocking open meets at once.
var errLeasedFile = errors.New("another process holds a lease on the file")

// leasedFile is the error of an update that left out name, a path in the
// checkout's objects, because the session holds a lease on it.
func leasedFile(name string) error {
	return fmt.Errorf("gitengine: the session holds a file lease on %s; it was left out of the server's copy for this pass", name)
}

// linkObject and maxObjectCopyBytes are variables so tests can refuse links
// and lower the cap.
var (
	linkObject         = linkOpenFile
	maxObjectCopyBytes = int64(MaxSnapshotInputBytes)
)

// listBatch is how many directory entries are read at a time.
const listBatch = 256

// maxPackFolderFiles bounds the files a checkout's objects/pack may hold.
const maxPackFolderFiles = 1 << 16

// maxReaderPacks bounds the packs a checkout reader holds open; git's
// automatic gc joins packs past 50.
const maxReaderPacks = 64

// maxHeldFiles bounds the files of checkout readers the server holds open
// at once (filePins).
const maxHeldFiles = 8192

// maxSessionFiles bounds the files the pins of one run and its extra
// repositories hold open at once. Past it, or past maxHeldFiles, a pack
// file is copied instead (objectCopies).
const maxSessionFiles = 128

// objectCopies is what one operation has copied of a checkout's objects
// that it could not link, across all of its passes, within
// maxObjectCopyBytes. With reserve set, each copy takes its size from
// reserve instead, released once it is written. dir holds each copy once,
// named by the file it was copied from (copyKey), and every object file
// copied from that file is a link to it; a copy cut short stays there as a
// partial file, one per file copied from (parts, by copyKey), the next copy
// of the same file goes on from. With copyLoose set, loose objects are
// copied, not linked. With pins set, every pack file of dst is kept open in
// pins from before git can read it, so no other process can take a write
// lease on it; a file another process holds a lease on is left out, and the
// update fails naming it (leasedFile). A pack file pins have no room for
// is copied instead. With lent set, pins open nothing: a pack file whose
// name in the folder linked from lent gives a held file for shares it.
type objectCopies struct {
	bytes     int64
	reserve   func(size int64) (release func(), err error)
	dir       string
	parts     map[string]string
	copyLoose bool
	pins      *filePins
	lent      func(name string) *heldFile
}

// heldFile is a file pins keep open, shared by every pins that holds it. It
// closes, and its count goes back, when the last of them lets go.
type heldFile struct {
	mu   sync.Mutex
	f    *os.File
	refs int
	give func()
}

func (h *heldFile) share() {
	h.mu.Lock()
	h.refs++
	h.mu.Unlock()
}

func (h *heldFile) let() {
	h.mu.Lock()
	h.refs--
	last := h.refs == 0
	h.mu.Unlock()
	if last {
		_ = h.f.Close()
		h.give()
	}
}

// filePins are files kept open by path, counted in session, which the pins
// of one run and its extra repositories share and maxSessionFiles bounds,
// and in total, which all of the server's pins share and maxHeldFiles
// bounds. copied names the files put in as copies, which need no pin.
type filePins struct {
	files   map[string]*heldFile
	copied  map[string]bool
	session *atomic.Int64
	total   *atomic.Int64
}

func (e *Engine) newFilePins(run domain.RunID) *filePins {
	parent, _ := domain.ParentRun(run)
	return &filePins{files: make(map[string]*heldFile), copied: make(map[string]bool), session: &e.storeLocksOf(parent).heldFiles, total: &e.heldFiles}
}

// release closes every file p holds and forgets its copies.
func (p *filePins) release() {
	for path := range p.files {
		p.close(path)
	}
	clear(p.copied)
}

func (p *filePins) close(path string) {
	if h := p.files[path]; h != nil {
		delete(p.files, path)
		h.let()
	}
}

// take counts one more held file, or reports there is no room for it.
func (p *filePins) take() bool {
	if p.session.Add(1) > maxSessionFiles {
		p.session.Add(-1)
		return false
	}
	if p.total.Add(1) > maxHeldFiles {
		p.give()
		return false
	}
	return true
}

func (p *filePins) give() {
	p.session.Add(-1)
	p.total.Add(-1)
}

// open holds dst open in the place take counted.
func (p *filePins) open(dst string) error {
	f, err := os.OpenFile(dst, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		p.give()
		if errors.Is(err, syscall.EAGAIN) {
			return errLeasedFile
		}
		return err
	}
	p.files[dst] = &heldFile{f: f, refs: 1, give: p.give}
	return nil
}

// pinned reports whether dst is to be held open.
func (c *objectCopies) pinned(dst string) bool {
	return c.pins != nil && c.lent == nil && strings.HasPrefix(filepath.Base(dst), "pack-")
}

// keep holds open dst, linked by an earlier update, unless it is held or a
// copy already; without room it puts a copy of dst in its place.
func (c *objectCopies) keep(ctx context.Context, dst string) error {
	if !c.pinned(dst) || c.pins.files[dst] != nil || c.pins.copied[dst] {
		return nil
	}
	if c.pins.take() {
		return c.pins.open(dst)
	}
	in, err := os.OpenFile(dst, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.EAGAIN) {
		return errLeasedFile
	} else if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	tmp := dst + ".copy"
	if err = removeFile(tmp); err != nil {
		return err
	}
	if _, err = linkOrCopy(ctx, in, tmp, c, false); err != nil {
		return err
	}
	if err = os.Rename(tmp, dst); err != nil {
		return err
	}
	c.pins.copied[dst] = true
	return nil
}

// drop removes path, closing it first when c holds it open.
func (c *objectCopies) drop(path string) error {
	if c.pins != nil {
		c.pins.close(path)
		delete(c.pins.copied, path)
	}
	return removeFile(path)
}

// linkCheckoutObjects puts the loose objects and the complete packs of a
// checkout's opened objects into dst, a server-owned object directory, so git
// reading dst opens only names the server made. Only object files are taken:
// loose objects and pack-<id>.pack with its .idx, and that pack's .rev and
// .bitmap. Each is opened without following a link and hard-linked from that
// descriptor, or copied when it cannot be linked, within copies. A file dst
// already has is kept. When a listed file went away or stopped being a
// regular file, as when git repacks, it lists again.
func linkCheckoutObjects(ctx context.Context, objects *os.Root, dst string, copies *objectCopies) error {
	for range maxObjectPasses {
		changed, err := linkObjectsPass(ctx, objects, dst, copies)
		if err != nil || !changed {
			return err
		}
	}
	return fmt.Errorf("gitengine: the checkout's objects kept changing while they were read %d times", maxObjectPasses)
}

// checkoutReaderDir, in a run's snapshot store, holds the run's checkout
// reader: an objects folder of links to, or copies of, the checkout's object
// files. Git reads the checkout's objects only through it.
const checkoutReaderDir = "checkout-reader"

// checkoutReader brings run's checkout reader up to date with the object
// files checkout holds now, within snapshotTimeout, and returns its objects
// folder. What the checkout no longer holds leaves first (pruneReader), then
// what it holds is linked (linkCheckoutObjects); work done before the
// deadline stays for the next call. Loose objects are copied and pack files
// held open (objectCopies.pins) until they leave the reader. A copy takes
// free disk (reserveCopy). A store that borrows a workspace repository's objects
// already holds the history on its own, so its objects folder is returned
// instead. The caller holds run's alternates lock.
func (e *Engine) checkoutReader(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if repo, borrowErr := e.borrowedRepo(store); borrowErr != nil || repo != "" {
		return filepath.Join(store, "objects"), borrowErr
	}
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return "", err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	reader := filepath.Join(store, checkoutReaderDir)
	dst := filepath.Join(reader, "objects")
	locks := e.storeLocksOf(run)
	if locks.readerPins == nil {
		locks.readerPins = e.newFilePins(run)
	}
	copies := objectCopies{reserve: e.reserveCopy(dst), dir: filepath.Join(reader, "copies"), copyLoose: true, pins: locks.readerPins}
	if err = os.MkdirAll(dst, 0o700); err == nil {
		err = pruneReader(ctx, objects, dst, &copies)
	}
	if err == nil {
		err = linkCheckoutObjects(ctx, objects, dst, &copies)
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: checkout reader of session %s: %w", run, err)
	}
	return dst, nil
}

// retireCheckoutAlternates points every snapshot store whose alternates name
// its checkout's objects, as an earlier server wrote them, at its checkout
// reader, which the next operation on the store fills. A store whose
// alternates it cannot read is left as it is; one it cannot point there
// loses its alternates instead, so git reading it fails rather
// than read the checkout, until scratchObjects rewrites them; that store
// does not stop the start.
func (e *Engine) retireCheckoutAlternates() error {
	entries, err := os.ReadDir(e.cfg.CheckoutsDir)
	if err != nil {
		return fmt.Errorf("gitengine: list diff history: %w", err)
	}
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), snapshotStoreSuffix)
		if !ok || !entry.IsDir() || validateID(key) != nil {
			continue
		}
		store := filepath.Join(e.cfg.CheckoutsDir, entry.Name())
		alternates := filepath.Join(store, "objects", "info", "alternates")
		data, err := os.ReadFile(alternates)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("gitengine: cannot read the alternates of a diff history", "run", key, "error", err)
			}
			continue
		}
		if filepath.Clean(strings.TrimSpace(string(data))) != filepath.Join(e.cfg.CheckoutsDir, key, ".git", "objects") {
			continue
		}
		reader := filepath.Join(store, checkoutReaderDir, "objects")
		if err = os.MkdirAll(reader, 0o700); err == nil {
			_, err = borrowObjects(store, reader, domain.RunID(key))
		}
		if err == nil {
			continue
		}
		slog.Warn("gitengine: cannot point a diff history at its checkout reader; removing its alternates", "run", key, "error", err)
		if err = os.Remove(alternates); err != nil {
			slog.Warn("gitengine: cannot remove the alternates of a diff history", "run", key, "error", err)
		}
	}
	return nil
}

// pruneReader removes from dst every file whose name the checkout's objects
// no longer hold as an object file, and every loose object that is the
// checkout's own file rather than a copy, and from copies.dir every copy no
// file of dst is a link to and every partial copy of a file that changed or
// went.
func pruneReader(ctx context.Context, objects *os.Root, dst string, copies *objectCopies) error {
	packs, err := checkoutPacks(ctx, objects)
	if err != nil {
		return err
	}
	err = eachEntry(ctx, dst, func(folder fs.DirEntry) error {
		path := filepath.Join(dst, folder.Name())
		if !folder.IsDir() {
			return copies.drop(path)
		}
		var src *os.Root
		if isHex(folder.Name(), 2) {
			var openErr error
			src, openErr = rootfs.OpenRoot(objects, folder.Name())
			if openErr != nil && !errors.Is(openErr, fs.ErrNotExist) {
				return openErr
			}
			if src != nil {
				defer func() { _ = src.Close() }()
			}
		}
		return eachEntry(ctx, path, func(file fs.DirEntry) error {
			name := file.Name()
			switch {
			case folder.Name() == "pack" && packs[name] != "":
				return nil
			case src != nil && (isHex(name, 38) || isHex(name, 62)):
				info, statErr := src.Lstat(name)
				if statErr == nil && info.Mode().IsRegular() {
					mine, mineErr := file.Info()
					if mineErr == nil && !os.SameFile(info, mine) {
						return nil
					}
				}
			}
			return copies.drop(filepath.Join(path, name))
		})
	})
	if err != nil {
		return err
	}
	return eachEntry(ctx, copies.dir, func(file fs.DirEntry) error {
		path := filepath.Join(copies.dir, file.Name())
		info, statErr := os.Lstat(path)
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		} else if statErr != nil {
			return statErr
		}
		if part, ok := strings.CutSuffix(file.Name(), ".part"); ok {
			if key, wanted := partWanted(objects, dst, packs, part); wanted && copies.parts[key] == "" {
				if copies.parts == nil {
					copies.parts = make(map[string]string)
				}
				copies.parts[key] = file.Name()
				return nil
			}
		} else if linkCount(info) > 1 {
			return nil
		}
		return removeFile(path)
	})
}

// partWanted reports the key of a partial copy, named by partName, and
// whether it is of a file the checkout holds now, unchanged, that dst does
// not have yet.
func partWanted(objects *os.Root, dst string, packs map[string]string, part string) (key string, wanted bool) {
	folder, rest, _ := strings.Cut(part, ".")
	cut := strings.LastIndexByte(rest, '.')
	if cut < 0 {
		return "", false
	}
	name, key := rest[:cut], rest[cut+1:]
	src := folder + "/" + name
	if folder == "pack" {
		src = "pack/" + packs[name]
	}
	if _, err := os.Lstat(filepath.Join(dst, folder, name)); !errors.Is(err, fs.ErrNotExist) {
		return key, false
	}
	info, err := objects.Lstat(src)
	if err != nil || !info.Mode().IsRegular() {
		return key, false
	}
	have, err := copyKey(info)
	return key, err == nil && have == key
}

// partName is the name, in a copies folder, of the partial copy of the file
// key names, started for the file to become dst.
func partName(dst, key string) string {
	return filepath.Base(filepath.Dir(dst)) + "." + filepath.Base(dst) + "." + key + ".part"
}

// checkoutPacks maps the name of each object file of a complete pack in the
// checkout's objects/pack, as linkPacks names it in dst, to its name there.
func checkoutPacks(ctx context.Context, objects *os.Root) (map[string]string, error) {
	src, err := rootfs.OpenRoot(objects, "pack")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()
	listed, err := packFiles(ctx, src)
	if err != nil {
		return nil, err
	}
	packs := make(map[string]string)
	for base, id := range completePacks(listed) {
		for _, ext := range packExtensions {
			if listed[base+ext] {
				packs["pack-"+id+ext] = base + ext
			}
		}
	}
	return packs, nil
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// eachEntry calls fn with each entry of the folder at path, read listBatch
// at a time, until ctx ends. A missing folder has none.
func eachEntry(ctx context.Context, path string, fn func(fs.DirEntry) error) error {
	dir, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return eachOpenEntry(ctx, dir, fn)
}

func eachOpenEntry(ctx context.Context, dir *os.File, fn func(fs.DirEntry) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(listBatch)
		for _, entry := range entries {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if fnErr := fn(entry); fnErr != nil {
				return fnErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// reserveCopy is objectCopies.reserve for copies into dir: each takes from
// the free disk, beside VM receives' reservations, the bytes it still has
// to write, and is refused when that would leave less than maxVMPackBytes
// free. Its error names the free disk.
func (e *Engine) reserveCopy(dir string) func(int64) (func(), error) {
	return func(size int64) (func(), error) {
		free, err := disk.Free(dir)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot inspect the free disk of %s: %w", ErrSnapshotStorageLimit, dir, err)
		}
		e.vmReceiveMu.Lock()
		defer e.vmReceiveMu.Unlock()
		if int64(free)-e.vmReceiveReserved-size < maxVMPackBytes {
			return nil, fmt.Errorf("%w: the disk of %s has %d bytes free, %d of them held for writes in progress; copying %d bytes of an object file of the checkout into its reader needs %d bytes free beyond those writes",
				ErrSnapshotStorageLimit, dir, free, e.vmReceiveReserved, size, size+maxVMPackBytes)
		}
		e.vmReceiveReserved += size
		return func() { e.releaseVMReceive(size) }, nil
	}
}

// dropCheckoutReader removes run's checkout reader from store, with the
// store's alternates file when that names it, for a checkout that is gone.
func (e *Engine) dropCheckoutReader(ctx context.Context, run domain.RunID, store string) error {
	locks := e.storeLocksOf(run)
	if err := locks.alternates.LockContext(ctx); err != nil {
		return fmt.Errorf("gitengine: wait for the checkout reader of session %s: %w", run, err)
	}
	defer locks.alternates.Unlock()
	if locks.readerPins != nil {
		locks.readerPins.release()
	}
	reader := filepath.Join(store, checkoutReaderDir)
	alternates := filepath.Join(store, "objects", "info", "alternates")
	if data, err := os.ReadFile(alternates); err == nil && strings.TrimSpace(string(data)) == filepath.Join(reader, "objects") {
		if err = os.Remove(alternates); err != nil {
			return err
		}
	}
	return os.RemoveAll(reader)
}

// sameCheckoutDirs refuses a checkout whose live .git or objects is no
// longer gitDir or objects.
func (e *Engine) sameCheckoutDirs(checkout string, gitDir, objects *os.Root) error {
	gitNow, objectsNow, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = gitNow.Close(); _ = objectsNow.Close() }()
	for _, dir := range []struct {
		name        string
		before, now *os.Root
	}{{".git", gitDir, gitNow}, {".git/objects", objects, objectsNow}} {
		before, beforeErr := dir.before.Stat(".")
		now, nowErr := dir.now.Stat(".")
		if err = errors.Join(beforeErr, nowErr); err != nil {
			return fmt.Errorf("gitengine: inspect checkout %s: %w", dir.name, err)
		}
		if !os.SameFile(before, now) {
			return fmt.Errorf("gitengine: the checkout's %s was replaced during the operation", dir.name)
		}
	}
	return nil
}

// looseFolders are the names of git's loose-object folders.
var looseFolders = func() []string {
	names := make([]string, 256)
	for i := range names {
		names[i] = fmt.Sprintf("%02x", i)
	}
	return names
}()

func linkObjectsPass(ctx context.Context, objects *os.Root, dst string, copies *objectCopies) (changed bool, err error) {
	// Packs go last: git moves loose objects into a pack before it deletes
	// them, so a pack written during the loose walk is still found.
	for _, name := range append(looseFolders, "pack") {
		src, err := rootfs.OpenRoot(objects, name)
		if err != nil {
			info, statErr := objects.Lstat(name)
			switch {
			case errors.Is(statErr, fs.ErrNotExist):
				continue
			case statErr == nil && !info.IsDir():
				continue
			}
			return false, fmt.Errorf("gitengine: open checkout objects/%s: %w", name, err)
		}
		var folderChanged bool
		if name == "pack" {
			folderChanged, err = linkPacks(ctx, src, filepath.Join(dst, name), copies)
		} else {
			if looseFolderOpened != nil {
				looseFolderOpened(filepath.Join(dst, name))
			}
			folderChanged, err = linkLoose(ctx, src, filepath.Join(dst, name), copies)
		}
		_ = src.Close()
		if err != nil {
			return false, fmt.Errorf("gitengine: read checkout objects/%s: %w", name, err)
		}
		changed = changed || folderChanged
	}
	return changed, nil
}

func linkLoose(ctx context.Context, src *os.Root, dst string, copies *objectCopies) (changed bool, err error) {
	dir, err := src.Open(".")
	if err != nil {
		return false, err
	}
	defer func() { _ = dir.Close() }()
	made := false
	err = eachOpenEntry(ctx, dir, func(file fs.DirEntry) error {
		if !file.Type().IsRegular() || !isHex(file.Name(), 38) && !isHex(file.Name(), 62) {
			return nil
		}
		if !made {
			if mkErr := os.MkdirAll(dst, 0o700); mkErr != nil {
				return mkErr
			}
			made = true
		}
		gone, linkErr := linkObjectFile(ctx, src, file.Name(), filepath.Join(dst, file.Name()), copies, !copies.copyLoose)
		changed = changed || gone
		if errors.Is(linkErr, errLeasedFile) {
			return leasedFile(filepath.Base(dst) + "/" + file.Name())
		}
		return linkErr
	})
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return changed, err
}

// maxPackBaseName bounds the name of a pack taken from a checkout.
const maxPackBaseName = 200

// packExtensions are the files of one pack that are linked, the .pack first.
var packExtensions = []string{".pack", ".idx", ".rev", ".bitmap"}

// packFiles lists the regular files of a checkout's objects/pack, refusing
// more than maxPackFolderFiles entries.
func packFiles(ctx context.Context, src *os.Root) (map[string]bool, error) {
	dir, err := src.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	listed := make(map[string]bool)
	entries := 0
	err = eachOpenEntry(ctx, dir, func(file fs.DirEntry) error {
		if entries++; entries > maxPackFolderFiles {
			return fmt.Errorf("gitengine: the checkout's objects/pack holds more than %d files", maxPackFolderFiles)
		}
		if file.Type().IsRegular() {
			listed[file.Name()] = true
		}
		return nil
	})
	return listed, err
}

// completePacks maps the base name of every pack whose .pack and .idx are
// both listed under a safe base name to the id its files take in dst.
func completePacks(listed map[string]bool) map[string]string {
	packs := make(map[string]string)
	for name := range listed {
		base, ok := strings.CutSuffix(name, ".pack")
		if !ok || base == "" || len(base) > maxPackBaseName || strings.HasPrefix(base, ".") || !listed[base+".idx"] {
			continue
		}
		sum := sha256.Sum256([]byte(base))
		packs[base] = hex.EncodeToString(sum[:])
	}
	return packs
}

// linkPacks links every complete pack (completePacks), with that pack's .rev
// and .bitmap, under a server-made name. A pack that lost a file meanwhile
// is taken out again.
func linkPacks(ctx context.Context, src *os.Root, dst string, copies *objectCopies) (changed bool, err error) {
	listed, err := packFiles(ctx, src)
	if err != nil {
		return false, err
	}
	if err = os.MkdirAll(dst, 0o700); err != nil {
		return false, err
	}
	packs := completePacks(listed)
	if copies.copyLoose && len(packs) > maxReaderPacks {
		return false, fmt.Errorf("gitengine: the checkout holds %d packs, more than the %d its reader takes; git repack -ad in the checkout joins them", len(packs), maxReaderPacks)
	}
	for base, id := range packs {
		for _, ext := range packExtensions {
			if !listed[base+ext] {
				continue
			}
			gone, err := linkObjectFile(ctx, src, base+ext, filepath.Join(dst, "pack-"+id+ext), copies, true)
			leased := errors.Is(err, errLeasedFile)
			if err != nil && !leased {
				return false, err
			}
			if gone || leased {
				// git is removing this pack, and the next pass takes what
				// replaced it, or the session holds a lease on it.
				changed = changed || gone
				for _, ext := range packExtensions {
					if err = copies.drop(filepath.Join(dst, "pack-"+id+ext)); err != nil {
						return false, err
					}
				}
				if leased {
					return false, leasedFile("pack/" + base + ext)
				}
				break
			}
		}
	}
	return changed, nil
}

// linkObjectFile links name in src to dst, or copies it when link is
// false, and reports a file that went away or is no longer a regular file
// as gone.
func linkObjectFile(ctx context.Context, src *os.Root, name, dst string, copies *objectCopies, link bool) (gone bool, err error) {
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if _, err = os.Lstat(dst); err == nil {
		return false, copies.keep(ctx, dst)
	}
	in, err := rootfs.Open(src, name)
	if errors.Is(err, syscall.EAGAIN) {
		return false, errLeasedFile
	} else if err != nil {
		info, statErr := src.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) || statErr == nil && !info.Mode().IsRegular() {
			return true, nil
		}
		return false, err
	}
	defer func() { _ = in.Close() }()
	pin := copies.pinned(dst)
	copied := pin && !copies.pins.take()
	if copied {
		pin, link = false, false
	}
	if gone, err = linkOrCopy(ctx, in, dst, copies, link); err != nil || gone {
		if pin {
			copies.pins.give()
		}
		return gone, err
	}
	if copied {
		copies.pins.copied[dst] = true
	}
	if pin {
		if err = copies.pins.open(dst); err != nil {
			_ = removeFile(dst)
			return false, err
		}
	}
	if copies.lent != nil && copies.pins.files[dst] == nil {
		if h := copies.lent(name); h != nil {
			h.share()
			copies.pins.files[dst] = h
		}
	}
	if objectLinked != nil {
		objectLinked(name)
	}
	return false, nil
}

// linkOrCopy links in to dst, or, when link is false or the link is
// refused, links dst to the copy of in in copies.dir, making that copy
// first. A file whose names
// already reach the file system's limit is refused. A copy is written aside
// and linked into place whole, so dst never holds part of a file. A file
// deleted since it was opened is gone.
func linkOrCopy(ctx context.Context, in *os.File, dst string, copies *objectCopies, link bool) (gone bool, err error) {
	if link {
		err = linkObject(in, dst)
		switch {
		case err == nil || errors.Is(err, fs.ErrExist):
			return false, nil
		case errors.Is(err, errDeletedFile):
			return true, nil
		case errors.Is(err, syscall.EMLINK):
			return false, err
		}
	}
	info, err := in.Stat()
	if err != nil {
		return false, err
	}
	key, err := copyKey(info)
	if err != nil {
		return false, err
	}
	whole := filepath.Join(copies.dir, key)
	if err = os.Link(whole, dst); err == nil || errors.Is(err, fs.ErrExist) {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err = os.MkdirAll(copies.dir, 0o700); err != nil {
		return false, err
	}
	if copies.parts[key] == "" {
		if copies.parts == nil {
			copies.parts = make(map[string]string)
		}
		copies.parts[key] = partName(dst, key)
	}
	part := filepath.Join(copies.dir, copies.parts[key])
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return false, err
	}
	err = copyRest(ctx, in, out, info.Size(), copies)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		if err = os.Rename(part, whole); err == nil {
			delete(copies.parts, key)
		}
	}
	if err == nil {
		if err = os.Link(whole, dst); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	return false, err
}

// copyRest copies into out what in holds beyond out's size, size bytes in
// all, within copies.
func copyRest(ctx context.Context, in, out *os.File, size int64, copies *objectCopies) error {
	have, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if have > size {
		if err = out.Truncate(0); err != nil {
			return err
		}
		if have, err = out.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	want := size - have
	if copies.reserve != nil {
		release, reserveErr := copies.reserve(want)
		if reserveErr != nil {
			return reserveErr
		}
		defer release()
	} else if copies.bytes += want; copies.bytes > maxObjectCopyBytes {
		return fmt.Errorf("%w: checkout objects to copy exceed %d bytes", ErrSnapshotStorageLimit, maxObjectCopyBytes)
	}
	// A buffer no larger than the file: most loose objects are small.
	n, err := io.CopyBuffer(struct{ io.Writer }{out}, contextReader{ctx, io.NewSectionReader(in, have, want)}, make([]byte, min(max(want, 1), 1<<15)))
	if err == nil && n != want {
		err = fmt.Errorf("gitengine: %s changed while it was copied", filepath.Base(in.Name()))
	}
	return err
}

// contextReader reads r until ctx ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// isHex reports whether s is n lowercase hex digits.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
