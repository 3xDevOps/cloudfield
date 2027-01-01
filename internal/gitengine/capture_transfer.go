package gitengine

import (
	"context"
	"io"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CaptureBytes measures one attempt, including work done before a failure.
// Read counts compressed Git bytes delivered to index-pack. Changed counts
// bytes in new nonempty packs installed in the session's private archive.
// Neither counts indexes, manifests, disk scans or logical checkout size.
type CaptureBytes struct {
	Read    int64
	Changed int64
}

// CaptureWorkMeasured is CaptureWork with incremental transfer from the
// previous capture in this generation. The new proofs are checked in full.
func (e *Engine) CaptureWorkMeasured(ctx context.Context, run *domain.Run, c artifact.Capture) ([]artifact.Receipt, CaptureBytes, error) {
	var counts CaptureBytes
	proofs, err := e.captureWork(ctx, run, c, &counts)
	return proofs, counts, err
}

type captureTransfer struct {
	counts *CaptureBytes
	prior  []string
}

type capturePackWriter struct {
	dst    io.Writer
	counts *CaptureBytes
}

func (w capturePackWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	w.counts.Read += int64(n)
	return n, err
}

func allHeld(tips, haves []string) bool {
	held := make(map[string]bool, len(haves))
	for _, id := range haves {
		held[id] = true
	}
	for _, id := range tips {
		if !held[id] {
			return false
		}
	}
	return true
}

// Only offer the checkout its own pinned objects. The pins narrow the
// transfer, never the independent walks of the new carry and tree.
func (e *Engine) captureHaves(ctx context.Context, key domain.RunID, archive string, keys []domain.RunID, meta runMeta, c artifact.Capture) ([]string, error) {
	digest, m, err := namedCapture(archive, key, carryLatest)
	if err != nil || digest == "" || m.Generation != c.Generation {
		return nil, err
	}
	if m.Run != c.Run || m.Workspace != meta.Workspace || m.Base != meta.Base || !slices.Equal(m.Checkouts, keys) {
		return nil, errInvalidCapture
	}
	pin, err := e.refTip(ctx, archive, capturePrefix(key)+digest+captureTree)
	if err != nil {
		return nil, err
	}
	if pin != m.Tree {
		return nil, errInvalidCapture
	}
	if _, err = receiptDigest(m.Carry); err != nil {
		return nil, err
	}
	work, err := e.pinnedCarry(ctx, key, archive, m.Carry)
	if err != nil {
		return nil, err
	}
	if work.Capture == nil || !sameCapture(*work.Capture, m.Capture) || work.Head != m.Head || work.Base != m.Base {
		return nil, errInvalidCapture
	}
	return append(work.ids(), m.Tree), nil
}
