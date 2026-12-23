package linkwire

import (
	"bytes"
	"crypto/rand"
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
	// Bytes no frame makes shorter.
	noise := make([]byte, full)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	changed := append([]byte{noise[0] + 1}, noise[1:]...)
	old := disk(noise, block(0, full), noise, block('d', 100))
	now := disk(noise, block(0, full), changed, block('d', 100))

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
	if sent, got, err := cross(nil); err != nil || !bytes.Equal(got, now) || sent < 2*full || sent > 2*full+100 {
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

	// What a frame makes shorter is sent as one, and nothing longer than a
	// block is unpacked from it.
	text := bytes.Repeat([]byte("a line of a source file\n"), full/24)
	var wire bytes.Buffer
	if err := SendBlocks(&wire, bytes.NewReader(text), int64(len(text)), nil); err != nil || wire.Len() > len(text)/100 {
		t.Fatalf("%d bytes of text crossed as %d: %v", len(text), wire.Len(), err)
	}
	frame := bytes.Clone(wire.Bytes())
	if got, err := io.ReadAll(NewBlocks(&wire, int64(len(text)), nil, read)); err != nil || !bytes.Equal(got, text) {
		t.Fatalf("the text came back as %d bytes: %v", len(got), err)
	}
	for _, size := range []int64{int64(len(text)) - 1, 100_000} {
		if _, err := io.ReadAll(NewBlocks(bytes.NewReader(frame), size, nil, read)); err == nil {
			t.Errorf("a frame of %d bytes was read as a disk of %d", len(text), size)
		}
	}

	for name, wire := range map[string][]byte{
		"a kept block nothing was named for": {blockKept},
		"an unknown kind":                    {9},
		"a block cut short":                  {blockSent, 'x'},
		"nothing":                            nil,
		"a frame of no bytes":                {blockPacked, 0, 0, 0, 0},
		"a frame longer than a block":        {blockPacked, 0xff, 0xff, 0xff, 0xff},
	} {
		if _, err := io.ReadAll(NewBlocks(bytes.NewReader(wire), full, nil, read)); err == nil {
			t.Errorf("%s was read as a disk", name)
		}
	}
}
