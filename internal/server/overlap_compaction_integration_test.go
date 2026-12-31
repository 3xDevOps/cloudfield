//go:build integration

package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A server that starts on a database holding run.overlap events from before
// file counts, each listing every shared path, rewrites them as summaries by
// itself: nobody runs a command, and the start does not wait for it.
func TestServerCompactsStoredOverlapEventsAfterItStarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const stored, filesPerPeer = 60, 400
	seedOldOverlapEvents(t, ctx, StorePath(dataDir), stored, filesPerPeer)

	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(StorePath(dataDir))+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	largest := func() int {
		t.Helper()
		var n int
		if scanErr := raw.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(octet_length(payload)), 0) FROM events WHERE type = 'run.overlap'`).Scan(&n); scanErr != nil {
			t.Fatalf("read the largest stored overlap event: %v", scanErr)
		}
		return n
	}
	before := largest()
	if before < 20_000 {
		t.Fatalf("largest seeded overlap event is %d bytes, want one listing every path", before)
	}

	rt, _, verifyNoLeaks := pickRuntime(t)
	defer verifyNoLeaks(t)
	srv, err := New(ctx, Config{DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	runDone := make(chan error, 1)
	runCtx, stop := context.WithCancel(ctx)
	go func() { runDone <- srv.Run(runCtx) }()
	defer func() {
		stop()
		if runDoneErr := <-runDone; runDoneErr != nil {
			t.Errorf("server.Run: %v", runDoneErr)
		}
	}()
	select {
	case <-srv.Recovered():
	case <-ctx.Done():
		t.Fatal("the server never finished starting")
	}

	const bound = 4096
	deadline := time.Now().Add(30 * time.Second)
	for largest() > bound {
		if time.Now().After(deadline) {
			t.Fatalf("30s after the server started, the largest stored run.overlap event is still %d bytes (%d when it started), want at most %d",
				largest(), before, bound)
		}
		time.Sleep(100 * time.Millisecond)
	}
	got, err := srv.log.Read(ctx, events.Filter{Types: []events.Type{events.TypeRunOverlap}}, 0, 0, stored+1)
	if err != nil {
		t.Fatalf("read the overlap events: %v", err)
	}
	if len(got) != stored {
		t.Fatalf("read %d overlap events, want %d", len(got), stored)
	}
	for _, e := range got {
		p := e.Payload.(events.OverlapPayload)
		if p.FileCount != filesPerPeer || len(p.With) != 2 || p.With[0].FileCount != filesPerPeer || len(p.With[0].Files) != events.OverlapSampleFiles {
			t.Fatalf("event %d reads as %+v, want %d files with both peers and %d paths each", e.Seq, p, filesPerPeer, events.OverlapSampleFiles)
		}
	}
}

// seedOldOverlapEvents appends n run.overlap events as a server from before
// file counts stored them: a payload without counts encodes to those bytes.
func seedOldOverlapEvents(t *testing.T, ctx context.Context, path string, n, filesPerPeer int) {
	t.Helper()
	db, err := storetest.Open(path)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	log, err := events.OpenSQLiteLog(path)
	if err != nil {
		t.Fatalf("open the event log: %v", err)
	}
	files := make([]string, filesPerPeer)
	for i := range files {
		files[i] = fmt.Sprintf("internal/billing/export/handler_%04d.go", i)
	}
	payload := events.OverlapPayload{With: []events.OverlapPeer{{RunID: "run-peer-a", Files: files}, {RunID: "run-peer-b", Files: files}}}
	for seq := 1; seq <= n; seq++ {
		if err := log.Append(ctx, events.Event{
			ID: fmt.Sprintf("evt-old-%d", seq), Seq: uint64(seq), Time: time.Unix(int64(seq), 0).UTC(),
			WorkspaceID: "ws-old", RunID: domain.RunID(fmt.Sprintf("run-%d", seq%5)), Type: events.TypeRunOverlap, Payload: payload,
		}); err != nil {
			t.Fatalf("append old overlap event %d: %v", seq, err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatalf("close the event log: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close the store: %v", err)
	}
}
