package edgeproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
)

const serverFrameContext = "cloudfield-server-frame-v1\x00"

// hostKeyKind is the only value of a server frame's "key" member this
// build signs or verifies: the frame is signed with the server's host key.
const hostKeyKind = "host"

// TranscriptSize is the length of ServerFrameTranscript's result.
const TranscriptSize = sha256.Size

const sshDSS = ssh.InsecureKeyAlgoDSA //nolint:staticcheck // named to refuse it

var errDSAServerFrame = errors.New("edgeproto: server messages are not signed with DSA host keys (ssh-dss signs with SHA-1); the server needs an Ed25519, ECDSA or RSA host key")

// serverFrameEnvelopeOverhead is the envelope around an empty frame at the
// largest seq, with a host key signature of the size a hello may carry.
const serverFrameEnvelopeOverhead = len(`{"type":"signed","key":"host","seq":18446744073709551615,"frame":"","sig":""}`) +
	(maxHostKeySize+2)/3*4

// MaxServerFrameSize is the largest frame SignServerFrame wraps: its
// envelope fits MaxControlMessageSize at any seq, with any signature up to
// the size of a hello's.
const MaxServerFrameSize = (MaxControlMessageSize - serverFrameEnvelopeOverhead) / 4 * 3

// ServerFrameTranscript is the SHA-256 of the Challenge, Hello and Ready
// that opened a control connection, each as the bytes on the connection
// and preceded by its length in 8 bytes big-endian. A server frame signed
// over it verifies only for the same three messages.
func ServerFrameTranscript(challenge, hello, ready []byte) []byte {
	h := sha256.New()
	for _, m := range [][]byte{challenge, hello, ready} {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(m))))
		h.Write(m)
	}
	return h.Sum(nil)
}

// serverFrameMessage is what a server signs for a frame:
// "cloudfield-server-frame-v1\x00" || key kind || "\x00" || server id || "\x00"
// || origin || "\x00" || nonce || transcript || protocol (4 bytes
// big-endian) || seq (8 bytes big-endian) || frame. The nonce and
// transcript have fixed sizes and neither the key kind, the server id nor
// the origin can hold a NUL byte.
func serverFrameMessage(keyKind, serverID, origin string, nonce, transcript []byte, protocol int, seq uint64, frame []byte) []byte {
	msg := make([]byte, 0, len(serverFrameContext)+len(keyKind)+len(serverID)+len(origin)+3+len(nonce)+len(transcript)+12+len(frame))
	msg = append(msg, serverFrameContext...)
	msg = append(msg, keyKind...)
	msg = append(msg, 0)
	msg = append(msg, serverID...)
	msg = append(msg, 0)
	msg = append(msg, origin...)
	msg = append(msg, 0)
	msg = append(msg, nonce...)
	msg = append(msg, transcript...)
	msg = binary.BigEndian.AppendUint32(msg, uint32(protocol))
	msg = binary.BigEndian.AppendUint64(msg, seq)
	return append(msg, frame...)
}

func checkServerFrame(serverID, origin string, nonce, transcript []byte, protocol int, frame []byte) error {
	if len(transcript) != TranscriptSize {
		return fmt.Errorf("edgeproto: a frame's transcript is %d bytes, want %d", len(transcript), TranscriptSize)
	}
	return checkFrame(serverID, origin, nonce, protocol, frame, MaxServerFrameSize)
}

// SignServerFrame wraps frame, one encoded control message, in a signed
// envelope: signed with the server's Ed25519, ECDSA or RSA host key, as number seq
// on the control connection at protocol to the edge at origin, the origin
// the server dialed, whose Challenge carried nonce and opened the
// connection with transcript, from ServerFrameTranscript.
func SignServerFrame(hostKey ssh.Signer, origin string, nonce, transcript []byte, protocol int, seq uint64, frame []byte) ([]byte, error) {
	if hostKey.PublicKey().Type() == sshDSS {
		return nil, errDSAServerFrame
	}
	serverID := ServerID(hostKey.PublicKey())
	if err := checkServerFrame(serverID, origin, nonce, transcript, protocol, frame); err != nil {
		return nil, err
	}
	sig, err := signWithHostKey(hostKey, "frame", serverFrameMessage(hostKeyKind, serverID, origin, nonce, transcript, protocol, seq, frame))
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(signedFrame{Type: SignedType, Key: hostKeyKind, Seq: seq, Frame: frame, Sig: sig})
	if err != nil {
		return nil, fmt.Errorf("edgeproto: encode signed frame: %w", err)
	}
	return out, nil
}

// VerifyServerFrame checks that envelope is SignServerFrame's encoding of
// a frame signed with hostKey, the key the server enrolled with, as number
// seq on this connection, and returns the frame. The caller decodes the
// frame. The envelope's "key" member must name the host key.
func VerifyServerFrame(hostKey ssh.PublicKey, origin string, nonce, transcript []byte, protocol int, seq uint64, envelope []byte) ([]byte, error) {
	f, err := decodeSignedFrame(envelope)
	if err != nil {
		return nil, err
	}
	switch f.Key {
	case hostKeyKind:
	case "":
		return nil, fmt.Errorf("edgeproto: the server frame names no signing key, want %q", hostKeyKind)
	default:
		return nil, fmt.Errorf("edgeproto: the server frame is signed with key %q; this build verifies only %q", f.Key, hostKeyKind)
	}
	serverID := ServerID(hostKey)
	if err = checkServerFrame(serverID, origin, nonce, transcript, protocol, f.Frame); err != nil {
		return nil, err
	}
	if f.Seq != seq {
		return nil, fmt.Errorf("edgeproto: signed frame %d, want %d", f.Seq, seq)
	}
	sig, err := parseHostKeySignature("frame", f.Sig)
	if err != nil {
		return nil, err
	}
	// ssh.Unmarshal keeps trailing bytes in Rest, which the key types a
	// server holds do not verify; refused so a signature carries no extra
	// bytes.
	if len(sig.Rest) != 0 {
		return nil, errors.New("edgeproto: the frame signature has bytes after it")
	}
	if sig.Format == sshDSS {
		return nil, errDSAServerFrame
	}
	if k, ok := hostKey.(ssh.CryptoPublicKey); ok {
		if ed, ok := k.CryptoPublicKey().(ed25519.PublicKey); ok && !ValidEdgeKey(ed) {
			return nil, errors.New("edgeproto: the server's Ed25519 host key is of small order; server messages are not verified with it")
		}
	}
	if err := hostKey.Verify(serverFrameMessage(f.Key, serverID, origin, nonce, transcript, protocol, seq, f.Frame), sig); err != nil {
		return nil, fmt.Errorf("edgeproto: the frame is not signed by the host key for this address, nonce, transcript and protocol: %w", err)
	}
	return f.Frame, nil
}
