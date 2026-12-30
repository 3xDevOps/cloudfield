package gitengine

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// VerifyCapturedCopy reads one stopped checkout from an immutable copy.
// open must confine every file and directory to that copy. Git sees only
// the private scratch repositories, with fresh configuration and no hooks.
func VerifyCapturedCopy(ctx context.Context, run *domain.Run, receipts []artifact.Receipt, open func(string) (*os.File, error)) (err error) {
	if len(run.Extras) != 0 || !validObjectID(run.BaseCommit) {
		return errInvalidCapture
	}
	dir, err := os.MkdirTemp("", "cloudfield-capture-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, e.Close()) }()
	sidecar, err := e.runMetaPath(run.ID)
	if err != nil {
		return err
	}
	repo, err := e.repoPath(run.WorkspaceID)
	if err != nil {
		return err
	}
	archive := savedRepo(repo, run.ID)
	src := captureCopy{dir, open}
	if err = src.copy(ctx, sidecar); err != nil {
		return err
	}
	format := "sha1"
	if len(run.BaseCommit) == 64 {
		format = "sha256"
	}
	for _, path := range []string{repo, archive} {
		if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--template=", "--object-format="+format, path); err != nil {
			return err
		}
	}
	for _, path := range []string{repo, archive} {
		for _, name := range []string{"HEAD", "objects"} {
			if err = src.copy(ctx, filepath.Join(path, name)); err != nil {
				return err
			}
		}
	}
	// The private archive may borrow the workspace, and nothing else.
	if _, err = os.Stat(filepath.Join(repo, "objects", "info", "alternates")); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(errInvalidCapture, err)
	}
	alternate, err := os.ReadFile(filepath.Join(archive, "objects", "info", "alternates"))
	if err != nil || string(alternate) != "../../../objects\n" {
		return errors.Join(errInvalidCapture, err)
	}
	base := savedBaseRef(run.ID, run.BaseCommit)
	refs := []string{filepath.Join(repo, "packed-refs"), filepath.Join(archive, "packed-refs"), pinsPath(repo, base)}
	var tree, carry string
	for _, receipt := range receipts {
		digest := hex.EncodeToString(receipt.Manifest[:])
		var manifests string
		switch receipt.Kind {
		case "tree":
			tree, manifests = digest, captureDir(archive, run.ID)
			refs = append(refs, pinsPath(archive, capturePrefix(run.ID)+tree+captureTree))
		case "carry":
			carry, manifests = digest, carryDir(archive, run.ID)
			refs = append(refs, pinsPath(archive, carryPrefix(run.ID)+carry))
		default:
			return errInvalidCapture
		}
		for _, name := range []string{carryLatest, digest + ".json"} {
			if err = src.copy(ctx, filepath.Join(manifests, name)); err != nil {
				return err
			}
		}
	}
	// Each required ref may be loose or packed.
	for _, path := range refs {
		if err = src.copy(ctx, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	m, err := readCapture(archive, run.ID, tree)
	if err != nil || m.Carry != carry || m.Base != run.BaseCommit {
		return errors.Join(errInvalidCapture, err)
	}
	pin, err := e.refTip(ctx, repo, base)
	if err != nil || pin != run.BaseCommit {
		return errors.Join(errInvalidCapture, err)
	}
	if _, err = e.git(ctx, repo, "rev-list", "--objects", "--quiet", pin); err != nil {
		return err
	}
	return e.VerifyCaptured(ctx, run, receipts)
}

type captureCopy struct {
	dir  string
	open func(string) (*os.File, error)
}

func (s captureCopy) copy(ctx context.Context, dst string) error {
	rel, err := filepath.Rel(s.dir, dst)
	if err != nil || !filepath.IsLocal(rel) {
		return errInvalidCapture
	}
	f, err := s.open(rel)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err = os.MkdirAll(dst, 0700); err != nil {
			return err
		}
		return eachOpenEntry(ctx, f, func(d fs.DirEntry) error {
			name := d.Name()
			switch folder := filepath.Base(dst); {
			case folder == "objects":
				if name != "info" && name != "pack" && !isHex(name, 2) {
					return nil
				}
			case folder == "info":
				if name != "alternates" {
					return nil
				}
			case folder == "pack":
				if ext := filepath.Ext(name); (ext != ".idx" && ext != ".pack") || !strings.HasPrefix(name, "pack-") {
					return nil
				}
			case isHex(folder, 2):
				if !validObjectID(folder + name) {
					return nil
				}
			}
			return s.copy(ctx, filepath.Join(dst, name))
		})
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("gitengine: expected a regular file at %s", rel)
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, contextReader{ctx, f})
	return errors.Join(err, out.Close())
}
