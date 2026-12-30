package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native/binding"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// Profile is the stopped private home and, for a Codex VM, the separate
// directory mounted at the profile's SQLite location.
type Profile struct {
	Home, VM *os.Root
}

// Profiles keeps sealed copies in a private directory on the controller.
type Profiles struct{ Dir string }

type Ref = binding.Ref

func profilePin(previous, manifest artifact.Digest) artifact.Digest {
	return sha256.Sum256(append(previous[:], manifest[:]...))
}

type profileReader struct {
	ctx context.Context
	io.Reader
}

func (r profileReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}

func writeProfileFile(ctx context.Context, dir, name string, r io.Reader) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, profileReader{ctx, r})
	return errors.Join(err, f.Sync(), f.Close())
}

func checkedProfileFile(f *os.File, err error) (*os.File, error) {
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errors.Join(errManifest, err, f.Close())
	}
	return f, nil
}

func (p Profiles) capture(ctx context.Context, src Profile, scope Scope) (Frozen, artifact.Digest, error) {
	if err := ctx.Err(); err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	if p.Dir == "" || src.Home == nil || (src.VM != nil) != scope.CodexVM || scope.Wake == 0 || !supported(scope) {
		return Frozen{}, artifact.Digest{}, errManifest
	}
	if scope.Adapter != "codex" {
		return Capture(src.Home, scope)
	}
	// SQLite may update its shared-memory index even on a read-only
	// connection. Open only a disposable copy of the stopped database.
	db := src.VM
	if db == nil {
		var err error
		db, err = rootfs.OpenRoot(src.Home, ".codex")
		if err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
		defer func() { _ = db.Close() }()
	}
	tmp, err := os.MkdirTemp(p.Dir, ".sqlite-")
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	entries, err := fs.ReadDir(db.FS(), ".")
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "state_") {
			continue
		}
		switch name {
		case codexState, codexState + "-wal", codexState + "-shm":
		default:
			return Frozen{}, artifact.Digest{}, errCodex
		}
		f, openErr := checkedProfileFile(rootfs.Open(db, name))
		if openErr != nil {
			return Frozen{}, artifact.Digest{}, openErr
		}
		if err = errors.Join(writeProfileFile(ctx, tmp, name, f), f.Close()); err != nil {
			return Frozen{}, artifact.Digest{}, err
		}
	}
	src.VM, err = os.OpenRoot(tmp)
	if err != nil {
		return Frozen{}, artifact.Digest{}, err
	}
	defer func() { _ = src.VM.Close() }()
	return src.capture(scope)
}

// Save takes a frozen home and the complete, sealed item log, if any.
// A retry can only reuse the same directory after a full readback.
func (p Profiles) Save(ctx context.Context, src Profile, scope Scope, previous artifact.Digest, history io.Reader) (Ref, error) {
	if (history == nil) != (scope.ACPHistory == (artifact.Digest{})) {
		return Ref{}, errManifest
	}
	frozen, digest, err := p.capture(ctx, src, scope)
	if err != nil {
		return Ref{}, err
	}
	ref := Ref{Scope: scope, Previous: previous, Pin: profilePin(previous, digest)}
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = root.Close() }()
	tmp, err := os.MkdirTemp(p.Dir, ".profile-")
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err = writeProfileFile(ctx, tmp, "manifest.json", bytes.NewReader(frozen.Record)); err != nil {
		return Ref{}, err
	}
	for id, data := range frozen.Objects {
		if err = writeProfileFile(ctx, tmp, hex.EncodeToString(id[:]), bytes.NewReader(data)); err != nil {
			return Ref{}, err
		}
	}
	if history != nil {
		if err = writeProfileFile(ctx, tmp, "items.jsonl", history); err != nil {
			return Ref{}, err
		}
	}
	staged := filepath.Base(tmp)
	if _, err = readProfile(ctx, root, staged, ref); err != nil {
		return Ref{}, err
	}
	if err = (restoreDirs{staged: true}).sync(root); err != nil {
		return Ref{}, err
	}
	err = rootfs.RenameNoReplace(root, staged, root, hex.EncodeToString(ref.Pin[:]))
	if errors.Is(err, fs.ErrExist) {
		err = p.Verify(ctx, ref)
	}
	if err != nil {
		return Ref{}, err
	}
	if err = (restoreDirs{".": true}).sync(root); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

func readProfile(ctx context.Context, parent *os.Root, name string, ref Ref) (Frozen, error) {
	root, err := rootfs.OpenRoot(parent, name)
	if err != nil {
		return Frozen{}, err
	}
	defer func() { _ = root.Close() }()
	return readFrozen(ctx, ref, func(file string) (*os.File, error) {
		if file == "." {
			return root.Open(".")
		}
		return rootfs.Open(root, file)
	})
}

// VerifyCopy reads a sealed selection on an independent volume. The caller
// confines each open beneath the copied profiles directory, including the
// open of the directory named by the pin.
func VerifyCopy(ctx context.Context, ref Ref, open func(string) (*os.File, error)) error {
	if open == nil {
		return errManifest
	}
	dir := hex.EncodeToString(ref.Pin[:])
	_, err := readFrozen(ctx, ref, func(name string) (*os.File, error) {
		return open(filepath.Join(dir, name))
	})
	return err
}

func readFrozen(ctx context.Context, ref Ref, open func(string) (*os.File, error)) (Frozen, error) {
	if err := ctx.Err(); err != nil {
		return Frozen{}, err
	}
	if ref.Scope.Wake == 0 || !supported(ref.Scope) {
		return Frozen{}, errManifest
	}
	read := func(file string, limit int64) ([]byte, error) {
		f, err := checkedProfileFile(open(file))
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(profileReader{ctx, f}, limit+1))
		if int64(len(data)) > limit {
			err = errManifest
		}
		return data, errors.Join(err, f.Close())
	}
	record, err := read("manifest.json", maxHistory)
	if err != nil {
		return Frozen{}, err
	}
	digest := sha256.Sum256(record)
	var m Manifest
	if profilePin(ref.Previous, digest) != ref.Pin || json.Unmarshal(record, &m) != nil || m.Scope != ref.Scope || len(m.Files) > 1024 {
		return Frozen{}, errManifest
	}
	frozen := Frozen{Record: record, Objects: make(map[artifact.Digest][]byte)}
	for _, file := range m.Files {
		if _, ok := frozen.Objects[file.Digest]; ok {
			continue
		}
		data, readErr := read(hex.EncodeToString(file.Digest[:]), file.Size)
		if readErr != nil {
			return Frozen{}, readErr
		}
		frozen.Objects[file.Digest] = data
	}
	want := 1 + len(frozen.Objects)
	var history io.Reader
	if ref.Scope.ACPHistory != (artifact.Digest{}) {
		f, openErr := checkedProfileFile(open("items.jsonl"))
		if openErr != nil {
			return Frozen{}, openErr
		}
		defer func() { _ = f.Close() }()
		history = profileReader{ctx, f}
		want++
	}
	dir, err := open(".")
	if err != nil {
		return Frozen{}, err
	}
	entries, err := dir.Readdirnames(want + 1)
	if err = errors.Join(err, dir.Close()); err != nil {
		return Frozen{}, err
	}
	if len(entries) != want {
		return Frozen{}, errManifest
	}
	if err = frozen.Verify(ref.Scope, digest, history); err != nil {
		return Frozen{}, err
	}
	return frozen, ctx.Err()
}

func (p Profiles) load(ctx context.Context, ref Ref) (Frozen, error) {
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return Frozen{}, err
	}
	defer func() { _ = root.Close() }()
	return readProfile(ctx, root, hex.EncodeToString(ref.Pin[:]), ref)
}

func (p Profiles) Verify(ctx context.Context, ref Ref) error {
	_, err := p.load(ctx, ref)
	return err
}

// Check also reads the restored profile and controller log before resume.
func (p Profiles) Check(ctx context.Context, src Profile, ref Ref, history io.Reader) error {
	if err := p.Verify(ctx, ref); err != nil {
		return err
	}
	frozen, digest, err := p.capture(ctx, src, ref.Scope)
	if err != nil {
		return err
	}
	if profilePin(ref.Previous, digest) != ref.Pin {
		return errManifest
	}
	if history != nil {
		history = profileReader{ctx, history}
	}
	return frozen.Verify(ref.Scope, digest, history)
}

// Restore requires fresh private staging, with a trusted initialized
// database for Codex. Discard the staging directories on any error.
func (p Profiles) Restore(ctx context.Context, dst Profile, ref Ref) error {
	if dst.Home == nil || (dst.VM != nil) != ref.Scope.CodexVM {
		return errManifest
	}
	frozen, err := p.load(ctx, ref)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(frozen.Record)
	if dst.VM == nil {
		return frozen.Restore(dst.Home, ref.Scope, digest)
	}
	return frozen.restore(dst, ref.Scope, digest)
}
