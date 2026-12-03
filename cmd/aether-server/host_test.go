package main

import (
	"bytes"
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// host join-code writes a code the server accepts, and refuses to run
// against a database older than the binary rather than migrate it.
func TestHostJoinCodeCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now()
	if err := hostJoinCode(ctx, &bytes.Buffer{}, dir, "server.example:2222", now); err == nil || !strings.Contains(err.Error(), "no Cloudfield server database") {
		t.Fatalf("join-code without a database = %v", err)
	}
	path := server.StorePath(dir)
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`DELETE FROM schema_migrations WHERE version = ?`, store.SchemaVersion()); err != nil {
		t.Fatal(err)
	}
	err = hostJoinCode(ctx, &bytes.Buffer{}, dir, "server.example:2222", now)
	if err == nil || !strings.Contains(err.Error(), "update the server first") {
		t.Fatalf("join-code on an older database = %v", err)
	}
	if v, verr := store.ReadSchemaVersion(path); verr != nil || v != store.SchemaVersion()-1 {
		t.Fatalf("schema after a refused join-code = %d, %v; want it left at %d", v, verr, store.SchemaVersion()-1)
	}
	if _, err = raw.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, unixepoch())`, store.SchemaVersion()); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	for _, bad := range []string{"server.example", ":2222", "server.example:", "server.example:65536", "server.example:ssh"} {
		if err = hostJoinCode(ctx, &bytes.Buffer{}, dir, bad, now); err == nil || !strings.Contains(err.Error(), "want the host:port") {
			t.Fatalf("address %q = %v", bad, err)
		}
	}
	var out bytes.Buffer
	if err = hostJoinCode(ctx, &out, dir, "server.example:2222", now); err != nil {
		t.Fatal(err)
	}
	id, err := serverID(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`join code: (\S+)`).FindStringSubmatch(out.String())
	if m == nil || !strings.HasPrefix(m[1], id+"-") || !strings.Contains(out.String(), "server.example:2222, server id "+id) {
		t.Fatalf("output:\n%s", out.String())
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // test
	h := &domain.Host{Name: "box", PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"}
	if err := db.JoinHost(ctx, hostproto.HashJoinCode(m[1]), h, now); err != nil {
		t.Fatalf("join with the printed code: %v", err)
	}
}
