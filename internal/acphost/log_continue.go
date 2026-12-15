package acphost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// logContinues is the first record of a log that follows earlier history
// kept elsewhere: the log's items start after Seq, and no item at or below
// it is missing from this log's history.
type logContinues struct {
	Seq int64 `json:"seq"`
}

// CreateLogAfter creates the item log at path, which must not exist, so its
// first item gets seq+1.
func CreateLogAfter(path string, seq int64) (*Log, error) {
	if seq < 0 {
		return nil, fmt.Errorf("acphost: create item log after seq %d: negative", seq)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("acphost: create item log directory: %w", err)
	}
	line, err := json.Marshal(logRecord{Continues: &logContinues{Seq: seq}})
	if err != nil {
		return nil, fmt.Errorf("acphost: encode the continuation record: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("acphost: create item log: %w", err)
	}
	_, err = f.Write(append(line, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, errors.Join(fmt.Errorf("acphost: write the continuation record: %w", err), os.Remove(path))
	}
	return OpenLog(path)
}

// Closed is the item as a closed conversation keeps it: a tool call keeps
// its name, title, status and locations, and no result body.
func (it Item) Closed() Item {
	if it.Raw != nil {
		it.Raw, it.Truncated = nil, true
	}
	if it.ToolCall == nil {
		return it
	}
	tc := *it.ToolCall
	if tc.Output != "" || tc.Content != nil || tc.Diffs != nil || tc.RawInput != nil || tc.RawOutput != nil {
		it.Truncated = true
	}
	tc.Output, tc.Content, tc.Diffs, tc.RawInput, tc.RawOutput = "", nil, nil, nil, nil
	it.ToolCall = &tc
	return it
}
