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
// first item gets seq+1. The log appears at path only with its
// continuation record written and synced.
func CreateLogAfter(path string, seq int64) (*Log, error) {
	if seq < 0 {
		return nil, fmt.Errorf("acphost: create item log after seq %d: negative", seq)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("acphost: create item log directory: %w", err)
	}
	line, err := json.Marshal(logRecord{Continues: &logContinues{Seq: seq}})
	if err != nil {
		return nil, fmt.Errorf("acphost: encode the continuation record: %w", err)
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+LogTempPattern)
	if err != nil {
		return nil, fmt.Errorf("acphost: create item log: %w", err)
	}
	tmp := f.Name()
	_, err = f.Write(append(line, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Link(tmp, path)
	}
	// The temporary name goes before the log is used, so no second name
	// for it outlives this call.
	if err = errors.Join(err, os.Remove(tmp)); err != nil {
		return nil, fmt.Errorf("acphost: create item log: %w", err)
	}
	if err = SyncDir(dir); err != nil {
		return nil, fmt.Errorf("acphost: create item log: %w", err)
	}
	return OpenLog(path)
}

// LogTempPattern, after a log's path, globs the names CreateLogAfter
// stages that log under.
const LogTempPattern = ".*.tmp"

// SyncDir syncs directory dir, so a file created or renamed in it stays.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Closed is the item as a closed conversation keeps it: a tool call keeps
// its name, title, status and locations, and a workflow it started its
// phases and each agent's label and state; no prompt, result or log. An
// action's notice keeps its method, target, summary and outcome, without
// the description or error a call's result wrote.
func (it Item) Closed() Item {
	if it.Raw != nil {
		it.Raw, it.Truncated = nil, true
	}
	if it.Notice != nil && it.Notice.Action != nil {
		n, a := *it.Notice, *it.Notice.Action
		if n.Description != "" || a.Error != "" {
			it.Truncated = true
		}
		n.Description, a.Error = "", ""
		n.Action = &a
		it.Notice = &n
	}
	if it.ToolCall == nil {
		return it
	}
	tc := *it.ToolCall
	if tc.Output != "" || tc.Content != nil || tc.Diffs != nil || tc.RawInput != nil || tc.RawOutput != nil {
		it.Truncated = true
	}
	if tc.Task != nil && tc.Task.Workflow != nil {
		tc.Task, it.Truncated = tc.Task.brief(), true
	}
	tc.Output, tc.Content, tc.Diffs, tc.RawInput, tc.RawOutput = "", nil, nil, nil, nil
	it.ToolCall = &tc
	return it
}
