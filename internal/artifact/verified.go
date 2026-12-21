package artifact

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
)

// VerifiedDisk fails the read ending a transferred disk unless its digest
// and, when supplied, byte count match. A size of zero means the inventory
// provided only a digest.
func VerifiedDisk(r io.Reader, want Digest, size int64) io.Reader {
	return &whole{r: r, h: sha256.New(), want: want, size: size}
}

type whole struct {
	r          io.Reader
	h          hash.Hash
	want       Digest
	size, read int64
	err        error
}

func (w *whole) Read(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.r.Read(p)
	w.read += int64(n)
	_, _ = w.h.Write(p[:n])
	switch {
	case err != nil && err != io.EOF:
		w.err = fmt.Errorf("artifact: disk stopped before its end: %w", err)
	case w.size != 0 && (w.read > w.size || err == io.EOF && w.read != w.size):
		w.err = errors.New("artifact: disk length differs from inventory")
	case err == nil:
		return n, nil
	case Digest(w.h.Sum(nil)) != w.want:
		w.err = errors.New("artifact: disk digest differs from inventory")
	default:
		return n, io.EOF
	}
	// saveDisk's ReadFull ignores errors on full blocks and treats an
	// unwrapped ErrUnexpectedEOF as a normal final partial block.
	if n > 0 {
		return n, nil
	}
	return 0, w.err
}
