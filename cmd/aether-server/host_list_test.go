package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// host list prints the hosts from the database and says the link is not
// known there; host remove removes one as the machine administrator, once.
func TestHostListAndRemoveCommands(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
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
	if got := list(); got != "No host has joined this server.\n" {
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
	if err = db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 5); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{Name: "box", PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}
	if err = db.JoinHost(ctx, "hash", h, time.Now()); err != nil {
		t.Fatal(err)
	}
	got := list()
	for _, want := range []string{string(h.ID), "box", "joined", ssh.FingerprintSHA256(signer.PublicKey()), "never",
		"unknown from the console"} {
		if !strings.Contains(got, want) {
			t.Errorf("host list = %q, want %q in it", got, want)
		}
	}

	var out bytes.Buffer
	if err = removeHost(ctx, &out, db, h.ID, time.Now()); err != nil || !strings.Contains(out.String(), "Removed host "+string(h.ID)+" (box)") {
		t.Fatalf("host remove = %q, %v", out.String(), err)
	}
	if got := list(); got != "No host has joined this server.\n" {
		t.Fatalf("host list after remove = %q", got)
	}
	if err = removeHost(ctx, &out, db, h.ID, time.Now()); err == nil || !strings.Contains(err.Error(), "was removed at") {
		t.Fatalf("second host remove = %v", err)
	}
	if err = removeHost(ctx, &out, db, "host-none", time.Now()); err == nil || !strings.Contains(err.Error(), "no host host-none") {
		t.Fatalf("host remove of no host = %v", err)
	}
	if _, err = db.GetHostByPublicKey(ctx, h.PublicKey); err != nil {
		t.Fatalf("a removed host keeps its row: %v", err)
	}
}

// The commands open the database under --data-dir and take no stray
// argument.
func TestHostCommandsArguments(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	config := filepath.Join(dir, "server.conf")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hostList([]string{"--config", config, "--data-dir", dir}); err != nil {
		t.Fatalf("host list: %v", err)
	}
	if err := hostList([]string{"--config", config, "--data-dir", dir, "extra"}); err == nil || err.Error() != hostListUsage {
		t.Fatalf("host list extra = %v", err)
	}
	if err := hostRemove(nil); err == nil || err.Error() != hostRemoveUsage {
		t.Fatalf("host remove without an id = %v", err)
	}
	if err := hostRemove([]string{"host-none", "--config", config, "--data-dir", dir}); err == nil || !strings.Contains(err.Error(), "no host host-none") {
		t.Fatalf("host remove of no host = %v", err)
	}
}
