package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// sessionStream uses the raw channel because x/crypto's Session.Wait fails
// with "ssh: session not started" after RequestSubsystem, so it cannot
// report a subsystem's exit status.
type sessionStream struct {
	io.Reader
	stdin io.WriteCloser
	// nil in tests that fake the stream.
	ch       ssh.Channel
	closeCh  func() error
	wait     func() error
	waitOnce sync.Once
	waitErr  error
	// statusPromised marks a stream whose server ends every acknowledged
	// session with an exit status, so a close without one is a lost
	// connection rather than a normal end.
	statusPromised bool
}

func (s *sessionStream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if err != io.EOF {
		return n, err
	}
	s.waitOnce.Do(func() {
		if s.wait != nil {
			s.waitErr = s.wait()
		}
		if errors.Is(s.waitErr, errNoExitStatus) && !s.statusPromised {
			s.waitErr = nil
		}
	})
	if s.waitErr != nil {
		return n, s.waitErr
	}
	return n, io.EOF
}

func (s *sessionStream) Write(p []byte) (int, error) { return s.stdin.Write(p) }
func (s *sessionStream) CloseWrite() error           { return s.stdin.Close() }

// Close sends no EOF first: x/crypto's CloseWrite sets a flag that a
// concurrent Write reads without a lock, and an abandoned call closes its
// channel while its writer may still run. The close alone ends the peer's
// reads.
func (s *sessionStream) Close() error {
	if s.closeCh == nil {
		return nil
	}
	return s.closeCh()
}

// channelStdin adapts an SSH channel's write side to io.WriteCloser with
// Close as half-close, so ending input leaves remote output readable.
type channelStdin struct{ ch ssh.Channel }

func (w channelStdin) Write(p []byte) (int, error) { return w.ch.Write(p) }
func (w channelStdin) Close() error                { return w.ch.CloseWrite() }

type ptyGeometry struct{ cols, rows uint }

// openChannel opens a channel until ctx ends or the connection does. An
// open sent on a connection x/crypto has just found ended is never
// answered and never fails, so the end itself is waited for.
func (c *Conn) openChannel(ctx context.Context, kind string, extra []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	type opened struct {
		ch   ssh.Channel
		reqs <-chan *ssh.Request
		err  error
	}
	result := make(chan opened)
	abandoned := make(chan struct{})
	go func() {
		ch, reqs, err := c.client.OpenChannel(kind, extra)
		select {
		case result <- opened{ch: ch, reqs: reqs, err: err}:
		case <-abandoned:
			if err == nil {
				_ = ch.Close()
			}
		}
	}()
	select {
	case o := <-result:
		return o.ch, o.reqs, o.err
	case <-c.ended():
	case <-ctx.Done():
	}
	close(abandoned)
	return nil, nil, c.gaveUp(ctx)
}

// gaveUp is why a wait on the connection stopped. An end that coincides
// with a cancel wins, so the caller learns the connection is dead.
func (c *Conn) gaveUp(ctx context.Context) error {
	select {
	case <-c.ended():
		return fmt.Errorf("the connection ended: %w", c.endErr)
	default:
		return ctx.Err()
	}
}

func (c *Conn) openSubsystem(ctx context.Context, name string, pty *ptyGeometry) (*sessionStream, error) {
	ch, reqs, err := c.openChannel(ctx, "session", nil)
	if err != nil {
		return nil, fmt.Errorf("cli: open ssh channel: %w", err)
	}
	exit := make(chan error, 1)
	go func() { exit <- awaitRequests(reqs) }()
	setup := make(chan error, 1)
	go func() { setup <- requestSubsystem(ch, name, pty) }()
	select {
	case err = <-setup:
	case <-c.ended():
		err = fmt.Errorf("cli: subsystem %s: %w", name, c.gaveUp(ctx))
	case <-ctx.Done():
		err = fmt.Errorf("cli: subsystem %s: %w", name, c.gaveUp(ctx))
	}
	if err != nil {
		// Close writes to the transport, which another channel's upload can
		// hold; the caller does not wait for it.
		go func() { _ = ch.Close() }()
		return nil, err
	}
	return &sessionStream{
		Reader:  ch,
		ch:      ch,
		stdin:   channelStdin{ch: ch},
		closeCh: ch.Close,
		wait:    func() error { return <-exit },
	}, nil
}

// requestSubsystem leaves closing ch to its caller, which may give up on
// it while a request here still waits for its reply.
func requestSubsystem(ch ssh.Channel, name string, pty *ptyGeometry) error {
	if pty != nil {
		if err := requestPTY(ch, pty.cols, pty.rows); err != nil {
			return err
		}
	}
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Subsystem string }{name}))
	if err == nil && !ok {
		err = errSubsystemRefused
	}
	if err != nil {
		return fmt.Errorf("cli: subsystem %s: %w", name, err)
	}
	return nil
}

type RemoteExitError = protocol.RemoteExitError

var errNoExitStatus = errors.New("cli: the connection ended before the server sent the session's exit status")

// awaitRequests returns errNoExitStatus for a close without any exit
// status. Requests are acknowledged negatively so an accidental one cannot
// block closure.
func awaitRequests(reqs <-chan *ssh.Request) error {
	res := errNoExitStatus
	for req := range reqs {
		if req.Type == "exit-status" && len(req.Payload) >= 4 {
			res = nil
			if status := binary.BigEndian.Uint32(req.Payload); status != 0 {
				res = &RemoteExitError{Status: int(status)}
			}
		}
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
	}
	return res
}

// requestPTY mirrors the wire format of x/crypto Session.RequestPty with
// an empty mode list.
func requestPTY(ch ssh.Channel, cols, rows uint) error {
	req := struct {
		Term          string
		Cols, Rows    uint32
		Width, Height uint32
		Modes         string
	}{
		Term: "xterm-256color",
		Cols: uint32(cols), Rows: uint32(rows),
		Width: uint32(cols * 8), Height: uint32(rows * 8),
		Modes: string([]byte{0}),
	}
	ok, err := ch.SendRequest("pty-req", true, ssh.Marshal(&req))
	if err == nil && !ok {
		err = errors.New("cli: pty-req refused")
	}
	return err
}

// TerminalStream is a PTY-backed subsystem stream; Resize sends the RFC
// 4254 window-change request on the underlying session channel.
type TerminalStream struct {
	*bufferedStream
}

func (t *TerminalStream) Resize(cols, rows uint) error {
	payload := ssh.Marshal(struct {
		Cols, Rows, WidthPx, HeightPx uint32
	}{Cols: uint32(cols), Rows: uint32(rows)})
	if _, err := t.ch.SendRequest("window-change", false, payload); err != nil {
		return fmt.Errorf("cli: window-change: %w", err)
	}
	return nil
}

func (c *Conn) Control() (*protocol.Client, error) {
	return c.ControlContext(context.Background())
}

// ControlContext is Control whose wait for the channel ends with ctx.
func (c *Conn) ControlContext(ctx context.Context) (*protocol.Client, error) {
	stream, err := c.openSubsystem(ctx, protocol.SubsystemControl, nil)
	if err != nil {
		return nil, err
	}
	return protocol.NewClient(stream), nil
}

// NewControlSessionID returns an opaque identifier stable for one logical
// attach. Callers retain it across reconnects and generate a new one for a
// separate tab.
func NewControlSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		binary.BigEndian.PutUint64(raw[:8], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint64(raw[8:], uint64(time.Now().UnixNano())^uint64(len(raw)))
	}
	return hex.EncodeToString(raw[:])
}

// AttachStream returns a refused ack with the error so callers can forward
// its code.
func (c *Conn) AttachStream(req protocol.AttachRequest) (*TerminalStream, protocol.AttachResponse, error) {
	var ack protocol.AttachResponse
	out, err := c.openStream(protocol.SubsystemAttach, &ptyGeometry{cols: req.Cols, rows: req.Rows}, req, "attach", &ack)
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, ack, refusal("attach", ack.Code, ack.Error, ack.Data)
	}
	out.statusPromised = true
	return &TerminalStream{bufferedStream: out}, ack, nil
}

// ACPStream opens an enhanced run's session stream. A refused ack comes
// back as *protocol.Error with the server's code.
func (c *Conn) ACPStream(req protocol.ACPStreamRequest) (io.ReadWriteCloser, protocol.ACPStreamResponse, error) {
	var ack protocol.ACPStreamResponse
	out, err := c.openStream(protocol.SubsystemACP, nil, req, "acp", &ack)
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, ack, &protocol.Error{Code: ack.Code, Message: ack.Error, Data: ack.Data}
	}
	return out, ack, nil
}

// AssistantStream opens the caller's assistant stream. A refused ack comes
// back as *protocol.Error with the server's code.
func (c *Conn) AssistantStream(req protocol.AssistantStreamRequest) (io.ReadCloser, protocol.ACPStreamResponse, error) {
	var ack protocol.ACPStreamResponse
	out, err := c.openStream(protocol.SubsystemAssistant, nil, req, "assistant", &ack)
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, ack, &protocol.Error{Code: ack.Code, Message: ack.Error, Data: ack.Data}
	}
	return out, ack, nil
}

// TerminalStream sends the geometry as an SSH pty-req before the JSON
// header, matching AttachStream.
func (c *Conn) TerminalStream(req protocol.TerminalRequest) (*TerminalStream, protocol.TerminalResponse, error) {
	var ack protocol.TerminalResponse
	out, err := c.openStream(protocol.SubsystemTerminal, &ptyGeometry{cols: req.Cols, rows: req.Rows}, req, "terminal", &ack)
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, ack, refusal("terminal", ack.Code, ack.Error, ack.Data)
	}
	out.statusPromised = true
	return &TerminalStream{bufferedStream: out}, ack, nil
}

// Sync returns the raw mutagen endpoint stream. force overrides the
// server's mid-write refusal for running runs.
func (c *Conn) Sync(runID string, force bool) (io.ReadWriteCloser, error) {
	var ack protocol.SyncResponse
	out, err := c.openStream(protocol.SubsystemSync, nil, protocol.SyncRequest{RunID: runID, Force: force}, "sync", &ack)
	if err != nil {
		return nil, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, refusal("sync", ack.Code, ack.Error, ack.Data)
	}
	return out, nil
}

// EventsStream returns a refused subscription as *protocol.Error with the
// server's code.
func (c *Conn) EventsStream(req protocol.SubscribeRequest) (io.ReadWriteCloser, error) {
	var ack protocol.SubscribeResponse
	out, err := c.openStream(protocol.SubsystemEvents, nil, req, "subscribe", &ack)
	if err != nil {
		return nil, err
	}
	if !ack.OK {
		_ = out.Close()
		return nil, &protocol.Error{Code: ack.Code, Message: ack.Error, Data: ack.Data}
	}
	return out, nil
}

func (c *Conn) Events(req protocol.SubscribeRequest) (io.ReadWriteCloser, error) {
	out, err := c.EventsStream(req)
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return nil, subscribeError{perr}
	}
	return out, err
}

type subscribeError struct{ refused *protocol.Error }

func (e subscribeError) Error() string { return "cli: subscribe: " + e.refused.Message }
func (e subscribeError) Unwrap() error { return e.refused }

// bufferedStream keeps leftover bytes from the ack-line bufio.Reader so
// they are not lost to the raw PTY/setup stream.
type bufferedStream struct {
	r *bufio.Reader
	*sessionStream
}

func (s *bufferedStream) Read(p []byte) (int, error) { return s.r.Read(p) }

func readAck(stream *sessionStream, v any) (*bufferedStream, error) {
	br := bufio.NewReader(stream)
	line, err := protocol.ReadLine(br)
	if err != nil {
		return nil, fmt.Errorf("cli: read ack: %w", err)
	}
	if err := json.Unmarshal(line, v); err != nil {
		return nil, fmt.Errorf("cli: decode ack: %w", err)
	}
	return &bufferedStream{r: br, sessionStream: stream}, nil
}

// refusal is a refused stream ack. An upgrade refusal keeps its code, so
// every caller stops rather than retrying what only an update fixes.
func refusal(what string, code int, message string, data json.RawMessage) error {
	if code == protocol.CodeUpgradeRequired {
		return &protocol.Error{Code: code, Message: message, Data: data}
	}
	return fmt.Errorf("cli: %s: %s", what, message)
}

// openStream decodes the ack whether or not it is a refusal; detecting
// refusal is the caller's job.
func (c *Conn) openStream(name string, pty *ptyGeometry, header any, what string, ack any) (*bufferedStream, error) {
	stream, err := c.openSubsystem(context.Background(), name, pty)
	if err != nil {
		return nil, err
	}
	line, err := json.Marshal(header)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	if _, err = stream.Write(append(line, '\n')); err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("cli: write %s header: %w", what, err)
	}
	out, err := readAck(stream, ack)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	return out, nil
}

// GitURL is the ssh:// remote matching sshd's git-upload-pack / receive-pack
// path (workspace ID, optional .git suffix, leading slash).
func GitURL(user, addr, workspaceID string) string {
	if user == "" {
		user = "cloudfield"
	}
	return "ssh://" + user + "@" + addr + "/" + workspaceID + ".git"
}
