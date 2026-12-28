package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// host list prints the hosts from the database and says the link is not
// known there; host remove removes one as the machine administrator, once.
func TestHostListAndRemoveCommands(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	list := func() string {
		var out bytes.Buffer
		if lerr := listHosts(ctx, &out, db); lerr != nil {
			t.Fatal(lerr)
		}
		return out.String()
	}
	if got := list(); got != "No machine has joined this server.\n" {
		t.Fatalf("host list with no host = %q", got)
	}

	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 5, ""); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}
	if err = db.JoinHost(ctx, "hash", h, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Nobody can type such a name. A machine with none is named by its own
	// hostname, which may hold anything.
	if err = db.SetHostHello(ctx, h.ID, "box\x1b[2J", "v1.0.0", 1, "192.0.2.7:4022"); err != nil {
		t.Fatal(err)
	}
	got := list()
	for _, want := range []string{string(h.ID), `"box\x1b[2J"`, "not turned on yet", ssh.FingerprintSHA256(signer.PublicKey()), "never",
		"unknown from the console"} {
		if !strings.Contains(got, want) {
			t.Errorf("host list = %q, want %q in it", got, want)
		}
	}

	var out bytes.Buffer
	if err = removeHost(ctx, &out, db, h.ID, time.Now()); err != nil || !strings.Contains(out.String(), "Removed machine "+string(h.ID)+` ("box\x1b[2J")`) {
		t.Fatalf("host remove = %q, %v", out.String(), err)
	}
	if got := list(); got != "No machine has joined this server.\n" {
		t.Fatalf("host list after remove = %q", got)
	}
	if err = removeHost(ctx, &out, db, h.ID, time.Now()); err == nil || !strings.Contains(err.Error(), "was removed at") {
		t.Fatalf("second host remove = %v", err)
	}
	if err = removeHost(ctx, &out, db, "host-none", time.Now()); err == nil || !strings.Contains(err.Error(), "no machine host-none") {
		t.Fatalf("host remove of no host = %v", err)
	}
	if _, err = db.GetHostByPublicKey(ctx, h.PublicKey); err != nil {
		t.Fatalf("a removed host keeps its row: %v", err)
	}
}

// The commands open the database under --data-dir, take no stray
// argument, and never migrate a database older than the binary.
func TestHostCommandsArguments(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	config := filepath.Join(dir, "server.conf")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(server.StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = hostList([]string{"--config", config, "--data-dir", dir}); err != nil {
		t.Fatalf("host list: %v", err)
	}
	if err = hostList([]string{"--config", config, "--data-dir", dir, "extra"}); err == nil || err.Error() != hostListUsage {
		t.Fatalf("host list extra = %v", err)
	}
	if err = os.WriteFile(config, []byte("durable-commits = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, durable, err := hostStorePath("host remove", []string{"--config", config, "--data-dir", dir}, hostRemoveUsage)
	if err != nil || path != server.StorePath(dir) || !durable {
		t.Fatalf("host remove database %q, durable %t, err %v", path, durable, err)
	}
	if err = hostRemove(nil); err == nil || err.Error() != hostRemoveUsage {
		t.Fatalf("host remove without an id = %v", err)
	}
	if err = hostRemove([]string{"host-none", "--config", config, "--data-dir", dir}); err == nil || !strings.Contains(err.Error(), "no machine host-none") {
		t.Fatalf("host remove of no host = %v", err)
	}

	old := t.TempDir()
	raw, err := sql.Open("sqlite", server.StorePath(old))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err = raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY); INSERT INTO schema_migrations VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	for _, run := range []func([]string) error{hostList, func(a []string) error { return hostRemove(append([]string{"host-none"}, a...)) }} {
		if err = run([]string{"--config", config, "--data-dir", old}); err == nil || !strings.Contains(err.Error(), "update the server first") {
			t.Fatalf("host command on an older database = %v", err)
		}
	}
	var tables int
	if err = raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'hosts'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("the older database was migrated: %d hosts tables, %v", tables, err)
	}
}
