package hostcall

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLastIsTheRunsLastCallAcrossARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	r := openRunner(t, path, done, time.Now())
	if g, s := r.Last("run-a"); g != 0 || s != 0 {
		t.Errorf("last of an unseen run = %d/%d", g, s)
	}
	r.Call(t.Context(), req("op-1", "run-a", 1, 1, "create"))
	r.Call(t.Context(), req("op-2", "run-a", 1, 2, "boot"))
	_ = r.Close()
	r = openRunner(t, path, done, time.Now())
	if g, s := r.Last("run-a"); g != 1 || s != 2 {
		t.Errorf("last after a restart = %d/%d, want 1/2", g, s)
	}
}
