package linkwire

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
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

// holed is a disk whose holes cannot be read.
type holed struct {
	t    *testing.T
	disk []byte
	at   int64
	hole func(at, n int64) bool
}

func (h *holed) SkipHole(n int64) bool {
	if !h.hole(h.at, n) {
		return false
	}
	h.at += n
	return true
}

func (h *holed) Read(p []byte) (int, error) {
	if h.hole(h.at, 1) {
		h.t.Errorf("read at %d, in a hole", h.at)
	}
	n := copy(p, h.disk[h.at:])
	h.at += int64(n)
	return n, nil
}

// A hole of a disk is sent as zero without being read, and the disk arrives
// as it was, also as a section of a sparse file.
func TestAHoleCrossesUnread(t *testing.T) {
	const full = artifact.BlockSize
	now := make([]byte, 5*full+100)
	copy(now[2*full+7:], "data")
	got := func(source io.Reader) []byte {
		t.Helper()
		var wire bytes.Buffer
		if err := SendBlocks(&wire, source, int64(len(now)), nil); err != nil {
			t.Fatal(err)
		}
		if wire.Len() > 5+full/100 {
			t.Fatalf("%d bytes crossed", wire.Len())
		}
		disk, err := io.ReadAll(NewBlocks(&wire, int64(len(now)), nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		return disk
	}
	if !bytes.Equal(got(&holed{t: t, disk: now, hole: func(at, n int64) bool { return at+n <= 2*full || at >= 3*full }}), now) {
		t.Fatal("a disk with holes came back as another")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "disk"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	const before = 3 * full
	if err = f.Truncate(before + int64(len(now))); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("data"), before+2*full+7); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got(io.NewSectionReader(f, before, int64(len(now)))), now) {
		t.Fatal("a section of a sparse file came back as another disk")
	}
}
