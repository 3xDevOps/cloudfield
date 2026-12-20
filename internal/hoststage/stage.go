// Package hoststage moves what a session VM needs onto a host (a machine
// that runs session VMs for a primary Cloudfield server) over the link's
// bulk connection: images that exist only on the primary, program disks and
// checkout packs. docs/plans/2026-11-27-multi-machine.md has the design.
package hoststage

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// The kinds of transfer.
const (
	KindImage   = "image"
	KindProgram = "program"
	KindPack    = "pack"
)

// maxHeader bounds a transfer's header; a real one is under 300 bytes.
// maxError bounds the error an answer carries, and maxAnswer the answer,
// which JSON escaping may make up to six times as long.
const (
	maxHeader = 4096
	maxError  = 8 << 10
	maxAnswer = 6*maxError + 64
)

// Header comes before a transfer's Size bytes. Digest is the image's config
// digest for an image, and the sha256 of the bytes for a program disk or a
// pack. Ref is the tag of an image and Commit the base commit a pack holds.
type Header struct {
	Kind   string `json:"kind"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
}

type answer struct {
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

var (
	sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitID     = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func (h Header) check() error {
	if h.Size < 0 {
		return fmt.Errorf("transfer size %d is negative", h.Size)
	}
	if !sha256Digest.MatchString(h.Digest) {
		return fmt.Errorf("%q is not a sha256 digest", h.Digest)
	}
	switch h.Kind {
	case KindImage:
		if !runtime.LocalOnlyImage(h.Ref) {
			return fmt.Errorf("image %q is not one only the primary has; the host pulls it itself", h.Ref)
		}
	case KindProgram:
	case KindPack:
		if !commitID.MatchString(h.Commit) {
			return fmt.Errorf("%q is not a commit id", h.Commit)
		}
	default:
		return fmt.Errorf("unknown transfer kind %q", h.Kind)
	}
	return nil
}

// Staged is how a host lists a transfer it holds in its report, so the
// primary sends only what is missing: kind:digest, and pack:commit for a
// pack, which the primary looks up before it builds one.
func (h Header) Staged() string {
	if h.Kind == KindPack {
		return KindPack + ":" + h.Commit
	}
	return h.Kind + ":" + h.Digest
}

// Send makes one transfer on ch, a bulk channel: the header's length as 4
// bytes big-endian, the header, h.Size bytes of body, then it reads the
// host's one-line answer. The host's refusal is the error; after any other
// error ch is out of step and must be closed.
func Send(ch io.ReadWriter, h Header, body io.Reader) error {
	if err := h.check(); err != nil {
		return fmt.Errorf("hoststage: %w", err)
	}
	head, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("hoststage: %w", err)
	}
	if len(head) > maxHeader {
		return fmt.Errorf("hoststage: transfer header of %d bytes is over %d", len(head), maxHeader)
	}
	if err = binary.Write(ch, binary.BigEndian, uint32(len(head))); err == nil {
		_, err = ch.Write(head)
	}
	if err != nil {
		return fmt.Errorf("hoststage: send %s: %w", h.Staged(), err)
	}
	n, err := io.Copy(ch, io.LimitReader(body, h.Size))
	if err == nil && n < h.Size {
		err = fmt.Errorf("the body ended after %d of %d bytes", n, h.Size)
	}
	if err != nil {
		return fmt.Errorf("hoststage: send %s: %w", h.Staged(), err)
	}
	line, err := bufio.NewReader(io.LimitReader(ch, maxAnswer)).ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("hoststage: read the host's answer to %s: %w", h.Staged(), err)
	}
	var a answer
	if err = json.Unmarshal(line, &a); err != nil {
		return fmt.Errorf("hoststage: the host's answer to %s, %q: %w", h.Staged(), line, err)
	}
	if !a.OK {
		return fmt.Errorf("hoststage: the host refused %s: %s", h.Staged(), a.Error)
	}
	return nil
}

// Serve answers the transfers on ch one at a time until ch ends. receive
// takes each with a body that fails with io.ErrUnexpectedEOF when ch ends
// early; its error is the host's answer. A header Serve cannot read ends
// the channel, since the next transfer's start is then unknown.
func Serve(ch io.ReadWriter, receive func(Header, io.Reader) error) error {
	for {
		var size uint32
		if err := binary.Read(ch, binary.BigEndian, &size); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("hoststage: read a transfer header: %w", err)
		}
		if size > maxHeader {
			return reply(ch, fmt.Errorf("transfer header of %d bytes is over %d", size, maxHeader), true)
		}
		head := make([]byte, size)
		if _, err := io.ReadFull(ch, head); err != nil {
			return fmt.Errorf("hoststage: read a transfer header: %w", err)
		}
		var h Header
		if err := json.Unmarshal(head, &h); err != nil {
			return reply(ch, fmt.Errorf("transfer header %q: %w", head, err), true)
		}
		body := &exact{r: ch, left: h.Size}
		err := h.check()
		if err == nil {
			err = receive(h, body)
		}
		if _, drainErr := io.Copy(io.Discard, body); drainErr != nil {
			return fmt.Errorf("hoststage: receive %s: %w", h.Staged(), drainErr)
		}
		if err = reply(ch, err, false); err != nil {
			return err
		}
	}
}

// reply writes the host's one-line answer; last also ends Serve with err.
func reply(ch io.Writer, err error, last bool) error {
	a := answer{OK: err == nil}
	if err != nil {
		a.Error = err.Error()
		if len(a.Error) > maxError {
			a.Error = a.Error[:maxError] + "…"
		}
	}
	line, _ := json.Marshal(a)
	if _, writeErr := ch.Write(append(line, '\n')); writeErr != nil {
		return fmt.Errorf("hoststage: answer a transfer: %w", writeErr)
	}
	if last {
		return fmt.Errorf("hoststage: %w", err)
	}
	return nil
}

// exact reads left bytes of r, and fails if r ends before them.
type exact struct {
	r    io.Reader
	left int64
}

func (e *exact) Read(p []byte) (int, error) {
	if e.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	if errors.Is(err, io.EOF) && e.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	if err == nil && e.left == 0 {
		err = io.EOF
	}
	return n, err
}
