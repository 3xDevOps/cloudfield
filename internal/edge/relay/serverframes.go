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

// serverFrames reads the control messages of one registration of server
// serverID. Its Ready asked the server to sign them. Once a message comes
// signed, every later one must be the next the server signed with
// hostKey, the key it enrolled with, for origin, nonce, transcript and
// protocol. A connection whose first message is plain stays plain, and an
// envelope on it is skipped, unless signsSince is set: then the plain
// message is refused. held is a message readFirst read, which read
// returns next.
type serverFrames struct {
	ws         *websocket.Conn
	serverID   string
	hostKey    ssh.PublicKey
	origin     string
	nonce      []byte
	transcript []byte
	protocol   int
	signsSince time.Time
	signed     bool
	plain      bool
	next       uint64
	held       *heldFrame
}

type heldFrame struct {
	m   edgeproto.Message
	err error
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
type unsignedRefusal struct {
	serverID string
	since    time.Time
}

func (u unsignedRefusal) Error() string {
	return fmt.Sprintf("unsigned; signed since %s: update the server again, or edge operator: accept-unsigned, or remove and claim again",
		u.since.UTC().Format(time.DateOnly))
}

// read reads the next message. A message it skips returns an error
// wrapping edgeproto.ErrUnknownMessage.
func (f *serverFrames) read() (edgeproto.Message, error) {
	if h := f.held; h != nil {
		f.held = nil
		return h.m, h.err
	}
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
		return nil, unsignedRefusal{f.serverID, f.signsSince}
	}
	f.plain = true
	return edgeproto.DecodeControl(data)
}

// readFirst reads the connection's first message, which read then
// returns, and fails unless it is one read would return or skip.
func (f *serverFrames) readFirst() error {
	m, err := f.read()
	if err != nil && !errors.Is(err, edgeproto.ErrUnknownMessage) {
		return err
	}
	f.held = &heldFrame{m, err}
	return nil
}

// admitVerified reads the first message of reg, whose server the edge
// records as signing, within the enrollment's ctx. Only once it verifies
// does the edge record reg's hello and install reg, in the server's turn,
// reading the claim again: it may have changed since the ready.
func (r *Relay) admitVerified(ctx context.Context, reg *registration) ([]*relayConn, error) {
	if err := reg.frames.readFirst(); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return nil, fmt.Errorf("relay: read the first message: %w", cause)
		}
		return nil, err
	}
	release, err := r.turn(ctx, reg.id)
	if err != nil {
		return nil, fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", reg.id, err)
	}
	defer release()
	claimed, signsSince, err := r.dir.Enroll(ctx, reg.id, reg.name, reg.policy, reg.origin, reg.agentVersion, true)
	if err != nil {
		return nil, enrollError(reg.id, err)
	}
	if !claimed {
		return nil, errUnenrolled
	}
	reg.signsSince = signsSince
	return r.install(reg)
}

// recordSigning records, in the server's turn, that reg's server signs
// its control messages, once a signed Signing arrived on reg and the
// server is claimed. A failure is returned, to close reg with: the server
// sends Signing again on its next connection.
func (r *Relay) recordSigning(reg *registration) error {
	ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
	defer cancel()
	release, err := r.turn(ctx, reg.id)
	if err != nil {
		return fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", reg.id, err)
	}
	defer release()
	return r.recordSigningInTurn(ctx, reg)
}

// recordSigningInTurn is recordSigning for a caller holding the server's
// turn. Only the server's current registration records: an enrollment
// reads the record in the turn, and one installed after this read would
// otherwise keep serving unsigned messages after the record.
func (r *Relay) recordSigningInTurn(ctx context.Context, reg *registration) error {
	r.mu.Lock()
	record := reg.signing && reg.claimed && !reg.recorded && reg.signsSince.IsZero() && r.servers[reg.id] == reg
	r.mu.Unlock()
	if !record {
		return nil
	}
	recorded, err := r.dir.RecordSigning(ctx, reg.id)
	if err != nil {
		return fmt.Errorf("relay: record that server %s signs its control messages: %w", reg.id, err)
	}
	if recorded {
		r.signingRecorded(reg)
	}
	return nil
}

// signingRecorded notes that the edge wrote the record of reg's server.
func (r *Relay) signingRecorded(reg *registration) {
	r.mu.Lock()
	reg.recorded = true
	r.mu.Unlock()
	slog.Info("relay: server signs its control messages; unsigned ones are refused from now on", "server", reg.id)
}

// refusedUnsigned logs the refusal of a server the edge recorded as
// signing its control messages, for the edge's operator.
func refusedUnsigned(u unsignedRefusal) {
	slog.Warn(fmt.Sprintf("relay: refused server %s: it has signed its control messages since %s and sent them unsigned on this connection; "+
		"if its operator rolled it back, it is accepted again once it is updated again, after `cloudfield-edge servers accept-unsigned %s`, "+
		"or once it is removed at the edge and claimed again", u.serverID, u.since.UTC().Format(time.DateOnly), u.serverID),
		"server", u.serverID)
}
