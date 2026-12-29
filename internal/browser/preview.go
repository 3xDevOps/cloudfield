package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Preview speaks only the same bounded operations as the companion. A desktop
// owns one ephemeral partition; neither side can choose another run or reuse a
// previous partition's control lease.
type Preview struct {
	conn      io.ReadWriteCloser
	authorize func(context.Context) error
	gate      chan struct{}
	replies   chan previewReply
	done      chan struct{}
	stop      func()
	sequence  uint64
	mu        sync.Mutex
	session   string
}

type previewReply struct {
	ID       uint64   `json:"id"`
	Result   Result   `json:"result"`
	Error    *Error   `json:"error"`
	Image    []byte   `json:"image"`
	Metadata Metadata `json:"metadata"`
}

func NewPreview(conn io.ReadWriteCloser, authorize func(context.Context) error) *Preview {
	p := &Preview{conn: conn, authorize: authorize, gate: make(chan struct{}, 1), replies: make(chan previewReply, 1), done: make(chan struct{}), session: "preview-" + uuid.NewString()}
	p.stop = sync.OnceFunc(func() {
		close(p.done)
		_ = p.conn.Close()
	})
	p.gate <- struct{}{}
	return p
}

func (p *Preview) Session() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.session
}

// Serve reads even while idle: the last page may disappear without another
// request. Closing the channel fences every outstanding call, without replay.
func (p *Preview) Serve(ctx context.Context) {
	defer p.stop()
	stop := context.AfterFunc(ctx, p.stop)
	defer stop()
	timer := time.AfterFunc(10*time.Second, p.stop)
	err := json.NewEncoder(p.conn).Encode(protocol.DevStreamResponse{OK: true, SessionID: p.Session()})
	timer.Stop()
	if err != nil {
		return
	}
	<-p.gate
	scanner := bufio.NewScanner(p.conn)
	scanner.Buffer(nil, protocol.MaxDevPreviewBytes+1)
	for scanner.Scan() {
		var reply previewReply
		if json.Unmarshal(scanner.Bytes(), &reply) != nil {
			return
		}
		select {
		case p.replies <- reply:
		default:
			return
		}
	}
}

func (p *Preview) exchange(ctx context.Context, req Request) (previewReply, error) {
	var reply previewReply
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	select {
	case p.gate <- struct{}{}:
		defer func() { <-p.gate }()
	case <-ctx.Done():
		return reply, ctx.Err()
	case <-p.done:
		return reply, ErrUnavailable
	}
	select {
	case <-p.done:
		return reply, ErrUnavailable
	default:
	}
	if req.SessionID != p.Session() {
		return reply, &Error{Code: "stale_target", Message: "the desktop preview changed"}
	}
	if err := p.authorize(ctx); err != nil {
		return reply, err
	}
	p.sequence++
	command := struct {
		ID      uint64  `json:"id"`
		Request Request `json:"request"`
		Next    string  `json:"next_session_id,omitempty"`
	}{ID: p.sequence, Request: req}
	if req.Operation == "reset" {
		command.Next = "preview-" + uuid.NewString()
	}
	// Drain an admitted command even when a viewer goes away. A timeout,
	// unlike a viewer disconnect, fences the whole transport.
	timer := time.AfterFunc(35*time.Second, p.stop)
	defer timer.Stop()
	if err := json.NewEncoder(p.conn).Encode(command); err != nil {
		return reply, fmt.Errorf("send desktop preview command: %w", err)
	}
	select {
	case reply = <-p.replies:
	case <-p.done:
		return reply, ErrUnavailable
	}
	if reply.ID != command.ID {
		p.stop()
		return reply, errors.New("unexpected desktop preview reply")
	}
	if reply.Error != nil {
		return reply, reply.Error
	}
	if command.Next != "" {
		p.mu.Lock()
		p.session = command.Next
		p.mu.Unlock()
		reply.Result.SessionID = command.Next
	}
	return reply, nil
}

func (p *Preview) Do(ctx context.Context, req Request) (Result, error) {
	if err := req.Validate(); err != nil {
		return Result{}, err
	}
	if req.Operation == "select_option" && req.Values == nil {
		req.Values = []string{}
	}
	reply, err := p.exchange(ctx, req)
	if err != nil {
		return Result{}, err
	}
	r := reply.Result
	if r.Page != nil && (r.Page.SessionID != req.SessionID || req.PageID != "" && r.Page.PageID != req.PageID) {
		return Result{}, errors.New("desktop preview page changed")
	}
	for _, page := range r.Pages {
		if page.SessionID != req.SessionID {
			return Result{}, errors.New("desktop preview session changed")
		}
	}
	return r, nil
}

func (p *Preview) ReleaseInput(ctx context.Context, session string) error {
	if p.Session() != session {
		return nil
	}
	_, err := p.exchange(ctx, Request{Operation: "release-input", SessionID: session})
	return err
}

func (p *Preview) Capture(ctx context.Context, req Request) (Capture, error) {
	if err := req.validateTarget(); err != nil {
		return Capture{}, err
	}
	req.Operation = "capture"
	reply, err := p.exchange(ctx, req)
	if err != nil {
		return Capture{}, err
	}
	m := reply.Metadata
	if m.SessionID != req.SessionID || m.PageID != req.PageID || m.PageRevision != req.PageRevision || m.ContentType != "image/png" || len(reply.Image) > MaxImageBytes {
		return Capture{}, errors.New("invalid desktop preview capture")
	}
	return validatePNG(Capture{Metadata: m, Bytes: reply.Image})
}

// Only other viewers need frames. The hosting desktop renders the guest
// directly; when nobody else is watching no images cross the connection.
func (p *Preview) Stream(ctx context.Context, req Request, receive func(Capture) error) error {
	req.Operation = "frame"
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		reply, err := p.exchange(ctx, req)
		if err != nil {
			return err
		}
		if reply.Metadata.ContentType != "image/jpeg" || len(reply.Image) == 0 || len(reply.Image) > MaxFrameBytes {
			return errors.New("invalid desktop preview frame")
		}
		if err := receive(Capture{Metadata: reply.Metadata, Bytes: reply.Image}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
