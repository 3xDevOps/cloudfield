package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// serverFrames reads the control messages of one registration. Its Ready
// asked the server to sign them. Once a message comes signed, every later
// one must be the next the server signed with hostKey, the key it
// enrolled with, for origin, nonce, transcript and protocol. A connection
// whose first message is plain stays plain, and an envelope on it is
// skipped, unless signsSince is set: then the plain message is refused.
type serverFrames struct {
	ws         *websocket.Conn
	hostKey    ssh.PublicKey
	origin     string
	nonce      []byte
	transcript []byte
	protocol   int
	signsSince time.Time
	signed     bool
	plain      bool
	next       uint64
}

// badFrame is a message on a signed connection that is not the next one
// the server signed.
type badFrame struct {
	seq uint64
	err error
}

func (b badFrame) Error() string { return fmt.Sprintf("frame %d: %v", b.seq, b.err) }

func (b badFrame) Unwrap() error { return b.err }

// unsignedRefusal closes the control connection of a server that the edge
// recorded as signing its control messages, and that sent one unsigned.
// Its text is the close reason the server shows, so it fits one.
type unsignedRefusal struct{ since time.Time }

func (u unsignedRefusal) Error() string {
	return fmt.Sprintf("unsigned; signed since %s: update the server again, or edge operator: accept-unsigned, or remove and claim again",
		u.since.UTC().Format(time.DateOnly))
}

// read reads the next message. A message it skips returns an error
// wrapping edgeproto.ErrUnknownMessage.
func (f *serverFrames) read() (edgeproto.Message, error) {
	_, data, err := f.ws.Read(context.Background())
	if err != nil {
		return nil, err
	}
	switch {
	case edgeproto.IsSignedFrame(data) && f.plain:
		return nil, fmt.Errorf("%w: a signed message on a connection whose first message was not signed", edgeproto.ErrUnknownMessage)
	case edgeproto.IsSignedFrame(data):
		frame, err := edgeproto.VerifyServerFrame(f.hostKey, f.origin, f.nonce, f.transcript, f.protocol, f.next, data)
		if err != nil {
			return nil, badFrame{f.next, err}
		}
		f.signed = true
		f.next++
		m, err := edgeproto.DecodeControl(frame)
		if err != nil && !errors.Is(err, edgeproto.ErrUnknownMessage) {
			return nil, badFrame{f.next - 1, err}
		}
		return m, err
	case f.signed:
		reason := errors.New("the server sent it unsigned")
		if _, derr := edgeproto.DecodeControl(data); derr != nil && !errors.Is(derr, edgeproto.ErrUnknownMessage) {
			reason = derr
		}
		return nil, badFrame{f.next, reason}
	case !f.signsSince.IsZero():
		return nil, unsignedRefusal{f.signsSince}
	}
	f.plain = true
	return edgeproto.DecodeControl(data)
}

// recordSigning records that reg's server signs its control messages,
// once a signed Signing arrived on reg and the server is claimed. A
// failure is logged: the server sends Signing on each signed connection.
func (r *Relay) recordSigning(reg *registration) {
	r.mu.Lock()
	record := reg.signing && reg.claimed && !reg.recorded && reg.signsSince.IsZero()
	reg.recorded = reg.recorded || record
	r.mu.Unlock()
	if !record {
		return
	}
	ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
	defer cancel()
	if err := r.dir.RecordSigning(ctx, reg.id); err != nil {
		r.mu.Lock()
		reg.recorded = false
		r.mu.Unlock()
		slog.Warn("relay: signed control messages not recorded; recorded when the server sends them again", "server", reg.id, "error", err)
		return
	}
	slog.Info("relay: server signs its control messages; unsigned ones are refused from now on", "server", reg.id)
}

// refusedUnsigned logs the refusal of a server the edge recorded as
// signing its control messages, for the edge's operator.
func refusedUnsigned(serverID string, u unsignedRefusal) {
	slog.Warn(fmt.Sprintf("relay: refused server %s: it has signed its control messages since %s and sent them unsigned on this connection; "+
		"if its operator rolled it back, it is accepted again once it is updated again, after `cloudfield-edge servers accept-unsigned %s`, "+
		"or once it is removed at the edge and claimed again", serverID, u.since.UTC().Format(time.DateOnly), serverID),
		"server", serverID)
}
