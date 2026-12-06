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

// objectCopies is what one operation has copied of a checkout's objects
// that it could not link, across all of its passes.
type objectCopies struct{ bytes int64 }

// linkCheckoutObjects puts the loose objects and the complete packs of a
// checkout's opened objects into dst, a server-owned object directory, so git
// reading dst opens only names the server made. Only object files are taken:
// loose objects and pack-<id>.pack with its .idx, and that pack's .rev and
// .bitmap. Each is opened without following a link and hard-linked from that
// descriptor, or copied when it cannot be linked, within MaxSnapshotInputBytes
// for copies in one operation. A file dst already has is kept. When a listed
// file went away or stopped being a regular file, as when git repacks, it
// lists again.
func linkCheckoutObjects(ctx context.Context, objects *os.Root, dst string, copies *objectCopies) error {
	for range maxObjectPasses {
		changed, err := linkObjectsPass(ctx, objects, dst, copies)
		if err != nil || !changed {
			return err
		}
	}
	return fmt.Errorf("gitengine: the checkout's objects kept changing while they were read %d times", maxObjectPasses)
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
	in, err := rootfs.Open(src, name)
	if err != nil {
		info, statErr := src.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) || statErr == nil && !info.Mode().IsRegular() {
			return true, nil
		}
		return false, err
	}
	gone, err = linkOrCopy(in, dst, copies)
	_ = in.Close()
	if err == nil && !gone && objectLinked != nil {
		objectLinked(name)
	}
	return gone, err
}

// linkOrCopy links in to dst, or copies it when it cannot be linked. A file
// deleted since it was opened is gone.
func linkOrCopy(in *os.File, dst string, copies *objectCopies) (gone bool, err error) {
	err = linkOpenFile(in, dst)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, errDeletedFile) {
		return true, nil
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, err := in.Stat()
	if err == nil {
		if copies.bytes += info.Size(); copies.bytes > MaxSnapshotInputBytes {
			err = fmt.Errorf("%w: checkout objects to copy exceed %d bytes", ErrSnapshotStorageLimit, MaxSnapshotInputBytes)
		}
	}
	if err != nil {
		_ = out.Close()
		return false, err
	}
	_, err = io.Copy(out, io.LimitReader(in, info.Size()))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return false, err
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
