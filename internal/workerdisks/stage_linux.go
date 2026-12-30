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

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
)

// Image is one disk image as a controller sends it: its bytes, and the
// length and SHA-256 they must have. File is the file on this machine that
// Data reads, where the caller has checked its bytes and gives it away: it
// is moved and not read again.
type Image struct {
	File string
	// Blocks says that Digest is the image's artifact.BlocksDigest.
	Blocks bool
	Data   io.Reader
	Size   int64
	Digest [sha256.Size]byte
}

// receive reads all of image into a new file in dir, one of the files kept
// only while b's create is staged, and returns its path. Bytes that are not
// of the image's length and digest leave no file. done removes the file.
func (p *Provider) receive(dir string, b hostvm.Binding, image Image) (path string, done func(), err error) {
	if image.Data == nil || image.Size <= 0 || image.Digest == [sha256.Size]byte{} {
		return "", nil, errors.New("worker disks: an image has its bytes, its length and its digest")
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	tmp, remove, err := p.scratch(dir, b)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			remove()
		}
	}()
	if image.File != "" && os.Rename(image.File, tmp.Name()) == nil {
		return tmp.Name(), remove, tmp.Close()
	}
	if image.Blocks {
		// Only such a file is given, and its digest is checked at its use.
		return "", nil, errors.New("worker disks: an image named by its blocks is a file on this filesystem")
	}
	if err = image.WriteRaw(tmp); err != nil {
		return "", nil, err
	}
	return tmp.Name(), remove, nil
}

// WriteRaw writes Data sparsely to a new empty disk and verifies its
// length and SHA-256. It closes disk on every return, including failure.
func (image Image) WriteRaw(disk *os.File) error {
	sum := sha256.New()
	// One byte more than the image has is read, so a longer one is seen.
	n, copyErr := copySparse(disk, sum, io.LimitReader(image.Data, image.Size+1))
	if err := errors.Join(copyErr, disk.Sync(), disk.Close()); err != nil {
		return err
	}
	if n != image.Size || [sha256.Size]byte(sum.Sum(nil)) != image.Digest {
		return errors.New("worker disks: the image's bytes are not of the length and digest it was sent with")
	}
	return nil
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
// disks bound, at any generation, one staged for another create, and a
// state disk that is there already. A joined machine can finish the same
// transfer after a restart if its staged state still matches.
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
	if err = p.claim(root, b); err != nil {
		return err
	}
	dir := statePath(root, b.Run, b.Generation)
	disk := filepath.Join(dir, stateDisk)
	if _, err = os.Lstat(disk); !errors.Is(err, fs.ErrNotExist) {
		if err == nil && state.File != "" {
			return p.StateStaged(b, state.Size, state.Digest)
		}
		return fmt.Errorf("worker disks: session %s generation %d has a state disk already: %w", b.Run, b.Generation, errors.Join(err, fs.ErrExist))
	}
	received, done, err := p.receive(dir, b, state)
	if err != nil {
		return err
	}
	defer done()
	if err = os.Rename(received, disk); err != nil {
		return err
	}
	return syncDir(dir)
}

// StageCheckout makes the checkout of exactly the create b names from
// image, a whole raw image of the session's checkout disk, in place of
// one made anew from the base, and binds b's disks. The pack of the
// checkout's base commit is staged first, as for Prepare. It refuses a
// session that has disks bound already, and one staged for another create.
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
	if err = p.claim(root, b); err != nil {
		return err
	}
	g, _, err := p.git(b.Team)
	if err != nil {
		return err
	}
	stage, err := sharedhost.StageDir(p.dataDir, b.Team)
	if err != nil {
		return err
	}
	received, done, err := p.receive(filepath.Join(root, "received"), b, image)
	if err != nil {
		return err
	}
	defer done()
	ws := domain.WorkspaceID(b.Team.String())
	repo, err := g.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		return err
	}
	if err = p.unpack(ctx, repo, (&hoststage.Stager{Dir: stage}).PackPath(c.GetCommit()), b); err != nil {
		return err
	}
	checkout, branch, err := g.CreateNamedRunCheckoutAt(ctx, ws, domain.RunID(key), c.GetCommit(), c.GetBaseBranch(), c.GetBranch(), c.GetOrigin(), false)
	if err != nil {
		return err
	}
	if branch != c.GetBranch() || checkout != checkoutPath(root, key) {
		return fmt.Errorf("worker disks: the checkout of session %s was made on %q at %s", b.Run, branch, checkout)
	}
	digest := hex.EncodeToString(image.Digest[:])
	if image.Blocks {
		digest = artifact.BlocksName(image.Digest)
	}
	// No VM of this create exists: its disks are not bound yet.
	if err = p.whileStopped(domain.RunID(key), func() error {
		return g.RestoreVMCheckoutDisk(ctx, domain.RunID(key), received, digest, "", "")
	}); err != nil {
		return fmt.Errorf("worker disks: install the checkout of session %s: %w", b.Run, err)
	}
	return bindRecord(root, b)
}

// Discard removes what was staged or prepared for exactly the create b
// names and that no VM was made on: its caller has removed any VM first.
// A session staged for or bound to another create, or at another
// generation, is an error and is kept as it is. A session with nothing
// staged has nothing to remove. Disks that were bound go as a removal of
// the create's own mark: asked again after a stop it goes on from what is
// left, and what another removal left is an error and is kept.
func (p *Provider) Discard(ctx context.Context, b hostvm.Binding) error {
	rec, root, bound, err := p.binding(b.Team, b.Run)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte("discard " + b.Create))
	mark := hex.EncodeToString(sum[:])
	if !bound {
		if _, removing, tieErr := readTie(root, b.Run); tieErr != nil {
			return tieErr
		} else if removing {
			return p.Drop(ctx, b.Team, b.Run, b.Generation, mark)
		}
		claimed, isClaimed, claimErr := readClaim(root, b.Run)
		switch {
		case claimErr != nil || !isClaimed:
			return claimErr
		case claimed.Generation != b.Generation || claimed.Create != b.Create:
			return fmt.Errorf("worker disks: session %s of team %s is staged for another create", b.Run, b.Team)
		}
		return p.clear(ctx, b.Team, b.Run, b.Generation, root, &claimed)
	}
	if rec.Generation != b.Generation || rec.Create != b.Create {
		return fmt.Errorf("worker disks: the disks of session %s of team %s are bound to another create", b.Run, b.Team)
	}
	if err = p.Mark(ctx, b.Team, b.Run, b.Generation, mark); err != nil {
		return err
	}
	return p.Drop(ctx, b.Team, b.Run, b.Generation, mark)
}

// bindRecord publishes b's record, which is what makes its disks ready:
// last, whole, and never over another.
func bindRecord(root string, b hostvm.Binding) error {
	return recordOf(b).bind(root)
}

func (r record) bind(root string) error {
	if err := os.MkdirAll(statePath(root, r.Run, r.Generation), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return publishNew(recordPath(root, r.Run), raw)
}
