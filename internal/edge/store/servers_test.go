package edgestore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// TestWritesQueueForOneConnection holds the writer connection inside a
// write transaction, as a long operator command does, while enrollments
// arrive: they wait for that one connection instead of each opening a
// connection that polls SQLite's write lock, a read still answers, and
// every enrollment is stored once the transaction ends.
func TestWritesQueueForOneConnection(t *testing.T) {
	s := openStore(t)
	s.writerWait = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const n = 32
	if _, err := s.db.ExecContext(ctx, `WITH RECURSIVE i(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM i WHERE n + 1 < ?)
		INSERT INTO servers (id, name, kind, access_policy, claimed_at) SELECT 's' || n, 'old', 'self-hosted', 'account', 0 FROM i`, n); err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	lock, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, n)
	for i := range n {
		go func() {
			id := fmt.Sprintf("s%d", i)
			claimed, _, _, enrollErr := s.EnrollServer(ctx, id, "new", edgeproto.PolicyAccount, Enrollment{}, false)
			if enrollErr == nil && !claimed {
				enrollErr = fmt.Errorf("%s enrolled as unclaimed", id)
			}
			errs <- enrollErr
		}()
	}
	for st := s.db.Stats(); st.WaitCount < n; st = s.db.Stats() {
		if st.OpenConnections > 1 {
			t.Errorf("%d writer connections open while a write holds one, %d enrollments waiting for one; want 1",
				st.OpenConnections, st.WaitCount)
			break
		}
		if ctx.Err() != nil {
			t.Errorf("%d of %d enrollments waiting for the writer: %v", st.WaitCount, n, ctx.Err())
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err = s.ServerAccess(ctx, "s0", owner()); err != nil {
		t.Errorf("read while enrollments wait for the writer: %v", err)
	}

	if _, err = lock.ExecContext(ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	for range n {
		if err = <-errs; err != nil {
			t.Error(err)
		}
	}
	var stored int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM servers WHERE name = 'new'`).Scan(&stored); err != nil || stored != n {
		t.Errorf("%d of %d enrollments stored, %v", stored, n, err)
	}
}

// TestAccountAccessUsesIndexes checks the servers an account reaches, and
// that finding them reads no server or directory the account has no
// candidate entry on: every signed-in list request runs this query.
func TestAccountAccessUsesIndexes(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	me := owner()
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "other"}
	claim(t, s, serverA, "alpha", me)
	ids := map[string]string{"beta": serverB, "gamma": "cccccccccccccccccccccccccc",
		"delta": "dddddddddddddddddddddddddd", "omega": "eeeeeeeeeeeeeeeeeeeeeeeeee"}
	entries := map[string]edgeproto.DirectoryEntry{
		"beta":  {Kind: edgeproto.EntryMember, Provider: me.Provider, Subject: me.Subject, Role: "collaborator"},
		"gamma": {Kind: edgeproto.EntryInvitation, Provider: me.Provider, Login: "OWNER", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
		"delta": {Kind: edgeproto.EntryInvitation, Email: "OWNER@example.test", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
		"omega": {Kind: edgeproto.EntryMember, Provider: other.Provider, Subject: other.Subject, Role: "admin"},
	}
	for name, id := range ids {
		claim(t, s, id, name, other)
		if err := s.ReplaceDirectory(ctx, id, []edgeproto.DirectoryEntry{entries[name]}); err != nil {
			t.Fatal(err)
		}
	}

	all, err := s.AccountAccess(ctx, me)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, acc := range all {
		got = append(got, acc.Name)
	}
	if want := []string{"alpha", "beta", "delta", "gamma"}; !slices.Equal(got, want) || !all[0].Owner || all[1].Owner ||
		len(all[0].Entries) != 0 || len(all[1].Entries) != 1 || all[1].Entries[0].Role != "collaborator" {
		t.Fatalf("access of %s: %+v, want servers %v", me.Login, all, want)
	}

	args := make([]any, strings.Count(accessQuery(accountServers), "?"))
	rows, err := s.db.QueryContext(ctx, `EXPLAIN QUERY PLAN `+accessQuery(accountServers), args...)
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
	for _, step := range plan {
		if strings.HasPrefix(step, "SCAN ") {
			t.Errorf("account access plan scans a table: %q", strings.Join(plan, "; "))
			break
		}
	}
}

// An operator deletes a member's account while a directory the server
// pushed before, naming the member, waits to be stored again. The
// deletion commits as the retry is about to store.
func TestRetriedDirectoryAfterAnAccountDeletionStoresNothing(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	gone := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7", Login: "gone"}
	if _, err := s.SignIn(ctx, gone, testNow); err != nil {
		t.Fatal(err)
	}
	member := edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: gone.Provider, Subject: gone.Subject, Role: "collaborator"}
	if err := s.ReplaceDirectory(ctx, serverA, []edgeproto.DirectoryEntry{member}); err != nil {
		t.Fatal(err)
	}
	retry := []edgeproto.DirectoryEntry{member,
		{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "new", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)}}

	s.directoryTx = func() {
		s.directoryTx = nil
		stamp := func() time.Time {
			if n := s.db.Stats().InUse; n != 1 {
				t.Errorf("the deletion took its time with %d writer connections in use, want 1: its own transaction", n)
			}
			return testNow
		}
		if _, err := s.DeleteAccount(ctx, gone.Provider, gone.Subject, stamp); err != nil {
			t.Error(err)
		}
	}
	if err := s.ReplaceRetriedDirectory(ctx, serverA, retry, testNow); !errors.Is(err, ErrDeletionOwed) {
		t.Fatalf("retry pushed before the deletion: %v, want ErrDeletionOwed", err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM directory_entries WHERE server_id = ?`, serverA).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%s holds %d directory entries after the dropped retry, want the deletion's 0", serverA, n)
	}

	if err := s.ReplaceRetriedDirectory(ctx, serverA, retry[1:], testNow.Add(time.Nanosecond)); err != nil {
		t.Fatalf("retry pushed after the deletion: %v", err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM directory_entries WHERE server_id = ?`, serverA).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%s holds %d directory entries after the later retry, %v; want 1", serverA, n, err)
	}
}

// An account is deleted while its server stays connected, and the
// server pushes a directory that still names it before it has received
// the deletion.
func TestDirectoryReplaceKeepsOwedDeletions(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	claim(t, s, serverB, "beta", owner())
	member := func(a edgeproto.Account) edgeproto.DirectoryEntry {
		return edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: a.Provider, Subject: a.Subject, Role: "collaborator"}
	}
	gone := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7", Login: "gone"}
	stays := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "8", Login: "stays"}
	elsewhere := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "9", Login: "elsewhere"}
	for _, a := range []edgeproto.Account{gone, stays, elsewhere} {
		if _, err := s.SignIn(ctx, a, testNow); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReplaceDirectory(ctx, serverA, []edgeproto.DirectoryEntry{member(gone), member(stays)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceDirectory(ctx, serverB, []edgeproto.DirectoryEntry{member(elsewhere)}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []edgeproto.Account{gone, elsewhere} {
		if _, err := s.DeleteAccount(ctx, a.Provider, a.Subject, testClock); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() []string { return storedSubjects(t, s, serverA) }

	push := []edgeproto.DirectoryEntry{member(gone), member(stays), member(elsewhere)}
	want := []string{stays.Subject, elsewhere.Subject}
	for range 2 {
		if err := s.ReplaceDirectory(ctx, serverA, push); err != nil {
			t.Fatal(err)
		}
		if got := stored(); !slices.Equal(got, want) {
			t.Fatalf("a directory replace keeps owed deletions: %s stores members %v, want %v", serverA, got, want)
		}
	}
	acc, err := s.ServerAccess(ctx, serverA, gone)
	if err != nil || len(acc.Entries) != 0 {
		t.Fatalf("a directory replace keeps owed deletions: %s access of the deleted account %+v, %v; want no entries", serverA, acc.Entries, err)
	}

	if err := s.DeletionApplied(ctx, serverA, edgeproto.AccountDeleted{Provider: gone.Provider, Subject: gone.Subject}); err != nil {
		t.Fatal(err)
	}
	s.directoryTx = func() {
		t.Errorf("a directory replace keeps owed deletions: the push without the deleted account wrote %s's directory", serverA)
	}
	if err := s.ReplaceDirectory(ctx, serverA, push[1:]); err != nil {
		t.Fatal(err)
	}
	if got := stored(); !slices.Equal(got, want) {
		t.Fatalf("a directory replace keeps owed deletions: after the deletion was received %s stores members %v, want %v", serverA, got, want)
	}
}

// A database written before the edge filtered owed deletions holds a
// member entry and a deletion owed for the same account on one server,
// and the server pushes that same directory again.
func TestUnchangedDirectoryDropsAStoredOwedMember(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	push := []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "7", Role: "collaborator"},
		{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "8", Role: "collaborator"},
	}
	if err := s.ReplaceDirectory(ctx, serverA, push); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO pending_account_deletions (server_id, provider, subject, created_at)
		VALUES (?, ?, ?, ?)`, serverA, edgeproto.ProviderGitHub, "7", unix(testNow)); err != nil {
		t.Fatal(err)
	}

	if err := s.ReplaceDirectory(ctx, serverA, push); err != nil {
		t.Fatal(err)
	}
	if got, want := storedSubjects(t, s, serverA), []string{"8"}; !slices.Equal(got, want) {
		t.Fatalf("unchanged push over a stored owed member: %s stores members %v, want %v", serverA, got, want)
	}
}

// A server's push of [B] over a stored [A, B] fails to store, an operator
// then deletes A, and the push is retried.
func TestRetriedUnchangedDirectoryAfterAnAccountDeletion(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	a := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7", Login: "a"}
	if _, err := s.SignIn(ctx, a, testNow); err != nil {
		t.Fatal(err)
	}
	b := edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "8", Role: "collaborator"}
	if err := s.ReplaceDirectory(ctx, serverA, []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryMember, Provider: a.Provider, Subject: a.Subject, Role: "collaborator"}, b}); err != nil {
		t.Fatal(err)
	}
	pushed := testNow
	if _, err := s.DeleteAccount(ctx, a.Provider, a.Subject, func() time.Time { return pushed.Add(time.Second) }); err != nil {
		t.Fatal(err)
	}

	if err := s.ReplaceRetriedDirectory(ctx, serverA, []edgeproto.DirectoryEntry{b}, pushed); !errors.Is(err, ErrDeletionOwed) {
		t.Fatalf("retry pushed before the deletion, equal to the stored directory: %v, want ErrDeletionOwed", err)
	}
}

func storedSubjects(t *testing.T, s *Store, serverID string) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `SELECT subject FROM directory_entries WHERE server_id = ? ORDER BY rowid`, serverID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []string
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			t.Fatal(err)
		}
		out = append(out, subject)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A directory that differs only in which invitations join by signing in,
// as when a server updates to a release that marks them, is stored, and
// read back with the mark.
func TestDirectoryStoresJoinBySignIn(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	invited := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "4242", Login: "invited", IdentityAt: testNow}
	entries := []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "invited",
		Role: "viewer", ExpiresAt: testNow.Add(time.Hour)}}
	marked := func() bool {
		t.Helper()
		acc, err := s.ServerAccess(ctx, serverA, invited)
		if err != nil || len(acc.Entries) != 1 {
			t.Fatalf("access = %+v, %v; want one entry", acc, err)
		}
		return acc.Entries[0].JoinBySignIn
	}
	if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
		t.Fatal(err)
	}
	if marked() {
		t.Fatal("an unmarked invitation reads back joined by signing in")
	}
	entries[0].JoinBySignIn = true
	if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
		t.Fatal(err)
	}
	if !marked() {
		t.Fatal("the push that marks the invitation was not stored")
	}
}

// The owner a server that takes its first owner from a statement is told
// is the owner of a record a signed order made, read with its account in
// one statement. A record a claim made names none, a claim never becomes
// the owner of an order's record, and a deleted owner's row id, which the
// next sign-in takes, names nobody.
func TestProvisionedOwner(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	alice := owner()
	bob := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2", Login: "Bob", Email: "bob@example.test"}

	claim(t, s, serverA, "alpha", alice)
	if got, err := s.ProvisionedOwner(ctx, serverA); err != nil || got != nil {
		t.Fatalf("provisioned owner of a claimed server = %+v, %v; want none", got, err)
	}
	if err := s.ProvisionServer(ctx, serverA, edgeproto.AccountPrincipal(alice), testNow); !errors.Is(err, ErrHasOwner) {
		t.Fatalf("order for a server its own account claimed: %v, want ErrHasOwner", err)
	}
	if got, err := s.ProvisionedOwner(ctx, serverB); err != nil || got != nil {
		t.Fatalf("provisioned owner of an unknown server = %+v, %v; want none", got, err)
	}

	if err := s.ProvisionServer(ctx, serverB, edgeproto.AccountPrincipal(alice), testNow); err != nil {
		t.Fatal(err)
	}
	got, err := s.ProvisionedOwner(ctx, serverB)
	if err != nil || got == nil || got.Provider != alice.Provider || got.Subject != alice.Subject || got.Login != alice.Login || got.Email != alice.Email {
		t.Fatalf("provisioned owner = %+v, %v; want %+v", got, err, alice)
	}

	if err = s.BlockAccount(ctx, alice.Provider, alice.Subject, testNow); err != nil {
		t.Fatal(err)
	}
	if got, err = s.ProvisionedOwner(ctx, serverB); err != nil || got != nil {
		t.Fatalf("provisioned owner while its account is blocked = %+v, %v; want none", got, err)
	}
	if err = s.UnblockAccount(ctx, alice.Provider, alice.Subject); err != nil {
		t.Fatal(err)
	}
	if got, err = s.ProvisionedOwner(ctx, serverB); err != nil || got == nil || got.Subject != alice.Subject {
		t.Fatalf("provisioned owner after the block was lifted = %+v, %v; want %+v", got, err, alice)
	}

	var aliceRow int64
	if err = s.db.QueryRowContext(ctx, `SELECT owner_account_id FROM servers WHERE id = ?`, serverB).Scan(&aliceRow); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeleteAccount(ctx, alice.Provider, alice.Subject, func() time.Time { return testNow }); err != nil {
		t.Fatal(err)
	}
	bobRow, err := s.SignIn(ctx, bob, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if bobRow != aliceRow {
		t.Fatalf("the next sign-in took row %d, not the deleted owner's %d: the test no longer covers a reused row", bobRow, aliceRow)
	}
	if got, err = s.ProvisionedOwner(ctx, serverB); err != nil || got != nil {
		t.Fatalf("provisioned owner after its account was deleted = %+v, %v; want none", got, err)
	}

	if err = s.DropOwner(ctx, serverA); err != nil {
		t.Fatal(err)
	}
	if closed, cerr := s.ServerOwned(ctx, serverA); cerr != nil || closed {
		t.Fatalf("a claimed server without an owner is closed to a claim: %v, %v", closed, cerr)
	}
	if closed, cerr := s.ServerOwned(ctx, serverB); cerr != nil || !closed {
		t.Fatalf("an order's record without an owner is open to a claim: %v, %v", closed, cerr)
	}
	if err = s.RecordClaim(ctx, serverB, "beta", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(bob), testEnrollment, testNow, false); !errors.Is(err, ErrHasOwner) {
		t.Fatalf("claim of an order's ownerless record: %v, want ErrHasOwner", err)
	}
	if got, err = s.ProvisionedOwner(ctx, serverB); err != nil || got != nil {
		t.Fatalf("provisioned owner after a refused claim = %+v, %v; want none", got, err)
	}
}
