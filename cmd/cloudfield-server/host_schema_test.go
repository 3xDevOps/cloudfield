package main

import (
	"database/sql"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func init() {
	migrationWait = 300 * time.Millisecond
}

// oneBehind returns a store one schema version below this binary's and a
// func that brings it current.
func oneBehind(t *testing.T) (string, func()) {
	t.Helper()
	path := t.TempDir() + "/cloudfield.db"
	db, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err = raw.Exec(`DELETE FROM schema_migrations WHERE version = ?`, store.SchemaVersion()); err != nil {
		t.Fatal(err)
	}
	return path, func() {
		if _, err := raw.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, unixepoch())`, store.SchemaVersion()); err != nil {
			t.Error(err)
		}
	}
}

// Not parallel: it changes the package's migrationWait.
func TestCurrentSchemaWaitsForAStartingServer(t *testing.T) {
	path, finish := oneBehind(t)
	old := migrationWait
	migrationWait = 5 * time.Second
	t.Cleanup(func() { migrationWait = old })

	go func() {
		time.Sleep(300 * time.Millisecond)
		finish()
	}()
	if err := currentSchema(path); err != nil {
		t.Fatalf("currentSchema while the schema catches up = %v", err)
	}
}

func TestCurrentSchemaRefusesAServerThatStaysBehind(t *testing.T) {
	path, _ := oneBehind(t)
	old := migrationWait
	migrationWait = 500 * time.Millisecond
	t.Cleanup(func() { migrationWait = old })

	err := currentSchema(path)
	if err == nil {
		t.Fatal("currentSchema on a schema that stays behind = nil")
	}
	for _, want := range []string{"still starting", "update the server first"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
}
