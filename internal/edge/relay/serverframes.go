package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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
	return fmt.Sprintf("unsigned; signed since %s: update the server again, or edge operator: accept-unsigned",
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
	r.firstRead(reg)
	release, err := r.turn(ctx, reg.id)
	if err != nil {
		return nil, fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", reg.id, err)
	}
	defer release()
	claimed, _, err := r.dir.Enroll(ctx, reg.id, reg.name, reg.policy, reg.origin, reg.agentVersion, true)
	if err != nil {
		return nil, enrollError(reg.id, err)
	}
	if !claimed {
		return nil, errUnenrolled
	}
	return r.install(reg)
}

// firstRead records, once reg's first message was read, whether it came
// signed. Only reg's reader calls it.
func (r *Relay) firstRead(reg *registration) {
	select {
	case <-reg.first:
		return
	default:
	}
	if !reg.frames.signed && !reg.frames.plain {
		return
	}
	r.mu.Lock()
	reg.signedConn = reg.frames.signed
	close(reg.first)
	r.mu.Unlock()
}

// firstPending is a claim connection's wait for the first message of reg,
// the registration it would open on: only that message tells whether
// reg's messages are signed.
type firstPending struct{ reg *registration }

func (firstPending) Error() string { return "relay: first control message not read yet" }

// awaitFirst waits until reg's first message was read, reg ended, or its
// enrollment's time ran out: a server that signs sends that message
// signed before then, and an edge that records the server as signing
// closes the connection when it does not. The wait is on the enrollment's
// clock, not one started here, so it never refuses a message that
// enrollment accepts.
func awaitFirst(ctx context.Context, reg *registration) error {
	t := time.NewTimer(time.Until(reg.firstBy))
	defer t.Stop()
	select {
	case <-reg.first:
	case <-reg.ctx.Done():
	case <-t.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// claimRefusalLocked is the refusal of a claim connection on reg, or
// firstPending while reg's first message may still arrive.
func claimRefusalLocked(reg *registration) error {
	select {
	case <-reg.first:
	default:
		switch {
		case reg.dsa:
		case time.Now().Before(reg.firstBy):
			return firstPending{reg}
		default:
			return edgeproto.RefusalNoFirstMessage
		}
	}
	if refusal := unsignedLocked(reg); refusal != "" {
		return refusal
	}
	return nil
}

// unsignedLocked is the refusal of a claim on reg, and of an ownership
// report on it, while its messages are not signed; empty once they are.
// Every connection whose first message is plain is refused alike: the
// hello, which names the server's release, is covered by no signature.
func unsignedLocked(reg *registration) edgeproto.Refusal {
	switch {
	case reg.dsa:
		return edgeproto.RefusalClaimDSA
	case !reg.signedConn:
		return edgeproto.RefusalClaimUnsigned
	}
	return ""
}

func (r *Relay) unsigned(reg *registration) edgeproto.Refusal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return unsignedLocked(reg)
}

// recordSigning records, in the server's turn, that reg's server signs
// its control messages, once a signed Signing arrived on reg and the
// server is claimed. It checks the stored record, not the one read at
// enrollment, which an operator's accept-unsigned may have cleared since.
// A Signing that finds no row, the server removed at the edge, stays for
// a claim on reg to write. A failure is returned, to close reg with: the
// server sends Signing again on its next connection.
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
	record := reg.signing && reg.claimed && r.servers[reg.id] == reg
	r.mu.Unlock()
	if !record {
		return nil
	}
	claimed, written, err := r.dir.RecordSigning(ctx, reg.id)
	switch {
	case err != nil:
		return signingWriteError{reg.id, err}
	case written:
		r.signingRecorded(reg)
	case claimed:
		r.mu.Lock()
		reg.signing = false
		r.mu.Unlock()
	}
	return nil
}

// signingRecorded notes that the edge wrote the record of reg's server,
// which consumes the Signing it recorded.
func (r *Relay) signingRecorded(reg *registration) {
	r.mu.Lock()
	reg.signing = false
	r.mu.Unlock()
	slog.Info("relay: server signs its control messages; unsigned ones are refused from now on", "server", reg.id)
}

// signingWriteError is a failure to write the record that server serverID
// signs its control messages. Its close reason starts with the cause: the
// relay's and the store's context, each naming the server, would push the
// cause out of a close frame.
type signingWriteError struct {
	serverID string
	err      error
}

func (e signingWriteError) Error() string {
	return fmt.Sprintf("relay: record that server %s signs its control messages: %v", e.serverID, e.err)
}

func (e signingWriteError) Unwrap() error { return e.err }

// reason is the first error in e's chain that does not name the server,
// and what failed.
func (e signingWriteError) reason() string {
	cause := e.err
	for strings.Contains(cause.Error(), e.serverID) && errors.Unwrap(cause) != nil {
		cause = errors.Unwrap(cause)
	}
	return cause.Error() + " (signing not recorded)"
}

// leaveRefusedError closes a connection whose leave the edge did not
// apply. The server tells it from an applied leave by the close status.
type leaveRefusedError struct{ reason string }

func (e leaveRefusedError) Error() string { return edgeproto.CloseLeaveRefused + e.reason }

// leaveRefused logs that the edge kept claimed server serverID, which
// asked to leave on a connection whose messages are not signed for
// refusal, and returns the error that closes the connection.
func leaveRefused(serverID string, refusal edgeproto.Refusal) error {
	err := leaveRefusedError{"control messages not signed (sign_frames)"}
	if refusal == edgeproto.RefusalClaimDSA {
		err = leaveRefusedError{"DSA host key signs no control messages (sign_frames)"}
	}
	slog.Warn("relay: kept a server that asked to leave: the edge removes a server at its request only on a connection whose control messages are signed",
		"server", serverID, "reason", err.reason)
	return err
}

// closeStatus is the status a server's control channel closes with for
// cause: a message that is not the next one the server signed, and a
// leave the edge did not apply, are refused.
func closeStatus(cause error) websocket.StatusCode {
	if errors.As(cause, new(badFrame)) || errors.As(cause, new(leaveRefusedError)) {
		return websocket.StatusPolicyViolation
	}
	return websocket.StatusNormalClosure
}

// refusedUnsigned logs the refusal of a server the edge recorded as
// signing its control messages, for the edge's operator.
func refusedUnsigned(u unsignedRefusal) {
	slog.Warn(fmt.Sprintf("relay: refused server %s: it has signed its control messages since %s and sent them unsigned on this connection; "+
		"if its operator rolled it back, it is accepted again once it is updated again, "+
		"or after `aether-edge servers accept-unsigned %s` (cloudfield-edge in the container image)", u.serverID, u.since.UTC().Format(time.DateOnly), u.serverID),
		"server", u.serverID)
}
