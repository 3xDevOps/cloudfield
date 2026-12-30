//go:build linux

package teamend

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
)

// Export is this machine's end of the export streams of its teams'
// controllers. Every field but Blocks is set.
type Export struct {
	Source  *fleetsession.Exports
	Budgets linkwire.ExportBudgets
	// Blocks offers every export in blocks. It is set on a machine that runs
	// its own team's sessions alone.
	Blocks bool
}

// exportAsk is the export a guest stream's payload asks for, if it asks
// for one.
func exportAsk(extra []byte) (linkwire.ExportAsk, bool) {
	var ask linkwire.ExportAsk
	if len(extra) > linkwire.ExportMaxAsk || json.Unmarshal(extra, &ask) != nil || ask.Export != 1 {
		return linkwire.ExportAsk{}, false
	}
	return ask, true
}

// serve answers one export stream of the connection ctx's link was
// opened on. A refusal writes no header: the stream's end is the answer.
// The machine's own reads before its header are not the stream's idle
// time: the controller bounds them, and the stream is bounded from the
// header on.
func (x *Export) serve(ctx context.Context, ask linkwire.ExportAsk, nc ssh.NewChannel, dial copyDial) {
	raw, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = raw.Close() }()
	err = x.Source.Export(ctx, fleetsession.ExportRequest{
		Run: domain.RunID(ask.Run), Generation: ask.Generation, CreateID: ask.Create, Epoch: ask.Epoch,
		Kind: fleetsession.ExportKind(ask.Kind), Finish: ask.Finish,
	}, func(e fleetsession.Export) error {
		ch := linkwire.NewIdle(raw, x.Budgets.Idle)
		defer ch.Stop()
		var send func(io.Reader, linkwire.ExportHeader) error
		if dial != nil {
			send = func(lines io.Reader, h linkwire.ExportHeader) error {
				copies := dial(lines)
				// The controller assembles each image before asking for
				// the next one or acknowledging the finished export.
				ch.Bound(max(x.Budgets.Idle, copies.Config.Timeout))
				defer ch.Bound(max(x.Budgets.Answer, copies.Config.Timeout))
				if copyErr := copies.Send(ctx, h.ExportImage(ask, false), e.State); copyErr != nil {
					return copyErr
				}
				if e.CheckoutSize > 0 {
					return copies.Send(ctx, h.ExportImage(ask, true), e.Checkout)
				}
				return nil
			}
		}
		return x.send(ch, e, send)
	})
	if err != nil {
		slog.Warn("teamend: an export is refused or was cut", "session", ask.Run, "kind", ask.Kind, "error", err)
	}
}

// send is the take of fleetsession.Exports.Export: it returns nil only
// once the controller said it kept the export. The controller has at
// least Budgets.Answer to say so after the last byte.
func (x *Export) send(ch *linkwire.Idle, e fleetsession.Export, send func(io.Reader, linkwire.ExportHeader) error) error {
	var blocks int64
	if x.Blocks {
		blocks = artifact.BlockSize
	}
	h := linkwire.ExportHeader{Copy: send != nil,
		Kind: int(e.Kind), Inventory: e.Inventory, Instance: e.Instance, Clean: e.Clean, StateName: e.StateName, StateTarget: e.StateTarget,
		Size: e.Size, CheckoutSize: e.CheckoutSize, CheckoutDigest: e.CheckoutDigest, Blocks: blocks, Batches: x.Blocks && e.CheckoutSize > 0,
	}
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(head) > linkwire.ExportMaxHeader {
		return fmt.Errorf("an export header of %d bytes is over %d", len(head), linkwire.ExportMaxHeader)
	}
	if err = binary.Write(ch, binary.BigEndian, uint32(len(head))); err == nil {
		_, err = ch.Write(head)
	}
	if err != nil {
		return fmt.Errorf("send the export's header: %w", err)
	}
	lines := bufio.NewReader(io.LimitReader(ch, 2*linkwire.ExportMaxLine+64+linkwire.ExportMaxNext+linkwire.ExportMaxBlocks*int64(len(artifact.Digest{}))))
	line, err := linkwire.ReadExportLine(lines)
	if err == nil && line.Copy {
		if send == nil || line.Body || line.Blocks {
			return errors.New("unexpected export transport")
		}
		if err = send(lines, h); err != nil {
			return err
		}
		line, err = linkwire.ReadExportLine(lines)
	} else if err == nil && send != nil && (line.Blocks || line.Body) {
		return errors.New("unexpected export transport")
	} else if err == nil && line.Blocks {
		if blocks == 0 || line.Have < 0 || line.Have > linkwire.ExportMaxBlocks {
			return fmt.Errorf("the controller asks for blocks of this export with %d of its own", line.Have)
		}
		have := make([]artifact.Digest, line.Have)
		for i := range have {
			if _, err = io.ReadFull(lines, have[i][:]); err != nil {
				return fmt.Errorf("read the blocks the controller has: %w", err)
			}
		}
		if err = linkwire.SendBlocks(ch, e.State, e.Size, have); err != nil {
			return fmt.Errorf("send the export's blocks: %w", err)
		}
		if e.CheckoutSize > 0 {
			var next io.ByteReader
			if line.Batches {
				next = lines
			}
			if err = linkwire.SendCheckoutBlocks(ch, e.Checkout, e.CheckoutSize, next); err != nil {
				return fmt.Errorf("send the checkout's blocks: %w", err)
			}
		}
		ch.Bound(x.Budgets.Answer)
		line, err = linkwire.ReadExportLine(lines)
	} else if err == nil && line.Body {
		for _, part := range []struct {
			r    io.Reader
			size int64
		}{{e.State, e.Size}, {e.Checkout, e.CheckoutSize}} {
			if part.size == 0 {
				continue
			}
			n, copyErr := io.Copy(ch, io.LimitReader(part.r, part.size))
			if copyErr == nil && n != part.size {
				copyErr = fmt.Errorf("the bytes ended after %d of %d", n, part.size)
			}
			if copyErr != nil {
				return fmt.Errorf("send the export's bytes: %w", copyErr)
			}
		}
		ch.Bound(x.Budgets.Answer)
		line, err = linkwire.ReadExportLine(lines)
	}
	switch {
	case err != nil:
		return fmt.Errorf("the controller ended the export before its answer: %w", err)
	case line.OK:
		_, _ = ch.Write([]byte{linkwire.ExportEnded})
		return nil
	case line.Error != "":
		return errors.New("the controller did not keep the export: " + line.Error)
	}
	return errors.New("the controller's answer says nothing")
}
