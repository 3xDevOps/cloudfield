package sshd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// stalledChannel is a control channel whose peer gives no window credit:
// Write blocks until the transport is aborted.
type stalledChannel struct {
	aborted chan struct{}
	written bytes.Buffer
	stall   bool
	// entered is closed once a stalled Write has begun.
	entered chan struct{}
}

func (c *stalledChannel) Read([]byte) (int, error) { return 0, io.EOF }
func (c *stalledChannel) Write(p []byte) (int, error) {
	if c.stall {
		close(c.entered)
		<-c.aborted
		return 0, io.ErrClosedPipe
	}
	return c.written.Write(p)
}
func (c *stalledChannel) Close() error                                   { return nil }
func (c *stalledChannel) CloseWrite() error                              { return nil }
func (c *stalledChannel) SendRequest(string, bool, []byte) (bool, error) { return false, nil }
func (c *stalledChannel) Stderr() io.ReadWriter                          { return &bytes.Buffer{} }

func refusedFrame(frameTimeout time.Duration) (*controlFrameReader, *stalledChannel) {
	ch := &stalledChannel{aborted: make(chan struct{})}
	s := &Server{cfg: Config{controlReadIdleTimeout: time.Hour, controlFrameTimeout: frameTimeout}}
	input := &controlFrameReader{server: s, ctx: context.Background(), abort: func() { close(ch.aborted) }}
	// As at admission: the probe byte recorded progress, which started the frame's timer.
	input.begin(false)
	input.recordProgress()
	return input, ch
}

func TestControlBusyAnswerKeepsFrameDeadline(t *testing.T) {
	t.Parallel()
	input, ch := refusedFrame(time.Hour)
	ch.stall = true
	ch.entered = make(chan struct{})
	input.ended = true
	done := make(chan bool, 1)
	go func() {
		done <- refuseControlFrame(ch, bufio.NewReader(strings.NewReader("")), input, []byte(`{"jsonrpc":"2.0","id":9,`), errMemberFrameBusy)
	}()
	// Only once the answer is stuck in Write does the frame's hour pass.
	<-ch.entered
	input.mu.Lock()
	input.started = input.started.Add(-2 * time.Hour)
	input.mu.Unlock()
	input.expire()
	select {
	case usable := <-done:
		if usable {
			t.Fatal("a busy answer the peer never took left the channel usable")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a busy answer the peer never took outlived the frame's deadline")
	}
	input.finish()
}

// repeatReader yields n bytes of 'a' and then a newline.
type repeatReader struct{ n int }

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n < 0 {
		return 0, io.EOF
	}
	if r.n == 0 {
		p[0] = '\n'
		r.n = -1
		return 1, nil
	}
	k := min(len(p), r.n)
	for i := range p[:k] {
		p[i] = 'a'
	}
	r.n -= k
	return k, nil
}

func TestControlRefusedLineCountsAdmissionByte(t *testing.T) {
	t.Parallel()
	prefix := []byte(`{"jsonrpc":"2.0","id":77,"method":"terminal.file","params":{"content":"`)
	// prefix, the dropped probe byte, the rest, and the newline.
	rest := protocol.MaxLineBytes - len(prefix) - 2
	for _, tc := range []struct {
		rest   int
		usable bool
	}{{rest, true}, {rest + 1, false}} {
		input, ch := refusedFrame(time.Hour)
		usable := refuseControlFrame(ch, bufio.NewReaderSize(&repeatReader{n: tc.rest}, maxPendingLineBytes), input, prefix, errMemberFrameBusy)
		input.finish()
		if usable != tc.usable {
			t.Fatalf("a refused line of %d bytes left the channel usable=%v, want %v", len(prefix)+tc.rest+2, usable, tc.usable)
		}
		if usable && !strings.Contains(ch.written.String(), `"id":77`) {
			t.Fatalf("busy answer %q does not carry id 77", ch.written.String())
		}
	}
}

func TestControlRefusedFrameRequestID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prefix, want string }{
		{`{"jsonrpc":"2.0","id":123,"method":"terminal.image","params":{"content":"`, `123`},
		{`{"jsonrpc":"2.0","id":"call-8","params":{"content":"`, `"call-8"`},
		{`{"jsonrpc":"2.0","method":"terminal.image","params":{"content":"aaaa"},"id":12`, `null`},
		{`{"jsonrpc":"2.0","params":{"content":"`, `null`},
	} {
		got, err := json.Marshal(requestID([]byte(tc.prefix)))
		if err != nil || string(got) != tc.want {
			t.Errorf("requestID(%q) = %s, %v; want %s", tc.prefix, got, err, tc.want)
		}
	}
}
