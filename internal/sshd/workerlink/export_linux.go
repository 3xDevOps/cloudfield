//go:build linux

// Package workerlink is a controller's reach to a worker's session path
// over the links the controller admitted, for what package sshd cannot
// name itself: fleetsession imports it.
package workerlink

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// ErrExportUnconfirmed is an export whose bytes the controller kept, and
// whose worker was not seen to take the answer. Every other error of an
// export kept nothing.
var ErrExportUnconfirmed = errors.New("the export is kept, and the worker was not seen to take the answer")

// Resident is one worker as a controller reaches what it already holds
// for the team: every export, release and call asks the
// admission gate for the link the worker's residents are reached on, and
// rides one stream of the connection that link was admitted on. Every
// field but Blocks is set.
type Resident struct {
	Links   *workeradmission.Links[*sshd.HostConn]
	Scope   workeradmission.Scope
	Worker  string
	Budgets linkwire.ExportBudgets
	// Blocks takes an export in blocks where the worker offers it. It is set
	// for a machine joined to this server.
	Blocks bool
}

// exportBody is the bytes of one export on its stream, asked for at the
// first read: left is what is still to come of the state disk and of the
// checkout.
type exportBody struct {
	ch    io.ReadWriter
	asked bool
	left  [2]int64
	err   error
	// blocks is set where the worker sends the disks in blocks, and known
	// and read are then what this controller has of the state disk's.
	blocks  bool
	batches bool
	known   []artifact.Digest
	read    func(artifact.Digest) ([]byte, error)
	// disks is what the bytes of the state disk and of the checkout are
	// read from.
	disks     [2]io.Reader
	copyImage func(int) (io.Reader, error)
}

// ask asks for the bytes, once.
func (b *exportBody) ask() error {
	if b.copyImage != nil {
		return linkwire.WriteExportLine(b.ch, linkwire.ExportLine{Copy: true})
	}
	b.disks = [2]io.Reader{b.ch, b.ch}
	if !b.blocks {
		return linkwire.WriteExportLine(b.ch, linkwire.ExportLine{Body: true})
	}
	if err := linkwire.WriteExportLine(b.ch, linkwire.ExportLine{Blocks: true, Batches: b.batches, Have: len(b.known)}); err != nil {
		return err
	}
	raw := make([]byte, 0, len(b.known)*len(artifact.Digest{}))
	for _, id := range b.known {
		raw = append(raw, id[:]...)
	}
	b.disks = [2]io.Reader{linkwire.NewBlocks(b.ch, b.left[0], b.known, b.read), linkwire.NewCheckoutBlocks(b.ch, b.left[1], b.batches)}
	_, err := b.ch.Write(raw)
	return err
}

type exportPart struct {
	b    *exportBody
	part int
}

func (p exportPart) Read(buf []byte) (int, error) {
	b := p.b
	if b.err != nil {
		return 0, b.err
	}
	if !b.asked {
		b.asked = true
		if b.err = b.ask(); b.err != nil {
			return 0, b.err
		}
	}
	if p.part == 1 && b.left[0] != 0 {
		b.err = errors.New("the checkout was read before the state disk's end")
		return 0, b.err
	}
	if b.left[p.part] == 0 {
		return 0, io.EOF
	}
	if int64(len(buf)) > b.left[p.part] {
		buf = buf[:b.left[p.part]]
	}
	if b.disks[p.part] == nil && b.copyImage != nil {
		b.disks[p.part], b.err = b.copyImage(p.part)
		if b.err != nil {
			return 0, b.err
		}
	}
	n, err := b.disks[p.part].Read(buf)
	b.left[p.part] -= int64(n)
	if err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		b.err = err
	}
	if n > 0 {
		return n, nil
	}
	return 0, err
}

// Export has the worker read the VM req names and gives take what it
// read, with the bytes of its disks still on the stream. It returns nil
// only once take kept them and the worker took that answer.
func (x Resident) Export(ctx context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error {
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return err
	}
	request := linkwire.ExportAsk{
		Export: 1, Run: string(req.Run), Generation: req.Generation, Create: req.CreateID, Epoch: req.Epoch, Kind: int(req.Kind), Finish: req.Finish,
	}
	ask, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if len(ask) > linkwire.ExportMaxAsk {
		return fmt.Errorf("an export request of %d bytes is over %d", len(ask), linkwire.ExportMaxAsk)
	}
	raw, closed, err := link.Conn.OpenCopyControl(ctx, ask)
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	ch := linkwire.NewIdle(raw, x.Budgets.Header)
	defer ch.Stop()

	var size uint32
	if err = binary.Read(ch, binary.BigEndian, &size); err != nil {
		return fmt.Errorf("the worker answered no export: %w", err)
	}
	ch.Bound(x.Budgets.Idle)
	if size == 0 || size > linkwire.ExportMaxHeader {
		return fmt.Errorf("an export header of %d bytes is not one", size)
	}
	head := make([]byte, size)
	if _, err = io.ReadFull(ch, head); err != nil {
		return fmt.Errorf("read the export's header: %w", err)
	}
	var h linkwire.ExportHeader
	if err = json.Unmarshal(head, &h); err != nil {
		return fmt.Errorf("read the export's header: %w", err)
	}
	copies := link.Conn.Copies(x.Scope, ch, closed)
	// Every bound is checked before a byte of an image is asked for.
	parked := req.Kind == fleetsession.ExportParked || req.Kind == fleetsession.ExportQuiesced
	kind, _ := vmkind.WorkerSandbox(string(req.Run))
	draft := kind == vmkind.Terminal
	switch {
	case h.Copy != (copies != nil) || h.Copy && h.Blocks != 0:
		err = errors.New("unexpected export transport")
	case h.Kind != int(req.Kind):
		err = errors.New("the header is of another kind of export")
	case draft && (parked || h.Size != vm.DraftDiskBytes || h.Blocks != 0), !draft && (h.Size <= 0 || h.Size > linkwire.ExportMaxState):
		err = fmt.Errorf("a state disk of %d bytes is out of bounds", h.Size)
	case parked && (h.CheckoutSize <= 0 || h.CheckoutSize > linkwire.ExportMaxCheckout), !parked && h.CheckoutSize != 0:
		err = fmt.Errorf("a checkout of %d bytes is out of bounds", h.CheckoutSize)
	}
	if err != nil {
		_ = linkwire.WriteExportLine(ch, linkwire.ExportLine{Error: "the header is refused"})
		return err
	}
	body := &exportBody{ch: ch, left: [2]int64{h.Size, h.CheckoutSize}, blocks: x.Blocks && h.Blocks == artifact.BlockSize, batches: parked && h.Batches}
	if copies != nil {
		body.copyImage = func(part int) (io.Reader, error) {
			current, _, linkErr := x.Links.ForResident(x.Scope, x.Worker)
			if linkErr != nil {
				return nil, linkErr
			}
			if !current.Conn.Same(link.Conn) {
				return nil, sshd.ErrHostNotLinked
			}
			return copies.Receive(ctx, h.ExportImage(request, part == 1))
		}
	}
	e := fleetsession.Export{
		Kind: fleetsession.ExportKind(h.Kind), Inventory: h.Inventory, Instance: h.Instance, Clean: h.Clean,
		StateName: h.StateName, StateTarget: h.StateTarget, Size: h.Size, State: exportPart{body, 0},
	}
	if body.blocks {
		e.Known = func(blocks []artifact.Digest, read func(artifact.Digest) ([]byte, error)) {
			body.known, body.read = blocks[:min(len(blocks), linkwire.ExportMaxBlocks)], read
		}
	}
	if parked {
		e.Checkout, e.CheckoutSize, e.CheckoutDigest = exportPart{body, 1}, h.CheckoutSize, h.CheckoutDigest
	}
	if err = take(e); err == nil && body.asked && body.left != [2]int64{} {
		err = errors.New("the export's bytes were not read to their end")
	}
	if err != nil {
		_ = linkwire.WriteExportLine(ch, linkwire.ExportLine{Error: "the export was not kept"})
		return err
	}
	ended := make([]byte, 1)
	if err = linkwire.WriteExportLine(ch, linkwire.ExportLine{OK: true}); err == nil {
		_, err = io.ReadFull(ch, ended)
	}
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrExportUnconfirmed, err)
	case ended[0] != linkwire.ExportEnded:
		return fmt.Errorf("%w: it answered %#x", ErrExportUnconfirmed, ended[0])
	}
	return nil
}
