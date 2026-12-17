package server

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A server that starts no one-off removes their logs past 30 days at a
// later tick of its sweep, and keeps a newer one.
func TestTheSweepRemovesOldOneOffLogs(t *testing.T) {
	data := t.TempDir()
	s, err := New(t.Context(), Config{DataDir: data, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	dir := filepath.Join(data, "assistant", "mem-ada", "one-offs")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	old, recent := filepath.Join(dir, "wake-wb-1.items.jsonl"), filepath.Join(dir, "wake-wb-2.items.jsonl")
	for path, at := range map[string]time.Time{old: start, recent: start.Add(25 * 24 * time.Hour)} {
		if err = os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err = os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	clock := start
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	ctx, cancel := context.WithCancel(t.Context())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); sweep(ctx, s.db, s.assistant, tick, now) }()
	tick <- start
	if _, err = os.Stat(old); err != nil {
		t.Fatalf("a log of today after a sweep: %v; want kept", err)
	}
	mu.Lock()
	clock = start.Add(31 * 24 * time.Hour)
	mu.Unlock()
	tick <- clock
	tick <- clock
	cancel()
	<-done
	if _, err = os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("a log 31 days old after a sweep: %v; want removed", err)
	}
	if _, err = os.Stat(recent); err != nil {
		t.Fatalf("a log 6 days old after a sweep: %v; want kept", err)
	}
}
