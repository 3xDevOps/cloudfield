package inventoryv1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// A snapshot's bytes travel in parts of PartBytes, the last one shorter
// or full, at most MaxParts of them.
const (
	PartBytes = 32 << 10
	MaxParts  = 32
	MaxBytes  = PartBytes * MaxParts
)

// MaxPartBody is the longest body a part is posted in: a worker id of 63
// bytes, a proof of 8192, a full part in base64url and the JSON around
// them.
const MaxPartBody = 63 + signed.MaxBytes + (PartBytes*4+2)/3 + 37

// Header is what the proof beside every part of one upload says in
// common. A reader refuses parts whose headers differ in any field.
type Header struct {
	Version int `json:"v"`
	// Op is OpSnapshot or OpStage.
	Op string `json:"op"`
	Enrolment
	// Challenge is the challenge the worker captured under.
	Challenge string `json:"challenge"`
	// Applied is what the service had applied when it gave the
	// challenge: this upload follows it and nothing else.
	Applied Applied `json:"applied"`
	// Staged is the chain of batches this upload follows; zero when it
	// follows Applied directly.
	Staged Staged `json:"staged"`
	// Seq is a snapshot's number, one more than Applied's, and 0 on a
	// batch.
	Seq uint64 `json:"seq"`
	// Cursor is the number of the worker's last event at the capture.
	// The upload carries every event after Staged's, or Applied's when
	// there is no chain, through it.
	Cursor uint64 `json:"cursor"`
	// CapturedAt is the worker's clock at the capture.
	CapturedAt signed.Time `json:"captured_at"`
	// Parts, Bytes and SHA256 are the count of parts, the length of the
	// whole and its SHA-256 in lowercase hex.
	Parts  int    `json:"parts"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// after is the number of the last event the service holds before this
// upload's.
func (h Header) after() uint64 {
	if h.Staged.Digest != "" {
		return h.Staged.Through
	}
	return h.Applied.Cursor
}

func (h Header) validate() error {
	switch {
	case h.Version != Version:
		return fmt.Errorf("inventory: version %d, this side reads %d", h.Version, Version)
	case h.Op != OpSnapshot && h.Op != OpStage:
		return fmt.Errorf("inventory: the operation is %s or %s", OpSnapshot, OpStage)
	case !isNonce(h.Challenge):
		return fmt.Errorf("inventory: a challenge is %d bytes in unpadded base64url", NonceBytes)
	case h.Op == OpSnapshot && h.Seq != h.Applied.Seq+1:
		return fmt.Errorf("inventory: snapshot %d does not follow %d", h.Seq, h.Applied.Seq)
	case h.Op == OpStage && h.Seq != 0:
		return errors.New("inventory: a batch has no snapshot number")
	case h.Cursor < h.after():
		return errors.New("inventory: the cursor is behind what the service holds")
	case h.Op == OpStage && h.Cursor == h.after():
		return errors.New("inventory: a batch carries at least one event")
	case h.CapturedAt.IsZero():
		return errors.New("inventory: captured_at is set")
	case h.Parts < 1 || h.Parts > MaxParts:
		return fmt.Errorf("inventory: an upload has 1 to %d parts", MaxParts)
	case h.Bytes <= (h.Parts-1)*PartBytes || h.Bytes > h.Parts*PartBytes:
		return fmt.Errorf("inventory: %d bytes are not %d parts of %d", h.Bytes, h.Parts, PartBytes)
	case !isDigest(h.SHA256):
		return errors.New("inventory: sha256 is a SHA-256 in lowercase hex")
	}
	if err := h.Enrolment.validate(); err != nil {
		return err
	}
	if err := h.Applied.validate(); err != nil {
		return err
	}
	return h.Staged.validate(h.Applied)
}

// Digest is the SHA-256, in lowercase hex, of the header in its signed
// encoding. It names the upload: the same bytes captured under another
// challenge, time or predecessor are another upload.
func (h Header) Digest() string {
	payload, _ := json.Marshal(h) // a Header has nothing that cannot be encoded
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// Proof is the payload of a worker-inventory: the header, and which part
// it stands beside.
type Proof struct {
	Header
	// Part counts from 0.
	Part       int    `json:"part"`
	PartSHA256 string `json:"part_sha256"`
}

func (p Proof) validate() error {
	if err := p.Header.validate(); err != nil {
		return err
	}
	switch {
	case p.Part < 0 || p.Part >= p.Parts:
		return fmt.Errorf("inventory: part %d of %d", p.Part, p.Parts)
	case !isDigest(p.PartSHA256):
		return errors.New("inventory: part_sha256 is a SHA-256 in lowercase hex")
	}
	return nil
}

// length is how long the proof's part is.
func (p Proof) length() int {
	if p.Part == p.Parts-1 {
		return p.Bytes - p.Part*PartBytes
	}
	return PartBytes
}

// PartBody is what a worker posts for one part: the id that names the
// key to check the proof with, the proof, and the part's bytes in
// unpadded base64url.
type PartBody struct {
	WorkerID string `json:"worker_id"`
	Proof    string `json:"proof"`
	Part     string `json:"part"`
}

// Part is a part whose proof held.
type Part struct {
	Proof Proof
	Data  []byte
}

// seal fills h's count, length and hash from content and signs a proof
// for each part.
func seal(key ed25519.PrivateKey, h Header, content []byte) (Header, []PartBody, error) {
	if len(content) == 0 || len(content) > MaxBytes {
		return Header{}, nil, fmt.Errorf("inventory: an upload is 1 to %d bytes, not %d", MaxBytes, len(content))
	}
	sum := sha256.Sum256(content)
	h.Parts, h.Bytes, h.SHA256 = (len(content)+PartBytes-1)/PartBytes, len(content), hex.EncodeToString(sum[:])
	if err := h.validate(); err != nil {
		return Header{}, nil, err
	}
	bodies := make([]PartBody, h.Parts)
	for i := range bodies {
		data := content[i*PartBytes : min((i+1)*PartBytes, len(content))]
		sum = sha256.Sum256(data)
		payload, err := json.Marshal(Proof{Header: h, Part: i, PartSHA256: hex.EncodeToString(sum[:])})
		if err != nil {
			return Header{}, nil, fmt.Errorf("inventory: %w", err)
		}
		doc, err := signed.Seal(key, signed.WorkerInventory, payload)
		if err != nil {
			return Header{}, nil, fmt.Errorf("inventory: %w", err)
		}
		bodies[i] = PartBody{WorkerID: h.Worker, Proof: doc, Part: base64.RawURLEncoding.EncodeToString(data)}
	}
	return h, bodies, nil
}

// SignSnapshot returns the bodies to post for s, one per part, and h
// with its count, length and hash filled in. The worker keeps that
// header: its Digest is what the service answers with once it has
// settled the snapshot.
func SignSnapshot(key ed25519.PrivateKey, h Header, s Snapshot) (Header, []PartBody, error) {
	if h.Op != OpSnapshot {
		return Header{}, nil, fmt.Errorf("inventory: the operation is %s", OpSnapshot)
	}
	if err := s.validate(h); err != nil {
		return Header{}, nil, err
	}
	content, err := json.Marshal(s)
	if err != nil {
		return Header{}, nil, fmt.Errorf("inventory: %w", err)
	}
	return seal(key, h, content)
}

// Open returns the part in b once its proof holds under key, the
// enrolled worker's, and the bytes are the ones the proof names. The
// proof is checked before the part is read. Open says nothing of whether
// the upload is expected: the reader compares the header with what it
// holds.
func (b PartBody) Open(key ed25519.PublicKey) (Part, error) {
	payload, err := signed.Open(b.Proof, signed.WorkerInventory, key)
	if err != nil {
		return Part{}, fmt.Errorf("inventory: %w", err)
	}
	var p Proof
	if err = signed.Decode(payload, &p); err != nil {
		return Part{}, fmt.Errorf("inventory: %w", err)
	}
	if err = p.validate(); err != nil {
		return Part{}, err
	}
	if p.Worker != b.WorkerID {
		return Part{}, errors.New("inventory: the proof is another worker's")
	}
	if len(b.Part) > base64.RawURLEncoding.EncodedLen(PartBytes) || strings.ContainsAny(b.Part, "\r\n") {
		return Part{}, errors.New("inventory: the part is not unpadded base64url of at most a full part")
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(b.Part)
	if err != nil {
		return Part{}, errors.New("inventory: the part is not unpadded base64url of at most a full part")
	}
	if len(data) != p.length() {
		return Part{}, fmt.Errorf("inventory: part %d is %d bytes, its proof says %d", p.Part, len(data), p.length())
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != p.PartSHA256 {
		return Part{}, fmt.Errorf("inventory: part %d is not the bytes its proof names", p.Part)
	}
	return Part{Proof: p, Data: data}, nil
}

// Assemble returns the header and the whole of an upload from its parts,
// each from Open, in order. It refuses a missing, repeated or misplaced
// part, parts whose headers differ, and bytes that are not the ones the
// header names. Nothing of an upload is read before Assemble takes it
// whole.
func Assemble(parts []Part) (Header, []byte, error) {
	if len(parts) == 0 {
		return Header{}, nil, errors.New("inventory: an upload has at least one part")
	}
	h := parts[0].Proof.Header
	digest := h.Digest()
	if len(parts) != h.Parts {
		return Header{}, nil, fmt.Errorf("inventory: %d of %d parts", len(parts), h.Parts)
	}
	content := make([]byte, 0, h.Bytes)
	for i, part := range parts {
		switch {
		case part.Proof.Part != i:
			return Header{}, nil, fmt.Errorf("inventory: part %d is where part %d belongs", part.Proof.Part, i)
		case part.Proof.Digest() != digest:
			return Header{}, nil, fmt.Errorf("inventory: part %d is of another upload", i)
		}
		content = append(content, part.Data...)
	}
	if sum := sha256.Sum256(content); len(content) != h.Bytes || hex.EncodeToString(sum[:]) != h.SHA256 {
		return Header{}, nil, errors.New("inventory: the parts are not the bytes their header names")
	}
	return h, content, nil
}

// DecodeSnapshot reads the content Assemble returned with h. It refuses
// a snapshot that is not in its signer's encoding, that does not carry
// exactly the events h names, or whose times and entries contradict each
// other, as a create it carries of a generation it neither holds nor
// ends. A snapshot refused here settles nothing: no part of it is used.
// The creates of a staged chain are not in content: the service, which
// holds the chain, checks those.
func DecodeSnapshot(h Header, content []byte) (Snapshot, error) {
	var s Snapshot
	if h.Op != OpSnapshot {
		return s, fmt.Errorf("inventory: the upload is a %s, not a %s", h.Op, OpSnapshot)
	}
	if err := signed.Decode(content, &s); err != nil {
		return Snapshot{}, fmt.Errorf("inventory: %w", err)
	}
	if err := s.validate(h); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}
