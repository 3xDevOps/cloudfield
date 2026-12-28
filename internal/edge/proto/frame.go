package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

const frameContext = "cloudfield-edge-frame-v1\x00"

// SignedType is the "type" member of a signed frame envelope. DecodeControl
// does not decode it: a reader passes the envelope to VerifyFrame, then the
// frame it returns to DecodeControl.
const SignedType = "signed"

// frameEnvelopeOverhead is the envelope around an empty frame at the
// largest seq, with its signature.
const frameEnvelopeOverhead = len(`{"type":"signed","seq":18446744073709551615,"frame":"","sig":""}`) +
	(ed25519.SignatureSize+2)/3*4

// MaxFrameSize is the largest frame SignFrame wraps: base64 writes 4 bytes
// for each 3, so its envelope fits MaxControlMessageSize at any seq.
const MaxFrameSize = (MaxControlMessageSize - frameEnvelopeOverhead) / 4 * 3

type signedFrame struct {
	Type  string `json:"type"`
	Key   string `json:"key,omitempty"`
	Seq   uint64 `json:"seq"`
	Frame []byte `json:"frame"`
	Sig   []byte `json:"sig"`
}

// frameMessage is what the edge key signs for a frame:
// "cloudfield-edge-frame-v1\x00" || server id || "\x00" || origin || "\x00" ||
// nonce || protocol (4 bytes big-endian) || seq (8 bytes big-endian) ||
// frame. The nonce has a fixed size and neither the server id nor the
// origin can hold a NUL byte.
func frameMessage(serverID, origin string, nonce []byte, protocol int, seq uint64, frame []byte) []byte {
	msg := make([]byte, 0, len(frameContext)+len(serverID)+len(origin)+2+len(nonce)+12+len(frame))
	msg = append(msg, frameContext...)
	msg = append(msg, serverID...)
	msg = append(msg, 0)
	msg = append(msg, origin...)
	msg = append(msg, 0)
	msg = append(msg, nonce...)
	msg = binary.BigEndian.AppendUint32(msg, uint32(protocol))
	msg = binary.BigEndian.AppendUint64(msg, seq)
	return append(msg, frame...)
}

func checkFrame(serverID, origin string, nonce []byte, protocol int, frame []byte, limit int) error {
	switch {
	case len(nonce) != NonceSize || !ValidServerID(serverID):
		return errors.New("edgeproto: a frame is signed for a server id and the nonce it drew")
	case strings.Contains(origin, "\x00"):
		return errors.New("edgeproto: a frame's origin holds a NUL byte")
	case protocol < 1 || uint64(protocol) > math.MaxUint32:
		return fmt.Errorf("edgeproto: a frame's protocol %d is out of range", protocol)
	case len(frame) == 0:
		return errors.New("edgeproto: the frame is empty")
	case len(frame) > limit:
		return fmt.Errorf("edgeproto: the frame is %d bytes, limit %d", len(frame), limit)
	}
	return nil
}

// SignFrame wraps frame, one encoded control message, in a signed envelope:
// signed with the edge key as number seq on the control connection at
// protocol of the server serverID, which dialed origin and sent nonce as
// Hello.NoticeNonce.
func SignFrame(edgeKey ed25519.PrivateKey, serverID, origin string, nonce []byte, protocol int, seq uint64, frame []byte) ([]byte, error) {
	if err := checkFrame(serverID, origin, nonce, protocol, frame, MaxFrameSize); err != nil {
		return nil, err
	}
	sig := ed25519.Sign(edgeKey, frameMessage(serverID, origin, nonce, protocol, seq, frame))
	out, err := json.Marshal(signedFrame{Type: SignedType, Seq: seq, Frame: frame, Sig: sig})
	if err != nil {
		return nil, fmt.Errorf("edgeproto: encode signed frame: %w", err)
	}
	return out, nil
}

// IsSignedFrame reports whether data is a signed envelope rather than a
// plain control message. It checks only the "type" member.
func IsSignedFrame(data []byte) bool {
	var env struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(data, &env) == nil && env.Type == SignedType
}

// UnverifiedFrame returns the frame envelope carries without checking its
// signature, for a reader that learns from the frame which key to verify
// the envelope with before VerifyFrame.
func UnverifiedFrame(envelope []byte) ([]byte, error) {
	var f signedFrame
	if err := json.Unmarshal(envelope, &f); err != nil {
		return nil, fmt.Errorf("edgeproto: decode signed frame: %w", err)
	}
	return f.Frame, nil
}

// VerifyFrame checks that envelope is SignFrame's encoding of a frame
// signed with the edge key as number seq on this connection, and returns
// the frame. The caller decodes the frame.
func VerifyFrame(edgeKey ed25519.PublicKey, serverID, origin string, nonce []byte, protocol int, seq uint64, envelope []byte) ([]byte, error) {
	if !ValidEdgeKey(edgeKey) {
		return nil, errors.New("edgeproto: the edge key is not an Ed25519 public key, or is of small order")
	}
	f, err := decodeSignedFrame(envelope)
	if err != nil {
		return nil, err
	}
	if f.Key != "" {
		return nil, fmt.Errorf("edgeproto: an edge frame names a signing key %q; only a server frame does", f.Key)
	}
	if err := checkFrame(serverID, origin, nonce, protocol, f.Frame, MaxFrameSize); err != nil {
		return nil, err
	}
	if f.Seq != seq {
		return nil, fmt.Errorf("edgeproto: signed frame %d, want %d", f.Seq, seq)
	}
	if !ed25519.Verify(edgeKey, frameMessage(serverID, origin, nonce, protocol, seq, f.Frame), f.Sig) {
		return nil, errors.New("edgeproto: the frame is not signed by the edge key for this server, address, nonce and protocol")
	}
	return f.Frame, nil
}

// decodeSignedFrame decodes an envelope of either direction and refuses
// any spelling but its signer's.
func decodeSignedFrame(envelope []byte) (signedFrame, error) {
	if len(envelope) > MaxControlMessageSize {
		return signedFrame{}, fmt.Errorf("edgeproto: signed frame is %d bytes, limit %d", len(envelope), MaxControlMessageSize)
	}
	var f signedFrame
	if err := json.Unmarshal(envelope, &f); err != nil {
		return signedFrame{}, fmt.Errorf("edgeproto: decode signed frame: %w", err)
	}
	// Go's decoder matches keys without case, keeps the last duplicate,
	// and skips CR and LF in base64, so only the signer's own bytes name
	// one frame.
	if want, err := json.Marshal(f); err != nil || !bytes.Equal(envelope, want) || f.Type != SignedType {
		return signedFrame{}, errors.New("edgeproto: the signed frame is not in its signer's encoding")
	}
	return f, nil
}
