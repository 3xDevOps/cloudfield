package gitengine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// Git never reads a checkout's objects but through the checkout reader
// (docs/security.md), so a nested repository's commit is read here, as
// inert data. maxNestedObjectBytes bounds what one read inflates, its
// deltas and their bases included, and maxNestedDeltas the deltas between
// an object and its base, git's own limit on pack.depth.
const (
	maxNestedObjectBytes = 4 << 20
	maxNestedDeltas      = 4095
)

var packedKinds = map[byte]string{1: "commit", 2: "tree", 3: "blob", 4: "tag"}

// commitTree returns the tree of commit id, read from objects, a nested
// repository's objects folder: a loose object, or one a pack's .idx places,
// through its deltas. What it read must hash to id, so neither a forged
// file nor a forged .idx can name another tree.
func commitTree(ctx context.Context, objects *os.Root, id string) (string, error) {
	kind, data, err := nestedObject(ctx, objects, id)
	if err != nil {
		return "", err
	}
	h := sha1.New() //nolint:gosec // git names sha1 objects by their SHA-1.
	if len(id) == 64 {
		h = sha256.New()
	}
	_, _ = fmt.Fprintf(h, "%s %d\x00", kind, len(data))
	_, _ = h.Write(data)
	if kind != "commit" || hex.EncodeToString(h.Sum(nil)) != id {
		return "", fmt.Errorf("gitengine: the object read for commit %s is not that commit", id)
	}
	tree, ok := bytes.CutPrefix(data, []byte("tree "))
	if !ok || len(tree) <= len(id) || tree[len(id)] != '\n' || !validObjectID(string(tree[:len(id)])) {
		return "", fmt.Errorf("gitengine: commit %s names no tree", id)
	}
	return string(tree[:len(id)]), nil
}

func nestedObject(ctx context.Context, objects *os.Root, id string) (string, []byte, error) {
	raw, err := hex.DecodeString(id)
	if err != nil || !validObjectID(id) {
		return "", nil, fmt.Errorf("gitengine: %q is not an object id", id)
	}
	loose, err := rootfs.Open(objects, id[:2]+"/"+id[2:])
	if err == nil {
		defer func() { _ = loose.Close() }()
		return looseObject(loose, id)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	packs, err := rootfs.OpenRoot(objects, "pack")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("gitengine: commit %s is not in its objects folder", id)
	}
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = packs.Close() }()
	listed, err := packFiles(ctx, packs)
	if err != nil {
		return "", nil, err
	}
	for base := range completePacks(listed) {
		kind, data, found, packErr := packedObject(packs, base, raw)
		if packErr != nil {
			return "", nil, fmt.Errorf("gitengine: read commit %s from pack %s: %w", id, base, packErr)
		}
		if found {
			return kind, data, nil
		}
	}
	return "", nil, fmt.Errorf("gitengine: commit %s is not in its objects folder", id)
}

func looseObject(f *os.File, id string) (string, []byte, error) {
	z, err := zlib.NewReader(f)
	if err != nil {
		return "", nil, fmt.Errorf("gitengine: read object %s: %w", id, err)
	}
	data, err := io.ReadAll(io.LimitReader(z, maxNestedObjectBytes))
	if err != nil {
		return "", nil, fmt.Errorf("gitengine: read object %s: %w", id, err)
	}
	header, body, _ := bytes.Cut(data, []byte{0})
	kind, size, _ := strings.Cut(string(header), " ")
	if n, sizeErr := strconv.Atoi(size); sizeErr != nil || n != len(body) {
		return "", nil, fmt.Errorf("gitengine: object file %s is not a whole object of at most %d bytes", id, maxNestedObjectBytes)
	}
	return kind, body, nil
}

// packedObject reads the object id from the pack named base, when its .idx
// lists id.
func packedObject(packs *os.Root, base string, id []byte) (kind string, data []byte, found bool, err error) {
	idx, err := rootfs.Open(packs, base+".idx")
	if err != nil {
		return "", nil, false, err
	}
	defer func() { _ = idx.Close() }()
	at, found, err := idxOffset(idx, id)
	if err != nil || !found {
		return "", nil, false, err
	}
	pack, err := rootfs.Open(packs, base+".pack")
	if err != nil {
		return "", nil, false, err
	}
	defer func() { _ = pack.Close() }()
	budget := int64(maxNestedObjectBytes)
	code, data, err := packEntry(pack, idx, at, len(id), &budget, 0)
	return packedKinds[code], data, true, err
}

// idxOffset finds id in a version 2 pack index and returns where its entry
// starts in the pack.
func idxOffset(idx *os.File, id []byte) (int64, bool, error) {
	info, err := idx.Stat()
	if err != nil {
		return 0, false, err
	}
	var head [8 + 256*4]byte
	if _, err = idx.ReadAt(head[:], 0); err != nil || string(head[:4]) != "\xfftOc" || binary.BigEndian.Uint32(head[4:8]) != 2 {
		return 0, false, errors.New("not a version 2 pack index")
	}
	fanout := func(b int) int64 { return int64(binary.BigEndian.Uint32(head[8+4*b:])) }
	n, size := fanout(255), int64(len(id))
	names, offsets := int64(len(head)), int64(len(head))+n*(size+4)
	lo, hi := int64(0), fanout(int(id[0]))
	if id[0] > 0 {
		lo = fanout(int(id[0]) - 1)
	}
	if lo > hi || hi > n || offsets+n*4+2*size > info.Size() {
		return 0, false, errors.New("the pack index is cut short or out of order")
	}
	name := make([]byte, size)
	var readErr error
	i := lo + int64(sort.Search(int(hi-lo), func(k int) bool {
		if _, probeErr := idx.ReadAt(name, names+(lo+int64(k))*size); probeErr != nil {
			readErr = probeErr
			return true
		}
		return bytes.Compare(name, id) >= 0
	}))
	if readErr != nil || i == hi {
		return 0, false, readErr
	}
	if _, err = idx.ReadAt(name, names+i*size); err != nil || !bytes.Equal(name, id) {
		return 0, false, err
	}
	var word [8]byte
	if _, err = idx.ReadAt(word[:4], offsets+i*4); err != nil {
		return 0, false, err
	}
	at := int64(binary.BigEndian.Uint32(word[:4]))
	if at&0x80000000 != 0 {
		large := offsets + n*4 + (at&0x7fffffff)*8
		if large+8 > info.Size()-2*size {
			return 0, false, errors.New("the pack index names an offset it does not hold")
		}
		if _, err = idx.ReadAt(word[:], large); err != nil {
			return 0, false, err
		}
		at = int64(binary.BigEndian.Uint64(word[:]))
	}
	if at < 12 {
		return 0, false, errors.New("the pack index names an offset before the first object")
	}
	return at, true, nil
}

// packEntry reads the object whose entry starts at at in pack, resolving a
// delta against its base, found by offset or through idx. budget is what
// the read may still inflate.
func packEntry(pack, idx *os.File, at int64, size int, budget *int64, depth int) (byte, []byte, error) {
	if depth > maxNestedDeltas {
		return 0, nil, fmt.Errorf("the object is more than %d deltas from its base", maxNestedDeltas)
	}
	// The longest header: a 10-byte size, then a 10-byte offset or an id.
	var head [10 + 32]byte
	n, err := pack.ReadAt(head[:], at)
	if n == 0 {
		return 0, nil, fmt.Errorf("read the entry at %d: %w", at, err)
	}
	b, bad := head[:n], fmt.Errorf("the entry at %d is malformed", at)
	c := b[0]
	code, length, i := c>>4&7, int64(c&15), 1
	for shift := 4; c&0x80 != 0; shift += 7 {
		if i == len(b) || shift > 56 {
			return 0, nil, bad
		}
		c = b[i]
		i++
		length |= int64(c&0x7f) << shift
	}
	var base []byte
	switch code {
	case 1, 2, 3, 4:
		data, inflateErr := inflateAt(pack, at+int64(i), length, budget)
		return code, data, inflateErr
	case 6:
		if i == len(b) {
			return 0, nil, bad
		}
		c = b[i]
		i++
		back := int64(c & 0x7f)
		for c&0x80 != 0 {
			if i == len(b) || back > 1<<48 {
				return 0, nil, bad
			}
			c = b[i]
			i++
			back = (back+1)<<7 | int64(c&0x7f)
		}
		if back <= 0 || back > at {
			return 0, nil, bad
		}
		code, base, err = packEntry(pack, idx, at-back, size, budget, depth+1)
	case 7:
		if i+size > len(b) {
			return 0, nil, bad
		}
		baseAt, found, findErr := idxOffset(idx, b[i:i+size])
		i += size
		if err = findErr; err == nil && !found {
			err = fmt.Errorf("the base of the delta at %d is not in its pack", at)
		}
		if err == nil {
			code, base, err = packEntry(pack, idx, baseAt, size, budget, depth+1)
		}
	default:
		return 0, nil, bad
	}
	if err != nil {
		return 0, nil, err
	}
	delta, err := inflateAt(pack, at+int64(i), length, budget)
	if err != nil {
		return 0, nil, err
	}
	data, err := applyDelta(base, delta, budget)
	return code, data, err
}

func inflateAt(pack *os.File, at, length int64, budget *int64) ([]byte, error) {
	if length > *budget {
		return nil, fmt.Errorf("the object at %d inflates past %d bytes", at, maxNestedObjectBytes)
	}
	*budget -= length
	z, err := zlib.NewReader(io.NewSectionReader(pack, at, 1<<62))
	if err != nil {
		return nil, fmt.Errorf("inflate the object at %d: %w", at, err)
	}
	data := make([]byte, length)
	if _, err = io.ReadFull(z, data); err != nil {
		return nil, fmt.Errorf("inflate the object at %d: %w", at, err)
	}
	return data, nil
}

// applyDelta builds the object delta describes from base, as git's pack
// format defines a delta.
func applyDelta(base, delta []byte, budget *int64) ([]byte, error) {
	bad := errors.New("a delta is malformed")
	from, delta, ok := deltaSize(delta)
	if !ok || from != int64(len(base)) {
		return nil, bad
	}
	to, delta, ok := deltaSize(delta)
	if !ok || to > *budget {
		return nil, bad
	}
	*budget -= to
	out := make([]byte, 0, to)
	for len(delta) > 0 {
		op := delta[0]
		delta = delta[1:]
		if op&0x80 == 0 {
			if op == 0 || int(op) > len(delta) || int64(len(out))+int64(op) > to {
				return nil, bad
			}
			out, delta = append(out, delta[:op]...), delta[op:]
			continue
		}
		var start, n int64
		for bit := range 7 {
			if op&(1<<bit) == 0 {
				continue
			}
			if len(delta) == 0 {
				return nil, bad
			}
			if bit < 4 {
				start |= int64(delta[0]) << (8 * bit)
			} else {
				n |= int64(delta[0]) << (8 * (bit - 4))
			}
			delta = delta[1:]
		}
		if n == 0 {
			n = 0x10000
		}
		if start+n > int64(len(base)) || int64(len(out))+n > to {
			return nil, bad
		}
		out = append(out, base[start:start+n]...)
	}
	if int64(len(out)) != to {
		return nil, bad
	}
	return out, nil
}

func deltaSize(b []byte) (int64, []byte, bool) {
	var v int64
	for i, shift := 0, 0; i < len(b) && shift < 63; i, shift = i+1, shift+7 {
		v |= int64(b[i]&0x7f) << shift
		if b[i]&0x80 == 0 {
			return v, b[i+1:], true
		}
	}
	return 0, nil, false
}
