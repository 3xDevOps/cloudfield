package workerdisks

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

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func draftRun(run string) bool {
	kind, ok := vmkind.WorkerSandbox(run)
	return ok && kind == vmkind.Terminal
}

func (p *Provider) draftPaths(b hostvm.Binding) (root, disk string, err error) {
	if !draftRun(b.Run) || b.Generation < 1 || b.Create == "" || b.Checkout != nil {
		return "", "", errors.New("worker disks: expected a terminal create without a checkout")
	}
	root, err = p.root(b.Team)
	if err != nil {
		return "", "", err
	}
	disk = filepath.Join(statePath(root, b.Run, b.Generation), stateDisk)
	for _, path := range []string{claimPath(root, b.Run), recordPath(root, b.Run), tiePath(root, b.Run), disk} {
		if err = plainUnder(p.dataDir, path); err != nil {
			return "", "", err
		}
		info, statErr := os.Lstat(path)
		if !errors.Is(statErr, fs.ErrNotExist) && (statErr != nil || !info.Mode().IsRegular()) {
			return "", "", errors.Join(statErr, errors.New("worker disks: expected a private draft file"))
		}
	}
	return root, disk, nil
}

// The disk belongs to just one create. Check the verified file's identity
// before boot without re-reading the image during admission.
func draftFile(path string) (string, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return "", err
	}
	if st.Mode != unix.S_IFREG|0o600 || st.Nlink != 1 || st.Size != vm.DraftDiskBytes {
		return "", errors.New("worker disks: expected one private draft disk")
	}
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d", st.Dev, st.Ino, st.Uid, st.Gid, st.Mtim.Nano(), st.Ctim.Nano()), nil
}

// StageDraft runs under the same turn as create and removal. The first
// generation starts empty. Every later one needs the full retained disk.
func (p *Provider) StageDraft(ctx context.Context, b hostvm.Binding, image *Image) error {
	root, disk, err := p.draftPaths(b)
	if err != nil {
		return err
	}
	if (image == nil) != (b.Generation == 1) || image != nil && (image.Data == nil || image.File != "" || image.Blocks || image.Size != vm.DraftDiskBytes || image.Digest == [sha256.Size]byte{}) {
		return errors.New("worker disks: expected a fresh draft or a complete raw restore")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	want := recordOf(b)
	if image != nil {
		want.DraftDigest = hex.EncodeToString(image.Digest[:])
	}
	held, _, bound, err := p.binding(b.Team, b.Run)
	if err != nil {
		return err
	}
	if bound {
		if held.DraftDigest != want.DraftDigest {
			return errors.New("worker disks: a different draft was staged")
		}
		_, err = p.Draft(ctx, b)
		return err
	}
	if err = p.claimRecord(root, want); err != nil {
		return err
	}
	dir := filepath.Dir(disk)
	_, err = os.Lstat(disk)
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	case image == nil:
		if err == nil {
			return errors.New("worker disks: fresh terminal already has a disk")
		}
	case err == nil:
		// A stop after rename but before binding left this create's disk.
		if _, err = draftFile(disk); err != nil {
			return err
		}
		f, openErr := os.Open(disk)
		if openErr != nil {
			return openErr
		}
		_, err = io.Copy(io.Discard, artifact.VerifiedDisk(environmentReader{ctx, f}, image.Digest, image.Size))
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	default:
		raw := *image
		raw.Data = environmentReader{ctx, raw.Data}
		received, done, receiveErr := p.receive(dir, b, raw)
		if receiveErr != nil {
			return receiveErr
		}
		defer done()
		if err = unix.Renameat2(unix.AT_FDCWD, received, unix.AT_FDCWD, disk, unix.RENAME_NOREPLACE); err != nil {
			return err
		}
	}
	if image != nil {
		if want.DraftFile, err = draftFile(disk); err != nil {
			return err
		}
		if err = syncDir(dir); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return want.bind(root)
}

// Draft resolves only the private state directory of this terminal create.
func (p *Provider) Draft(ctx context.Context, b hostvm.Binding) (string, error) {
	root, disk, err := p.draftPaths(b)
	if err != nil {
		return "", err
	}
	rec, _, err := p.readBinding(b.Team, b.Run)
	if err != nil {
		return "", err
	}
	if _, removing, readErr := readTie(root, b.Run); readErr != nil || removing {
		return "", errors.Join(readErr, errors.New("worker disks: draft removal pending"))
	}
	claim, ok, err := readClaim(root, b.Run)
	want := recordOf(b)
	info, errDir := os.Lstat(filepath.Dir(disk))
	if err != nil || !ok || errDir != nil || !info.IsDir() {
		return "", errors.Join(err, errDir, errors.New("worker disks: missing draft claim or directory"))
	}
	if b.Generation == 1 {
		if _, err = os.Lstat(disk); !errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("worker disks: fresh terminal already has a disk")
		}
	} else {
		if len(rec.DraftDigest) != sha256.Size*2 {
			return "", errors.New("worker disks: missing draft digest")
		}
		want.DraftDigest = rec.DraftDigest
		if want.DraftFile, err = draftFile(disk); err != nil {
			return "", err
		}
	}
	if rec != want || claim.DraftFile != "" {
		return "", errors.New("worker disks: draft changed before create")
	}
	want.DraftFile = ""
	if claim != want {
		return "", errors.New("worker disks: draft claimed for another create")
	}
	return filepath.Dir(disk), ctx.Err()
}
