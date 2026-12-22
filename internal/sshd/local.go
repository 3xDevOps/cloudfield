package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Local is an in-process client of one member's control channel and
// subsystems, behind the server-hosted dashboard. Each stream runs the same
// handler an SSH channel would over an in-memory pipe, so replay, revocation
// and steer checks have one implementation. Local trusts the member it is
// given the way handleConn trusts a completed handshake.
type Local struct {
	s         *Server
	member    domain.MemberID
	id        *connIdentity
	assistant bool
	// node is the tailnet node a dashboard request came from.
	node string
}

func (s *Server) Local(member domain.MemberID) *Local {
	return &Local{s: s, member: member}
}

// TailnetLocal is Local for a tailnet dashboard request that WhoIs placed
// on node: its calls carry the node, which PersonPresent reads.
func (s *Server) TailnetLocal(member domain.MemberID, node string) *Local {
	return &Local{s: s, member: member, node: node}
}

// AssistantLocal is Local for member's built-in assistant, whose calls and
// streams a handler can tell apart with fromAssistant.
func (s *Server) AssistantLocal(member domain.MemberID) *Local {
	return &Local{s: s, member: member, assistant: true}
}

type assistantCallKey struct{}

func fromAssistant(ctx context.Context) bool {
	via, _ := ctx.Value(assistantCallKey{}).(bool)
	return via
}

// assistantLease refuses a control lease the Assistant names: only a client
// that took control holds one, and the Assistant never does.
func assistantLease(ctx context.Context, method string, lease protocol.ACPLease) *protocol.Error {
	if !fromAssistant(ctx) || lease == (protocol.ACPLease{}) {
		return nil
	}
	return invalidParams(method + ": control_session_id and control_generation are not accepted from the Assistant; it holds no control lease")
}

// ConnectorLocal is Local for connector connectorID, which client (such as
// ChatGPT) holds under grant with scopes: its calls are judged by the
// grant's device, as a relayed connection on that device is, each method
// needs its scope, and audit records name the connector.
func (s *Server) ConnectorLocal(grant ConnectorGrant, connectorID, client string, scopes []string) *Local {
	return &Local{s: s, member: grant.Member, id: &connIdentity{member: grant.Member, device: grant.Device,
		connector: connectorID, connectorClient: client, scopes: scopes, edgeSignIn: grant.Subject != ""}}
}

// Call applies the SSH control channel's request payload budget, which the
// in-process path has no framing reader to enforce.
func (l *Local) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if len(params) > protocol.MaxLineBytes {
		return nil, &protocol.Error{
			Code:    protocol.CodeParse,
			Message: fmt.Sprintf("control request exceeds %d bytes", protocol.MaxLineBytes),
		}
	}
	if l.assistant {
		ctx = context.WithValue(ctx, assistantCallKey{}, true)
	}
	if l.node != "" {
		ctx = context.WithValue(ctx, tailnetNodeKey{}, l.node)
	}
	if l.id != nil {
		if err := domain.CheckClientName(l.id.connectorClient); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("connector %s is refused: %v", l.id.connector, err)}
		}
		ctx = domain.WithVia(context.WithValue(ctx, connIdentityKey{}, *l.id), l.id.connectorClient)
	}
	if !l.s.beginCall() {
		return nil, errClientsClosed()
	}
	defer l.s.endCall()
	return l.s.dispatch(ctx, l.member, method, params)
}

// Events returns one event line per protocol.Event after the subscription is
// acknowledged; a refusal comes back as *protocol.Error.
func (l *Local) Events(ctx context.Context, req protocol.SubscribeRequest) (io.ReadCloser, error) {
	var ack protocol.SubscribeResponse
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) {
		l.s.serveEvents(ctx, l.member, ch)
	})
	if err != nil {
		return nil, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, &protocol.Error{Code: ack.Code, Message: ack.Error}
	}
	return stream, nil
}

// Attach returns the terminal and the server's ack, including a refused ack
// alongside its error. The requested geometry stands in for an SSH pty-req.
func (l *Local) Attach(ctx context.Context, req protocol.AttachRequest) (*LocalTerminal, protocol.AttachResponse, error) {
	var ack protocol.AttachResponse
	st := &sessionState{resize: make(chan [2]uint, 16)}
	st.setPTY(req.Cols, req.Rows)
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) {
		l.s.serveAttach(ctx, l.member, st, ch)
	})
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, ack, fmt.Errorf("sshd: attach: %s", ack.Error)
	}
	return &LocalTerminal{localStream: stream, st: st}, ack, nil
}

// ACP opens an enhanced run's session stream: one protocol.ACPFrame or
// control frame per line after the ack; control frames written to it go to
// the server. A refused ack is returned with the error.
func (l *Local) ACP(ctx context.Context, req protocol.ACPStreamRequest) (io.ReadWriteCloser, protocol.ACPStreamResponse, error) {
	var ack protocol.ACPStreamResponse
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) {
		l.s.serveACP(ctx, l.member, ch)
	})
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, ack, &protocol.Error{Code: ack.Code, Message: ack.Error}
	}
	return stream, ack, nil
}

// Assistant opens the member's assistant stream: one protocol.AssistantFrame
// per line after the ack. A refused ack is returned with the error.
func (l *Local) Assistant(ctx context.Context, req protocol.AssistantStreamRequest) (io.ReadCloser, protocol.ACPStreamResponse, error) {
	var ack protocol.ACPStreamResponse
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) {
		l.s.serveAssistant(ctx, l.member, ch)
	})
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, ack, &protocol.Error{Code: ack.Code, Message: ack.Error}
	}
	return stream, ack, nil
}

// Terminal opens the member's persistent environment terminal. Framed
// requests receive geometry records in the same stream as output.
func (l *Local) Terminal(ctx context.Context, req protocol.TerminalRequest) (*LocalTerminal, protocol.TerminalResponse, error) {
	var ack protocol.TerminalResponse
	st := &sessionState{resize: make(chan [2]uint, 16)}
	st.setPTY(req.Cols, req.Rows)
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) {
		l.s.serveTerminal(ctx, l.member, st, ch)
	})
	if err != nil {
		return nil, ack, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, ack, fmt.Errorf("sshd: terminal: %s", ack.Error)
	}
	return &LocalTerminal{localStream: stream, st: st}, ack, nil
}

// open runs serve on a fresh pipe, writes the header and reads the ack; the
// returned stream carries the bytes after it. Server Close ends and waits for
// the handler like a channel handler.
func (l *Local) open(ctx context.Context, header, ack any, serve func(context.Context, subsystemConn)) (*localStream, error) {
	if l.id != nil && l.id.connector != "" {
		return nil, fmt.Errorf("sshd: %s calls methods only and opens no stream", ConnectorLabel(l.id.connectorClient, l.id.connector))
	}
	line, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	server, client := net.Pipe()
	ch := &pipeConn{Conn: server}
	if !l.s.trackConn(server) || !l.s.beginHandler() {
		_ = server.Close()
		_ = client.Close()
		return nil, errors.New("sshd: server closed")
	}
	// Only the server-hosted dashboard opens streams, for a member its
	// tailnet login identified, so removing that login or the member ends
	// them as it ends that login's SSH connections.
	l.s.bindConn(server, connIdentity{member: l.member})
	if l.assistant {
		ctx = context.WithValue(ctx, assistantCallKey{}, true)
	}
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		defer l.s.wg.Done()
		defer l.s.untrackConn(server)
		// Presence is recorded only for a member with a live connection, and
		// a member on the server-hosted dashboard has no other.
		if svc := l.s.cfg.Services.Approvals; svc != nil {
			svc.ConnectionOpened(l.member)
			defer svc.ConnectionClosed(l.member)
		}
		contain.Run("serve a dashboard stream", string(l.member), func() { serve(ctx, ch) }, func(error) { _ = ch.Close() })
	}()
	stream := &localStream{conn: client, server: ch, cancel: cancel}
	if _, werr := client.Write(append(line, '\n')); werr != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("sshd: write header: %w", werr)
	}
	br := bufio.NewReader(client)
	ackLine, err := protocol.ReadLine(br)
	if err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("sshd: read ack: %w", err)
	}
	if uerr := json.Unmarshal(ackLine, ack); uerr != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("sshd: decode ack: %w", uerr)
	}
	stream.r = br
	return stream, nil
}

// pipeConn is the server end of an in-process subsystem stream. The exit
// status is recorded before the handler closes the pipe, so the client
// end reads it once it sees EOF.
type pipeConn struct {
	net.Conn
	status atomic.Int32
}

func (c *pipeConn) exit(status int) { c.status.Store(int32(status)) }

// localStream is the client end: the bytes after the ack, and the exit
// status the handler ended with, surfaced as *protocol.RemoteExitError
// after EOF the way an SSH session channel's exit-status is.
type localStream struct {
	r      *bufio.Reader
	conn   net.Conn
	server *pipeConn
	cancel context.CancelFunc
	once   sync.Once
}

func (t *localStream) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if errors.Is(err, io.EOF) {
		if status := t.server.status.Load(); status != 0 {
			return n, &protocol.RemoteExitError{Status: int(status)}
		}
	}
	return n, err
}

func (t *localStream) Write(p []byte) (int, error) { return t.conn.Write(p) }

// Close ends the stream: the handler's context is canceled, which is what
// unsubscribes an events stream, and the pipe is closed under it.
func (t *localStream) Close() error {
	t.once.Do(func() {
		t.cancel()
		_ = t.conn.Close()
	})
	return nil
}

// LocalTerminal is an in-process PTY attach.
type LocalTerminal struct {
	*localStream
	st *sessionState
}

func (t *LocalTerminal) Resize(cols, rows uint) error {
	t.st.setPTY(cols, rows)
	select {
	case t.st.resize <- [2]uint{cols, rows}:
	default:
	}
	return nil
}
