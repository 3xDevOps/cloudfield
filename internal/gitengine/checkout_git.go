package gitengine

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// openCheckoutGit opens a run checkout's .git through rootfs, so no component
// is a symlink leading out of the checkout, and checks the parts of it git
// reads: .git, .git/info, .git/objects, .git/objects/info, .git/objects/pack
// and every two-hex object folder must be real directories, and .git/commondir
// and .git/objects/info/alternates must not exist (git follows both to another
// repository; a run checkout is a clone --local and has neither). It returns
// the open .git root, which the caller closes, and the object-store path.
func (e *Engine) openCheckoutGit(checkout string) (_ *os.Root, objects string, err error) {
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: open %s/.git: %w", checkout, err)
	}
	defer func() {
		if err != nil {
			_ = gitRoot.Close()
		}
	}()
	if info, lerr := gitRoot.Lstat("info"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, "", fmt.Errorf("%w: %s/.git/info is not a directory", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return nil, "", fmt.Errorf("gitengine: inspect %s/.git/info: %w", checkout, lerr)
	}
	objectsRoot, err := rootfs.OpenRoot(gitRoot, "objects")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: open %s/.git/objects: %w", checkout, err)
	}
	defer func() { _ = objectsRoot.Close() }()
	dir, err := objectsRoot.Open(".")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: read %s/.git/objects: %w", checkout, err)
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: read %s/.git/objects: %w", checkout, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		_, hexErr := strconv.ParseUint(name, 16, 8)
		folder := len(name) == 2 && hexErr == nil && strings.ToLower(name) == name
		if name != "info" && name != "pack" && !folder {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() {
			return nil, "", fmt.Errorf("%w: %s/.git/objects/%s is not a directory", ErrInvalidPath, checkout, name)
		}
	}
	for _, name := range []string{"commondir", "objects/info/alternates"} {
		shown := checkout + "/.git/" + name
		if _, lerr := gitRoot.Lstat(name); lerr == nil {
			return nil, "", fmt.Errorf("%w: %s exists", ErrInvalidPath, shown)
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("gitengine: inspect %s: %w", shown, lerr)
		}
	}
	return gitRoot, objectsRoot.Name(), nil
}

// checkoutGitFiles checks a run checkout's .git as openCheckoutGit does, also
// refuses a .git/index that is a symlink or not a regular file, and returns
// the index and object-store paths for git commands that write them. A
// missing index is allowed and its path still returned, as a fresh checkout
// has none.
func (e *Engine) checkoutGitFiles(checkout string) (index, objects string, err error) {
	gitRoot, objects, err := e.openCheckoutGit(checkout)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = gitRoot.Close() }()
	if info, lerr := gitRoot.Lstat("index"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("%w: %s/.git/index is not a regular file", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return "", "", fmt.Errorf("gitengine: inspect %s/.git/index: %w", checkout, lerr)
	}
	return filepath.Join(gitRoot.Name(), "index"), objects, nil
}

// seedCheckoutIndex checks a run checkout's .git as openCheckoutGit does and
// copies .git/index to dst through rootfs, so the bytes checked are the bytes
// git reads. A split index's .git/sharedindex.<id> is copied beside dst, as
// git looks for it next to the index it reads. A checkout without an index
// writes nothing. It returns the object-store path.
func (e *Engine) seedCheckoutIndex(checkout, dst string) (objects string, err error) {
	gitRoot, objects, err := e.openCheckoutGit(checkout)
	if err != nil {
		return "", err
	}
	defer func() { _ = gitRoot.Close() }()
	data, err := readIndexFile(gitRoot, checkout, "index")
	if errors.Is(err, fs.ErrNotExist) {
		return objects, nil
	}
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(dst, data, 0o600); err != nil {
		return "", fmt.Errorf("gitengine: copy %s/.git/index: %w", checkout, err)
	}
	format, err := e.checkoutObjectFormat(checkout)
	if err != nil {
		return "", err
	}
	hashSize := 20
	if format == "sha256" {
		hashSize = 32
	}
	name := sharedIndexName(data, hashSize)
	if name == "" {
		return objects, nil
	}
	shared, err := readIndexFile(gitRoot, checkout, name)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(dst), name), shared, 0o600); err != nil {
		return "", fmt.Errorf("gitengine: copy %s/.git/%s: %w", checkout, name, err)
	}
	return objects, nil
}

// readIndexFile reads the regular file name under .git through rootfs,
// refusing it before any read when it is larger than MaxSnapshotInputBytes.
func readIndexFile(gitRoot *os.Root, checkout, name string) ([]byte, error) {
	file, err := rootfs.Open(gitRoot, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %s/.git/%s: %v", ErrInvalidPath, checkout, name, err)
	}
	defer func() { _ = file.Close() }()
	tooLarge := fmt.Errorf("%w: %s/.git/%s is larger than %d bytes", ErrSnapshotStorageLimit, checkout, name, MaxSnapshotInputBytes)
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("gitengine: stat %s/.git/%s: %w", checkout, name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s/.git/%s is not a regular file", ErrInvalidPath, checkout, name)
	}
	if info.Size() > MaxSnapshotInputBytes {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxSnapshotInputBytes+1))
	if err != nil {
		return nil, fmt.Errorf("gitengine: read %s/.git/%s: %w", checkout, name, err)
	}
	if len(data) > MaxSnapshotInputBytes {
		return nil, tooLarge
	}
	return data, nil
}

// sharedIndexName returns "sharedindex.<id>" when the index in data has a
// split-index link extension naming a shared index, and "" otherwise. An
// index it cannot walk is left for git to report.
func sharedIndexName(data []byte, hashSize int) string {
	if len(data) < 12 || string(data[:4]) != "DIRC" {
		return ""
	}
	version := binary.BigEndian.Uint32(data[4:8])
	count := binary.BigEndian.Uint32(data[8:12])
	end := len(data) - hashSize
	at := 12
	for range count {
		fixed := 40 + hashSize + 2
		if at+fixed > end {
			return ""
		}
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
			return ""
		}
		at = name + nul + 1
		if version != 4 {
			at = name - fixed + (fixed+nul+8)&^7
		}
	}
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

// checkedStore returns run's snapshot store after the check scratchObjects
// runs, for a reader that resolves objects through the store's alternate
// into the checkout. A store detached onto the workspace repository, a VM
// session's store and a store whose checkout is gone read no checkout.
func (e *Engine) checkedStore(run domain.RunID) (string, error) {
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
	if _, _, err = e.checkoutGitFiles(checkout); err != nil {
		return "", err
	}
	return store, nil
}
