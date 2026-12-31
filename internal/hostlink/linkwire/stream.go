package linkwire

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

const (
	StageBlocks  uint8 = 1
	ExportBlocks uint8 = 2
	copyEnd            = ^uint32(0)
)

// CopyStream owns one established channel. The authenticated link supplies
// Worker, channel type and local role independently of the authorized pin.
type CopyStream struct {
	Conn     net.Conn
	Worker   artifact.Digest
	Channel  string
	OnWorker bool
	disk     artifact.Digest // whole image named on the admitted stream

	// Abort must interrupt local I/O on this copy transport, even when
	// the peer cannot acknowledge an SSH channel close. Bind it to the
	// connection that opened Conn, never to a replacement or input link.
	Abort func()
}

// CopyPin comes from local authorization for the current generation.
// Scope includes the disk, operation and direction. Reauthorize on reconnect.
type CopyPin struct {
	Version           uint8
	Worker, Operation artifact.Digest
	Generation        uint64
	Direction         uint8
	Scope, Base, Root artifact.Digest
	Size              int64
}

type copyOffer struct {
	Pin       CopyPin
	Challenge [16]byte
}

type copySession struct {
	Challenge, Reply [16]byte
}

type copyRequest struct {
	Session copySession
	Index   uint32
}

var errCopyStream = errors.New("blockcopy: unexpected stream record")

func (s CopyStream) check(p CopyPin, sending bool) (BlockRecord, error) {
	r := BlockRecord{Version: int(p.Version), Scope: p.Scope, Base: p.Base, Root: p.Root, Size: p.Size, disk: s.disk}
	if s.Channel != hostproto.ChannelCopy || s.Worker != p.Worker || p.Worker == (artifact.Digest{}) ||
		p.Operation == (artifact.Digest{}) || p.Generation == 0 || !r.matches(r) || p.Size > ExportMaxCheckout ||
		(p.Direction != StageBlocks && p.Direction != ExportBlocks) || (p.Direction == ExportBlocks) != (sending == s.OnWorker) {
		return BlockRecord{}, errCopyStream
	}
	return r, nil
}

var copyOrder = binary.BigEndian

func (s CopyStream) watch(ctx context.Context) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		s.Abort()
		close(done)
	})
	return func() {
		// Closing an SSH channel can itself wait for a transport write.
		_ = s.Conn.Close()
		if !stop() {
			<-done
		}
	}
}

// Send serves increasing requests from a pinned image until the peer ends
// the exchange. Completion conveys no permission to restore the disk.
func (s CopyStream) Send(ctx context.Context, p CopyPin, image io.ReaderAt) error {
	if s.Abort == nil {
		_ = s.Conn.Close()
		return errCopyStream
	}
	defer s.watch(ctx)()
	r, err := s.check(p, true)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	offer := copyOffer{Pin: p}
	_, _ = rand.Read(offer.Challenge[:])
	if err = binary.Write(s.Conn, copyOrder, offer); err != nil {
		return err
	}
	var echo copyOffer
	if err = binary.Read(s.Conn, copyOrder, &echo); err != nil {
		return err
	}
	if echo != offer {
		return errCopyStream
	}
	session := copySession{Challenge: offer.Challenge}
	if _, err = io.ReadFull(s.Conn, session.Reply[:]); err != nil {
		return err
	}
	var next uint32
	var buf bytes.Buffer
	for {
		var q copyRequest
		if err = binary.Read(s.Conn, copyOrder, &q); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if q.Session != session || q.Index < next {
			return errCopyStream
		}
		if q.Index == copyEnd {
			return binary.Write(s.Conn, copyOrder, q)
		}
		next = q.Index + 1
		buf.Reset()
		if err = SendBlock(&buf, image, r, r, int(q.Index)); err != nil {
			return err
		}
		if err = binary.Write(s.Conn, copyOrder, q); err != nil {
			return err
		}
		if err = binary.Write(s.Conn, copyOrder, uint32(buf.Len())); err != nil {
			return err
		}
		if _, err = buf.WriteTo(s.Conn); err != nil {
			return err
		}
	}
}

// Receive requests missing blocks only. Retry with a fresh stream and the
// same store after an interrupted exchange.
func (s CopyStream) Receive(ctx context.Context, p CopyPin, dir string, key [32]byte, blocks []artifact.Digest) (*artifact.Folder, error) {
	if s.Abort == nil {
		_ = s.Conn.Close()
		return nil, errCopyStream
	}
	defer s.watch(ctx)()
	r, err := s.check(p, false)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var offer copyOffer
	if err = binary.Read(s.Conn, copyOrder, &offer); err != nil {
		return nil, err
	}
	if offer.Pin != p {
		return nil, errCopyStream
	}
	session := copySession{Challenge: offer.Challenge}
	_, _ = rand.Read(session.Reply[:])
	if err = binary.Write(s.Conn, copyOrder, offer); err != nil {
		return nil, err
	}
	if _, err = s.Conn.Write(session.Reply[:]); err != nil {
		return nil, err
	}
	request := func(index uint32) error {
		q := copyRequest{session, index}
		if writeErr := binary.Write(s.Conn, copyOrder, q); writeErr != nil {
			return writeErr
		}
		var echo copyRequest
		if readErr := binary.Read(s.Conn, copyOrder, &echo); readErr != nil {
			return readErr
		}
		if echo != q {
			return errCopyStream
		}
		return ctx.Err()
	}
	folder, err := ReceiveBlocks(ctx, dir, key, r, r, blocks, func(i int) ([]byte, error) {
		if requestErr := request(uint32(i)); requestErr != nil {
			return nil, requestErr
		}
		var n uint32
		if sizeErr := binary.Read(s.Conn, copyOrder, &n); sizeErr != nil {
			return nil, sizeErr
		}
		extent := min(int64(artifact.BlockSize), r.Size-int64(i)*artifact.BlockSize)
		if n == 0 || int64(n) > extent+1 {
			return nil, errCopyStream
		}
		body := make([]byte, n)
		_, bodyErr := io.ReadFull(s.Conn, body)
		return body, bodyErr
	})
	if err != nil {
		return nil, err
	}
	if err = request(copyEnd); err != nil {
		return nil, err
	}
	return folder, nil
}
