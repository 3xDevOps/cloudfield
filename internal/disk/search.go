package disk

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// FilesHolding lists the files under root that hold one of values, by
// path relative to root. skip names what is not searched. It follows no
// link and reads regular files only.
func FilesHolding(root string, values [][]byte, skip func(rel string) bool) ([]string, error) {
	longest := 0
	for _, v := range values {
		if len(v) == 0 {
			return nil, errors.New("disk: an empty value is in every file")
		}
		longest = max(longest, len(v))
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel != "." && skip(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		holds, err := fileHolds(path, values, longest)
		if err != nil {
			return err
		}
		if holds {
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("disk: search %s: %w", root, err)
	}
	return found, nil
}

// fileHolds reads path in blocks that overlap by the longest value, so
// one that spans two blocks is still found.
func fileHolds(path string, values [][]byte, longest int) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	block := make([]byte, 0, 1<<20+longest)
	for {
		n, err := file.Read(block[len(block):cap(block)])
		block = block[:len(block)+n]
		for _, v := range values {
			if bytes.Contains(block, v) {
				return true, nil
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		keep := min(len(block), longest-1)
		block = append(block[:0], block[len(block)-keep:]...)
	}
}
