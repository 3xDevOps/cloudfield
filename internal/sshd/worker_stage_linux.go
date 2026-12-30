//go:build linux

package sshd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerreplace"
)

var (
	// ErrStageMoved is a step whose destination linked again, or was
	// admitted on another connection, while the step ran.
	ErrStageMoved = errors.New("the destination's link is not the one the transfer began on")
	// ErrStageUnknown is a step the worker was told to keep and whose
	// answer did not arrive: the worker may or may not hold it.
	ErrStageUnknown = errors.New("the worker's answer to the commit was lost")
)

// stageWatch is how often a step under way asks whether its connection
// is still the host's.
const stageWatch = 20 * time.Millisecond

// Replacement is what binds one replacement to the link of its reserved
// destination. Every field is set.
type Replacement struct {
	Links *workeradmission.Links[*HostConn]
	Scope workeradmission.Scope
	// Order is the order the destination takes the create under.
	Order workeradmission.Entry
	Dst   workerrecovery.Target
	// Create is the ID of the create statement the controller reserved for
	// Dst's session at Dst's generation.
	Create string
	// SendCreate and SendFirstBoot send the reserved create of the VM and
	// its first boot, as the one sender of that generation's calls does:
	// on the link ForCreate gives for exactly Order when each is sent.
	SendCreate, SendFirstBoot func(ctx context.Context) (*hostpb.CallReply, error)
	Checkout                  *hostpb.CheckoutStage
	// Dirs is the state directories the controller made the session with.
	Dirs []string
	// Pack is the pack of the checkout's base commit.
	Pack []byte
	// Check answers an error unless the source is fenced and Dst is still
	// the reserved placement.
	Check func(context.Context) error
}

// replacementWorker is workerreplace.Worker for one Replacement. Every
// step asks ForCreate for exactly the order, also where the destination
// holds nothing of the team yet, and asks Check: both before a byte is
// sent and again before the worker is told to keep what it received. One
// connection carries a step from its start to its end.
type replacementWorker struct{ r Replacement }

// Worker is the destination of r as workerreplace reaches it.
func (r Replacement) Worker() (workerreplace.Worker, error) {
	if r.Links == nil || r.Create == "" || r.SendCreate == nil || r.SendFirstBoot == nil || r.Checkout == nil || r.Check == nil {
		return nil, errors.New("sshd: a replacement names its links, its create with what sends it and its first boot, its checkout and its check")
	}
	return &replacementWorker{r: r}, nil
}

func (w *replacementWorker) header(op string, dst workerrecovery.Target) (linkwire.Header, error) {
	r := w.r
	if dst != r.Dst || dst.Worker != r.Order.Worker || dst.Source.Team != r.Scope.Team {
		return linkwire.Header{}, fmt.Errorf("the link is bound to another replacement than %s generation %d on %s", dst.Source.Run, dst.Generation, dst.Worker)
	}
	checkout, err := proto.Marshal(r.Checkout)
	return linkwire.Header{Op: op, Run: string(dst.Source.Run), Generation: dst.Generation, Create: r.Create, Checkout: checkout}, err
}

// stageBody is one image as the controller's recovery hands it over, sent
// as linkwire.SendBlocks writes it where blocks is set.
type stageBody struct {
	data   io.Reader
	size   int64
	blocks bool
}

// send writes exactly the image's size and reads data to its end, which
// the recovery's Install requires. Nothing past the size is sent.
func (b stageBody) send(ch io.Writer) error {
	var err error
	if b.blocks {
		err = linkwire.SendBlocks(ch, b.data, b.size, nil)
	} else {
		_, err = io.CopyN(ch, b.data, b.size)
	}
	if err != nil {
		return fmt.Errorf("send an image of %d bytes: %w", b.size, err)
	}
	more, err := io.Copy(io.Discard, b.data)
	if err == nil && more != 0 {
		err = fmt.Errorf("the image is %d bytes longer than its size", more)
	}
	return err
}

func (w *replacementWorker) pack() (*linkwire.Image, stageBody) {
	pack := w.r.Pack
	return linkwire.ImageOf(int64(len(pack)), sha256.Sum256(pack)), stageBody{data: bytes.NewReader(pack), size: int64(len(pack))}
}

func (w *replacementWorker) Stage(ctx context.Context, dst workerrecovery.Target, disks workerrecovery.Restore) error {
	h, err := w.header(linkwire.OpStage, dst)
	switch {
	case err != nil:
		return err
	case !slices.Equal(disks.Dirs, w.r.Dirs):
		return fmt.Errorf("the state image holds %q, not the directories the session was made with", disks.Dirs)
	case disks.State == nil || (disks.Park == nil) != (disks.Checkout == nil):
		return errors.New("a restore has its state, and a parked checkout with its image or neither")
	}
	h.Dirs, h.State = disks.Dirs, linkwire.ImageOf(disks.Point.Size, disks.Point.Disk)
	bodies := []stageBody{{data: disks.State, size: disks.Point.Size}}
	if disks.Park != nil {
		if disks.Park.Checkout != dst.Source.Run {
			return fmt.Errorf("the parked checkout is %s, not the session's own", disks.Park.Checkout)
		}
		// The worker makes no checkout, a parked one neither, without the
		// pack of its base commit, and no step follows a park to bring it.
		image, body := w.pack()
		h.Park, h.Pack = linkwire.ImageOf(disks.Park.Size, disks.Park.Disk), image
		bodies = append(bodies, stageBody{data: disks.Checkout, size: disks.Park.Size}, body)
	}
	return w.exchange(ctx, h, bodies...)
}

// StageDraft stages a private state disk without a checkout or Git pack.
func (r Replacement) StageDraft(ctx context.Context, disks *workerrecovery.Restore) error {
	dst := r.Dst
	if r.Links == nil || r.Check == nil || dst.Worker != r.Order.Worker || dst.Source.Team != r.Scope.Team {
		return errors.New("invalid draft destination")
	}
	h := linkwire.Header{Op: linkwire.OpDraft, Run: string(dst.Source.Run), Generation: dst.Generation, Create: r.Create}
	var bodies []stageBody
	if disks != nil {
		if disks.State == nil || disks.Park != nil || disks.Checkout != nil || !slices.Equal(disks.Dirs, []string{"draft"}) ||
			disks.Point.Run != dst.Source.Run || disks.Point.Generation != dst.Source.Generation || dst.Generation <= dst.Source.Generation {
			return errors.New("invalid draft state")
		}
		h.State = linkwire.ImageOf(disks.Point.Size, disks.Point.Disk)
		bodies = []stageBody{{data: artifact.VerifiedDisk(disks.State, disks.Point.Disk, disks.Point.Size), size: disks.Point.Size}}
	}
	if err := h.Check(); err != nil {
		return err
	}
	return (&replacementWorker{r: r}).exchange(ctx, h, bodies...)
}

func (w *replacementWorker) Fresh(ctx context.Context, dst workerrecovery.Target) error {
	h, err := w.header(linkwire.OpFresh, dst)
	if err != nil {
		return err
	}
	image, body := w.pack()
	h.Pack = image
	return w.exchange(ctx, h, body)
}

func (w *replacementWorker) Discard(ctx context.Context, dst workerrecovery.Target) error {
	h, err := w.header(linkwire.OpDiscard, dst)
	if err != nil {
		return err
	}
	return w.exchange(ctx, h)
}

// current is the connection of the link a create of exactly the order
// goes on now, while Check holds.
func (w *replacementWorker) current(ctx context.Context) (*HostConn, error) {
	if err := w.r.Check(ctx); err != nil {
		return nil, err
	}
	k, err := w.r.Links.ForCreate(w.r.Scope, w.r.Order)
	if err != nil {
		return nil, err
	}
	return k.Conn, nil
}

// still is nil while the connection a create of exactly the order goes on
// is on, and Check holds.
func (w *replacementWorker) still(ctx context.Context, on *HostConn) error {
	again, err := w.current(ctx)
	switch {
	case err != nil:
		return err
	case !again.Same(on) || !on.Current():
		return ErrStageMoved
	}
	return nil
}

func (w *replacementWorker) exchange(ctx context.Context, h linkwire.Header, bodies ...stageBody) error {
	on, err := w.current(ctx)
	if err != nil {
		return err
	}
	ch, closed, err := on.OpenCopyControl(ctx, []byte(linkwire.StageStream))
	if err != nil {
		return err
	}
	// The stream ends with its caller, and as soon as its connection is
	// no longer the host's.
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		tick := time.NewTicker(stageWatch)
		defer tick.Stop()
		for on.Current() {
			select {
			case <-done:
				return
			case <-ctx.Done():
				_ = ch.Close()
				return
			case <-tick.C:
			}
		}
		_ = ch.Close()
	}()
	defer func() {
		close(done)
		<-watched
		_ = ch.Close()
	}()

	copies := on.Copies(w.r.Scope, ch, closed)
	h.Copy = copies != nil && len(bodies) > 0
	err = linkwire.WriteHeader(ch, h)
	checked := h.Op == linkwire.OpEnvironment || h.Op == linkwire.OpDraft
	if err == nil && checked {
		answer, readErr := linkwire.ReadLine(ch)
		if readErr != nil {
			return fmt.Errorf("read the worker's %s admission: %w", h.Op, readErr)
		}
		if answer != linkwire.Ready {
			return fmt.Errorf("the worker refused the %s transfer", h.Op)
		}
	}
	for i, body := range bodies {
		if err != nil {
			break
		}
		if h.Copy || checked {
			if err = w.still(ctx, on); err != nil {
				return err
			}
		}
		if !h.Copy {
			if h.Op == linkwire.OpEnvironment {
				image := [...]*linkwire.Image{h.Base, h.Program}[i]
				digest, sumErr := image.Sum()
				if sumErr != nil {
					return sumErr
				}
				body.data = artifact.VerifiedDisk(body.data, digest, image.Size)
			}
			err = body.send(ch)
			continue
		}
		part := "pack"
		if h.State != nil {
			part = [...]string{"state", "park", "pack"}[i]
		} else if h.Op == linkwire.OpEnvironment {
			part = [...]string{"base", "program"}[i]
		}
		err = copies.Send(ctx, h.StageImage(part), body.data)
	}
	if err != nil && h.Blocks == 0 {
		return err
	}
	if err != nil {
		// A machine that is out of room says so and reads no further. One
		// that waits for the rest answers once there is none.
		_ = ch.CloseWrite()
	}
	noRoom := func() error {
		return fmt.Errorf("machine %s has not enough free disk for the files of session %s", w.r.Order.Worker, h.Run)
	}
	switch answer, readErr := linkwire.ReadLine(ch); {
	case readErr == nil && answer == linkwire.NoRoom:
		return noRoom()
	case err != nil:
		return err
	case readErr != nil:
		return fmt.Errorf("the worker's answer to %s of %s generation %d was lost: %w", h.Op, h.Run, h.Generation, readErr)
	case answer != linkwire.Taken:
		return fmt.Errorf("the worker did not take %s of %s generation %d", h.Op, h.Run, h.Generation)
	}
	if err = w.still(ctx, on); err != nil {
		return err
	}
	if err = linkwire.WriteLine(ch, linkwire.Commit); err != nil {
		return fmt.Errorf("%w: %w", ErrStageUnknown, err)
	}
	switch answer, readErr := linkwire.ReadLine(ch); {
	case readErr != nil:
		return fmt.Errorf("%w: %w", ErrStageUnknown, readErr)
	case h.Blocks != 0 && answer == linkwire.NoRoom:
		return noRoom()
	case answer != linkwire.Taken:
		return fmt.Errorf("the worker did not keep %s of %s generation %d", h.Op, h.Run, h.Generation)
	}
	if checked {
		return w.still(ctx, on)
	}
	return nil
}

// Make has the destination make the session's VM under the create's
// statement, and starts nothing.
func (w *replacementWorker) Make(ctx context.Context, dst workerrecovery.Target) error {
	if _, err := w.header("make", dst); err != nil {
		return err
	}
	on, err := w.current(ctx)
	if err != nil {
		return err
	}
	made, err := w.r.SendCreate(ctx)
	if err == nil {
		err = answeredDone("create", made)
	}
	if err == nil {
		err = w.still(ctx, on)
	}
	return err
}

// Guest has the destination make the session's VM under the create's
// statement and start it for the first time, and returns its git service
// as the connection of the admitted link reaches it. Every stream of that
// service is opened on that one connection, after the same checks as a
// stage.
func (w *replacementWorker) Guest(ctx context.Context, dst workerrecovery.Target) (workerreplace.Guest, error) {
	h, err := w.header("guest", dst)
	if err != nil {
		return nil, err
	}
	r := w.r
	on, err := w.current(ctx)
	if err != nil {
		return nil, err
	}
	made, err := r.SendCreate(ctx)
	if err == nil {
		err = answeredDone("create", made)
	}
	if err == nil {
		err = w.still(ctx, on)
	}
	if err != nil {
		return nil, err
	}
	booted, err := r.SendFirstBoot(ctx)
	if err == nil {
		err = answeredDone("first boot", booted)
	}
	if err == nil {
		err = w.still(ctx, on)
	}
	if err != nil {
		return nil, err
	}
	git, err := guest.NewGit(func(dialCtx context.Context) (net.Conn, error) {
		if stillErr := w.still(dialCtx, on); stillErr != nil {
			return nil, stillErr
		}
		return on.DialGuest(dialCtx, h.Run, h.Generation, guest.GitPort)
	})
	if err != nil {
		return nil, err
	}
	return &replacementGuest{checkout: r.Checkout, run: dst.Source.Run, git: git}, nil
}

// answeredDone is nil for the answer of a call the worker carried out.
func answeredDone(call string, reply *hostpb.CallReply) error {
	if reply.GetStatus() != hostcall.StatusDone {
		return fmt.Errorf("the worker answered the %s %s: %s", call, reply.GetStatus(), reply.GetError())
	}
	return nil
}

// replacementGuest is the VM of one replacement. Its checkout has the
// session's own ID on every call: the worker's end gives it its own.
type replacementGuest struct {
	checkout *hostpb.CheckoutStage
	run      domain.RunID
	git      *guest.Git
}

func (g *replacementGuest) Git() *guest.Git { return g.git }

func (g *replacementGuest) Setup(ctx context.Context, head string) error {
	c := g.checkout
	_, err := g.git.Setup(ctx, []guest.Checkout{{
		Key: string(g.run), Branch: c.GetBranch(), Base: c.GetCommit(), BaseBranch: c.GetBaseBranch(),
		UID: int(c.GetUid()), GID: int(c.GetGid()), Head: head,
	}})
	return err
}

func (g *replacementGuest) Apply(ctx context.Context, key domain.RunID, head, tree string) error {
	if key != g.run {
		return fmt.Errorf("the held VM is session %s's, not %s's", g.run, key)
	}
	return g.git.ApplyTree(ctx, string(key), head, tree)
}

func (g *replacementGuest) Close() error { return g.git.Close() }
