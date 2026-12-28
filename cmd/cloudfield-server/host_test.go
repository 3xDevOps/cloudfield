package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/testprimary"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// host join-code writes a code the server accepts, and refuses to run
// against a database older than the binary rather than migrate it.
func TestHostJoinCodeCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now()
	if err := hostJoinCode(ctx, &bytes.Buffer{}, dir, "server.example:2222", now, true); err == nil || !strings.Contains(err.Error(), "no Cloudfield server database") {
		t.Fatalf("join-code without a database = %v", err)
	}
	path := server.StorePath(dir)
	db, err := storetest.Open(path)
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
	err = hostJoinCode(ctx, &bytes.Buffer{}, dir, "server.example:2222", now, true)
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
		if err = hostJoinCode(ctx, &bytes.Buffer{}, dir, bad, now, true); err == nil || !strings.Contains(err.Error(), "want the host:port") {
			t.Fatalf("address %q = %v", bad, err)
		}
	}
	var out bytes.Buffer
	if err = hostJoinCode(ctx, &out, dir, "server.example:2222", now, true); err != nil {
		t.Fatal(err)
	}
	id, err := serverID(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`join code: (\S+)`).FindStringSubmatch(out.String())
	if m == nil || !strings.HasPrefix(m[1], id+"-") || !strings.Contains(out.String(), "server.example:2222, server id "+id) ||
		!strings.Contains(out.String(), "sudo cloudfield-server host join server.example:2222") {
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

// host join refuses before it dials: a bad address, a server's data
// directory, a code from stdin without --yes, and a malformed code.
func TestHostJoinRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := t.TempDir()
	if err := os.WriteFile(filepath.Join(server, "cloudfield.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(key))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, dir, addr, stdin string
		yes                    bool
		want                   string
	}{
		{"no port", t.TempDir(), "server.example", code, true, "want the main machine's host:port"},
		{"code as the address", t.TempDir(), code, code, true, "that is the join code"},
		{"server data dir", server, "server.example:2222", code, true, "a Cloudfield server's data directory"},
		{"stdin without --yes", t.TempDir(), "server.example:2222", code, false, "add --yes"},
		{"not a code", t.TempDir(), "server.example:2222", "hello", true, "join code"},
		{"no code", t.TempDir(), "server.example:2222", "", true, "join code"},
	} {
		var out bytes.Buffer
		err := hostJoin(ctx, &out, strings.NewReader(c.stdin), c.dir, c.addr, "", c.yes, true, false)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
}

// A join says whether the machine runs bare VMs for the server from then
// on, and never does unless it was asked to.
func TestHostJoinBareVMs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		bare bool
		want string
	}{
		{"asked", true, "this machine also runs bare VMs for the main machine, for team tlocal"},
		{"not asked", false, ""},
	} {
		p := testprimary.Start(t, "127.0.0.1:0")
		dir := t.TempDir()
		var out bytes.Buffer
		if err := hostJoin(t.Context(), &out, strings.NewReader(p.Code), dir, p.Addr(), "", true, true, c.bare); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if says := strings.Contains(out.String(), "bare VMs"); says != c.bare || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: the join printed %q", c.name, out.String())
		}
		link, err := hostlink.ReadLink(dir)
		if err != nil || link.BareVMs != c.bare || !link.Pinned() {
			t.Errorf("%s: link = %+v, %v", c.name, link, err)
		}
	}
}

// host status says what host serve last saw, and exits 3 unless the link
// is connected and host serve still writes.
func TestHostStatus(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dir := t.TempDir()
	if err := hostStatus(&bytes.Buffer{}, dir, now); !errors.Is(err, errHostNotLinked) || !strings.Contains(err.Error(), "has not joined") {
		t.Fatalf("status before a join = %v", err)
	}
	write := func(name string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "host", name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	for _, c := range []struct {
		name   string
		status *hostlink.Status
		linked bool
		want   string
	}{
		{"no status yet", nil, false, "link: host serve has not run yet"},
		{"connected", &hostlink.Status{State: hostlink.StateConnected, Since: now, UpdatedAt: now, RoundTripMillis: 1.5, Mode: "joined", PrimaryRelease: "v1.0.0"}, true, "round trip 1.5 ms"},
		{"turned off", &hostlink.Status{State: hostlink.StateConnected, Since: now, UpdatedAt: now, Mode: "off"}, true, "host-1, off: no new session starts here"},
		{"refused", &hostlink.Status{State: hostlink.StateRefused, Since: now, UpdatedAt: now, Error: "this machine is not a host of this server"}, false, "link: refused since"},
		{"stale", &hostlink.Status{State: hostlink.StateConnected, Since: now, UpdatedAt: now.Add(-time.Minute)}, false, "host serve is not running"},
	} {
		if c.status != nil {
			write("status.json", c.status)
		}
		var out bytes.Buffer
		err := hostStatus(&out, dir, now)
		if c.linked != (err == nil) || (err != nil && !errors.Is(err, errHostNotLinked)) || !strings.Contains(out.String(), c.want) ||
			!strings.Contains(out.String(), "this machine: host-1") && c.status != nil {
			t.Errorf("%s: %v\n%s", c.name, err, out.String())
		}
	}
}
