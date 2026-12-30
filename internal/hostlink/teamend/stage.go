//go:build linux

package teamend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
)

// Disks is the part of *workerdisks.Provider a stage stream ends in.
type Disks interface {
	hostvm.Disks
	StageState(ctx context.Context, b hostvm.Binding, dirs []string, state workerdisks.Image) error
	StageCheckout(ctx context.Context, b hostvm.Binding, image workerdisks.Image) error
	Prepare(ctx context.Context, b hostvm.Binding) error
	Discard(ctx context.Context, b hostvm.Binding) error
	Held(team teamkey.Key, run string, generation int64) (workerdisks.Held, error)
}

// Stage is this machine's end of the stage streams of its teams'
// controllers. Every field but Blocks and Environment is set.
type Stage struct {
	Sessions *fleetsession.Sessions
	Disks    Disks
	// Packs is the stager of team's own staged content.
	Packs func(team teamkey.Key) (*hoststage.Stager, error)
	// Scratch is a directory only this machine's own service reads, on
	// the filesystem of its disks. What a stream brought is held there
	// until it is kept or its stream ends.
	Scratch string
	// Turn runs keep with the turn of b's session held, as the session's
	// creates, exports and releases take it, once the worker's checks let
	// link take the step op for exactly b, and returns keep's error. A
	// stage or a fresh checkout is for a session that has no VM on this
	// machine and no other create recorded at b's generation. A discard
	// is only of what was staged and never bound or made into a VM:
	// anything bound, made or uncertain is refused before a disk goes.
	// ctx names the whole request (fleetsession.StageRequest). Only a stage
	// or fresh checkout can be answered from a previous request.
	Turn func(ctx context.Context, link *workercheck.Link, b hostvm.Binding, op string, keep func() error) error
	// Room books the n bytes a stream is about to bring, named what in a
	// refusal, on the ledger of the machine's disks, until release: its
	// (*disk.Ledger).Book for a new session's growth.
	Room func(n uint64, what string) (release func(), err error)
	// Blocks takes disks that come in blocks. It is set on a machine that
	// runs its own team's sessions alone.
	Blocks bool
	// Environment verifies and keeps a selected base and program together
	// for a staged checkout. A nil hook refuses this step before its bytes.
	Environment func(context.Context, hostvm.Binding, string, uint64, workerdisks.Image, workerdisks.Image) error
	Draft       func(context.Context, hostvm.Binding, *workerdisks.Image) error
}

// serve takes one stage stream of link's connection. The team is the
// link's: a stream names none. What it refuses it answers only as
// refused, since the reason may name this machine's paths, or, to a server
// that sends blocks, as no room where that is the reason. A stream that
// admit refuses is answered so before any of its images' bytes are read.
func (s *Stage) serve(ctx context.Context, link *workercheck.Link, nc ssh.NewChannel, dial copyDial) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	ctx = fleetsession.WithLink(ctx, link)
	var h linkwire.Header
	// answer says whether the step went on, and writes so.
	answer := func(step string, refusal error) bool {
		line := linkwire.Taken
		if refusal != nil {
			line = linkwire.Refused
			if short := (*disk.Shortage)(nil); h.Blocks != 0 && errors.As(refusal, &short) {
				line = linkwire.NoRoom
			}
			slog.Warn("teamend: a stage stream is refused", "team", link.Team, "step", step, "error", refusal)
		}
		return linkwire.WriteLine(ch, line) == nil && refusal == nil
	}
	named, b, err := s.header(ctx, ch)
	if err != nil {
		answer("header", err)
		return
	}
	h = named
	var copies *linkwire.Copies
	noTransfer := h.Op == linkwire.OpDiscard || h.Op == linkwire.OpDraft && h.State == nil
	if !noTransfer && (h.Copy != (dial != nil) || h.Copy && h.Blocks != 0) {
		answer(h.Op, errors.New("unexpected stage transport"))
		return
	}
	if h.Copy && dial != nil {
		copies = dial(ch)
	}
	booked, err := s.admit(ctx, link, h, b)
	if err != nil {
		answer(h.Op, err)
		return
	}
	// Return any bookings still held if the transfer ends early.
	defer booked.release()
	if (h.Op == linkwire.OpEnvironment || h.Op == linkwire.OpDraft) && linkwire.WriteLine(ch, linkwire.Ready) != nil {
		return
	}
	held, err := s.receive(ctx, ch, h, b, booked, copies)
	defer func() {
		for _, path := range held {
			_ = os.Remove(path)
		}
	}()
	if !answer(h.Op, err) {
		return
	}
	// A stream that ends here leaves nothing: only held, removed above.
	if line, lineErr := linkwire.ReadLine(ch); lineErr != nil || line != linkwire.Commit {
		return
	}
	request, err := requestDigest(h)
	if err != nil {
		answer(h.Op, err)
		return
	}
	// The whole request, so the session path answers this very step again
	// as kept where it kept it before and its answer was lost.
	asked := fleetsession.StageRequest(ctx, request)
	if h.Op == linkwire.OpStage && h.State != nil && h.Park == nil {
		digest, sumErr := h.State.Sum()
		if sumErr != nil {
			answer(h.Op, sumErr)
			return
		}
		asked = fleetsession.StateOnly(asked, h.State.Size, digest)
	}
	answer(h.Op, s.Turn(asked, link, b, h.Op, func() error {
		if h.Blocks != 0 && h.Park != nil {
			// The received files are on disk. The checkout store books
			// the copy on this same ledger when it restores the disk.
			booked.release()
		}
		return s.keep(ctx, h, b, held)
	}))
}

// errChecked ends the turn admit takes: the checks let the step go on,
// and the turn keeps nothing.
var errChecked = errors.New("the step is checked and not kept")

// bookStep is how much of an image that comes in blocks is booked at a time.
const bookStep = 256 << 20

const bookedFor = "the disks a stage stream brings"

// room is what one stage stream has booked. What an image in blocks holds
// is known only as it comes, so it is booked a step at a time: once for
// what is held under Scratch, given back when the next step is booked since
// it is on the disk by then, and once, until release, for the copy Disks
// writes of it.
type room struct {
	book     func(n uint64, what string) (release func(), err error)
	left     uint64
	coming   func()
	releases []func()
}

// take books the n bytes about to be written under Scratch.
func (r *room) take(n uint64) error {
	if n > r.left {
		if r.coming != nil {
			r.coming()
			r.coming, r.left = nil, 0
		}
		step := max(n, bookStep)
		held, err := r.book(step, bookedFor)
		if err != nil {
			return err
		}
		r.releases = append(r.releases, held)
		if r.coming, err = r.book(step, bookedFor); err != nil {
			return err
		}
		r.left = step
	}
	r.left -= n
	return nil
}

func (r *room) release() {
	if r.coming != nil {
		r.coming()
	}
	for _, release := range r.releases {
		release()
	}
	r.coming, r.releases = nil, nil
}

// admit is what a stream passes on its header alone, before a byte of an
// image is read: each image is no longer than the disk it is of may be,
// the checks of the step's turn hold for b now, and the machine's ledger
// books room for all the bytes the stream writes, until release: a pack
// once, and a disk image twice, since Disks writes its own copy of what
// is held under Scratch before that is removed. An image that comes in
// blocks may be nearly all zero, so its room is booked as it comes. The turn
// is asked without the request, so a step kept before is checked as any
// other and nothing is written down. A step that brings no bytes passes
// with nothing checked or booked: its turn at the commit checks it.
func (s *Stage) admit(ctx context.Context, link *workercheck.Link, h linkwire.Header, b hostvm.Binding) (*room, error) {
	maxState := int64(linkwire.ExportMaxState)
	if h.Op == linkwire.OpDraft {
		if s.Draft == nil || s.Blocks || h.State != nil && h.State.Size != vm.DraftDiskBytes {
			return nil, errors.New("invalid draft transfer")
		}
		maxState = vm.DraftDiskBytes
	}
	if h.Op == linkwire.OpEnvironment && (s.Environment == nil || s.Blocks) {
		return nil, errors.New("environment transfer is disabled")
	}
	var need uint64
	brings := false
	for _, image := range []struct {
		name   string
		of     *linkwire.Image
		most   int64
		copies uint64
	}{
		{"state", h.State, maxState, 2},
		{"park", h.Park, linkwire.ExportMaxCheckout, 2},
		{"pack", h.Pack, linkwire.ExportMaxCheckout, 1},
		{"base", h.Base, linkwire.EnvironmentMaxImage, 2},
		{"program", h.Program, linkwire.EnvironmentMaxImage, 2},
	} {
		if image.of == nil {
			continue
		}
		if image.of.Size <= 0 || image.of.Size > image.most {
			return nil, fmt.Errorf("a %s image of %d bytes is out of bounds", image.name, image.of.Size)
		}
		brings = true
		if h.Blocks == 0 || image.of == h.Pack {
			need += image.copies * uint64(image.of.Size)
			if h.Copy {
				// The encrypted cache and the ordinary staged image coexist.
				const overhead = 12 + 16 // AES-GCM nonce and tag per block.
				need += uint64(image.of.Size) + overhead*uint64(1+(image.of.Size-1)/artifact.BlockSize)
			}
		}
	}
	if !brings {
		return &room{}, nil
	}
	if s.Room == nil {
		return nil, errors.New("this machine books no room for a stage stream's bytes")
	}
	check := func() error {
		if h.Op == linkwire.OpEnvironment {
			if _, err := s.Disks.Bound(ctx, b); err != nil {
				return err
			}
		}
		return errChecked
	}
	switch err := s.Turn(ctx, link, b, h.Op, check); {
	case err == nil:
		return nil, errors.New("the step's turn checked nothing")
	case !errors.Is(err, errChecked):
		return nil, err
	}
	booked := &room{book: s.Room}
	if need != 0 {
		release, err := s.Room(need, bookedFor)
		if err != nil {
			return nil, err
		}
		booked.releases = append(booked.releases, release)
	}
	return booked, nil
}

// requestDigest names all a step asks for: its step, session, generation
// and create, the checkout it names, and the size and digest of each image
// it brings. The team is the link's.
func requestDigest(h linkwire.Header) (string, error) {
	h.Copy = false // Transport does not change a retry of the same request.
	raw, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// header reads the stream's header for the team the session path names
// for ctx's link now.
func (s *Stage) header(ctx context.Context, ch io.Reader) (linkwire.Header, hostvm.Binding, error) {
	team, err := s.Sessions.Team(ctx)
	if err != nil {
		return linkwire.Header{}, hostvm.Binding{}, err
	}
	h, err := linkwire.ReadHeader(ch)
	if err != nil {
		return linkwire.Header{}, hostvm.Binding{}, err
	}
	if h.Blocks != 0 && (!s.Blocks || h.Blocks != artifact.BlockSize) {
		return linkwire.Header{}, hostvm.Binding{}, fmt.Errorf("the disks come in blocks of %d bytes, which this machine does not take", h.Blocks)
	}
	if h.Op == linkwire.OpDraft {
		return h, hostvm.Binding{Team: team, Run: h.Run, Generation: h.Generation, Create: h.Create}, nil
	}
	checkout := &hostpb.CheckoutStage{}
	if err = proto.Unmarshal(h.Checkout, checkout); err != nil {
		return linkwire.Header{}, hostvm.Binding{}, err
	}
	return h, hostvm.Binding{Team: team, Run: h.Run, Generation: h.Generation, Create: h.Create, Checkout: checkout}, nil
}

// holes writes to a file and leaves a hole for each write that is all
// zeros: a checkout's image is as long as its disk may grow. Where take is
// set, it is asked for the room of every other write.
type holes struct {
	f    *os.File
	take func(n uint64) error
}

func (w holes) Write(p []byte) (int, error) {
	if len(bytes.Trim(p, "\x00")) != 0 {
		if w.take != nil {
			if err := w.take(uint64(len(p))); err != nil {
				return 0, err
			}
		}
		return w.f.Write(p)
	}
	_, err := w.f.Seek(int64(len(p)), io.SeekCurrent)
	return len(p), err
}

// receive takes the bytes of h's images off the stream: a pack into the
// team's staged packs, which a checkout names by commit and digest, and
// each disk image into a file under Scratch, returned by its name in the
// header, where no create finds it.
func (s *Stage) receive(ctx context.Context, ch io.Reader, h linkwire.Header, b hostvm.Binding, booked *room, copies *linkwire.Copies) (map[string]string, error) {
	held := map[string]string{}
	// The images come in this order.
	for _, part := range []struct {
		name string
		of   *linkwire.Image
	}{{"state", h.State}, {"park", h.Park}, {"base", h.Base}, {"program", h.Program}} {
		name, image := part.name, part.of
		if image == nil {
			continue
		}
		digest, err := image.Sum()
		if err != nil {
			return held, err
		}
		body := ch
		if copies != nil {
			body, err = copies.Receive(ctx, h.StageImage(name))
			if err != nil {
				return held, err
			}
		}
		tmp, err := os.CreateTemp(s.Scratch, "received-*")
		if err != nil {
			return held, err
		}
		held[name] = tmp.Name()
		if h.Blocks != 0 && name == "park" {
			err = linkwire.NewBlocks(ch, image.Size, nil, nil).WriteFile(tmp, booked.take)
			var got artifact.Digest
			if err == nil {
				got, err = artifact.FileBlocks(ctx, tmp)
			}
			if err = errors.Join(err, tmp.Sync(), tmp.Close()); err == nil && got != digest {
				err = errors.New("the park image is not of the blocks it was sent with")
			}
			if err != nil {
				return held, err
			}
			continue
		}
		file := holes{f: tmp}
		if h.Blocks != 0 {
			file.take = booked.take
			body = linkwire.NewBlocks(ch, image.Size, nil, nil)
		}
		sum := sha256.New()
		_, copyErr := io.CopyN(io.MultiWriter(file, sum), body, image.Size)
		// A hole at the end is no byte of the file until this.
		if err = errors.Join(copyErr, tmp.Truncate(image.Size), tmp.Sync(), tmp.Close()); err != nil {
			return held, err
		}
		if [sha256.Size]byte(sum.Sum(nil)) != digest {
			return held, fmt.Errorf("the %s image is not of the digest it was sent with", name)
		}
	}
	if h.Pack != nil {
		if _, err := h.Pack.Sum(); err != nil {
			return held, err
		}
		packs, err := s.Packs(b.Team)
		if err != nil {
			return held, err
		}
		body := io.LimitReader(ch, h.Pack.Size)
		if copies != nil {
			body, err = copies.Receive(ctx, h.StageImage("pack"))
			if err != nil {
				return held, err
			}
		}
		err = packs.Receive(ctx)(hoststage.Header{
			Kind: hoststage.KindPack, Digest: "sha256:" + h.Pack.Digest, Size: h.Pack.Size, Commit: b.Checkout.GetCommit(),
		}, body)
		// A pack held already is not read: the stream goes on past it.
		if _, drainErr := io.Copy(io.Discard, body); err != nil || drainErr != nil {
			return held, errors.Join(err, drainErr)
		}
	}
	return held, nil
}

// keep puts what was received where a create of exactly b finds it, while
// the session path still names b's team for the link.
func (s *Stage) keep(ctx context.Context, h linkwire.Header, b hostvm.Binding, held map[string]string) error {
	if team, err := s.Sessions.Team(ctx); err != nil || team != b.Team {
		return errors.Join(err, errors.New("the link is no longer its team's"))
	}
	image := func(name string, of *linkwire.Image) (workerdisks.Image, func(), error) {
		digest, err := of.Sum()
		if err != nil {
			return workerdisks.Image{}, nil, err
		}
		f, err := os.Open(held[name])
		if err != nil {
			return workerdisks.Image{}, nil, err
		}
		given := workerdisks.Image{Data: f, Size: of.Size, Digest: digest}
		if h.Blocks != 0 {
			given.File, given.Blocks = held[name], name == "park"
		}
		return given, func() { _ = f.Close() }, nil
	}
	switch h.Op {
	case linkwire.OpDraft:
		if h.State == nil {
			return s.Draft(ctx, b, nil)
		}
		state, done, err := image("state", h.State)
		if err != nil {
			return err
		}
		defer done()
		return s.Draft(ctx, b, &state)
	case linkwire.OpFresh:
		return s.Disks.Prepare(ctx, b)
	case linkwire.OpDiscard:
		return s.Disks.Discard(ctx, b)
	case linkwire.OpEnvironment:
		if _, err := s.Disks.Bound(ctx, b); err != nil {
			return err
		}
		base, closeBase, err := image("base", h.Base)
		if err != nil {
			return err
		}
		defer closeBase()
		program, closeProgram, err := image("program", h.Program)
		if err != nil {
			return err
		}
		defer closeProgram()
		return s.Environment(ctx, b, h.Member, h.Version, base, program)
	}
	state, closeState, err := image("state", h.State)
	if err != nil {
		return err
	}
	defer closeState()
	if err = s.Disks.StageState(ctx, b, h.Dirs, state); err != nil || h.Park == nil {
		return err
	}
	park, closePark, err := image("park", h.Park)
	if err == nil {
		defer closePark()
		err = s.Disks.StageCheckout(ctx, b, park)
	}
	if err != nil {
		// A state disk with no checkout is no replacement.
		return errors.Join(err, s.Disks.Discard(ctx, b))
	}
	return nil
}
