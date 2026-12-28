package workerdisks

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

// scratchPrefix starts the name of each file the machine keeps only while
// it stages create at generation of session run: a received image, and its
// own copy of a pack. The name is all that says whose such a file is once
// a stop of the machine has cut its staging off. A session ID holds no
// ".", so no session's prefix starts another's.
func scratchPrefix(run string, generation int64, create string) string {
	sum := sha256.Sum256([]byte(create))
	return ".staging-" + run + "." + strconv.FormatInt(generation, 10) + "." + hex.EncodeToString(sum[:8]) + "."
}

// scratch makes a new file in dir, which is there, that is kept only while
// the create b names is staged. It first removes the ones an earlier
// staging of that create left there. done removes the file.
func (p *Provider) scratch(dir string, b hostvm.Binding) (f *os.File, done func(), err error) {
	prefix := scratchPrefix(b.Run, b.Generation, b.Create)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err = p.sweep(dir, prefix); err != nil {
		return nil, nil, err
	}
	if f, err = os.CreateTemp(dir, prefix+"*"); err != nil {
		return nil, nil, err
	}
	name := f.Name()
	p.writing[name] = struct{}{}
	return f, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.writing, name)
		_ = os.Remove(name)
	}, nil
}

// sweep removes the files in dir whose names start with prefix, but for
// the ones a call of this provider still writes: what is left is what a
// stop of the machine cut off. Its caller holds p.mu.
func (p *Provider) sweep(dir, prefix string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if _, written := p.writing[path]; written || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
