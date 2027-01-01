package linkwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

func changeBase(size int64, blocks ...artifact.Digest) BlockBase {
	return BlockBase{Pin: CopyPin{
		Version: 1, Direction: ExportBlocks, Generation: 5, Worker: artifact.Digest{1},
		Operation: artifact.Digest{2}, Scope: artifact.Digest{3}, Base: artifact.Digest{4},
		Root: artifact.BlocksDigest(size, blocks), Size: size,
	}, Blocks: blocks}
}

type changeSource struct {
	io.ReaderAt
	reads []int64
	bytes int64
}

func (s *changeSource) ReadAt(b []byte, at int64) (int, error) {
	s.reads = append(s.reads, at)
	n, err := s.ReaderAt.ReadAt(b, at)
	s.bytes += int64(n)
	return n, err
}

func TestReadChangedBlocks(t *testing.T) {
	const full = artifact.BlockSize
	const size = full*3 + 3
	ctx := t.Context()
	a, b := bytes.Repeat([]byte{1}, full), bytes.Repeat([]byte{2}, full)
	old := []artifact.Digest{sha256.Sum256(a), sha256.Sum256(b), sha256.Sum256(a), sha256.Sum256([]byte("old"))}
	base := changeBase(size, old...)
	now := slices.Clone(old)
	now[1] = sha256.Sum256(zeroBlock[:])
	now[3] = sha256.Sum256([]byte("new"))
	pin := base.Pin
	pin.Operation[0]++
	pin.Root = artifact.BlocksDigest(size, now)
	data := bytes.Join([][]byte{a, zeroBlock[:], a, []byte("new")}, nil)
	dir := t.TempDir()
	store, err := artifact.Open(dir, "sample", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range [][]byte{a, b, []byte("old")} {
		if err := store.Put(ctx, sha256.Sum256(block), block); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		dirty []bool
		reads []int64
		bytes int64
	}{
		{"two candidates", []bool{false, true, false, true}, []int64{full, 3 * full}, full + 3},
		{"extra candidate", []bool{true, true, false, true}, []int64{0, full, 3 * full}, 2*full + 3},
		{"no tracker", nil, []int64{0, full, 2 * full, 3 * full}, size},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &changeSource{ReaderAt: bytes.NewReader(data)}
			var staged int
			got, counts, readErr := ReadChangedBlocks(ctx, io.NewSectionReader(src, 0, size), pin, base, tc.dirty,
				func(ctx context.Context, id artifact.Digest, block []byte) error {
					staged += len(block)
					return store.Put(ctx, id, block)
				})
			if readErr != nil || !slices.Equal(got, now) || staged != 3 {
				t.Fatalf("manifest matches: %t, staged %d: %v", slices.Equal(got, now), staged, readErr)
			}
			want := ChangeCounts{SourceBytes: tc.bytes, ChangedBytes: full + 3, ReusedBytes: 2 * full}
			if counts != want || src.bytes != tc.bytes || !slices.Equal(src.reads, tc.reads) {
				t.Fatalf("counts %+v, source %d at %v", counts, src.bytes, src.reads)
			}
			if !slices.Equal(base.Blocks, old) || artifact.BlocksDigest(size, old) != base.Pin.Root {
				t.Fatal("base changed")
			}
			reopened, openErr := artifact.Open(dir, "sample", [32]byte{1})
			if openErr != nil {
				t.Fatal(openErr)
			}
			for i, id := range got {
				if id == now[1] {
					continue
				}
				block, getErr := reopened.Get(ctx, id)
				if getErr != nil || !bytes.Equal(block, data[i*full:min((i+1)*full, size)]) {
					t.Fatalf("read back block %d: %v", i, getErr)
				}
			}
		})
	}
}

func TestReadChangedBlocksReusesPinnedData(t *testing.T) {
	const full = artifact.BlockSize
	a, b := bytes.Repeat([]byte{1}, full), bytes.Repeat([]byte{2}, full)
	da, db := artifact.Digest(sha256.Sum256(a)), artifact.Digest(sha256.Sum256(b))
	base := changeBase(3*full, da, da, da)
	data := bytes.Join([][]byte{a, b, b}, nil)
	pin := base.Pin
	pin.Operation[0]++
	pin.Root = artifact.BlocksDigest(pin.Size, []artifact.Digest{da, db, db})
	src := &changeSource{ReaderAt: bytes.NewReader(data)}
	var calls int
	stage := func(_ context.Context, id artifact.Digest, block []byte) error {
		calls++
		if id != db || !bytes.Equal(block, b) {
			t.Fatal("staged the wrong block")
		}
		return nil
	}
	image := io.NewSectionReader(src, 0, pin.Size)
	blocks, counts, err := ReadChangedBlocks(t.Context(), image, pin, base, []bool{false, true, true}, stage)
	if err != nil || calls != 1 || counts != (ChangeCounts{2 * full, 2 * full, full}) {
		t.Fatalf("first read %+v, staged %d: %v", counts, calls, err)
	}
	kept := BlockBase{Pin: pin, Blocks: blocks}
	pin.Operation[0]++
	got, counts, err := ReadChangedBlocks(t.Context(), image, pin, kept, nil, stage)
	if err != nil || calls != 1 || src.bytes != 2*full || counts != (ChangeCounts{ReusedBytes: pin.Size}) || !slices.Equal(blocks, got) {
		t.Fatalf("next end %+v, read %d, staged %d: %v", counts, src.bytes, calls, err)
	}
	got[0] = db
	if kept.Blocks[0] != da {
		t.Fatal("result shares the pinned slice")
	}
}

func TestReadChangedBlocksChecksBothPins(t *testing.T) {
	base := changeBase(3, sha256.Sum256([]byte("old")))
	current := changeBase(3, sha256.Sum256([]byte("new"))).Pin
	current.Operation[0]++
	empty := artifact.Digest{}
	for _, change := range []func(*CopyPin){
		func(p *CopyPin) { p.Version++ },
		func(p *CopyPin) { p.Direction = StageBlocks },
		func(p *CopyPin) { p.Worker[0]++ },
		func(p *CopyPin) { p.Scope[0]++ },
		func(p *CopyPin) { p.Base[0]++ },
		func(p *CopyPin) { p.Generation++ },
		func(p *CopyPin) { p.Size++ },
		func(p *CopyPin) { p.Root = empty },
		func(p *CopyPin) { p.Operation = empty },
	} {
		other := base
		change(&other.Pin)
		checkInvalidChange(t, current, other, nil)
		changed := current
		change(&changed)
		checkInvalidChange(t, changed, base, nil)
	}
	other := base
	other.Blocks = []artifact.Digest{current.Root}
	checkInvalidChange(t, current, other, nil)
	checkInvalidChange(t, current, changeBase(3, empty), nil)
	checkInvalidChange(t, current, changeBase(3), nil)
	checkInvalidChange(t, current, base, []bool{})
	checkInvalidChange(t, current, base, []bool{true, false})
}

func checkInvalidChange(t *testing.T, pin CopyPin, base BlockBase, hints []bool) {
	t.Helper()
	src := &changeSource{ReaderAt: bytes.NewReader([]byte("new"))}
	blocks, counts, err := ReadChangedBlocks(t.Context(), io.NewSectionReader(src, 0, 3), pin, base, hints,
		func(context.Context, artifact.Digest, []byte) error {
			t.Fatal("unexpected staging")
			return nil
		})
	if err == nil || blocks != nil || counts != (ChangeCounts{}) || len(src.reads) != 0 {
		t.Fatalf("invalid input returned %d blocks, %+v, reads %v: %v", len(blocks), counts, src.reads, err)
	}
}

func TestReadChangedBlocksChecksFinalRoot(t *testing.T) {
	const full = artifact.BlockSize
	const size = full + 3
	before := sha256.Sum256(zeroBlock[:])
	base := changeBase(size, before, sha256.Sum256([]byte("old")))
	image := make([]byte, size)
	image[0] = 42
	copy(image[full:], "new")
	pin := changeBase(size, sha256.Sum256(image[:full]), sha256.Sum256(image[full:])).Pin
	pin.Operation[0]++
	src := &changeSource{ReaderAt: bytes.NewReader(image)}
	section := io.NewSectionReader(src, 0, size)
	stage := func(context.Context, artifact.Digest, []byte) error { return nil }
	for _, hints := range [][]bool{{false, false}, {true, false}, {false, true}} {
		start := src.bytes
		got, counts, err := ReadChangedBlocks(t.Context(), section, pin, base, hints, stage)
		if err == nil || got != nil || counts != (ChangeCounts{SourceBytes: src.bytes - start}) {
			t.Fatalf("incomplete candidates returned %d blocks, %+v: %v", len(got), counts, err)
		}
	}
	image[full]++
	got, counts, err := ReadChangedBlocks(t.Context(), section, pin, base, nil, stage)
	if err == nil || got != nil || counts != (ChangeCounts{SourceBytes: size}) {
		t.Fatalf("different bytes returned %d blocks, %+v: %v", len(got), counts, err)
	}
}

func TestReadChangedBlocksInterrupted(t *testing.T) {
	base := changeBase(3, sha256.Sum256([]byte("old")))
	pin := changeBase(3, sha256.Sum256([]byte("new"))).Pin
	pin.Operation[0]++
	stopped := errors.New("staging stopped")
	for _, tc := range []struct {
		data string
		want error
	}{
		{"ne", io.ErrUnexpectedEOF},
		{"new", stopped},
		{"new", context.Canceled},
		{"new", nil},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		src := &changeSource{ReaderAt: bytes.NewReader([]byte(tc.data))}
		got, counts, err := ReadChangedBlocks(ctx, io.NewSectionReader(src, 0, 3), pin, base, nil,
			func(context.Context, artifact.Digest, []byte) error {
				switch tc.want {
				case stopped:
					return stopped
				case context.Canceled:
					cancel()
				case io.ErrUnexpectedEOF:
					t.Fatal("staged a partial block")
				}
				return nil
			})
		cancel()
		if !errors.Is(err, tc.want) || (got == nil) != (tc.want != nil) || counts.SourceBytes != int64(len(tc.data)) ||
			counts.SourceBytes != src.bytes || (counts.ChangedBytes == 3) != (err == nil) {
			t.Fatalf("want %v, got %d blocks, %+v: %v", tc.want, len(got), counts, err)
		}
	}
}

func TestReadChangedBlocksSparseSection(t *testing.T) {
	const full = artifact.BlockSize
	const size = 2*full + 5
	f, err := os.CreateTemp(t.TempDir(), "image")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := f.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if err = f.Truncate(full + size); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int64{0, 2*full + 123} {
		if _, err = f.WriteAt([]byte{1}, at); err != nil {
			t.Fatal(err)
		}
	}
	empty := sha256.Sum256(zeroBlock[:])
	data := make([]byte, full)
	data[123] = 1
	nonzero := sha256.Sum256(data)
	base := changeBase(size, nonzero, empty, sha256.Sum256([]byte("prior")))
	now := changeBase(size, empty, nonzero, sha256.Sum256(zeroBlock[:5]))
	now.Pin.Operation[0]++
	wantRead := int64(full)
	if disk.NextData(f, full) < 2*full {
		wantRead += full
	}
	if disk.NextData(f, 3*full) < full+size {
		wantRead += 5
	}
	stage := func(context.Context, artifact.Digest, []byte) error {
		t.Fatal("zeros and already pinned data need no upload")
		return nil
	}
	src := io.NewSectionReader(f, full, size)
	got, counts, err := ReadChangedBlocks(t.Context(), src, now.Pin, base, nil, stage)
	if err != nil || !slices.Equal(got, now.Blocks) || counts != (ChangeCounts{SourceBytes: wantRead, ChangedBytes: size}) {
		t.Fatalf("sparse section read %+v, expected %d source bytes: %v", counts, wantRead, err)
	}
	if err := f.Truncate(full + size - 1); err != nil {
		t.Fatal(err)
	}
	if got, _, err := ReadChangedBlocks(t.Context(), src, now.Pin, base, nil, stage); err == nil || got != nil {
		t.Fatal("accepted a truncated section")
	}
}

// The fixture materializes only the last block. Any other read is an
// error, even if it would have produced the right digest.
type lastBlock []byte

func (b lastBlock) ReadAt(dst []byte, off int64) (int, error) {
	if off != ExportMaxCheckout-artifact.BlockSize || len(dst) != len(b) {
		return 0, errors.New("unexpected source range")
	}
	return copy(dst, b), nil
}

func TestReadChangedBlocksOneEdit(t *testing.T) {
	const full = artifact.BlockSize
	const n = ExportMaxCheckout / full
	original := make([]artifact.Digest, n)
	block := make(lastBlock, full)
	block[0] = 1
	old := sha256.Sum256(block)
	for i := range original {
		original[i] = old
	}
	base := changeBase(ExportMaxCheckout, original...)
	block[full-1]++
	updated := sha256.Sum256(block)
	expected := slices.Clone(original)
	expected[n-1] = updated
	pin := base.Pin
	pin.Operation[0]++
	pin.Root = artifact.BlocksDigest(pin.Size, expected)
	dirty := make([]bool, n)
	dirty[n-1] = true
	src := &changeSource{ReaderAt: block}
	var staged int
	got, counts, err := ReadChangedBlocks(t.Context(), io.NewSectionReader(src, 0, pin.Size), pin, base, dirty,
		func(_ context.Context, id artifact.Digest, data []byte) error {
			if id != updated || !bytes.Equal(data, block) {
				t.Fatal("unexpected block")
			}
			staged += len(data)
			return nil
		})
	want := ChangeCounts{SourceBytes: full, ChangedBytes: full, ReusedBytes: pin.Size - full}
	if err != nil || counts != want || src.bytes != full || staged != full || !slices.Equal(got, expected) {
		t.Fatalf("one edit %+v, source %d, staged %d: %v", counts, src.bytes, staged, err)
	}
}
