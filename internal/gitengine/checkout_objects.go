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
	"maps"
	"os"
	"path/filepath"
	"strings"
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

// objectCopies is what one operation has copied of a checkout's objects
// that it could not link, across all of its passes, within
// maxObjectCopyBytes. With reserve set, each copy takes its size from
// reserve instead, released once it is written. dir holds each copy once,
// named by the file it was copied from (copyKey), and every object file
// copied from that file is a link to it; a copy cut short stays there as a
// partial file, one per file copied from (parts, by copyKey), the next copy
// of the same file goes on from. packs are the pack files linkPacks last
// listed (packNames).
type objectCopies struct {
	bytes   int64
	reserve func(size int64) (release func(), err error)
	dir     string
	parts   map[string]string
	packs   map[string]string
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
// folder. Unused copies and partial copies leave first, then what the
// checkout holds is linked (linkCheckoutObjects), and only then does what it
// no longer holds leave (pruneReader), so a git reading the reader meanwhile
// finds every object; when the disk refuses a copy, that leaves too and the
// update fails. Work done before the deadline stays for the next call. A
// copy takes free disk (reserveCopy). A store that borrows a workspace repository's objects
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
	copies := objectCopies{reserve: e.reserveCopy(dst), dir: filepath.Join(reader, "copies")}
	if err = os.MkdirAll(dst, 0o700); err == nil {
		err = pruneReader(ctx, objects, dst, &copies, false)
	}
	if err == nil {
		err = linkCheckoutObjects(ctx, objects, dst, &copies)
		if err == nil || errors.Is(err, ErrSnapshotStorageLimit) {
			err = errors.Join(err, pruneReader(ctx, objects, dst, &copies, true))
		}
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

// pruneReader removes, with links set, from dst every file whose name
// neither the checkout's objects nor linkPacks' last listing hold as an
// object file, and then from copies.dir every copy no file of dst is a link
// to and every partial copy of a file that changed or went. Git deletes a
// loose object only once a pack holds it, so the link of one the checkout
// no longer holds goes only while the checkout's packs are still those
// linkPacks listed.
func pruneReader(ctx context.Context, objects *os.Root, dst string, copies *objectCopies, links bool) error {
	packs, err := checkoutPacks(ctx, objects)
	if err != nil {
		return err
	} else if !links {
		return pruneCopies(ctx, objects, dst, packs, copies)
	}
	var stale []string
	removeStale := func() error {
		now, listErr := checkoutPacks(ctx, objects)
		if listErr != nil || !maps.Equal(now, copies.packs) {
			stale = nil
			return listErr
		}
		for _, path := range stale {
			if removeErr := removeFile(path); removeErr != nil {
				return removeErr
			}
		}
		stale = stale[:0]
		return nil
	}
	err = eachEntry(ctx, dst, func(folder fs.DirEntry) error {
		path := filepath.Join(dst, folder.Name())
		if !folder.IsDir() {
			return removeFile(path)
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
			case folder.Name() == "pack" && (packs[name] != "" || copies.packs[name] != ""):
				return nil
			case isHex(folder.Name(), 2) && (isHex(name, 38) || isHex(name, 62)):
				if src != nil {
					if info, statErr := src.Lstat(name); statErr == nil && info.Mode().IsRegular() {
						return nil
					}
				}
				if stale = append(stale, filepath.Join(path, name)); len(stale) == listBatch {
					return removeStale()
				}
				return nil
			}
			return removeFile(filepath.Join(path, name))
		})
	})
	if err == nil && len(stale) > 0 {
		err = removeStale()
	}
	if err != nil {
		return err
	}
	return pruneCopies(ctx, objects, dst, packs, copies)
}

func pruneCopies(ctx context.Context, objects *os.Root, dst string, packs map[string]string, copies *objectCopies) error {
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
	return packNames(listed), nil
}

// packNames maps the name each object file of a complete pack in listed
// takes in dst to its name in the checkout.
func packNames(listed map[string]bool) map[string]string {
	packs := make(map[string]string)
	for base, id := range completePacks(listed) {
		for _, ext := range packExtensions {
			if listed[base+ext] {
				packs["pack-"+id+ext] = base + ext
			}
		}
	}
	return packs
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
		gone, linkErr := linkObjectFile(ctx, src, file.Name(), filepath.Join(dst, file.Name()), copies)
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
	copies.packs = packNames(listed)
	for base, id := range completePacks(listed) {
		for _, ext := range packExtensions {
			if !listed[base+ext] {
				continue
			}
			gone, err := linkObjectFile(ctx, src, base+ext, filepath.Join(dst, "pack-"+id+ext), copies)
			leased := errors.Is(err, errLeasedFile)
			if err != nil && !leased {
				return false, err
			}
			if gone || leased {
				// git is removing this pack, and the next pass takes what
				// replaced it, or the session holds a lease on it.
				changed = changed || gone
				for _, ext := range packExtensions {
					if err = removeFile(filepath.Join(dst, "pack-"+id+ext)); err != nil {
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

// linkObjectFile links name in src to dst, and reports a file that went away
// or is no longer a regular file as gone.
func linkObjectFile(ctx context.Context, src *os.Root, name, dst string, copies *objectCopies) (gone bool, err error) {
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if _, err = os.Lstat(dst); err == nil {
		return false, nil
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
	gone, err = linkOrCopy(ctx, in, dst, copies)
	_ = in.Close()
	if err == nil && !gone && objectLinked != nil {
		objectLinked(name)
	}
	return gone, err
}

// linkOrCopy links in to dst, or, when the link is refused, links dst to
// the copy of in in copies.dir, making that copy first. A file whose names
// already reach the file system's limit is refused. A copy is written aside
// and linked into place whole, so dst never holds part of a file. A file
// deleted since it was opened is gone.
func linkOrCopy(ctx context.Context, in *os.File, dst string, copies *objectCopies) (gone bool, err error) {
	err = linkObject(in, dst)
	switch {
	case err == nil || errors.Is(err, fs.ErrExist):
		return false, nil
	case errors.Is(err, errDeletedFile):
		return true, nil
	case errors.Is(err, syscall.EMLINK):
		return false, err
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
