package linkwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

// The fixture supplies the authenticated link identity separately from
// either endpoint's disk record. Only the channel byte stream is used.
type fixtureChannel struct {
	ssh.Channel
	pipe net.Conn
}

func (c fixtureChannel) Read(b []byte) (int, error)  { return c.pipe.Read(b) }
func (c fixtureChannel) Write(b []byte) (int, error) { return c.pipe.Write(b) }
func (c fixtureChannel) Close() error                { return c.pipe.Close() }

func fixtureStream(c net.Conn, worker bool) CopyStream {
	return CopyStream{
		Conn:   chanconn.New(fixtureChannel{pipe: c}, c.LocalAddr(), c.RemoteAddr()),
		Worker: artifact.Digest{1}, Channel: hostproto.ChannelCopy, OnWorker: worker,
		Abort: func() { _ = c.Close() },
	}
}

type copyImage struct {
	*bytes.Reader
	offsets []int64
}

func (i *copyImage) ReadAt(b []byte, off int64) (int, error) {
	i.offsets = append(i.offsets, off)
	return i.Reader.ReadAt(b, off)
}

type copyPipe struct {
	net.Conn
	write func([]byte) []byte
}

func (p copyPipe) Write(b []byte) (int, error) {
	out := p.write(b)
	if len(out) != len(b) {
		_, err := p.Conn.Write(out)
		return len(out), errors.Join(err, io.ErrUnexpectedEOF)
	}
	return p.Conn.Write(out)
}

func TestCopyStream(t *testing.T) {
	const size = artifact.BlockSize
	data := make([]byte, size+3)
	data[0] = 1
	copy(data[size:], "end")
	ids := []artifact.Digest{sha256.Sum256(data[:size]), sha256.Sum256(data[size:])}
	for _, direction := range []uint8{StageBlocks, ExportBlocks} {
		pin := CopyPin{
			Version: 1, Worker: artifact.Digest{1}, Operation: artifact.Digest{2},
			Generation: 3, Direction: direction, Scope: artifact.Digest{direction},
			Base: artifact.Digest{4}, Root: artifact.BlocksDigest(int64(len(data)), ids), Size: int64(len(data)),
		}
		dir := t.TempDir()
		link := CopyStream{Worker: pin.Worker, OnWorker: direction == ExportBlocks}
		link.Channel = hostproto.ChannelStream
		if _, err := link.check(pin, true); err == nil {
			t.Fatal("expected copy channel")
		}

		run := func(want CopyPin, edit func([]byte) []byte, ok bool, offsets ...int64) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			a, b := net.Pipe()
			sender := fixtureStream(a, direction == ExportBlocks)
			receiver := fixtureStream(b, !sender.OnWorker)
			if edit != nil {
				sender.Conn = copyPipe{sender.Conn, edit}
			}
			image := &copyImage{Reader: bytes.NewReader(data)}
			done := make(chan error, 1)
			go func() { done <- sender.Send(ctx, pin, image) }()
			folder, err := receiver.Receive(ctx, want, dir, [32]byte{1}, ids)
			sent := <-done
			if ctx.Err() != nil || (err == nil) != ok || (folder != nil) != ok || (ok && sent != nil) || !slices.Equal(image.offsets, offsets) {
				t.Fatalf("direction %d: send %v receive %v reads %v", direction, sent, err, image.offsets)
			}
		}
		for _, change := range []func(*CopyPin){
			func(p *CopyPin) { p.Worker[0]++ }, func(p *CopyPin) { p.Operation[0]++ },
			func(p *CopyPin) { p.Generation++ }, func(p *CopyPin) { p.Direction = 3 - direction },
			func(p *CopyPin) { p.Version++ }, func(p *CopyPin) { p.Scope[0]++ },
			func(p *CopyPin) { p.Root[0]++ }, func(p *CopyPin) { p.Base[0]++ }, func(p *CopyPin) { p.Size++ },
		} {
			other := pin
			change(&other)
			run(other, nil, false)
		}
		var old []byte
		run(pin, func(b []byte) []byte {
			if len(b) == binary.Size(copyRequest{}) {
				old = bytes.Clone(b)
			}
			if len(b) == 4 {
				copyOrder.PutUint32(b, size+2)
			}
			return b
		}, false, 0)
		run(pin, func(b []byte) []byte {
			if len(b) == len(old) {
				return old
			}
			return b
		}, false, 0)
		var first []byte
		run(pin, func(b []byte) []byte {
			if len(b) == binary.Size(copyRequest{}) {
				if first != nil {
					return first
				}
				first = bytes.Clone(b)
			}
			return b
		}, false, 0, size)
		run(pin, func(b []byte) []byte {
			if bytes.Equal(b, []byte{blockSent, 'e', 'n', 'd'}) {
				return b[:2]
			}
			return b
		}, false, size)
		run(pin, func(b []byte) []byte {
			if len(b) == binary.Size(copyRequest{}) && copyOrder.Uint32(b[len(b)-4:]) == copyEnd {
				return nil
			}
			return b
		}, false, size)
		run(pin, nil, true)
		data[size]++
		ids[1] = sha256.Sum256(data[size:])
		pin.Root = artifact.BlocksDigest(pin.Size, ids)
		run(pin, nil, true, size)
		data[size]--
		ids[1] = sha256.Sum256(data[size:])
	}
}

type pendingOffer struct {
	net.Conn
	reading chan struct{}
}

func (c pendingOffer) Read(b []byte) (int, error) {
	close(c.reading)
	return c.Conn.Read(b)
}

// Sending a channel close does not itself deliver EOF to the local reader.
func (pendingOffer) Close() error { return nil }

func TestCopyStreamCancelOffer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	s := fixtureStream(a, true)
	reading := make(chan struct{})
	s.Conn = pendingOffer{s.Conn, reading}
	p := CopyPin{Version: 1, Worker: s.Worker, Operation: artifact.Digest{2}, Generation: 1, Direction: StageBlocks, Scope: artifact.Digest{3}, Base: artifact.Digest{4}, Root: artifact.Digest{5}, Size: 1}
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, err := s.Receive(ctx, p, dir, [32]byte{1}, nil)
		done <- err
	}()
	select {
	case <-reading:
	case err := <-done:
		t.Fatalf("receive ended before the offer: %v", err)
	case <-time.After(time.Second):
		t.Fatal("receive did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("copy completed")
		}
	case <-time.After(time.Second):
		t.Fatal("receive still pending")
	}
}

func TestCopyStreamInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	p := CopyPin{Version: 1, Worker: artifact.Digest{1}, Operation: artifact.Digest{2}, Generation: 1, Direction: StageBlocks, Scope: artifact.Digest{3}, Base: artifact.Digest{4}, Root: artifact.Digest{5}, Size: 1}
	blocked := make(chan struct{})
	s := fixtureStream(copyPipe{a, func(b []byte) []byte { close(blocked); return b }}, false)
	done := make(chan error, 1)
	go func() { done <- s.Send(ctx, p, bytes.NewReader([]byte{1})) }()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("copy did not start")
	}
	input, peer := net.Pipe()
	defer func() { _ = input.Close(); _ = peer.Close() }()
	if err := input.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = peer.Write([]byte("x")) }()
	var key [1]byte
	if _, err := io.ReadFull(input, key[:]); err != nil || key[0] != 'x' {
		t.Fatal("input", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("copy completed")
		}
	case <-time.After(time.Second):
		t.Fatal("copy still pending")
	}
}

func TestCopyStreamImageScope(t *testing.T) {
	dir := t.TempDir()
	cfg := &CopyConfig{Timeout: 5 * time.Second, Cache: func(context.Context, string) (string, [32]byte, error) {
		return dir, [32]byte{1}, nil
	}}
	data := []byte("disk")
	h := Header{Copy: true, Op: OpStage, Run: "run", Create: "create", Generation: 3, State: ImageOf(int64(len(data)), sha256.Sum256(data))}
	for _, test := range []struct {
		from, to   string
		generation int64
		offsets    int
		ok         bool
	}{{"a", "a", 3, 1, true}, {"a", "a", 3, 0, true}, {"b", "b", 3, 1, true}, {"a", "b", 3, 0, false}, {"a", "a", 4, 0, false}} {
		a, b := net.Pipe()
		sender := Copies{Config: cfg, Team: test.from, Epoch: 2, Open: func(context.Context) (CopyStream, error) { return fixtureStream(a, false), nil }}
		receiver := Copies{Config: cfg, Team: test.to, Epoch: 2, Open: func(context.Context) (CopyStream, error) { return fixtureStream(b, true), nil }}
		done := make(chan error, 1)
		image := &copyImage{Reader: bytes.NewReader(data)}
		go func() { done <- sender.Send(t.Context(), h.StageImage("state"), image) }()
		want := h
		want.Generation = test.generation
		body, err := receiver.Receive(t.Context(), want.StageImage("state"))
		if sent := <-done; (sent == nil) != test.ok || (err == nil) != test.ok || len(image.offsets) != test.offsets {
			t.Fatalf("%+v: sender %v, receiver %v, offsets %v", test, sent, err, image.offsets)
		}
		if err == nil {
			if got, err := io.ReadAll(body); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("received %d bytes: %v", len(got), err)
			}
		}
	}
}
