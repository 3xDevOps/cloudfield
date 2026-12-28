package edgestore

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

var testNow = time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)

const (
	serverA = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	serverB = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

const (
	testSignin = "https://signin.example.test"
	testRelay  = "https://relay.example.test"
)

func testClock() time.Time { return testNow }

var testEnrollment = Enrollment{RelayOrigin: testRelay, AgentVersion: "v1.0.0", At: testNow}

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() }) //nolint:errcheck // test cleanup
	return s
}

func owner() edgeproto.Account {
	return edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1", Login: "Owner", Email: "owner@example.test"}
}

// addDevice gives account id a device through the device flow.
func addDevice(t *testing.T, s *Store, accountID int64, deviceID, tokenHash string) {
	t.Helper()
	ctx := context.Background()
	auth := DeviceAuth{CodeHash: "code-" + deviceID, UserCodeHash: "user-" + deviceID, Label: "laptop",
		Key: "ssh-ed25519 AAAA", CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour)}
	if err := s.CreateDeviceAuth(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideDeviceAuth(ctx, auth.UserCodeHash, accountID, true, testNow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemDeviceAuth(ctx, auth.CodeHash, Device{ID: deviceID, TokenHash: tokenHash}, true, testNow); err != nil {
		t.Fatal(err)
	}
}

// claim signs a in and records it as the owner of server id.
func claim(t *testing.T, s *Store, id, name string, a edgeproto.Account) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.SignIn(ctx, a, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordClaim(ctx, id, name, edgeproto.PolicyAccount, edgeproto.AccountPrincipal(a), testEnrollment, testNow, false); err != nil {
		t.Fatal(err)
	}
}

func TestRecordClaim(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	o := edgeproto.AccountPrincipal(owner())
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, o, testEnrollment, testNow, false); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("claim naming an account the edge does not hold: %v", err)
	}
	if _, err := s.SignIn(ctx, owner(), testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.BlockServer(ctx, serverA, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, o, testEnrollment, testNow, false); !errors.Is(err, ErrServerBlocked) {
		t.Fatalf("claim of a blocked server: %v", err)
	}
	if _, err := s.Server(ctx, serverA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused claim recorded the server: %v", err)
	}
	if err := s.UnblockServer(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, o, testEnrollment, testNow, false); err != nil {
		t.Fatal(err)
	}
	srv, err := s.Server(ctx, serverA)
	if err != nil || srv.Owner == nil || srv.Owner.Subject != "1" || !edgeproto.ValidAccountID(srv.Owner.ID) ||
		srv.Name != "alpha" || srv.Kind != edgeproto.ServerSelfHosted || srv.AccessPolicy != edgeproto.PolicyAccount {
		t.Fatalf("claimed server %+v, %v", srv, err)
	}

	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "other"}
	if _, err = s.SignIn(ctx, other, testNow); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(other), testEnrollment, testNow, false); !errors.Is(err, ErrHasOwner) {
		t.Fatalf("second claim of an owned server: %v", err)
	}
	if err = s.DropOwner(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if owned, oerr := s.ServerOwned(ctx, serverA); oerr != nil || owned {
		t.Fatalf("ownerless server owned = %v, %v", owned, oerr)
	}
	if err = s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyApprovedDevices, edgeproto.AccountPrincipal(other), testEnrollment, testNow, false); err != nil {
		t.Fatalf("claim of an ownerless server: %v", err)
	}
	if srv, err = s.Server(ctx, serverA); err != nil || srv.Owner.Subject != "2" || srv.AccessPolicy != edgeproto.PolicyApprovedDevices {
		t.Fatalf("reclaimed server %+v, %v", srv, err)
	}

	stranger := edgeproto.Principal{Type: edgeproto.PrincipalAccount, Provider: edgeproto.ProviderGitHub, Subject: "404"}
	if err = s.TransferOwner(ctx, serverA, stranger); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("transfer to an account the edge does not hold: %v", err)
	}
	if err = s.TransferOwner(ctx, serverB, o); !errors.Is(err, ErrNotFound) {
		t.Fatalf("transfer of an unclaimed server: %v", err)
	}
	if err = s.BlockAccount(ctx, o.Provider, o.Subject, testNow); err != nil {
		t.Fatal(err)
	}
	if err = s.TransferOwner(ctx, serverA, o); !errors.Is(err, ErrAccountBlocked) {
		t.Fatalf("transfer to a blocked account: %v", err)
	}
	if err = s.UnblockAccount(ctx, o.Provider, o.Subject); err != nil {
		t.Fatal(err)
	}
	if err = s.TransferOwner(ctx, serverA, o); err != nil {
		t.Fatal(err)
	}
	if srv, err = s.Server(ctx, serverA); err != nil || srv.Owner.Subject != "1" {
		t.Fatalf("transferred server %+v, %v", srv, err)
	}
	if err = s.DropOwner(ctx, serverB); !errors.Is(err, ErrNotFound) {
		t.Fatalf("drop owner of an unclaimed server: %v", err)
	}
}

// A claim reported again, its answer lost, is a success that writes
// nothing; a claim by another account still finds the server owned.
func TestRecordClaimRepeated(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	later := Enrollment{RelayOrigin: "https://relay2.example.test", AgentVersion: "v2.0.0", At: testNow.Add(time.Hour)}
	if err := s.RecordClaim(ctx, serverA, "renamed", edgeproto.PolicyApprovedDevices, edgeproto.AccountPrincipal(owner()), later, testNow.Add(time.Hour), false); err != nil {
		t.Fatalf("repeated claim by the owner: %v", err)
	}
	if srv, err := s.Server(ctx, serverA); err != nil || srv.Owner == nil || srv.Owner.Subject != "1" ||
		srv.Name != "alpha" || srv.AccessPolicy != edgeproto.PolicyAccount {
		t.Fatalf("server after a repeated claim %+v, %v; want it as first claimed", srv, err)
	}
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "other"}
	if _, err := s.SignIn(ctx, other, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(other), testEnrollment, testNow, false); !errors.Is(err, ErrHasOwner) {
		t.Fatalf("claim by another account of an owned server: %v", err)
	}
}

func TestOwnedBy(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "other"}
	if _, err := s.SignIn(ctx, other, testNow); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		server string
		owner  edgeproto.Account
		want   bool
	}{
		{serverA, owner(), true},
		{serverA, other, false},
		{serverB, owner(), false},
	} {
		if got, err := s.OwnedBy(ctx, c.server, edgeproto.AccountPrincipal(c.owner)); err != nil || got != c.want {
			t.Errorf("OwnedBy(%s, %s) = %v, %v; want %v", c.server, c.owner.Subject, got, err, c.want)
		}
	}
}

func TestAccountIDIsAssignedOnce(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	first, err := s.SignIn(ctx, owner(), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSession(ctx, "session-1", "hash-1", first, testSignin, testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	renamed := owner()
	renamed.Login, renamed.Email = "renamed", "new@example.test"
	if _, err = s.SignIn(ctx, renamed, testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	sess, err := s.UseSession(ctx, "hash-1", testSignin, testNow, testNow.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !edgeproto.ValidAccountID(sess.Account.ID) || sess.Account.Login != "renamed" {
		t.Fatalf("account %+v", sess.Account)
	}
	id := sess.Account.ID
	if _, err = s.DeleteAccount(ctx, renamed.Provider, renamed.Subject, testClock); err != nil {
		t.Fatal(err)
	}
	again, err := s.SignIn(ctx, renamed, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSession(ctx, "session-2", "hash-2", again, testSignin, testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sess, err = s.UseSession(ctx, "hash-2", testSignin, testNow, testNow.Add(time.Hour)); err != nil || sess.Account.ID == id {
		t.Fatalf("a deleted account signing in again kept its id %s: %+v, %v", id, sess.Account, err)
	}
}

func TestBlockServer(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	claim(t, s, serverB, "beta", owner())
	if err := s.BlockServer(ctx, serverA, testNow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Server(ctx, serverA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blocked server still claimed: %v", err)
	}
	if blocked, err := s.ServerBlocked(ctx, serverA); err != nil || !blocked {
		t.Fatalf("ServerBlocked = %v, %v", blocked, err)
	}
	rows, err := s.ListServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != serverB || rows[0].ClaimedAt.IsZero() || rows[0].Owner.Subject != "1" ||
		rows[1].ID != serverA || rows[1].BlockedAt.IsZero() || rows[1].Name != "" {
		t.Fatalf("servers %+v", rows)
	}
	if err := s.UnblockServer(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if err := s.UnblockServer(ctx, serverA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unblock of a server that is not blocked: %v", err)
	}
}

func TestBlockAccount(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a := owner()
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSession(ctx, "session-1", "session-hash", id, testSignin, testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	addDevice(t, s, id, "device-1", "token-hash")
	stranger := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002"}

	for _, b := range []edgeproto.Account{a, stranger} {
		if err = s.BlockAccount(ctx, b.Provider, b.Subject, testNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.UseSession(ctx, "session-hash", testSignin, testNow, testNow.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("session of a blocked account: %v", err)
	}
	if _, err = s.UseDevice(ctx, "token-hash", testSignin, testNow); !errors.Is(err, ErrNotFound) {
		t.Errorf("device token of a blocked account: %v", err)
	}
	for _, b := range []edgeproto.Account{a, stranger} {
		if _, err = s.SignIn(ctx, b, testNow); !errors.Is(err, ErrAccountBlocked) {
			t.Errorf("sign-in of blocked %s:%s: %v", b.Provider, b.Subject, err)
		}
	}
	rows, err := s.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Account.Subject != "1" || !rows[0].Blocked || rows[0].Devices != 0 ||
		rows[1].Account != stranger || !rows[1].Blocked || !rows[1].CreatedAt.IsZero() {
		t.Fatalf("accounts %+v", rows)
	}

	if err := s.UnblockAccount(ctx, a.Provider, a.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn(ctx, a, testNow); err != nil {
		t.Fatalf("sign-in after unblock: %v", err)
	}
	if err := s.UnblockAccount(ctx, a.Provider, a.Subject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unblock of an account that is not blocked: %v", err)
	}
}

func TestDeleteAccount(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a := owner()
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateSession(ctx, "session-1", "session-hash", id, testSignin, testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	addDevice(t, s, id, "device-1", "token-hash")
	claim(t, s, serverA, "alpha", a)
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "other"}
	claim(t, s, serverB, "beta", other)
	serverC := "cccccccccccccccccccccccccc"
	claim(t, s, serverC, "gamma", other)
	kept := []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryMember, Provider: "github", Subject: "2", Role: "admin"},
		{Kind: edgeproto.EntryInvitation, Provider: "github", Login: "owner", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
		{Kind: edgeproto.EntryInvitation, Email: "Owner@Example.test", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
	}
	if err = s.ReplaceDirectory(ctx, serverB, append(slices.Clone(kept),
		edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: "github", Subject: "1", Role: "collaborator"})); err != nil {
		t.Fatal(err)
	}
	if err = s.BlockAccount(ctx, a.Provider, a.Subject, testNow); err != nil {
		t.Fatal(err)
	}
	// The relay admitted the account to serverD, whose directory does not
	// name it yet, and to serverB, and the other account to serverC.
	serverD := "dddddddddddddddddddddddddd"
	claim(t, s, serverD, "delta", other)
	for _, id := range []string{serverD, serverB, serverD} {
		if err = s.RecordReach(ctx, id, a); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.RecordReach(ctx, serverC, other); err != nil {
		t.Fatal(err)
	}

	got, err := s.DeleteAccount(ctx, a.Provider, a.Subject, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if got.Account.Login != "Owner" || !slices.Equal(got.Owned, []string{serverA}) ||
		!slices.Equal(got.Member, []string{serverB}) || !slices.Equal(got.Reached, []string{serverB, serverD}) ||
		!slices.Equal(got.Notify, []string{serverA, serverB, serverD}) {
		t.Fatalf("deleted %+v", got)
	}
	var reach int
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM account_reach`).Scan(&reach); err != nil || reach != 1 {
		t.Fatalf("admissions left after the deletion = %d, %v; want the other account's only", reach, err)
	}
	srv, err := s.Server(ctx, serverA)
	if err != nil || srv.Owner != nil {
		t.Errorf("owned server %+v, %v; want it kept, ownerless", srv, err)
	}
	var entries []edgeproto.DirectoryEntry
	rows, err := s.db.Query(`SELECT kind, provider, subject, login, email, role, expires_at FROM directory_entries
		WHERE server_id = ? ORDER BY rowid`, serverB)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var e edgeproto.DirectoryEntry
		var expires int64
		if err = rows.Scan(&e.Kind, &e.Provider, &e.Subject, &e.Login, &e.Email, &e.Role, &expires); err != nil {
			t.Fatal(err)
		}
		if expires != 0 {
			e.ExpiresAt = fromUnix(expires)
		}
		entries = append(entries, e)
	}
	if err = rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(entries, kept) {
		t.Errorf("directory of %s after delete %+v, want %+v", serverB, entries, kept)
	}
	for _, sid := range []string{serverA, serverB, serverD} {
		owed, perr := s.PendingDeletions(ctx, sid)
		if perr != nil || len(owed) != 1 || owed[0] != (edgeproto.AccountDeleted{Provider: a.Provider, Subject: a.Subject}) {
			t.Errorf("owed to %s: %+v, %v", sid, owed, perr)
		}
	}
	if owed, perr := s.PendingDeletions(ctx, serverC); perr != nil || len(owed) != 0 {
		t.Errorf("owed to %s, which never named the account: %+v, %v", serverC, owed, perr)
	}
	var left int
	for _, table := range []string{"web_sessions", "devices", "device_authorizations"} {
		var n int
		if err = s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		left += n
	}
	if left != 0 {
		t.Errorf("%d session or device rows left", left)
	}
	accounts, err := s.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The block outlives the account, so the person cannot sign back in.
	if len(accounts) != 2 || accounts[1].Account.Subject != "1" || !accounts[1].Blocked || accounts[1].Account.Login != "" {
		t.Errorf("accounts after delete %+v", accounts)
	}
	if _, err := s.DeleteAccount(ctx, a.Provider, a.Subject, testClock); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestPendingDeletions(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	// Equal timestamps exercise insertion order, not lexical subject order.
	const count = 1003
	for i := range count {
		if err = oweDeletion(ctx, tx, serverA, "github", strconv.Itoa(i), testNow); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	last := edgeproto.Account{Provider: "github", Subject: strconv.Itoa(count - 1)}
	if err := s.RecordReach(ctx, serverA, last); !errors.Is(err, edgeproto.RefusalBusy) {
		t.Fatalf("relink before delivery: %v", err)
	}
	if err := s.ReplaceDirectory(ctx, serverA, []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: last.Provider, Subject: last.Subject, Role: "viewer"}}); err != nil {
		t.Fatal(err)
	}
	if got := storedSubjects(t, s, serverA); len(got) != 0 {
		t.Fatalf("stored member awaiting a later batch: %v", got)
	}
	for i := 0; i < count; {
		owed, err := s.PendingDeletions(ctx, serverA)
		if err != nil || len(owed) == 0 || len(owed) > deletionBatch {
			t.Fatalf("batch at %d: %d notices, %v", i, len(owed), err)
		}
		for _, d := range owed {
			if d.Provider != "github" || d.Subject != strconv.Itoa(i) {
				t.Fatalf("notice %d: %+v", i, d)
			}
			i++
		}
		// Exercise the durable acknowledgment at the end of each batch;
		// remove the rest together to avoid a thousand fsyncs in this test.
		if _, err := s.db.Exec(`DELETE FROM pending_account_deletions
			WHERE server_id = ? AND CAST(subject AS INTEGER) < ?`, serverA, i-1); err != nil {
			t.Fatal(err)
		}
		if err := s.DeletionApplied(ctx, serverA, owed[len(owed)-1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordReach(ctx, serverA, last); err != nil {
		t.Fatalf("relink after delivery: %v", err)
	}
	if owed, err := s.PendingDeletions(ctx, serverA); err != nil || len(owed) != 0 {
		t.Fatalf("after delivery: %+v, %v", owed, err)
	}
}

func TestServerRetirementForgetsAccountNotices(t *testing.T) {
	for _, how := range []string{"remove", "owner", "block"} {
		t.Run(how, func(t *testing.T) {
			ctx := t.Context()
			s := openStore(t)
			claim(t, s, serverA, "alpha", owner())
			claim(t, s, serverB, "beta", owner())
			gone := edgeproto.Account{Provider: "github", Subject: "7", Login: "gone"}
			if _, err := s.SignIn(ctx, gone, testNow); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{serverA, serverB} {
				for _, a := range []edgeproto.Account{owner(), gone} {
					if err := s.RecordReach(ctx, id, a); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := s.DeleteAccount(ctx, gone.Provider, gone.Subject, testClock); err != nil {
				t.Fatal(err)
			}
			var err error
			switch how {
			case "remove":
				err = s.DeleteServer(ctx, serverA)
			case "owner":
				err = s.DeleteOwnedServer(ctx, serverA, owner())
			case "block":
				err = s.BlockServer(ctx, serverA, testNow)
			}
			if err != nil {
				t.Fatal(err)
			}
			d, err := s.DeleteAccount(ctx, owner().Provider, owner().Subject, testClock)
			if err != nil || !slices.Equal(d.Reached, []string{serverB}) {
				t.Fatalf("reach after retirement: %v, %v", d.Reached, err)
			}
			if owed, err := s.PendingDeletions(ctx, serverA); err != nil || len(owed) != 0 {
				t.Fatalf("retired server still owed %+v, %v", owed, err)
			}
			if owed, err := s.PendingDeletions(ctx, serverB); err != nil || len(owed) != 2 || owed[0].Subject != gone.Subject {
				t.Fatalf("other server owed %+v, %v", owed, err)
			}
		})
	}
}

// TestGoogleAccountFromAnEarlierVersion meets what a build from the
// v0.5.2-alpha.3 tag stored for an account signed in with Google: the operator
// lists and deletes it, and no server is owed a deletion it would refuse,
// however it was recorded.
func TestGoogleAccountFromAnEarlierVersion(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	google := edgeproto.Account{Provider: "google", Subject: "g-1", Email: "person@example.test"}
	if _, err := s.SignIn(ctx, google, testNow); err != nil {
		t.Fatal(err)
	}
	claim(t, s, serverA, "alpha", owner())
	if err := s.RecordReach(ctx, serverA, google); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO pending_account_deletions (server_id, provider, subject, created_at)
		VALUES (?, 'google', '7', ?), (?, 'github', '7', ?)`, serverA, unix(testNow), serverA, unix(testNow)+1); err != nil {
		t.Fatal(err)
	}

	rows, err := s.ListAccounts(ctx)
	if err != nil || len(rows) != 2 || rows[1].Account.Provider != "google" || rows[1].Account.Subject != "g-1" {
		t.Fatalf("accounts %+v, %v", rows, err)
	}
	d, err := s.DeleteAccount(ctx, "google", "g-1", testClock)
	if err != nil || !slices.Equal(d.Reached, []string{serverA}) || len(d.Notify) != 0 {
		t.Fatalf("delete: %+v, %v", d, err)
	}
	owed, err := s.PendingDeletions(ctx, serverA)
	if err != nil || !slices.Equal(owed, []edgeproto.AccountDeleted{{Provider: "github", Subject: "7"}}) {
		t.Fatalf("owed to %s: %+v, %v; want the GitHub deletion only", serverA, owed, err)
	}
	if err = s.DeletionApplied(ctx, serverA, owed[0]); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordReach(ctx, serverA, edgeproto.Account{Provider: "github", Subject: "7"}); err != nil {
		t.Fatalf("legacy Google notice prevented a GitHub relink: %v", err)
	}
	if owed, err = s.PendingDeletions(ctx, serverA); err != nil || len(owed) != 0 {
		t.Fatalf("after acknowledging GitHub, owed %+v, %v", owed, err)
	}
	if rows, err = s.ListAccounts(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("accounts after delete %+v, %v", rows, err)
	}
}

// TestExpiryPrunesUseAnIndex checks the deletes that run before every new
// session and device authorization: unauthenticated requests start the
// latter, so the delete must not scan its table.
func TestExpiryPrunesUseAnIndex(t *testing.T) {
	s := openStore(t)
	for _, table := range []string{"web_sessions", "device_authorizations"} {
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN DELETE FROM `+table+` WHERE expires_at <= ?`, 0)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(plan, "; "); !strings.Contains(got, "USING") || !strings.Contains(got, "INDEX") {
			t.Errorf("expiry delete on %s: plan %q scans the table", table, got)
		}
	}
}

// The record that a server signs its control messages: EnrollServer
// reports it on either path and, until the connection verified, writes
// nothing; the first time stays, AcceptUnsigned clears it, and removing
// the server drops it with the row.
func TestSigningRecord(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	enroll := func(name string, verified bool) time.Time {
		t.Helper()
		claimed, _, since, err := s.EnrollServer(ctx, serverA, name, edgeproto.PolicyAccount, testEnrollment, verified)
		if err != nil || !claimed {
			t.Fatalf("enroll as %s: %v %v", name, claimed, err)
		}
		return since
	}
	signs := func(name string) time.Time {
		t.Helper()
		return enroll(name, false)
	}
	named := func(want string, since time.Time) {
		t.Helper()
		if rows, err := s.ListServers(ctx); err != nil || len(rows) != 1 || rows[0].Name != want || !rows[0].SignsSince.Equal(since) {
			t.Fatalf("servers %+v, %v; want %s signing since %s", rows, err, want, since)
		}
	}
	if since := signs("alpha"); !since.IsZero() {
		t.Fatalf("signs since %s before any record", since)
	}
	if written, err := s.RecordSigning(ctx, serverA, testNow); err != nil || !written {
		t.Fatalf("first record: written %v, %v", written, err)
	}
	if written, err := s.RecordSigning(ctx, serverA, testNow.Add(time.Hour)); err != nil || written {
		t.Fatalf("second record: written %v, %v", written, err)
	}
	if since := signs("alpha"); !since.Equal(testNow) {
		t.Fatalf("read path: signs since %s, want %s", since, testNow)
	}
	if since := signs("renamed"); !since.Equal(testNow) {
		t.Fatalf("unverified: signs since %s, want %s", since, testNow)
	}
	named("alpha", testNow)
	if since := enroll("renamed", true); !since.Equal(testNow) {
		t.Fatalf("write path: signs since %s, want %s", since, testNow)
	}
	named("renamed", testNow)
	if _, err := s.RecordSigning(ctx, serverB, testNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("record of a server that is not claimed: %v", err)
	}
	if err := s.AcceptUnsigned(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptUnsigned(ctx, serverA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second accept: %v", err)
	}
	if since := signs("renamed"); !since.IsZero() {
		t.Fatalf("signs since %s after accept", since)
	}
	if _, err := s.RecordSigning(ctx, serverA, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServer(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	claim(t, s, serverA, "alpha", owner())
	if since := signs("alpha"); !since.IsZero() {
		t.Fatalf("signs since %s after removal and a new claim", since)
	}
}

// A claim with signs set writes the record with the owner: on a new row,
// on a repeated claim by the owner, and on an ownerless row, where an
// earlier record stays.
func TestClaimRecordsSigning(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.SignIn(ctx, owner(), testNow); err != nil {
		t.Fatal(err)
	}
	o := edgeproto.AccountPrincipal(owner())
	since := func(id string) time.Time {
		t.Helper()
		_, _, since, err := s.EnrollServer(ctx, id, "alpha", edgeproto.PolicyAccount, testEnrollment, false)
		if err != nil {
			t.Fatal(err)
		}
		return since
	}
	later := testNow.Add(time.Hour)
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, o, testEnrollment, testNow, true); err != nil {
		t.Fatal(err)
	}
	if got := since(serverA); !got.Equal(testNow) {
		t.Fatalf("new claim: signs since %s, want %s", got, testNow)
	}
	if err := s.RecordClaim(ctx, serverB, "alpha", edgeproto.PolicyAccount, o, testEnrollment, testNow, false); err != nil {
		t.Fatal(err)
	}
	if got := since(serverB); !got.IsZero() {
		t.Fatalf("claim without signing: signs since %s", got)
	}
	if err := s.RecordClaim(ctx, serverB, "alpha", edgeproto.PolicyAccount, o, testEnrollment, later, true); err != nil {
		t.Fatal(err)
	}
	if got := since(serverB); !got.Equal(later) {
		t.Fatalf("repeated claim by the owner: signs since %s, want %s", got, later)
	}
	if err := s.DropOwner(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, o, testEnrollment, later, true); err != nil {
		t.Fatal(err)
	}
	if got := since(serverA); !got.Equal(testNow) {
		t.Fatalf("claim of an ownerless row: signs since %s, want the earlier %s", got, testNow)
	}
}

// With the read pool failing, an enrollment of a server recorded as
// signing still writes nothing until its connection verified.
func TestUnverifiedEnrollmentWritesNothingWhenTheReadFails(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	if _, err := s.RecordSigning(ctx, serverA, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.rdb.Close(); err != nil {
		t.Fatal(err)
	}
	stored := func() (name string, policy edgeproto.AccessPolicy) {
		t.Helper()
		if err := s.db.QueryRowContext(ctx, `SELECT name, access_policy FROM servers WHERE id = ?`, serverA).
			Scan(&name, &policy); err != nil {
			t.Fatal(err)
		}
		return name, policy
	}
	for _, verified := range []bool{false, true} {
		claimed, _, since, err := s.EnrollServer(ctx, serverA, "renamed", edgeproto.PolicyApprovedDevices, testEnrollment, verified)
		if err != nil || !claimed || !since.Equal(testNow) {
			t.Fatalf("verified %v: claimed %v, signs since %s, %v", verified, claimed, since, err)
		}
		want := "alpha"
		if verified {
			want = "renamed"
		}
		if name, policy := stored(); name != want || (policy == edgeproto.PolicyApprovedDevices) != verified {
			t.Fatalf("verified %v: stored %s, %s", verified, name, policy)
		}
	}
}
