package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// Resume only fills absent conversation files. The worker already has the
// selected state disk, so Codex must read back against that database, never
// against a newly initialized one.
func (p Profiles) Resume(ctx context.Context, dst Profile, ref Ref, history io.ReadSeeker, uid, gid int) error {
	check := func(home *os.Root) error {
		if history != nil {
			if _, err := history.Seek(0, io.SeekStart); err != nil {
				return err
			}
		}
		return p.Check(ctx, Profile{Home: home, VM: dst.VM}, ref, history)
	}
	if err := check(dst.Home); err == nil {
		return nil
	}
	tmp, err := os.MkdirTemp(p.Dir, ".resume-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	stage, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer func() { _ = stage.Close() }()
	if dst.VM == nil {
		if err = p.Restore(ctx, Profile{Home: stage}, ref); err != nil {
			return err
		}
	} else {
		frozen, loadErr := p.load(ctx, ref)
		if loadErr != nil {
			return loadErr
		}
		_, file, verifyErr := frozen.verifiedFiles(ref.Scope, sha256.Sum256(frozen.Record))
		if verifyErr != nil {
			return verifyErr
		}
		var threads []codexThread
		if file.Path != "threads.json" || json.Unmarshal(frozen.Objects[file.Digest], &threads) != nil {
			return errManifest
		}
		for _, thread := range threads {
			if !fs.ValidPath(thread.Rel) {
				return errManifest
			}
			if err = stage.MkdirAll(path.Dir(thread.Rel), 0700); err != nil {
				return err
			}
			if err = writeProfileFile(ctx, tmp, thread.Rel, bytes.NewReader(thread.Rollout)); err != nil {
				return err
			}
		}
	}
	if err = check(stage); err != nil {
		return err
	}
	dirs := restoreDirs{".": true}
	err = fs.WalkDir(stage.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		parent, err := rootfs.OpenRoot(dst.Home, path.Dir(name))
		if err != nil {
			return err
		}
		defer func() { _ = parent.Close() }()
		leaf := path.Base(name)
		if d.IsDir() {
			dirs[name] = true
			if err = parent.Mkdir(leaf, 0700); err == nil {
				return parent.Lchown(leaf, uid, gid)
			}
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			info, statErr := parent.Lstat(leaf)
			if statErr != nil || !info.IsDir() {
				return errors.Join(errManifest, statErr)
			}
			return nil
		}
		if err = stage.Lchown(name, uid, gid); err != nil {
			return err
		}
		from, err := rootfs.OpenRoot(stage, path.Dir(name))
		if err != nil {
			return err
		}
		defer func() { _ = from.Close() }()
		err = rootfs.RenameNoReplace(from, leaf, parent, leaf)
		if errors.Is(err, fs.ErrExist) {
			// The final recapture verifies all existing files as well.
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	if err = dirs.sync(dst.Home); err != nil {
		return err
	}
	return check(dst.Home)
}
