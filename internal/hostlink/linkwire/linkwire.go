// Package linkwire holds what both ends of a worker's link agree on beside
// the Host service: how a create's statement and a first boot ride on
// Host.Call, and how a stream that carries a session's disks is framed.
package linkwire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// StatementKey and FirstBootKey are metadata of one Host.Call. A call with
// StatementKey is a create under a serve order, and its one value the
// create statement the controller signed for it. A call with FirstBootKey
// is the first boot of the VM such a create made. A call carries at most
// one of them, once.
const (
	StatementKey = "cloudfield-create-statement"
	FirstBootKey = "cloudfield-first-boot"
)

// StageStream is the whole payload of a guest stream that stages a
// session's disks. What is staged comes on the stream: a Header of at
// most HeaderMax bytes behind its length as four bytes, big-endian, then
// the bytes of each image it names, in the order state, park, pack. For
// an environment the controller waits for Ready before sending the base
// and program, so a worker without this step receives neither disk. The
// worker answers the line Taken or Refused once it holds them, kept
// nowhere a create looks, and after the controller's line Commit one
// more, when they are where a create of exactly the header's session,
// generation and create finds them.
//
// With Copy the control stream carries a one-use rendezvous per image,
// in the same order. Each image travels on its own signed connection.
//
// Where the header's Blocks is artifact.BlockSize, the state and park images
// come as SendBlocks writes them, and the digest of the park image is its
// artifact.BlocksDigest. Only a server sends so, to a machine
// joined to it, and only that machine answers NoRoom, before the images' end
// too: its disk has not the room for what they hold.
const (
	StageStream = `{"stage":1}`
	HeaderMax   = 4096
	Ready       = "ready"
	Commit      = "commit"
	Taken       = "ok"
	Refused     = "refused"
	NoRoom      = "no room"
)

// The steps a Header names.
const (
	OpStage       = "stage"
	OpFresh       = "fresh"
	OpDiscard     = "discard"
	OpEnvironment = "environment"
	OpDraft       = "draft"
)

// EnvironmentMaxImage bounds each raw disk by the VM root size.
const EnvironmentMaxImage = 64 << 30

var environmentMember = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

// Image is the length and the SHA-256 of one image's bytes.
type Image struct {
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

// ImageOf is the Image of size bytes with digest.
func ImageOf(size int64, digest [sha256.Size]byte) *Image {
	return &Image{Size: size, Digest: hex.EncodeToString(digest[:])}
}

// Sum is the image's digest. An image of no bytes has none.
func (i *Image) Sum() (digest [sha256.Size]byte, err error) {
	raw, err := hex.DecodeString(i.Digest)
	if err != nil || len(raw) != len(digest) || i.Size <= 0 {
		return digest, fmt.Errorf("an image of %d bytes and digest %q: %w", i.Size, i.Digest, errors.Join(err, errors.ErrUnsupported))
	}
	return [sha256.Size]byte(raw), nil
}

// Header names one step for one create. It names no team: the worker has
// that from its own link. Checkout is a marshalled hostpb.CheckoutStage.
type Header struct {
	Op         string   `json:"op"`
	Run        string   `json:"run"`
	Generation int64    `json:"generation"`
	Create     string   `json:"create"`
	Checkout   []byte   `json:"checkout"`
	Dirs       []string `json:"dirs,omitempty"`
	State      *Image   `json:"state,omitempty"`
	Park       *Image   `json:"park,omitempty"`
	Pack       *Image   `json:"pack,omitempty"`
	Blocks     int64    `json:"blocks,omitempty"`
	Copy       bool     `json:"copy,omitempty"`
	Member     string   `json:"member,omitempty"`
	Version    uint64   `json:"version,omitempty"`
	Base       *Image   `json:"base,omitempty"`
	Program    *Image   `json:"program,omitempty"`
}

// Check is nil for a header whose step takes exactly the images it names.
func (h Header) Check() error {
	if h.Op != OpEnvironment && (h.Member != "" || h.Version != 0 || h.Base != nil || h.Program != nil) {
		return errors.New("unexpected environment on a stage stream")
	}
	ok := false
	switch h.Op {
	case OpDraft:
		kind, _ := vmkind.WorkerSandbox(h.Run)
		ok = kind == vmkind.Terminal && h.Generation > 0 && h.Create != "" &&
			len(h.Checkout) == 0 && len(h.Dirs) == 0 && h.Park == nil && h.Pack == nil &&
			h.Blocks == 0 && (h.State == nil) == (h.Generation == 1) && (!h.Copy || h.State != nil)
		if h.State != nil {
			digest, err := h.State.Sum()
			ok = ok && err == nil && digest != [sha256.Size]byte{} && h.State.Digest == hex.EncodeToString(digest[:])
		}
	case OpStage:
		ok = h.State != nil && (h.Park == nil) == (h.Pack == nil)
	case OpFresh:
		ok = h.State == nil && h.Park == nil && h.Pack != nil
	case OpDiscard:
		ok = h.State == nil && h.Park == nil && h.Pack == nil
	case OpEnvironment:
		ok = h.State == nil && h.Park == nil && h.Pack == nil && h.Blocks == 0 && len(h.Dirs) == 0 &&
			h.Run != "" && h.Generation > 0 && h.Create != "" && len(h.Checkout) > 0 &&
			environmentMember.MatchString(h.Member) && !strings.Contains(h.Member, "..") && h.Version != 0
		for _, image := range []*Image{h.Base, h.Program} {
			if image == nil || image.Size > EnvironmentMaxImage {
				return errors.New("an environment requires two bounded raw disks")
			}
			if sum, err := image.Sum(); err != nil || sum == [sha256.Size]byte{} || image.Digest != hex.EncodeToString(sum[:]) {
				return errors.New("invalid environment disk size or digest")
			}
		}
	}
	if !ok {
		return fmt.Errorf("a stage stream of %q with images it does not take, or without its own", h.Op)
	}
	return nil
}

// WriteHeader writes h behind its length.
func WriteHeader(w io.Writer, h Header) error {
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(head) > HeaderMax {
		return fmt.Errorf("a stage header of %d bytes is over %d", len(head), HeaderMax)
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(head))); err != nil {
		return err
	}
	_, err = w.Write(head)
	return err
}

// ReadHeader reads the header WriteHeader wrote, and nothing past it. A
// header with a field this end does not know is refused.
func ReadHeader(r io.Reader) (Header, error) {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return Header{}, err
	}
	if size == 0 || size > HeaderMax {
		return Header{}, fmt.Errorf("a stage header of %d bytes", size)
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return Header{}, err
	}
	var h Header
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return Header{}, err
	}
	if (h.Op == OpEnvironment || h.Op == OpDraft) && len(bytes.TrimSpace(raw[dec.InputOffset():])) != 0 {
		return Header{}, errors.New("unexpected data after a stage header")
	}
	return h, h.Check()
}

// ReadLine reads one short line, a byte at a time so that nothing past it
// is taken from the stream.
func ReadLine(r io.Reader) (string, error) {
	var line []byte
	one := make([]byte, 1)
	for len(line) < 64 {
		if _, err := io.ReadFull(r, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return string(line), nil
		}
		line = append(line, one[0])
	}
	return "", errors.New("a stage stream's line is too long")
}

// WriteLine writes line as ReadLine reads it.
func WriteLine(w io.Writer, line string) error {
	_, err := io.WriteString(w, line+"\n")
	return err
}
