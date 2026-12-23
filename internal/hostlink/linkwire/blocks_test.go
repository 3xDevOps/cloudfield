package linkwire

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/artifact"
)

func TestADiskCrossesAsItsChangedBlocks(t *testing.T) {
	block := func(fill byte, size int) []byte { return bytes.Repeat([]byte{fill}, size) }
	disk := func(blocks ...[]byte) []byte { return bytes.Join(blocks, nil) }
	const full = artifact.BlockSize
	old := disk(block('a', full), block(0, full), block('c', full), block('d', 100))
	now := disk(block('a', full), block(0, full), block('x', full), block('d', 100))

	kept := map[artifact.Digest][]byte{}
	var have []artifact.Digest
	for rest := old; len(rest) > 0; {
		b := rest[:min(len(rest), full)]
		rest = rest[len(b):]
		id := artifact.Digest(sha256.Sum256(b))
		kept[id], have = b, append(have, id)
	}
	read := func(id artifact.Digest) ([]byte, error) {
		b, ok := kept[id]
		if !ok {
			return nil, errors.New("not kept")
		}
		return b, nil
	}
	cross := func(have []artifact.Digest) (sent int, got []byte, err error) {
		var wire bytes.Buffer
		if err = SendBlocks(&wire, bytes.NewReader(now), int64(len(now)), have); err != nil {
			t.Fatal(err)
		}
		sent = wire.Len()
		got, err = io.ReadAll(NewBlocks(&wire, int64(len(now)), have, read))
		return sent, got, err
	}

	// The first save leaves out only what is empty.
	if sent, got, err := cross(nil); err != nil || !bytes.Equal(got, now) || sent != 4+2*full+100 {
		t.Fatalf("a first save sent %d bytes: %v", sent, err)
	}
	if sent, got, err := cross(have); err != nil || !bytes.Equal(got, now) || sent != 4+full {
		t.Fatalf("a save of one changed block sent %d bytes: %v", sent, err)
	}
	// A block this server lost is named as none, and is sent again.
	lost := append([]artifact.Digest{{}}, have[1:]...)
	if sent, got, err := cross(lost); err != nil || !bytes.Equal(got, now) || sent != 4+2*full {
		t.Fatalf("a save over a lost block sent %d bytes: %v", sent, err)
	}

	for name, wire := range map[string][]byte{
		"a kept block nothing was named for": {blockKept},
		"an unknown kind":                    {9},
		"a block cut short":                  {blockSent, 'x'},
		"nothing":                            nil,
	} {
		if _, err := io.ReadAll(NewBlocks(bytes.NewReader(wire), full, nil, read)); err == nil {
			t.Errorf("%s was read as a disk", name)
		}
	}
}
