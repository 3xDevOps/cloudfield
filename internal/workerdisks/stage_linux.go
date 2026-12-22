package workerdisks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/sharedhost"
)

// Image is one disk image as a controller sends it: its bytes, and the
// length and SHA-256 they must have.
type Image struct {
	Data   io.Reader
	Size   int64
	Digest [sha256.Size]byte
}

// receive reads all of image into a new file in dir and returns its path.
// Bytes that are not of the image's length and digest leave no file.
func receive(dir string, image Image) (path string, err error) {
	if image.Data == nil || image.Size <= 0 || image.Digest == [sha256.Size]byte{} {
		return "", errors.New("worker disks: an image has its bytes, its length and its digest")
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".image-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	sum := sha256.New()
	// One byte more than the image has is read, so a longer one is seen.
	n, copyErr := copySparse(tmp, sum, io.LimitReader(image.Data, image.Size+1))
	if err = errors.Join(copyErr, tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	if n != image.Size || [sha256.Size]byte(sum.Sum(nil)) != image.Digest {
		return "", errors.New("worker disks: the image's bytes are not of the length and digest it was sent with")
	}
	return tmp.Name(), nil
}

// copySparse writes src to dst and to sum, and leaves a hole in dst for
// each megabyte of zeros: a checkout's raw image is as long as its disk
// may grow, and nearly all of it is zeros.
func copySparse(dst *os.File, sum io.Writer, src io.Reader) (n int64, err error) {
	buf := make([]byte, 1<<20)
	zeros := make([]byte, len(buf))
	for {
		read, readErr := io.ReadFull(src, buf)
		chunk := buf[:read]
		if _, err = sum.Write(chunk); err != nil {
			return n, err
		}
		if bytes.Equal(chunk, zeros[:read]) {
			_, err = dst.Seek(int64(read), io.SeekCurrent)
		} else {
			_, err = dst.Write(chunk)
		}
		if err != nil {
			return n, err
		}
		n += int64(read)
		switch {
		case errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF):
			// A hole at the end is no byte of the file until this.
			return n, dst.Truncate(n)
		case readErr != nil:
			return n, readErr
		}
	}
}

// StageState keeps state as the state disk a create of exactly b finds,
// before that create's disks are bound: it refuses a session that has
// disks bound, at any generation, and a state disk that is there already.
// dirs is the directories the controller says the image holds, which are
// this machine's one configured name and no other. Nothing is kept of an
// image whose bytes are not the ones it names.
func (p *Provider) StageState(_ context.Context, b hostvm.Binding, dirs []string, state Image) error {
	_, root, bound, err := p.binding(b.Team, b.Run)
	switch {
	case err != nil:
		return err
	case p.stateName == "" || len(dirs) != 1 || dirs[0] != p.stateName:
		return errors.New("worker disks: the state image does not hold this machine's one state directory")
	case bound:
		return fmt.Errorf("worker disks: session %s of team %s has disks bound already", b.Run, b.Team)
	case b.Generation < 1:
		return errors.New("worker disks: a state disk is of a generation")
	}
	dir := statePath(root, b.Run, b.Generation)
	disk := filepath.Join(dir, stateDisk)
	if _, err = os.Lstat(disk); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("worker disks: session %s generation %d has a state disk already: %w", b.Run, b.Generation, errors.Join(err, fs.ErrExist))
	}
	received, err := receive(dir, state)
	if err != nil {
		return err
	}
	if err = os.Rename(received, disk); err != nil {
		return errors.Join(err, os.Remove(received))
	}
	return syncDir(dir)
}

// StageCheckout makes the checkout of exactly the create b names from
// image, a whole raw image of the session's checkout disk, in place of
// one made anew from the base, and binds b's disks. The pack of the
// checkout's base commit is staged first, as for Prepare. It refuses a
// session that has disks bound already.
func (p *Provider) StageCheckout(ctx context.Context, b hostvm.Binding, image Image) error {
	c := b.Checkout
	if c == nil || sharedhost.ByDigest(c.GetPackDigest(), nil) != nil || c.GetBranch() == "" || c.GetBaseBranch() == "" || b.Create == "" || b.Generation < 1 {
		return errors.New("worker disks: a binding names a generation, a create and a checkout with its pack, its branch and its base branch")
	}
	_, root, bound, err := p.binding(b.Team, b.Run)
	if err != nil {
		return err
	}
	key := checkoutKey(b.Team, b.Run)
	if bound || !guest.ValidCheckoutKey(key) {
		return fmt.Errorf("worker disks: session %s of team %s has disks bound already, or no usable checkout key", b.Run, b.Team)
	}
	g, _, err := p.git(b.Team)
	if err != nil {
		return err
	}
	stage, err := sharedhost.StageDir(p.dataDir, b.Team)
	if err != nil {
		return err
	}
	received, err := receive(filepath.Join(root, "received"), image)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(received) }()
	ws := domain.WorkspaceID(b.Team.String())
	repo, err := g.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		return err
	}
	if err = p.unpack(ctx, repo, (&hoststage.Stager{Dir: stage}).PackPath(c.GetCommit()), c); err != nil {
		return err
	}
	checkout, branch, err := g.CreateNamedRunCheckoutAt(ctx, ws, domain.RunID(key), c.GetCommit(), c.GetBaseBranch(), c.GetBranch(), "", false)
	if err != nil {
		return err
	}
	if branch != c.GetBranch() || checkout != checkoutPath(root, key) {
		return fmt.Errorf("worker disks: the checkout of session %s was made on %q at %s", b.Run, branch, checkout)
	}
	// No VM of this create exists: its disks are not bound yet.
	if err = p.whileStopped(domain.RunID(key), func() error {
		return g.RestoreVMCheckoutDisk(ctx, domain.RunID(key), received, hex.EncodeToString(image.Digest[:]), "", "")
	}); err != nil {
		return fmt.Errorf("worker disks: install the checkout of session %s: %w", b.Run, err)
	}
	return bindRecord(root, b)
}

// Discard removes what was staged or prepared for exactly the create b
// names and that no VM was made on: its caller has removed any VM first.
// Disks bound to another create, or of another generation, are kept.
func (p *Provider) Discard(ctx context.Context, b hostvm.Binding) error {
	rec, root, bound, err := p.binding(b.Team, b.Run)
	if err != nil {
		return err
	}
	if !bound {
		// A checkout and a state disk staged before their binding was
		// written.
		key := checkoutKey(b.Team, b.Run)
		if _, err = os.Lstat(checkoutPath(root, key)); err == nil {
			g, _, gitErr := p.git(b.Team)
			if gitErr != nil {
				return gitErr
			}
			if err = p.whileStopped(domain.RunID(key), func() error { return g.DiscardRunCheckout(ctx, domain.RunID(key)) }); err != nil {
				return fmt.Errorf("worker disks: remove the checkout of session %s: %w", b.Run, err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		dir := statePath(root, b.Run, b.Generation)
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
		if err = os.Remove(filepath.Dir(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil
	}
	if rec.Generation != b.Generation || rec.Create != b.Create {
		return fmt.Errorf("worker disks: the disks of session %s of team %s are bound to another create", b.Run, b.Team)
	}
	sum := sha256.Sum256([]byte("discard " + b.Create))
	mark := hex.EncodeToString(sum[:])
	if err = p.Mark(ctx, b.Team, b.Run, b.Generation, mark); err != nil {
		return err
	}
	return p.Drop(ctx, b.Team, b.Run, b.Generation, mark)
}

// bindRecord writes b's record, which is what makes its disks ready: last,
// and never over another.
func bindRecord(root string, b hostvm.Binding) error {
	if err := os.MkdirAll(statePath(root, b.Run, b.Generation), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(recordOf(b))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(recordPath(root, b.Run)), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(recordPath(root, b.Run), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return errors.Join(err, f.Sync(), f.Close())
}
