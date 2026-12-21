package workercheck

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Placed is a controller's record of which worker holds each session. A
// controller takes a report on a session only from that worker.
type Placed struct {
	mu      sync.Mutex
	workers map[string]string
}

// Place records that session was placed on worker.
func (p *Placed) Place(session, worker string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.workers == nil {
		p.workers = map[string]string{}
	}
	p.workers[session] = worker
}

// Forget drops session.
func (p *Placed) Forget(session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.workers, session)
}

// From reports whether a report on session that arrived from worker
// counts.
func (p *Placed) From(worker, session string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	placed, ok := p.workers[session]
	return ok && worker != "" && placed == worker
}

// keyMarker ends the first line of every PEM and OpenSSH private key.
var keyMarker = []byte("PRIVATE KEY-----")

// holdsKey reports whether the file at path holds keyMarker anywhere.
func holdsKey(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 64<<10)
	keep := 0
	for {
		n, err := f.Read(buf[keep:])
		if bytes.Contains(buf[:keep+n], keyMarker) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		keep = copy(buf, buf[max(0, keep+n-len(keyMarker)+1):keep+n])
	}
}

// SignerInventory lists the files under dir that hold a private key in PEM
// or OpenSSH form, other than those in own, paths relative to dir: a
// worker holds its own key and nothing else that can sign. A raw key with
// no such header is not found.
func SignerInventory(dir string, own ...string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if slices.Contains(own, rel) {
			return nil
		}
		holds, err := holdsKey(path)
		if err != nil {
			return err
		}
		if holds {
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("signer inventory of %s: %w", dir, err)
	}
	return found, nil
}
