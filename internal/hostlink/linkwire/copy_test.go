package linkwire

import (
	"bytes"
	"crypto/sha256"
	"io"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

func TestBlockCopy(t *testing.T) {
	const size = artifact.BlockSize
	ctx := t.Context()
	dir := t.TempDir()
	key := [32]byte{1}
	image := make([]byte, 2*size+3)
	image[0] = 1
	copy(image[2*size:], "end")
	before := sha256.Sum256(image)
	ids := []artifact.Digest{sha256.Sum256(image[:size]), sha256.Sum256(image[size : 2*size]), sha256.Sum256(image[2*size:])}
	for _, direction := range []string{"stage", "export"} {
		r := BlockRecord{Version: 1, Scope: sha256.Sum256([]byte(direction)), Base: artifact.Digest{2}, Size: int64(len(image)), disk: before}
		r.Root = artifact.BlocksDigest(r.Size, ids)
		source := image
		var sent, calls int
		fetch := func(i int) ([]byte, error) {
			calls++
			var b bytes.Buffer
			if err := SendBlock(&b, bytes.NewReader(source), r, r, i); err != nil {
				return nil, err
			}
			sent += b.Len()
			return b.Bytes(), nil
		}
		for _, edit := range []func(*BlockRecord){
			func(x *BlockRecord) { x.Version++ }, func(x *BlockRecord) { x.Scope[0]++ }, func(x *BlockRecord) { x.Base[0]++ }, func(x *BlockRecord) { x.Size++ }, func(x *BlockRecord) { x.Root[0]++ },
		} {
			other := r
			edit(&other)
			if _, err := ReceiveBlocks(ctx, dir, key, r, other, ids, fetch); err == nil {
				t.Fatal("accepted different record")
			}
			if err := SendBlock(io.Discard, bytes.NewReader(source), r, other, 0); err == nil {
				t.Fatal("sent different record")
			}
		}
		if _, err := ReceiveBlocks(ctx, dir, key, r, r, ids[:2], fetch); err == nil || calls != 0 {
			t.Fatal("unexpected request")
		}
		if _, err := ReceiveBlocks(ctx, dir, key, r, r, ids, func(i int) ([]byte, error) {
			if i == 2 {
				return nil, io.ErrUnexpectedEOF
			}
			return fetch(i)
		}); err == nil || calls != 1 {
			t.Fatal("first transfer", calls, err)
		}
		for _, bad := range [][]byte{{blockSent, 'e', 'n'}, {blockSent, 'e', 'n', 'x'}, {blockSent, 'e', 'n', 'd', blockZero}} {
			if _, err := ReceiveBlocks(ctx, dir, key, r, r, ids, func(int) ([]byte, error) { return bad, nil }); err == nil {
				t.Fatal("unexpected completion")
			}
		}
		for range 2 {
			store, err := ReceiveBlocks(ctx, dir, key, r, r, ids, fetch)
			if err != nil {
				t.Fatal(err)
			}
			got, err := store.Get(ctx, ids[2])
			if err != nil || string(got) != "end" || calls != 2 || sent >= size {
				t.Fatal(direction, calls, sent, err)
			}
		}
		t.Logf("%s logical=%d encoded=%d", direction, len(image), sent)
		source = bytes.Clone(image)
		source[2*size] = 'a'
		ids[2] = sha256.Sum256(source[2*size:])
		r.Root = artifact.BlocksDigest(r.Size, ids)
		sent = 0
		if _, err := ReceiveBlocks(ctx, dir, key, r, r, ids, fetch); err == nil {
			t.Fatal("unexpected disk digest")
		}
		r.disk = sha256.Sum256(source)
		if _, err := ReceiveBlocks(ctx, dir, key, r, r, ids, fetch); err != nil || sent != 4 || calls != 3 {
			t.Fatal("tail", sent, calls, err)
		}
		source = image
		ids[2] = sha256.Sum256(source[2*size:])
		if sha256.Sum256(image) != before {
			t.Fatal("image changed")
		}
	}
}
