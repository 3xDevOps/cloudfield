package acphost

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// logContinues is the first record of a log that follows an earlier log:
// the log's items start after Seq.
type logContinues struct {
	Seq int64 `json:"seq"`
}

// LogTempPattern, after a log's path, globs the names ReplaceLogAfter
// and CreateLogAfter stage that log under.
const LogTempPattern = ".*.tmp"

// ReplaceLogAfter puts an empty item log at path, in place of any log
// there, so its first item gets seq+1. Path holds either the earlier log
// or the new one with its continuation record written and synced, never
// neither.
func ReplaceLogAfter(path string, seq int64) error {
	return placeLogAfter(path, seq, os.Rename)
}

// CreateLogAfter creates an empty item log at path so its first item gets
// seq+1. It fails with fs.ErrExist when path already holds a log.
func CreateLogAfter(path string, seq int64) error {
	return placeLogAfter(path, seq, publishNew)
}

func placeLogAfter(path string, seq int64, place func(staged, path string) error) error {
	if seq < 0 {
		return fmt.Errorf("acphost: start item log after seq %d: negative", seq)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("acphost: create item log directory: %w", err)
	}
	line, err := json.Marshal(logRecord{Continues: &logContinues{Seq: seq}})
	if err != nil {
		return fmt.Errorf("acphost: encode the continuation record: %w", err)
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+LogTempPattern)
	if err != nil {
		return fmt.Errorf("acphost: start item log: %w", err)
	}
	tmp := f.Name()
	_, err = f.Write(append(line, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = place(tmp, path)
	}
	// A staged name left after a failure, or a second name after a link,
	// goes before the log is used.
	if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		err = errors.Join(err, rmErr)
	}
	if err != nil {
		return fmt.Errorf("acphost: start item log: %w", err)
	}
	if err = syncDir(dir); err != nil {
		return fmt.Errorf("acphost: start item log: %w", err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
