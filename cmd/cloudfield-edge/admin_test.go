package main

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
	"github.com/3xDevOps/cloudfield/internal/provision"
	"github.com/3xDevOps/cloudfield/internal/provision/provisiontest"
)

const testServer = "aaaaaaaaaaaaaaaaaaaaaaaaaa"

// run runs one operator command against dir and returns what it printed.
func run(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := servers
	if args[0] == "accounts" {
		cmd = accounts
	}
	err := cmd(append([]string{args[1], "--data", dir}, args[2:]...), envOf(nil), &out)
	return out.String(), err
}

func TestOperatorCommands(t *testing.T) {
	dir := t.TempDir()
	s, err := edgestore.Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "42", Login: "octo"}
	if _, err = s.SignIn(ctx, owner, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordClaim(ctx, testServer, "workstation", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(owner), edgestore.Enrollment{RelayOrigin: "https://relay.example.test", AgentVersion: "v1.0.0", At: time.Now()}, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, dir, "servers", "list")
	if err != nil || !strings.Contains(out, testServer+"  claimed  workstation  github:42  octo") {
		t.Fatalf("servers list:\n%s%v", out, err)
	}
	if _, err = run(t, dir, "servers", "block", testServer); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, dir, "servers", "list")
	if err != nil || !strings.Contains(out, testServer+"  blocked  -") {
		t.Fatalf("servers list after block:\n%s%v", out, err)
	}
	if _, err = run(t, dir, "servers", "remove", testServer); err == nil || !strings.Contains(err.Error(), "is not claimed") {
		t.Fatalf("remove of a blocked server: %v", err)
	}
	if _, err = run(t, dir, "servers", "unblock", testServer); err != nil {
		t.Fatal(err)
	}
	if _, err = run(t, dir, "servers", "unblock", testServer); err == nil || !strings.Contains(err.Error(), "is not blocked") {
		t.Fatalf("second unblock: %v", err)
	}

	s, err = edgestore.Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RecordClaim(ctx, testServer, "workstation", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(owner), edgestore.Enrollment{RelayOrigin: "https://relay.example.test", AgentVersion: "v1.0.0", At: time.Now()}, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = run(t, dir, "accounts", "block", "github:42"); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, dir, "accounts", "list")
	if err != nil || !strings.Contains(out, "github:42  blocked  octo") {
		t.Fatalf("accounts list:\n%s%v", out, err)
	}
	out, err = run(t, dir, "accounts", "delete", "github:42")
	if err != nil || !strings.Contains(out, "deleted account github:42 (octo): 0 devices; ownerless now: ["+testServer+"]") {
		t.Fatalf("accounts delete:\n%s%v", out, err)
	}
	out, err = run(t, dir, "servers", "list")
	if err != nil || !strings.Contains(out, testServer+"  ownerless  workstation  -") {
		t.Fatalf("servers list after the owner's deletion:\n%s%v", out, err)
	}
	if _, err := run(t, dir, "accounts", "delete", "github:42"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := run(t, dir, "accounts", "unblock", "github:42"); err != nil {
		t.Fatalf("unblock of a deleted account: %v", err)
	}

	for _, bad := range [][]string{
		{"servers", "block", "not-an-id"},
		{"accounts", "block", "42"},
		{"accounts", "block", "gitlab:42"},
		{"accounts", "block", "google:g-1"},
		{"accounts", "delete", "google"},
	} {
		if _, err := run(t, dir, bad...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// servers list shows since when a server signs its control messages, and
// servers accept-unsigned clears that record.
func TestAcceptUnsigned(t *testing.T) {
	dir := t.TempDir()
	s, err := edgestore.Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "42", Login: "octo"}
	if _, err = s.SignIn(ctx, owner, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordClaim(ctx, testServer, "workstation", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(owner), edgestore.Enrollment{}, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	if _, err = s.RecordSigning(ctx, testServer, since); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, dir, "servers", "list")
	if err != nil || !strings.Contains(out, "  SIGNS\n") || !strings.Contains(out, "  since 2026-12-05T09:30:00Z\n") {
		t.Fatalf("servers list:\n%s%v", out, err)
	}
	t.Logf("servers list:\n%s", out)
	out, err = run(t, dir, "servers", "accept-unsigned", testServer)
	if err != nil || out != "server "+testServer+": unsigned control messages are accepted from its next connection; it is recorded again once it signs them\n" {
		t.Fatalf("accept-unsigned: %q %v", out, err)
	}
	t.Logf("servers accept-unsigned:\n%s", out)
	if out, err = run(t, dir, "servers", "list"); err != nil || !strings.Contains(out, "  no\n") {
		t.Fatalf("servers list after accept-unsigned:\n%s%v", out, err)
	}
	if _, err = run(t, dir, "servers", "accept-unsigned", testServer); err == nil ||
		err.Error() != "server "+testServer+" is not recorded as signing its control messages at this edge" {
		t.Fatalf("second accept-unsigned: %v", err)
	}
	if _, err = run(t, dir, "servers", "accept-unsigned", "not-an-id"); err == nil {
		t.Fatal("accept-unsigned of a malformed id succeeded")
	}
}

// TestGoogleAccountFromAnEarlierVersion lists and deletes an account a
// build from the v0.5.2-alpha.3 tag created with Google.
func TestGoogleAccountFromAnEarlierVersion(t *testing.T) {
	dir := t.TempDir()
	s, err := edgestore.Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SignIn(context.Background(), edgeproto.Account{Provider: "google", Subject: "g-1", Email: "person@example.test"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, dir, "accounts", "list")
	if err != nil || !strings.Contains(out, "google:g-1  active  -      person@example.test") {
		t.Fatalf("accounts list:\n%s%v", out, err)
	}
	if _, err = run(t, dir, "accounts", "block", "google:g-1"); err == nil ||
		!strings.Contains(err.Error(), `sign-in provider "google" is not supported: Cloudfield signs in with GitHub only`) {
		t.Fatalf("block: %v", err)
	}
	out, err = run(t, dir, "accounts", "delete", "google:g-1")
	if err != nil || !strings.Contains(out, "deleted account google:g-1 (person@example.test): 0 devices") ||
		!strings.Contains(out, "sent the deletion when each next enrolls: []") {
		t.Fatalf("accounts delete:\n%s%v", out, err)
	}
	if out, err = run(t, dir, "accounts", "list"); err != nil || strings.Contains(out, "google") {
		t.Fatalf("accounts list after delete:\n%s%v", out, err)
	}
}

// TestOperatorCommandsOnlyRemoveAndBlock lists every cloudfield-edge command.
// An operator command may list, remove or block; unblock only lifts the
// operator's own block, and accept-unsigned the edge's refusal of a
// server's unsigned control messages. None may grant: approve a device, record an
// owner, or admit an account to a server. The edge is not a recovery path
// (docs/plans/2026-09-28-edge-access-policies.md, rule 10). A command
// added here needs that review. Both provisioning commands require a signed
// order, and the server admits that owner only with an owner
// statement that names the same server id and account
// (TestProvisionedOwner in internal/edge/edgetest).
func TestOperatorCommandsOnlyRemoveAndBlock(t *testing.T) {
	for _, tt := range []struct {
		group string
		got   []string
		want  []string
	}{
		{"cloudfield-edge", slices.Collect(maps.Keys(commands)), []string{"accounts", "backup", "healthcheck", "relay", "relays", "release-check", "restore", "retiring", "reviewer", "schema", "serve", "servers", "version"}},
		{"cloudfield-edge servers", slices.Collect(maps.Keys(serverCommands)), []string{"accept-unsigned", "block", "list", "provision", "remove", "unblock"}},
		{"cloudfield-edge servers with receipts", slices.Collect(maps.Keys(receiptCommands)), []string{"provision-check", "provision-install", "provision-read"}},
		{"cloudfield-edge accounts", slices.Collect(maps.Keys(accountCommands)), []string{"block", "delete", "list", "unblock"}},
	} {
		slices.Sort(tt.got)
		if !slices.Equal(tt.got, tt.want) {
			t.Errorf("%s commands are %v, reviewed %v", tt.group, tt.got, tt.want)
		}
	}
}

func TestOperatorCommandsNeedAnEdgeDatabase(t *testing.T) {
	dir := t.TempDir()
	if _, err := run(t, dir, "servers", "list"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("list without a database: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "edge.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a database was created: %v", err)
	}
}

// servers provision records the server and the owner a signed order
// names, only under the operator anchor the edge is given, and never
// replaces a record.
func TestProvisionServer(t *testing.T) {
	dir := t.TempDir()
	s, err := edgestore.Open(filepath.Join(dir, "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	octo := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "42", Login: "octo"}
	mona := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "43", Login: "mona"}
	for _, a := range []edgeproto.Account{octo, mona} {
		if _, err = s.SignIn(ctx, a, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	iss := provisiontest.New(t)
	anchor := provisiontest.Key(iss.Root)
	order := func(serverID string, owner edgeproto.Account, issued time.Time) string {
		path := filepath.Join(t.TempDir(), "order.json")
		provisiontest.Write(t, path, iss.File(t, serverID, owner, issued))
		return path
	}
	provisionAs := func(key, path string) (string, error) {
		return run(t, dir, "servers", "provision", "--anchor", key, path)
	}
	now := time.Now()
	first := order(testServer, octo, now)

	if _, err = run(t, dir, "servers", "provision", first); err == nil || !strings.Contains(err.Error(), "is off: this edge has no operator anchor; set CLOUDFIELD_EDGE_OPERATOR_ANCHOR") {
		t.Fatalf("provision on an edge without an anchor: %v", err)
	}
	if _, err = provisionAs(provisiontest.Key(provisiontest.New(t).Root), first); !errors.Is(err, provision.ErrSignature) {
		t.Fatalf("order signed under another anchor: %v", err)
	}
	if _, err = provisionAs(anchor, order(testServer, octo, now.Add(-provision.OwnerStatementTTL-time.Minute))); !errors.Is(err, provision.ErrExpired) {
		t.Fatalf("order past its life: %v", err)
	}
	stranger := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "99"}
	if _, err = provisionAs(anchor, order(testServer, stranger, now)); err == nil || !strings.Contains(err.Error(), "account github:99 has never signed in at this edge") {
		t.Fatalf("order for an account the edge does not hold: %v", err)
	}
	if out, lerr := run(t, dir, "servers", "list"); lerr != nil || strings.Contains(out, testServer) {
		t.Fatalf("a refused order left a record:\n%s%v", out, lerr)
	}

	for range 2 {
		out, perr := provisionAs(anchor, first)
		if perr != nil || !strings.Contains(out, "server "+testServer+" is recorded as claimed by github:42") {
			t.Fatalf("provision, and the same order again:\n%s%v", out, perr)
		}
	}
	if out, lerr := run(t, dir, "servers", "list"); lerr != nil || !strings.Contains(out, testServer+"  claimed  -     github:42  octo") {
		t.Fatalf("servers list after provision:\n%s%v", out, lerr)
	}
	if _, err = provisionAs(anchor, order(testServer, mona, now)); err == nil || !strings.Contains(err.Error(), "already has a record at this edge") {
		t.Fatalf("order that changes the owner: %v", err)
	}
	if out, lerr := run(t, dir, "servers", "list"); lerr != nil || !strings.Contains(out, "github:42  octo") {
		t.Fatalf("servers list after a refused owner change:\n%s%v", out, lerr)
	}

	const blocked = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err = run(t, dir, "servers", "block", blocked); err != nil {
		t.Fatal(err)
	}
	if _, err = provisionAs(anchor, order(blocked, octo, now)); err == nil || !strings.Contains(err.Error(), "is blocked at this edge") {
		t.Fatalf("order for a blocked server: %v", err)
	}
}
