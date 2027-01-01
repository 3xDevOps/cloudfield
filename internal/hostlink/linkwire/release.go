package linkwire

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// ReleaseStream is the whole payload of a guest stream that carries one
// release. The controller writes the operation and the worker answers a
// ReleaseAnswer, each as JSON of at most ReleaseMax bytes behind its
// length as four bytes, big-endian. The worker's answer is the last thing
// on the stream.
const (
	ReleaseStream = `{"release":1}`
	// A peer that does not understand a lookup must never see a release.
	LookupReleaseStream = `{"lookupRelease":1}`
	ReleaseMax          = 64 << 10
)

// ReleaseAnswer is the worker's answer to one operation: the confirmation
// it kept, or Refused. A refusal says no more: the worker's reason may
// name its paths.
type ReleaseAnswer struct {
	Confirmation *workerrelease.Confirmation `json:"confirmation,omitempty"`
	Refused      bool                        `json:"refused,omitempty"`
}

// WriteFrame writes v as JSON behind its length.
func WriteFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > ReleaseMax {
		return fmt.Errorf("a release frame of %d bytes is over %d", len(raw), ReleaseMax)
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(raw))); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ReadFrame reads into v the frame WriteFrame wrote, and nothing past it.
func ReadFrame(r io.Reader, v any) error {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > ReleaseMax {
		return fmt.Errorf("a release frame of %d bytes", size)
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
