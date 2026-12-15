//go:build !windows

package memfile

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// WriteFiles puts MEMORY.md in dir and AGENTS.md and CLAUDE.md as
// instructions followed by it. Each file is replaced by rename, so a
// reader sees the old file or the new one, never part of one. Only the
// server writes these files, and Windows refuses a rename onto a file a
// reader holds open, so the writer is not built there.
func WriteFiles(dir, instructions, memory string) error {
	files := []struct{ name, text string }{
		{"MEMORY.md", memory},
		{"AGENTS.md", instructions + "\n\n" + memory},
		{"CLAUDE.md", instructions + "\n\n" + memory},
	}
	for _, f := range files {
		if err := replace(filepath.Join(dir, f.name), f.text); err != nil {
			return fmt.Errorf("memfile: write %s: %w", f.name, err)
		}
	}
	return nil
}

func replace(path, text string) error {
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	tmp := path + ".tmp-" + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
