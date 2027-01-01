package linkwire

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// SendCounts includes partial reads and writes on failure. SourceBytes
// includes TransferBytes, the reads for requests after scanning candidates.
// WireBytes counts sender writes on the copy channel, excluding SSH framing.
type SendCounts struct {
	ChangeCounts
	TransferReads, TransferBytes int64
	WireWrites, WireBytes        int64
}

// FrozenPin binds the locally authorized frozen state export to the worker's
// authenticated key fingerprint and an independently verified block root.
// The caller must obtain both digests independently of the transfer.
func (c *Copies) FrozenPin(ask ExportAsk, h ExportHeader, worker, root artifact.Digest) (CopyPin, error) {
	const frozen = 2 // fleetsession.ExportFrozen on the wire
	_, sandbox := vmkind.WorkerSandbox(ask.Run)
	if sandbox || vmkind.IsSignIn(ask.Run) || ask.Export != 1 || ask.Kind != frozen || ask.Finish != 0 ||
		ask.Epoch <= 0 || uint64(ask.Epoch) != c.Epoch || h.Kind != ask.Kind || !h.Copy || h.Blocks != 0 || h.Batches ||
		h.Size > ExportMaxState || h.CheckoutSize != 0 || h.CheckoutDigest != (artifact.Digest{}) ||
		h.Instance == "" || h.Clean || h.Inventory.Stopped || !h.Inventory.Booted || h.Inventory.Wake == 0 ||
		h.Inventory.Worker == "" || worker == (artifact.Digest{}) || root == (artifact.Digest{}) {
		return CopyPin{}, errCopyStream
	}
	p, _, err := c.pin(h.ExportImage(ask, false))
	if err != nil {
		return CopyPin{}, err
	}
	p.bind(worker, ask.Create, root)
	return p, nil
}

// SendChanged keeps the same exchange as Send. The caller pins the frozen
// source and verified base through the transfer. A changed root requires
// explicit hints. Only the normal receiver can verify the raw disk digest.
func (c *Copies) SendChanged(ctx context.Context, ask ExportAsk, h ExportHeader, source *io.SectionReader,
	current CopyPin, base BlockBase, dirty []bool,
) (SendCounts, error) {
	var counts SendCounts
	p, err := c.FrozenPin(ask, h, current.Worker, current.Root)
	if err != nil {
		return counts, err
	}
	if p != current || dirty == nil && current.Root != base.Pin.Root {
		return counts, errCopyStream
	}
	ctx, cancel := context.WithTimeout(ctx, c.Config.Timeout)
	defer cancel()
	s, err := c.Open(ctx)
	if err != nil {
		return counts, err
	}
	if s.Abort == nil {
		_ = s.Conn.Close()
		return counts, errCopyStream
	}
	defer s.Abort()
	defer context.AfterFunc(ctx, s.Abort)()
	if _, err = s.check(p, true); err != nil {
		return counts, err
	}
	// The frozen image itself backs every request, including a cache miss
	// for an unchanged block. No provisional copy is needed.
	blocks, scan, err := ReadChangedBlocks(ctx, source, current, base, dirty,
		func(context.Context, artifact.Digest, []byte) error { return nil })
	counts.ChangeCounts = scan
	if err != nil {
		return counts, err
	}
	s.Conn = countedCopy{s.Conn, &counts}
	if err = binary.Write(s.Conn, copyOrder, blocks); err == nil {
		err = s.Send(ctx, current, frozenSource{source, blocks, &counts})
	}
	return counts, err
}

type countedCopy struct {
	net.Conn
	counts *SendCounts
}

func (c countedCopy) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.counts.WireWrites++
	c.counts.WireBytes += int64(n)
	return n, err
}

type frozenSource struct {
	source *io.SectionReader
	blocks []artifact.Digest
	counts *SendCounts
}

// SendBlock requests a whole extent. Check it before any of it crosses
// the link, including extents the hints let the scan skip.
func (s frozenSource) ReadAt(p []byte, off int64) (int, error) {
	n, err := s.source.ReadAt(p, off)
	s.counts.TransferReads++
	s.counts.TransferBytes += int64(n)
	s.counts.SourceBytes += int64(n)
	if err != nil && err != io.EOF {
		return 0, err
	}
	if n != len(p) || sha256.Sum256(p) != s.blocks[off/artifact.BlockSize] {
		return 0, errCopyStream
	}
	return n, nil
}
