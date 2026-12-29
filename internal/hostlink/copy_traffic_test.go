package hostlink

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
)

// Hold the body until the sender exits. The sender waits for the header reads
// before filling the window so none of the initial credit is replenished.
type heldBody struct {
	net.Conn
	ready chan struct{}
	ctx   context.Context
}

func (c *heldBody) Read(b []byte) (int, error) {
	if c.ready != nil && len(b) > copyWindow {
		close(c.ready)
		c.ready = nil
		<-c.ctx.Done()
	}
	return c.Conn.Read(b)
}

const copyWindow = 64 * (32 << 10)

type windowWriter struct {
	net.Conn
	ctx     context.Context
	headers int
	ready   chan struct{}
	full    chan struct{}
}

func (c *windowWriter) Write(b []byte) (int, error) {
	if len(b) <= copyWindow {
		c.headers += len(b)
		return c.Conn.Write(b)
	}
	select {
	case <-c.ready:
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	}
	n, err := c.Conn.Write(b[:copyWindow-c.headers])
	if err != nil {
		return n, err
	}
	close(c.full)
	m, err := c.Conn.Write(b[n:])
	return n + m, err
}

func checkCopyStreams(t *testing.T, p *fakePrimary, key ssh.PublicKey, dial func() *ssh.Client, probe func(string)) {
	t.Helper()
	worker := sha256.Sum256(key.Marshal())
	data := make([]byte, artifact.BlockSize)
	_, _ = rand.Read(data)
	ids := []artifact.Digest{sha256.Sum256(data)}
	for _, direction := range []uint8{linkwire.StageBlocks, linkwire.ExportBlocks} {
		dir := t.TempDir()
		pin := linkwire.CopyPin{
			Version: 1, Worker: worker, Operation: artifact.Digest{2}, Generation: 3,
			Direction: direction, Scope: artifact.Digest{direction}, Base: artifact.Digest{4},
			Root: artifact.BlocksDigest(int64(len(data)), ids), Size: int64(len(data)),
		}
		attempt := func(hold bool) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			client := dial()
			copies := &Copies{client: client}
			abort := func() { _ = client.Close() }
			defer func() { _ = copies.Close() }()
			opened := make(chan net.Conn, 1)
			failed := make(chan error, 1)
			go func() {
				c, err := copies.DialContext(ctx, "", "")
				if err != nil {
					failed <- err
					return
				}
				opened <- c
			}()
			var nc ssh.NewChannel
			select {
			case nc = <-p.copyOpens:
			case err := <-failed:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			ch, requests, err := nc.Accept()
			if err != nil {
				t.Fatal(err)
			}
			go ssh.DiscardRequests(requests)
			var local net.Conn
			select {
			case local = <-opened:
			case err := <-failed:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			sender := linkwire.CopyStream{Abort: abort, Conn: local, Worker: worker, Channel: nc.ChannelType(), OnWorker: true}
			receiver := linkwire.CopyStream{Abort: abort, Conn: chanconn.New(ch, local.RemoteAddr(), local.LocalAddr()), Worker: worker, Channel: nc.ChannelType()}
			if direction == linkwire.StageBlocks {
				sender, receiver = receiver, sender
			}
			transfer, stop := context.WithCancel(ctx)
			defer stop()
			held, release := context.WithCancel(ctx)
			defer release()
			full := make(chan struct{})
			if hold {
				ready := make(chan struct{})
				sender.Conn = &windowWriter{ctx: transfer, Conn: sender.Conn, ready: ready, full: full}
				receiver.Conn = &heldBody{receiver.Conn, ready, held}
			}
			streamCtx := transfer
			if direction == linkwire.ExportBlocks {
				streamCtx = ctx
			}
			sent := make(chan error, 1)
			go func() {
				defer release()
				sent <- sender.Send(streamCtx, pin, bytes.NewReader(data))
			}()
			received := make(chan error, 1)
			go func() {
				folder, err := receiver.Receive(streamCtx, pin, dir, [32]byte{1}, ids)
				if err == nil {
					var got []byte
					got, err = folder.Get(ctx, ids[0])
					if err == nil && !bytes.Equal(got, data) {
						err = errors.New("recovered copy differs")
					}
				}
				received <- err
			}()
			if hold {
				select {
				case <-full:
				case err := <-sent:
					t.Fatalf("early send: %v", err)
				case err := <-received:
					t.Fatalf("early receive: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if direction == linkwire.StageBlocks {
					probe("stage window full")
				} else {
					probe("export window full")
				}
				select {
				case err := <-sent:
					t.Fatalf("unexpected send completion: %v", err)
				default:
				}
				if direction == linkwire.ExportBlocks {
					_ = copies.Close()
				}
				stop()
			}
			for _, done := range []chan error{sent, received} {
				select {
				case err := <-done:
					if ctx.Err() != nil {
						t.Fatal(ctx.Err())
					}
					if (err != nil) != hold {
						t.Fatalf("direction %d interrupted %t: %v", direction, hold, err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		}
		attempt(true)
		attempt(false)
		probe("stream recovered")
	}
}
