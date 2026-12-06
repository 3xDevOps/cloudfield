package gitengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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

// linkObject and maxObjectCopyBytes are variables so tests can refuse links
// and lower the cap.
var (
	linkObject         = linkOpenFile
	maxObjectCopyBytes = int64(MaxSnapshotInputBytes)
)

// objectCopies is what one operation has copied of a checkout's objects
// that it could not link, across all of its passes, within
// maxObjectCopyBytes. With reserve set, each copy takes its size from
// reserve instead, released once it is written. kept, when set, collects
// every destination path the operation linked, copied or found in place.
type objectCopies struct {
	bytes   int64
	reserve func(size int64) (release func(), err error)
	kept    map[string]bool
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
// files checkout holds now (linkCheckoutObjects), within snapshotTimeout,
// and returns its objects folder. A file the checkout no longer holds
// leaves it. A copy takes free disk as a VM receive does (reserveCopy). A
// store that borrows a workspace repository's objects already holds the
// history on its own, so its objects folder is returned instead. The caller
// holds run's alternates lock.
func (e *Engine) checkoutReader(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if repo, borrowErr := e.borrowedRepo(store); borrowErr != nil || repo != "" {
		return filepath.Join(store, "objects"), borrowErr
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return "", err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	dst := filepath.Join(store, checkoutReaderDir, "objects")
	if err = os.MkdirAll(dst, 0o700); err != nil {
		return "", fmt.Errorf("gitengine: checkout reader of session %s: %w", run, err)
	}
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	copies := objectCopies{reserve: e.reserveCopy(dst), kept: make(map[string]bool)}
	if err = linkCheckoutObjects(ctx, objects, dst, &copies); err != nil {
		return "", fmt.Errorf("gitengine: checkout reader of session %s: %w", run, err)
	}
	if err = pruneObjects(dst, copies.kept); err != nil {
		return "", fmt.Errorf("gitengine: checkout reader of session %s: %w", run, err)
	}
	return dst, nil
}

// pruneObjects removes from each folder of dst every file not in kept.
func pruneObjects(dst string, kept map[string]bool) error {
	folders, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		dir := filepath.Join(dst, folder.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, file := range files {
			if path := filepath.Join(dir, file.Name()); !kept[path] {
				if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
	}
	return nil
}

// reserveCopy is objectCopies.reserve for copies into dir: each takes its
// size from the free disk, as a VM receive does (reserveVMReceive). Its
// error names the free disk when that is short.
func (e *Engine) reserveCopy(dir string) func(int64) (func(), error) {
	return func(size int64) (func(), error) {
		grant, err := e.reserveVMReceive(dir, size)
		if err == nil && grant == size {
			return func() { e.releaseVMReceive(grant) }, nil
		}
		e.releaseVMReceive(grant)
		free, freeErr := disk.Free(dir)
		if freeErr != nil {
			return nil, fmt.Errorf("%w: cannot inspect the free disk of %s: %w", ErrSnapshotStorageLimit, dir, freeErr)
		}
		e.vmReceiveMu.Lock()
		reserved := e.vmReceiveReserved
		e.vmReceiveMu.Unlock()
		return nil, fmt.Errorf("%w: the disk of %s has %d bytes free, %d of them held for writes in progress; copying a %d-byte object file of the checkout, which cannot be hard-linked, needs %d bytes free beyond those writes",
			ErrSnapshotStorageLimit, dir, free, reserved, size, max(size, maxVMPackBytes+1)+maxVMPackBytes)
	}
}

// dropCheckoutReader removes run's checkout reader from store, with the
// store's alternates file when that names it, for a checkout that is gone.
func (e *Engine) dropCheckoutReader(run domain.RunID, store string) error {
	locks := e.storeLocksOf(run)
	locks.alternates.Lock()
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

func linkObjectsPass(ctx context.Context, objects *os.Root, dst string, copies *objectCopies) (changed bool, err error) {
	folders, err := fs.ReadDir(objects.FS(), ".")
	if err != nil {
		return false, fmt.Errorf("gitengine: list checkout objects: %w", err)
	}
	names := []string{}
	for _, folder := range folders {
		if isHex(folder.Name(), 2) {
			names = append(names, folder.Name())
		}
	}
	// Packs go last: git moves loose objects into a pack before it deletes
	// them, so a pack written during the loose walk is still found.
	for _, name := range append(names, "pack") {
		src, err := rootfs.OpenRoot(objects, name)
		if err != nil {
			info, statErr := objects.Lstat(name)
			switch {
			case errors.Is(statErr, fs.ErrNotExist):
				changed = changed || name != "pack"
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
	files, err := fs.ReadDir(src.FS(), ".")
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if err = os.MkdirAll(dst, 0o700); err != nil {
		return false, err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !isHex(file.Name(), 38) && !isHex(file.Name(), 62) {
			continue
		}
		gone, err := linkObjectFile(ctx, src, file.Name(), filepath.Join(dst, file.Name()), copies)
		if err != nil {
			return false, err
		}
		changed = changed || gone
	}
	return changed, nil
}

// maxPackBaseName bounds the name of a pack taken from a checkout.
const maxPackBaseName = 200

// packExtensions are the files of one pack that are linked, the .pack first.
var packExtensions = []string{".pack", ".idx", ".rev", ".bitmap"}

// linkPacks links every pack whose .pack and .idx are both listed under a
// safe base name, with that pack's .rev and .bitmap, under a server-made
// name. A pack that lost a file meanwhile is taken out again.
func linkPacks(ctx context.Context, src *os.Root, dst string, copies *objectCopies) (changed bool, err error) {
	files, err := fs.ReadDir(src.FS(), ".")
	if err != nil {
		return false, err
	}
	if err = os.MkdirAll(dst, 0o700); err != nil {
		return false, err
	}
	listed := make(map[string]bool)
	for _, file := range files {
		if file.Type().IsRegular() {
			listed[file.Name()] = true
		}
	}
	for name := range listed {
		base, ok := strings.CutSuffix(name, ".pack")
		if !ok || base == "" || len(base) > maxPackBaseName || strings.HasPrefix(base, ".") || !listed[base+".idx"] {
			continue
		}
		sum := sha256.Sum256([]byte(base))
		id := hex.EncodeToString(sum[:])
		for _, ext := range packExtensions {
			if !listed[base+ext] {
				continue
			}
			gone, err := linkObjectFile(ctx, src, base+ext, filepath.Join(dst, "pack-"+id+ext), copies)
			if err != nil {
				return false, err
			}
			if gone {
				// git is removing this pack; the next pass takes what replaced it.
				changed = true
				for _, ext := range packExtensions {
					if err = os.Remove(filepath.Join(dst, "pack-"+id+ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return false, err
					}
					delete(copies.kept, filepath.Join(dst, "pack-"+id+ext))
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
		copies.keep(dst)
		return false, nil
	}
	in, err := rootfs.Open(src, name)
	if err != nil {
		info, statErr := src.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) || statErr == nil && !info.Mode().IsRegular() {
			return true, nil
		}
		return false, err
	}
	gone, err = linkOrCopy(ctx, in, dst, copies)
	_ = in.Close()
	if err == nil && !gone {
		copies.keep(dst)
		if objectLinked != nil {
			objectLinked(name)
		}
	}
	return gone, err
}

func (c *objectCopies) keep(dst string) {
	if c.kept != nil {
		c.kept[dst] = true
	}
}

// linkOrCopy links in to dst, or copies it when it cannot be linked. A copy
// is written aside and linked into place whole, so dst never holds part of
// a file. A file deleted since it was opened is gone.
func linkOrCopy(ctx context.Context, in *os.File, dst string, copies *objectCopies) (gone bool, err error) {
	err = linkObject(in, dst)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if errors.Is(err, errDeletedFile) {
		return true, nil
	}
	info, err := in.Stat()
	if err != nil {
		return false, err
	}
	size := info.Size()
	if copies.reserve != nil {
		release, reserveErr := copies.reserve(size)
		if reserveErr != nil {
			return false, reserveErr
		}
		defer release()
	} else if copies.bytes += size; copies.bytes > maxObjectCopyBytes {
		return false, fmt.Errorf("%w: checkout objects to copy exceed %d bytes", ErrSnapshotStorageLimit, maxObjectCopyBytes)
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".copy-")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	n, err := io.Copy(out, io.LimitReader(contextReader{ctx, in}, size))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != size {
		err = fmt.Errorf("gitengine: %s changed while it was copied", filepath.Base(dst))
	}
	if err == nil {
		if err = os.Link(out.Name(), dst); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	return false, err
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
