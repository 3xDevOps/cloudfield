//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// The test stages a replacement's disks on a guest stream of the admitted
// connection. The stream's payload is stageStream alone: what is staged
// comes on the stream, as a header of at most stageHeaderMax bytes behind
// its length, then each image's bytes: the state, a parked checkout, and
// the pack of the checkout's base commit, which goes with a parked checkout
// or with the step that makes one anew. The worker answers one line once it
// holds them, checked and kept nowhere a create looks, and one more after
// the controller's stageCommit, when they are where a create of exactly
// that team, session, generation and create finds them. Nothing outside
// this test reads any of it.
const (
	stageStream    = `{"stage":1}`
	stageHeaderMax = 4096
	stageCommit    = "commit"
	stageTaken     = "ok"
	stageRefused   = "refused"
)

var (
	errStageMoved   = errors.New("the destination's link is not the one the transfer began on")
	errStageUnknown = errors.New("the worker's answer to the commit was lost")
)

// stageImage is the length and the SHA-256 of one image's bytes.
type stageImage struct {
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func stageImageOf(size int64, digest [sha256.Size]byte) *stageImage {
	return &stageImage{Size: size, Digest: hex.EncodeToString(digest[:])}
}

// stageHeader names one step for one create. It names no team: the worker
// has that from its own link.
type stageHeader struct {
	Op         string      `json:"op"`
	Run        string      `json:"run"`
	Generation int64       `json:"generation"`
	Create     string      `json:"create"`
	Checkout   []byte      `json:"checkout"`
	Dirs       []string    `json:"dirs,omitempty"`
	State      *stageImage `json:"state,omitempty"`
	Park       *stageImage `json:"park,omitempty"`
	Pack       *stageImage `json:"pack,omitempty"`
}

// stageLine reads one short line, a byte at a time so that nothing past
// it is taken from the stream.
func stageLine(r io.Reader) (string, error) {
	var line []byte
	one := make([]byte, 1)
	for len(line) < 64 {
		if _, err := io.ReadFull(r, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return string(line), nil
		}
		line = append(line, one[0])
	}
	return "", errors.New("a stage stream's line is too long")
}

// stageBody is one image as the controller's recovery hands it over.
type stageBody struct {
	data io.Reader
	size int64
}

// send writes exactly the image's size and reads data to its end, which
// the recovery's Install requires. Nothing past the size is sent.
func (b stageBody) send(ch io.Writer) error {
	if _, err := io.CopyN(ch, b.data, b.size); err != nil {
		return fmt.Errorf("send an image of %d bytes: %w", b.size, err)
	}
	more, err := io.Copy(io.Discard, b.data)
	if err == nil && more != 0 {
		err = fmt.Errorf("the image is %d bytes longer than its size", more)
	}
	return err
}

// stageConn is what a link of the stage test's own Links holds: the one
// connection it was admitted on.
type stageConn struct{ on *sshd.Greeted }

// stageWorker is workerreplace.Worker's Stage, Fresh and Discard for one
// replacement, on the link Links admitted for the reserved destination.
// Every step asks ForCreate for exactly order, also where the destination
// holds nothing of the team yet, and asks check, which answers an error
// unless the source is fenced and dst is still the reserved placement:
// both before a byte is sent and again before the worker is told to keep
// what it received. One connection carries a step from its start to its
// end.
type stageWorker struct {
	links    *workeradmission.Links[stageConn]
	scope    workeradmission.Scope
	order    workeradmission.Entry
	dst      workerrecovery.Target
	create   string
	checkout *hostpb.CheckoutStage
	// dirs is the state directories the controller made the session with.
	dirs  []string
	pack  []byte
	check func(context.Context) error
}

func (w *stageWorker) header(op string, dst workerrecovery.Target) (stageHeader, error) {
	if dst != w.dst || dst.Worker != w.order.Worker || dst.Source.Team != w.scope.Team {
		return stageHeader{}, fmt.Errorf("the link is bound to another replacement than %s generation %d on %s", dst.Source.Run, dst.Generation, dst.Worker)
	}
	checkout, err := proto.Marshal(w.checkout)
	return stageHeader{Op: op, Run: string(dst.Source.Run), Generation: dst.Generation, Create: w.create, Checkout: checkout}, err
}

func (w *stageWorker) Stage(ctx context.Context, dst workerrecovery.Target, disks workerrecovery.Restore) error {
	h, err := w.header("stage", dst)
	switch {
	case err != nil:
		return err
	case !slices.Equal(disks.Dirs, w.dirs):
		return fmt.Errorf("the state image holds %q, not the directories the session was made with", disks.Dirs)
	case disks.State == nil || (disks.Park == nil) != (disks.Checkout == nil):
		return errors.New("a restore has its state, and a parked checkout with its image or neither")
	}
	h.Dirs, h.State = disks.Dirs, stageImageOf(disks.Point.Size, disks.Point.Disk)
	bodies := []stageBody{{disks.State, disks.Point.Size}}
	if disks.Park != nil {
		if disks.Park.Checkout != dst.Source.Run {
			return fmt.Errorf("the parked checkout is %s, not the session's own", disks.Park.Checkout)
		}
		// The worker makes no checkout, a parked one neither, without the
		// pack of its base commit, and no step follows a park to bring it.
		h.Park, h.Pack = stageImageOf(disks.Park.Size, disks.Park.Disk), stageImageOf(int64(len(w.pack)), sha256.Sum256(w.pack))
		bodies = append(bodies, stageBody{disks.Checkout, disks.Park.Size}, stageBody{bytes.NewReader(w.pack), int64(len(w.pack))})
	}
	return w.exchange(ctx, h, bodies...)
}

func (w *stageWorker) Fresh(ctx context.Context, dst workerrecovery.Target) error {
	h, err := w.header("fresh", dst)
	if err != nil {
		return err
	}
	h.Pack = stageImageOf(int64(len(w.pack)), sha256.Sum256(w.pack))
	return w.exchange(ctx, h, stageBody{bytes.NewReader(w.pack), int64(len(w.pack))})
}

func (w *stageWorker) Discard(ctx context.Context, dst workerrecovery.Target) error {
	h, err := w.header("discard", dst)
	if err != nil {
		return err
	}
	return w.exchange(ctx, h)
}

// current is the connection of the link a create of exactly order goes on
// now, while check holds.
func (w *stageWorker) current(ctx context.Context) (*sshd.Greeted, error) {
	if err := w.check(ctx); err != nil {
		return nil, err
	}
	k, err := w.links.ForCreate(w.scope, w.order)
	if err != nil {
		return nil, err
	}
	return k.Conn.on, nil
}

func (w *stageWorker) exchange(ctx context.Context, h stageHeader, bodies ...stageBody) error {
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(head) > stageHeaderMax {
		return fmt.Errorf("a stage header of %d bytes is over %d", len(head), stageHeaderMax)
	}
	on, err := w.current(ctx)
	if err != nil {
		return err
	}
	ch, err := on.OpenGuest([]byte(stageStream))
	if err != nil {
		return err
	}
	// The stream ends with its caller, and as soon as its connection is
	// no longer the host's.
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		tick := time.NewTicker(20 * time.Millisecond)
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

	if err = binary.Write(ch, binary.BigEndian, uint32(len(head))); err == nil {
		_, err = ch.Write(head)
	}
	for i := 0; err == nil && i < len(bodies); i++ {
		err = bodies[i].send(ch)
	}
	if err != nil {
		return err
	}
	switch answer, readErr := stageLine(ch); {
	case readErr != nil:
		return fmt.Errorf("the worker's answer to %s of %s generation %d was lost: %w", h.Op, h.Run, h.Generation, readErr)
	case answer != stageTaken:
		return fmt.Errorf("the worker did not take %s of %s generation %d", h.Op, h.Run, h.Generation)
	}
	again, err := w.current(ctx)
	switch {
	case err != nil:
		return err
	case !again.Same(on) || !on.Current():
		return errStageMoved
	}
	if _, err = io.WriteString(ch, stageCommit+"\n"); err != nil {
		return fmt.Errorf("%w: %w", errStageUnknown, err)
	}
	switch answer, readErr := stageLine(ch); {
	case readErr != nil:
		return fmt.Errorf("%w: %w", errStageUnknown, readErr)
	case answer != stageTaken:
		return fmt.Errorf("the worker did not keep %s of %s generation %d", h.Op, h.Run, h.Generation)
	}
	return nil
}

// stageDisks is the part of *workerdisks.Provider a stage stream ends in.
type stageDisks interface {
	StageState(ctx context.Context, b hostvm.Binding, dirs []string, state workerdisks.Image) error
	StageCheckout(ctx context.Context, b hostvm.Binding, image workerdisks.Image) error
	Prepare(ctx context.Context, b hostvm.Binding) error
	Discard(ctx context.Context, b hostvm.Binding) error
	Held(team teamkey.Key, run string, generation int64) (workerdisks.Held, error)
}

// stageProvider is a worker's disks with the steps that need an image
// store and a checkout's disk stood in: each keeps what it was given,
// checked as the provider checks an image, and a session whose checkout
// was made is held under the key the provider gives it. As the provider
// does, it makes no checkout whose pack is not staged for the team under
// the digest the checkout names. The state disk is the provider's own.
type stageProvider struct {
	*workerdisks.Provider
	packs *hoststage.Stager

	mu        sync.Mutex
	checkouts map[string][]byte
	prepared  []string
	bound     map[string]hostvm.Binding
}

func (p *stageProvider) Held(team teamkey.Key, run string, generation int64) (workerdisks.Held, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, ok := p.bound[run]
	if !ok || b.Team != team || b.Generation != generation {
		return workerdisks.Held{}, fmt.Errorf("session %s of team %s has no disks bound at generation %d", run, team, generation)
	}
	return workerdisks.Held{Create: b.Create, Run: run, Checkout: guest.Checkout{Key: team.String() + "-" + run}}, nil
}

func (p *stageProvider) packed(c *hostpb.CheckoutStage) error {
	pack, err := os.ReadFile(p.packs.PackPath(c.GetCommit()))
	if err != nil {
		return fmt.Errorf("no pack is staged for commit %s: %w", c.GetCommit(), err)
	}
	if sum := sha256.Sum256(pack); "sha256:"+hex.EncodeToString(sum[:]) != c.GetPackDigest() {
		return fmt.Errorf("the pack staged for commit %s is not of the checkout's digest", c.GetCommit())
	}
	return nil
}

func (p *stageProvider) StageCheckout(_ context.Context, b hostvm.Binding, image workerdisks.Image) error {
	if err := p.packed(b.Checkout); err != nil {
		return err
	}
	data, err := io.ReadAll(image.Data)
	if err != nil {
		return err
	}
	if int64(len(data)) != image.Size || sha256.Sum256(data) != image.Digest {
		return errors.New("the checkout image is not of the length and digest it was sent with")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checkouts[b.Create], p.bound[b.Run] = data, b
	return nil
}

func (p *stageProvider) Prepare(_ context.Context, b hostvm.Binding) error {
	if err := p.packed(b.Checkout); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepared, p.bound[b.Run] = append(p.prepared, b.Create), b
	return nil
}

func (p *stageProvider) Discard(ctx context.Context, b hostvm.Binding) error {
	p.mu.Lock()
	delete(p.checkouts, b.Create)
	if p.bound[b.Run].Create == b.Create {
		delete(p.bound, b.Run)
	}
	p.mu.Unlock()
	return p.Provider.Discard(ctx, b)
}

func (p *stageProvider) checkout() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checkouts[stageCreate]
}

func (p *stageProvider) preparedFor() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.prepared)
}

// stageEnd is the worker's end of the stage streams of one link. team is
// the team of that link, from the worker's own configuration: a stream
// names none. What it refuses it says only as stageRefused, since the
// reason may name this machine's paths, and keeps for the test.
type stageEnd struct {
	hostpb.UnimplementedHostServer
	team    teamkey.Key
	disks   stageDisks
	packs   *hoststage.Stager
	scratch string
	// vms is the machine's VMs, and guests the git service the machine's
	// engine would start in the VM of each of its keys.
	vms    *stageVMs
	guests map[string]guestpb.GitClient

	mu      sync.Mutex
	streams int
	refused []error
}

func (e *stageEnd) Linked(context.Context, func([]byte) (ssh.Channel, error)) {}

func (e *stageEnd) Guest(ctx context.Context, nc ssh.NewChannel) {
	if string(nc.ExtraData()) != stageStream {
		e.guestStream(ctx, nc)
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	e.mu.Lock()
	e.streams++
	e.mu.Unlock()
	// answer says whether the step went on, and writes so.
	answer := func(refusal error) bool {
		line := stageTaken
		if refusal != nil {
			line = stageRefused
			e.mu.Lock()
			e.refused = append(e.refused, refusal)
			e.mu.Unlock()
		}
		_, writeErr := io.WriteString(ch, line+"\n")
		return refusal == nil && writeErr == nil
	}
	h, b, err := e.header(ch)
	if err != nil {
		answer(err)
		return
	}
	held, err := e.receive(ctx, ch, h, b)
	defer func() {
		for _, path := range held {
			_ = os.Remove(path)
		}
	}()
	if !answer(err) {
		return
	}
	// A stream that ends here leaves nothing: only held, removed above.
	if line, lineErr := stageLine(ch); lineErr != nil || line != stageCommit {
		return
	}
	answer(e.keep(ctx, h, b, held))
}

func (e *stageEnd) header(ch io.Reader) (stageHeader, hostvm.Binding, error) {
	var size uint32
	if err := binary.Read(ch, binary.BigEndian, &size); err != nil {
		return stageHeader{}, hostvm.Binding{}, err
	}
	if size == 0 || size > stageHeaderMax {
		return stageHeader{}, hostvm.Binding{}, fmt.Errorf("a stage header of %d bytes", size)
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(ch, raw); err != nil {
		return stageHeader{}, hostvm.Binding{}, err
	}
	var h stageHeader
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return stageHeader{}, hostvm.Binding{}, err
	}
	checkout := &hostpb.CheckoutStage{}
	if err := proto.Unmarshal(h.Checkout, checkout); err != nil {
		return stageHeader{}, hostvm.Binding{}, err
	}
	// A stage has its pack exactly where it has a parked checkout.
	images := map[string][]*stageImage{"stage": nil, "fresh": {h.State, h.Park}, "discard": {h.State, h.Park, h.Pack}}
	absent, known := images[h.Op]
	if !known || slices.ContainsFunc(absent, func(i *stageImage) bool { return i != nil }) ||
		h.Op == "stage" && (h.State == nil || (h.Park == nil) != (h.Pack == nil)) || h.Op == "fresh" && h.Pack == nil {
		return stageHeader{}, hostvm.Binding{}, fmt.Errorf("a stage stream of %q with images it does not take, or without its own", h.Op)
	}
	return h, hostvm.Binding{Team: e.team, Run: h.Run, Generation: h.Generation, Create: h.Create, Checkout: checkout}, nil
}

func stageDigest(image *stageImage) (digest [sha256.Size]byte, err error) {
	raw, err := hex.DecodeString(image.Digest)
	if err != nil || len(raw) != len(digest) || image.Size <= 0 {
		return digest, fmt.Errorf("an image of %d bytes and digest %q: %w", image.Size, image.Digest, errors.Join(err, errors.ErrUnsupported))
	}
	return [sha256.Size]byte(raw), nil
}

// stageHoles writes to a file and leaves a hole for each write that is
// all zeros: a checkout's image is as long as its disk may grow.
type stageHoles struct{ f *os.File }

func (w stageHoles) Write(p []byte) (int, error) {
	if len(bytes.Trim(p, "\x00")) != 0 {
		return w.f.Write(p)
	}
	_, err := w.f.Seek(int64(len(p)), io.SeekCurrent)
	return len(p), err
}

// receive takes the bytes of h's images off the stream: a pack into the
// team's staged packs, which a checkout names by commit and digest, and
// each disk image into a file of the end's own, returned by its name in
// the header, where no create finds it.
func (e *stageEnd) receive(ctx context.Context, ch io.Reader, h stageHeader, b hostvm.Binding) (map[string]string, error) {
	held := map[string]string{}
	// The images come in this order.
	for _, name := range []string{"state", "park"} {
		image := map[string]*stageImage{"state": h.State, "park": h.Park}[name]
		if image == nil {
			continue
		}
		digest, err := stageDigest(image)
		if err != nil {
			return held, err
		}
		tmp, err := os.CreateTemp(e.scratch, "received-*")
		if err != nil {
			return held, err
		}
		held[name] = tmp.Name()
		sum := sha256.New()
		_, copyErr := io.CopyN(io.MultiWriter(stageHoles{tmp}, sum), ch, image.Size)
		// A hole at the end is no byte of the file until this.
		if err = errors.Join(copyErr, tmp.Truncate(image.Size), tmp.Close()); err != nil {
			return held, err
		}
		if [sha256.Size]byte(sum.Sum(nil)) != digest {
			return held, fmt.Errorf("the %s image is not of the digest it was sent with", name)
		}
	}
	if h.Pack != nil {
		if _, err := stageDigest(h.Pack); err != nil {
			return held, err
		}
		body := io.LimitReader(ch, h.Pack.Size)
		err := e.packs.Receive(ctx)(hoststage.Header{
			Kind: hoststage.KindPack, Digest: "sha256:" + h.Pack.Digest, Size: h.Pack.Size, Commit: b.Checkout.GetCommit(),
		}, body)
		// A pack held already is not read: the stream goes on past it.
		if _, drainErr := io.Copy(io.Discard, body); err != nil || drainErr != nil {
			return held, errors.Join(err, drainErr)
		}
	}
	return held, nil
}

// keep puts what was received where a create of exactly b finds it.
func (e *stageEnd) keep(ctx context.Context, h stageHeader, b hostvm.Binding, held map[string]string) error {
	image := func(name string, of *stageImage) (workerdisks.Image, func(), error) {
		digest, err := stageDigest(of)
		if err != nil {
			return workerdisks.Image{}, nil, err
		}
		f, err := os.Open(held[name])
		if err != nil {
			return workerdisks.Image{}, nil, err
		}
		return workerdisks.Image{Data: f, Size: of.Size, Digest: digest}, func() { _ = f.Close() }, nil
	}
	switch h.Op {
	case "fresh":
		return e.disks.Prepare(ctx, b)
	case "discard":
		// The VM made under the create goes before its disks.
		if physical, create, err := e.physical(b.Run, b.Generation); err == nil && create == b.Create {
			e.vms.mu.Lock()
			delete(e.vms.vms, physical)
			e.vms.mu.Unlock()
		}
		return e.disks.Discard(ctx, b)
	}
	state, closeState, err := image("state", h.State)
	if err != nil {
		return err
	}
	defer closeState()
	if err = e.disks.StageState(ctx, b, h.Dirs, state); err != nil || h.Park == nil {
		return err
	}
	park, closePark, err := image("park", h.Park)
	if err == nil {
		defer closePark()
		err = e.disks.StageCheckout(ctx, b, park)
	}
	if err != nil {
		// A state disk with no checkout is no replacement.
		return errors.Join(err, e.disks.Discard(ctx, b))
	}
	return nil
}

func (e *stageEnd) seen() (streams int, refused []error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.streams, slices.Clone(e.refused)
}
