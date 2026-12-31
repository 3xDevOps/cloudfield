//go:build linux

package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

const packDigestPrefix = "sha256:"

// FirstCheckout is what binds the checkout a new session starts from to
// the link of its reserved worker: the worker makes it from the pack of
// the session's base commit, where only the create of exactly Run,
// Generation and Create finds it. A session that returns after its
// release is staged from its saved disks under the same binding. Every
// field but Blocks is set, except that discard and environment need no pack.
type FirstCheckout struct {
	Links *workeradmission.Links[*HostConn]
	Scope workeradmission.Scope
	// Order is the order the worker takes the create under.
	Order      workeradmission.Entry
	Run        domain.RunID
	Generation int64
	// Create is the ID of the create statement the controller reserved.
	Create string
	// Checkout is the checkout as the create's spec names it. Its pack
	// digest is that of Pack's bytes.
	Checkout *hostpb.CheckoutStage
	// Pack opens the pack of the checkout's base commit, PackSize bytes,
	// the same at every attempt.
	Pack     func() (io.ReadCloser, error)
	PackSize int64
	// Check answers an error unless the worker, the generation and the
	// create are still the session's reserved placement.
	Check func(context.Context) error
	// Blocks sends saved disks in blocks. It is set for a machine joined to
	// this server.
	Blocks bool
}

// step is the header of one step of f and what sends it: a
// replacement's own exchange, which asks ForCreate for exactly the order
// and Check before a byte is sent and again before the worker is told to
// keep what it received, on one connection.
func (f FirstCheckout) step(op string) (linkwire.Header, *replacementWorker, error) {
	c := f.Checkout
	switch {
	case f.Links == nil || f.Order.Worker == "" || f.Run == "" || f.Generation < 1 || f.Create == "" || c == nil || f.Check == nil ||
		(op != linkwire.OpDiscard && op != linkwire.OpEnvironment && f.Pack == nil):
		return linkwire.Header{}, nil, errors.New("sshd: a first checkout names its links and order, its session, generation and create, its checkout with the pack, and its check")
	case c.GetBranch() == "" || c.GetBaseBranch() == "" || c.GetBranch() == c.GetBaseBranch() || !filepath.IsAbs(c.GetTarget()):
		return linkwire.Header{}, nil, errors.New("sshd: a first checkout names its branch, another base branch and its place in the VM")
	}
	checkout, err := proto.Marshal(c)
	w := &replacementWorker{r: Replacement{Links: f.Links, Scope: f.Scope, Order: f.Order, Check: f.Check}}
	return linkwire.Header{Op: op, Run: string(f.Run), Generation: f.Generation, Create: f.Create, Checkout: checkout}, w, err
}

// Send has the worker make the checkout and returns nil once the worker
// answered that it keeps it. It sends no create. After ErrStageUnknown the
// worker may hold the checkout: the caller sends exactly the same again
// or reconciles, and never stages the session for another create.
func (f FirstCheckout) Send(ctx context.Context) error {
	h, w, err := f.step(linkwire.OpFresh)
	if err != nil {
		return err
	}
	pack, err := f.pack(&h)
	if err != nil {
		return err
	}
	defer func() { _ = pack.Close() }()
	return w.exchange(ctx, h, stageBody{data: pack, size: f.PackSize})
}

// SendEnvironment stages a member's selected base and program after the
// checkout of this create. With bulk copy, each source also supplies ReadAt.
func (f FirstCheckout) SendEnvironment(ctx context.Context, member string, version uint64, base, program *linkwire.Image, baseData, programData io.Reader) error {
	h, w, err := f.step(linkwire.OpEnvironment)
	if err != nil {
		return err
	}
	if f.Blocks || baseData == nil || programData == nil {
		return errors.New("sshd: a worker environment needs both raw disks on a certified worker link")
	}
	h.Member, h.Version, h.Base, h.Program = member, version, base, program
	if err = h.Check(); err != nil {
		return err
	}
	return w.exchange(ctx, h, stageBody{data: baseData, size: base.Size}, stageBody{data: programData, size: program.Size})
}

// pack names the pack in h by the checkout's digest and opens it.
func (f FirstCheckout) pack(h *linkwire.Header) (io.ReadCloser, error) {
	digest, named := strings.CutPrefix(f.Checkout.GetPackDigest(), packDigestPrefix)
	h.Pack = &linkwire.Image{Size: f.PackSize, Digest: digest}
	if _, err := h.Pack.Sum(); err != nil || !named {
		return nil, fmt.Errorf("sshd: a checkout's pack of digest %q: %w", f.Checkout.GetPackDigest(), errors.Join(err, errors.ErrUnsupported))
	}
	pack, err := f.Pack()
	if err != nil {
		return nil, fmt.Errorf("sshd: open a checkout's pack: %w", err)
	}
	return pack, nil
}

// StageSaved has the worker keep the saved disks of a session that
// returns after its release, in place of a first checkout: its state disk
// and its parked checkout, with the pack of that checkout's base commit,
// where only the create of exactly Run, Generation and Create finds
// them. dirs is the state directories the session was made with. Both
// images are read to their end before it returns nil, and the worker
// checks each against the size and digest disks names.
func (f FirstCheckout) StageSaved(ctx context.Context, dirs []string, disks workerrecovery.Restore) error {
	h, w, err := f.step(linkwire.OpStage)
	switch {
	case err != nil:
		return err
	case disks.State == nil || disks.Park == nil || disks.Checkout == nil:
		return errors.New("sshd: a session's saved disks are its state and its parked checkout")
	case disks.Park.Checkout != f.Run:
		return fmt.Errorf("sshd: the parked checkout is %s, not the session's own", disks.Park.Checkout)
	case !slices.Equal(disks.Dirs, dirs):
		return fmt.Errorf("sshd: the state image holds %q, not the directories the session was made with", disks.Dirs)
	}
	h.Dirs, h.State, h.Park = dirs, linkwire.ImageOf(disks.Point.Size, disks.Point.Disk), linkwire.ImageOf(disks.Park.Size, disks.Park.Disk)
	pack, err := f.pack(&h)
	if err != nil {
		return err
	}
	defer func() { _ = pack.Close() }()
	if f.Blocks {
		if disks.CheckoutBlocks == (artifact.Digest{}) {
			return errors.New("sshd: a checkout that goes out in blocks names their digest")
		}
		h.Blocks, h.Park.Digest = artifact.BlockSize, hex.EncodeToString(disks.CheckoutBlocks[:])
	}
	return w.exchange(ctx, h, stageBody{disks.State, disks.Point.Size, f.Blocks}, stageBody{disks.Checkout, disks.Park.Size, f.Blocks}, stageBody{data: pack, size: f.PackSize})
}

// Discard has the worker remove what Send staged, for a create that was
// never made. The worker refuses it for anything bound to a VM or made
// into one.
func (f FirstCheckout) Discard(ctx context.Context) error {
	h, w, err := f.step(linkwire.OpDiscard)
	if err != nil {
		return err
	}
	return w.exchange(ctx, h)
}

// SpoolPack writes what write produces to a new file in dir that only
// this server's user reads, synced, and returns its path, its size and
// the digest a CheckoutStage names it by. The caller removes the file.
func SpoolPack(dir string, write func(io.Writer) error) (string, int64, string, error) {
	f, err := os.CreateTemp(dir, "pack-*")
	if err != nil {
		return "", 0, "", fmt.Errorf("sshd: spool a checkout's pack: %w", err)
	}
	sum := sha256.New()
	size, err := spool(f, sum, write)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", 0, "", fmt.Errorf("sshd: spool a checkout's pack: %w", errors.Join(err, os.Remove(f.Name())))
	}
	return f.Name(), size, packDigestPrefix + hex.EncodeToString(sum.Sum(nil)), nil
}

func spool(f *os.File, sum io.Writer, write func(io.Writer) error) (int64, error) {
	if err := write(io.MultiWriter(f, sum)); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
