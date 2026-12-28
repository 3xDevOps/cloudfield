package edgestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// reconnecting is what a claimed server sends the edge at every
// enrollment: its hello's name and policy, its owner and its directory.
type reconnecting struct {
	id, name string
	owner    edgeproto.Account
	entries  []edgeproto.DirectoryEntry
}

func directoryOf(i int, owner edgeproto.Account) []edgeproto.DirectoryEntry {
	return []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryMember, Provider: owner.Provider, Subject: owner.Subject, Role: "admin"},
		{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(1000 + i), Login: "member" + strconv.Itoa(i), Role: "collaborator"},
		{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(2000 + i), Email: "viewer@example.test", Role: "viewer"},
		{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "invited" + strconv.Itoa(i), Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
		{Kind: edgeproto.EntryInvitation, Email: "invited@example.test", Role: "collaborator", ExpiresAt: testNow.Add(24 * time.Hour)},
	}
}

// seedReconnecting claims n servers, each with its own owner and a
// directory of five entries, enrolled at testEnrollment.
func seedReconnecting(t *testing.T, s *Store, n int) []reconnecting {
	t.Helper()
	out := make([]reconnecting, n)
	for i := range out {
		o := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(1 + i), Login: "owner" + strconv.Itoa(i)}
		r := reconnecting{id: fmt.Sprintf("server%020d", i), name: "srv-" + strconv.Itoa(i), owner: o, entries: directoryOf(i, o)}
		claim(t, s, r.id, r.name, o)
		if err := s.ReplaceDirectory(context.Background(), r.id, r.entries); err != nil {
			t.Fatal(err)
		}
		out[i] = r
	}
	return out
}

// commits watches the database at path through PRAGMA data_version on a
// read-only handle of its own, outside the store's read pool: the value it
// returns changes after another connection committed, and is 0 while none
// has.
func commits(t *testing.T, path string) func() int64 {
	t.Helper()
	db, err := openRO(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	read := func() int64 {
		var v int64
		if err := c.QueryRowContext(context.Background(), `PRAGMA data_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	start := read()
	return func() int64 { return read() - start }
}

// holdWriteLock holds the database's write lock from another connection
// until the returned function releases it, as an operator command or a
// burst of other writes does.
func holdWriteLock(t *testing.T, path string) (release func()) {
	t.Helper()
	db, err := openRW(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	return func() {
		_, err := c.ExecContext(context.Background(), `ROLLBACK`)
		if err = errors.Join(err, c.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	}
}

// TestUnchangedReconnectCommitsNothing reconnects claimed servers that
// report what the edge stores, half of them ownerless, while another
// connection holds the write lock: none of them needs the lock, which
// would fail them with SQLITE_BUSY after the busy timeout, and nothing is
// committed, with origins recorded or not.
func TestUnchangedReconnectCommitsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	servers := seedReconnecting(t, s, 10)
	for i := 1; i < len(servers); i += 2 {
		if err := s.DropOwner(context.Background(), servers[i].id); err != nil {
			t.Fatal(err)
		}
	}
	committed := commits(t, path)
	defer holdWriteLock(t, path)()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i, r := range servers {
		for _, e := range []Enrollment{{}, testEnrollment} {
			if claimed, _, _, err := s.EnrollServer(ctx, r.id, r.name, edgeproto.PolicyAccount, e, false); err != nil || !claimed {
				t.Fatalf("enroll %s with %+v: claimed %v, %v", r.id, e, claimed, err)
			}
		}
		if i%2 == 1 {
			if err := s.DropOwner(ctx, r.id); err != nil {
				t.Fatalf("%s ownerless again: %v", r.id, err)
			}
		} else if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(r.owner)); err != nil {
			t.Fatalf("owner of %s again: %v", r.id, err)
		}
		if err := s.ReplaceDirectory(ctx, r.id, r.entries); err != nil {
			t.Fatalf("directory of %s again: %v", r.id, err)
		}
	}
	if n := committed(); n != 0 {
		t.Fatalf("unchanged reconnects committed: data_version moved by %d", n)
	}
}

// TestReconnectDuringFirstClaim enrolls a server again while its first
// claim holds the writer with its row inserted but not committed: the
// enrollment waits for the claim and is told the server is claimed.
func TestReconnectDuringFirstClaim(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	tx, end, err := s.begin(ctx, write{name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if _, err := tx.ExecContext(ctx, `INSERT INTO servers (id, name, kind, access_policy, claimed_at) VALUES (?, 'alpha', ?, ?, 0)`,
		serverA, edgeproto.ServerSelfHosted, edgeproto.PolicyAccount); err != nil {
		t.Fatal(err)
	}
	waits := s.db.Stats().WaitCount
	type result struct {
		claimed bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		claimed, _, _, err := s.EnrollServer(ctx, serverA, "alpha", edgeproto.PolicyAccount, Enrollment{}, false)
		done <- result{claimed, err}
	}()
	var res result
wait:
	for {
		select {
		case res = <-done:
			break wait
		case <-time.After(time.Millisecond):
			if s.db.Stats().WaitCount > waits {
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				end()
				res = <-done
				break wait
			}
		}
	}
	if res.err != nil || !res.claimed {
		t.Fatalf("enrolled during the claim: claimed %v, %v", res.claimed, res.err)
	}
}

// TestFailedComparisonWrites fails every read on the read pool: each
// report is then written as before and its change is stored.
func TestFailedComparisonWrites(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	r := seedReconnecting(t, s, 1)[0]
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "999", Login: "other"}
	if _, err := s.SignIn(ctx, other, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.rdb.Close(); err != nil {
		t.Fatal(err)
	}
	if claimed, _, _, err := s.EnrollServer(ctx, r.id, "renamed", edgeproto.PolicyAccount, Enrollment{}, false); err != nil || !claimed {
		t.Errorf("enroll: claimed %v, %v", claimed, err)
	}
	if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(other)); err != nil {
		t.Errorf("transfer owner: %v", err)
	}
	entries := r.entries[:2]
	if err := s.ReplaceDirectory(ctx, r.id, entries); err != nil {
		t.Errorf("replace directory: %v", err)
	}
	want := stateOf(r, testEnrollment, entries, other)
	want.name = "renamed"
	if got := readServerState(t, s, r.id); !sameState(got, want) {
		t.Errorf("stored %+v, want %+v", got, want)
	}
	if err := s.DropOwner(ctx, r.id); err != nil {
		t.Errorf("drop owner: %v", err)
	}
	if got := readServerState(t, s, r.id); got.owner != "" {
		t.Errorf("owner %q after drop owner", got.owner)
	}
}

// TestDirectoryOrderDecidesRole pushes two live invitations for the same
// login with different roles, then the same two in the other order: the
// first entry that matches gives the role (service.roleOf), so the second
// push is stored and changes the role.
func TestDirectoryOrderDecidesRole(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	claim(t, s, serverA, "alpha", owner())
	invited := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "4242", Login: "invited", IdentityAt: testNow}
	entries := []edgeproto.DirectoryEntry{
		{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "invited", Role: "viewer", ExpiresAt: testNow.Add(time.Hour)},
		{Kind: edgeproto.EntryInvitation, Provider: edgeproto.ProviderGitHub, Login: "invited", Role: "collaborator", ExpiresAt: testNow.Add(time.Hour)},
	}
	role := func() string {
		t.Helper()
		acc, err := s.ServerAccess(ctx, serverA, invited)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range acc.Entries {
			if e.Matches(invited, testNow) {
				return e.Role
			}
		}
		return ""
	}
	if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
		t.Fatal(err)
	}
	if got := role(); got != "viewer" {
		t.Fatalf("role %q, want viewer", got)
	}
	slices.Reverse(entries)
	if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
		t.Fatal(err)
	}
	if got := role(); got != "collaborator" {
		t.Fatalf("role after the reordered push %q, want collaborator", got)
	}
}

// serverState is everything the edge stores of one claimed server that a
// reconnect reports.
type serverState struct {
	name          string
	policy        edgeproto.AccessPolicy
	origin, build sql.NullString
	at            sql.NullInt64
	owner         string
	directory     []entryRow
}

func readServerState(t *testing.T, s *Store, id string) serverState {
	t.Helper()
	var st serverState
	if err := s.db.QueryRow(`SELECT s.name, s.access_policy, s.relay_origin, s.agent_version, s.enrolled_at,
			COALESCE(a.provider || ':' || a.subject, '')
		FROM servers s LEFT JOIN accounts a ON a.id = s.owner_account_id WHERE s.id = ?`, id).
		Scan(&st.name, &st.policy, &st.origin, &st.build, &st.at, &st.owner); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT kind, provider, subject, login, email, role, expires_at FROM directory_entries
		WHERE server_id = ? ORDER BY rowid`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r entryRow
		if err := rows.Scan(&r.kind, &r.provider, &r.subject, &r.login, &r.email, &r.role, &r.expires); err != nil {
			t.Fatal(err)
		}
		st.directory = append(st.directory, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	return st
}

// stateOf is what the edge must store for r after it reported e, entries
// and owner, the directory in the order pushed. It maps each entry to its
// columns itself, not through the store's code.
func stateOf(r reconnecting, e Enrollment, entries []edgeproto.DirectoryEntry, owner edgeproto.Account) serverState {
	st := serverState{name: r.name, policy: edgeproto.PolicyAccount,
		origin: sql.NullString{String: e.RelayOrigin, Valid: true}, build: sql.NullString{String: e.AgentVersion, Valid: true},
		at: sql.NullInt64{Int64: e.At.UnixNano(), Valid: true}, owner: owner.Provider + ":" + owner.Subject}
	for _, e := range entries {
		var expires int64
		if !e.ExpiresAt.IsZero() {
			expires = e.ExpiresAt.UnixNano()
		}
		st.directory = append(st.directory, entryRow{kind: e.Kind, provider: e.Provider, subject: e.Subject,
			login: e.Login, email: e.Email, role: e.Role, expires: expires})
	}
	return st
}

// TestRealChangeIsStored changes one thing a reconnecting server reports
// at a time: each change is committed and reads back, and an entry
// removed is gone.
func TestRealChangeIsStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	ctx := context.Background()
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "999", Login: "other"}
	if _, err := s.SignIn(ctx, other, testNow); err != nil {
		t.Fatal(err)
	}
	type change struct {
		name string
		// apply reports the change for r and returns what the edge must
		// then store.
		apply func(r reconnecting) (serverState, error)
		// ownerless drops r's owner before the change.
		ownerless bool
	}
	enroll := func(r reconnecting, name string, policy edgeproto.AccessPolicy, e Enrollment) (serverState, error) {
		stored := testEnrollment
		if e != (Enrollment{}) {
			stored = e
		}
		want := stateOf(r, stored, r.entries, r.owner)
		want.name, want.policy = name, policy
		claimed, _, _, err := s.EnrollServer(ctx, r.id, name, policy, e, false)
		if err == nil && !claimed {
			err = errors.New("enrolled as unclaimed")
		}
		return want, err
	}
	push := func(r reconnecting, edit func([]edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry) (serverState, error) {
		entries := edit(slices.Clone(r.entries))
		return stateOf(r, testEnrollment, entries, r.owner), s.ReplaceDirectory(ctx, r.id, entries)
	}
	changes := []change{
		{name: "name", apply: func(r reconnecting) (serverState, error) {
			return enroll(r, "renamed", edgeproto.PolicyAccount, Enrollment{})
		}},
		{name: "policy", apply: func(r reconnecting) (serverState, error) {
			return enroll(r, r.name, edgeproto.PolicyApprovedDevices, Enrollment{})
		}},
		{name: "relay origin", apply: func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.RelayOrigin = "https://relay2.example.test"
			return enroll(r, r.name, edgeproto.PolicyAccount, e)
		}},
		{name: "build", apply: func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.AgentVersion = "v1.0.1"
			return enroll(r, r.name, edgeproto.PolicyAccount, e)
		}},
		{name: "name, with its enrollment time", apply: func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.At = e.At.Add(time.Nanosecond)
			return enroll(r, "renamed", edgeproto.PolicyAccount, e)
		}},
		{name: "owner", apply: func(r reconnecting) (serverState, error) {
			return stateOf(r, testEnrollment, r.entries, other), s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(other))
		}},
		{name: "ownerless, its former owner again", ownerless: true, apply: func(r reconnecting) (serverState, error) {
			return stateOf(r, testEnrollment, r.entries, r.owner), s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(r.owner))
		}},
		{name: "ownerless", apply: func(r reconnecting) (serverState, error) {
			want := stateOf(r, testEnrollment, r.entries, r.owner)
			want.owner = ""
			return want, s.DropOwner(ctx, r.id)
		}},
		{name: "provider", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[4].Provider = edgeproto.ProviderGitHub
				return d
			})
		}},
		{name: "kind", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[1].Kind = edgeproto.EntryInvitation
				return d
			})
		}},
		{name: "order", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { slices.Reverse(d); return d })
		}},
		{name: "member added", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				return append(d, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "777", Role: "viewer"})
			})
		}},
		{name: "member removed", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { return slices.Delete(d, 1, 2) })
		}},
		{name: "directory emptied", apply: func(r reconnecting) (serverState, error) {
			return push(r, func([]edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { return nil })
		}},
		{name: "role", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[1].Role = "admin"; return d })
		}},
		{name: "member subject", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[1].Subject = "778"; return d })
		}},
		{name: "login", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[3].Login = "renamed"; return d })
		}},
		{name: "email", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[4].Email = "other@example.test"
				return d
			})
		}},
		{name: "expiry by 1ns", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[3].ExpiresAt = d[3].ExpiresAt.Add(time.Nanosecond)
				return d
			})
		}},
		{name: "an entry twice in place of another", apply: func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[2] = d[1]; return d })
		}},
	}
	servers := seedReconnecting(t, s, len(changes))
	for i, c := range changes {
		if c.ownerless {
			if err := s.DropOwner(ctx, servers[i].id); err != nil {
				t.Fatal(err)
			}
		}
	}
	committed := commits(t, path)
	for i, c := range changes {
		r := servers[i]
		before := committed()
		want, err := c.apply(r)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if committed() == before {
			t.Errorf("%s: nothing committed", c.name)
		}
		if got := readServerState(t, s, r.id); !sameState(got, want) {
			t.Errorf("%s: stored %+v, want %+v", c.name, got, want)
		}
	}

	r := servers[0]
	if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "404"})); !errors.Is(err, ErrNoAccount) {
		t.Errorf("owner without an account: %v", err)
	}
	if err := s.TransferOwner(ctx, "unknown", edgeproto.AccountPrincipal(r.owner)); !errors.Is(err, ErrNotFound) {
		t.Errorf("owner of an unknown server: %v", err)
	}
	if err := s.ReplaceDirectory(ctx, "unknown", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("directory of an unknown server: %v", err)
	}
	if err := s.DropOwner(ctx, "unknown"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ownerless report of an unknown server: %v", err)
	}
	if claimed, _, _, err := s.EnrollServer(ctx, "unknown", "new", edgeproto.PolicyAccount, testEnrollment, false); err != nil || claimed {
		t.Errorf("enroll an unknown server: claimed %v, %v", claimed, err)
	}
	if err := s.BlockAccount(ctx, r.owner.Provider, r.owner.Subject, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(r.owner)); !errors.Is(err, ErrAccountBlocked) {
		t.Errorf("the same owner, now blocked: %v", err)
	}
}

// TestEnrollmentTimeBatched reconnects 100 claimed servers that changed
// neither origin nor build while another connection holds the write
// lock, with origins recorded: within the hour of their stored
// enrollment time and past it, nothing commits, and only the reconnects
// past it report the time stale. A RefreshEnrolled whose last update
// fails records none of the 100 times; without the failure it records
// all of them in one commit.
func TestEnrollmentTimeBatched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	servers := seedReconnecting(t, s, 100)
	committed := commits(t, path)
	release := holdWriteLock(t, path)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var seen []Seen
	for _, after := range []time.Duration{time.Hour, time.Hour + time.Nanosecond} {
		e := testEnrollment
		e.At = e.At.Add(after)
		for _, r := range servers {
			claimed, stale, _, err := s.EnrollServer(ctx, r.id, r.name, edgeproto.PolicyAccount, e, false)
			if err != nil || !claimed || stale != (after > time.Hour) {
				t.Fatalf("enroll %s %v after its stored time: claimed %v, stale %v, %v", r.id, after, claimed, stale, err)
			}
			if stale {
				seen = append(seen, Seen{ID: r.id, RelayOrigin: e.RelayOrigin, At: e.At})
			}
		}
	}
	if n := committed(); n != 0 {
		t.Fatalf("reconnects with the same origin and build committed: data_version moved by %d", n)
	}
	release()
	if n := committed(); n != 0 {
		t.Fatalf("data_version moved by %d before RefreshEnrolled", n)
	}
	last := seen[len(seen)-1].ID
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_last BEFORE UPDATE OF enrolled_at ON servers
		WHEN NEW.id = '`+last+`' BEGIN SELECT RAISE(ABORT, 'test: refresh of the last server fails'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshEnrolled(ctx, seen); err == nil {
		t.Fatalf("RefreshEnrolled with the update of %s failing: no error", last)
	}
	if got := readServerState(t, s, servers[0].id); !sameState(got, stateOf(servers[0], testEnrollment, servers[0].entries, servers[0].owner)) {
		t.Fatalf("%s after a RefreshEnrolled whose last update failed: %+v, want it rolled back", servers[0].id, got)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER fail_last`); err != nil {
		t.Fatal(err)
	}
	before := committed()
	if err := s.RefreshEnrolled(ctx, seen); err != nil {
		t.Fatal(err)
	}
	if n := committed() - before; n != 1 {
		t.Fatalf("RefreshEnrolled of %d servers: data_version moved by %d, want 1", len(seen), n)
	}
	for _, r := range servers {
		want := testEnrollment
		want.At = want.At.Add(time.Hour + time.Nanosecond)
		if got := readServerState(t, s, r.id); !sameState(got, stateOf(r, want, r.entries, r.owner)) {
			t.Fatalf("%s after RefreshEnrolled: %+v", r.id, got)
		}
	}
}

// TestLateRefreshChangesNothing records a refresh queued at the relay
// origin the server then moved away from, the move itself timed over an
// hour earlier, so only the origin guard rejects the refresh,
// as when two enrollments of one server overlap, a refresh older than
// one already recorded, and a refresh seconds after one recorded, as
// when a batch queued while the one before waited for the writer: none
// changes the stored enrollment.
func TestLateRefreshChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	ctx := context.Background()
	servers := seedReconnecting(t, s, 3)
	moved, refreshed, again := servers[0], servers[1], servers[2]
	stale := testEnrollment.At.Add(2 * time.Hour)
	move := Enrollment{RelayOrigin: "https://relay2.example.test", AgentVersion: testEnrollment.AgentVersion, At: stale.Add(-90 * time.Minute)}
	if _, _, _, err := s.EnrollServer(ctx, moved.id, moved.name, edgeproto.PolicyAccount, move, false); err != nil {
		t.Fatal(err)
	}
	newer := testEnrollment
	newer.At = stale.Add(time.Minute)
	recorded := testEnrollment
	recorded.At = stale
	if err := s.RefreshEnrolled(ctx, []Seen{
		{ID: refreshed.id, RelayOrigin: testRelay, At: newer.At},
		{ID: again.id, RelayOrigin: testRelay, At: recorded.At},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshEnrolled(ctx, []Seen{
		{ID: moved.id, RelayOrigin: testRelay, At: stale},
		{ID: refreshed.id, RelayOrigin: testRelay, At: stale},
		{ID: again.id, RelayOrigin: testRelay, At: stale.Add(5 * time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	if got := readServerState(t, s, moved.id); !sameState(got, stateOf(moved, move, moved.entries, moved.owner)) {
		t.Errorf("moved server after a late refresh: %+v, want %+v", got, move)
	}
	if got := readServerState(t, s, refreshed.id); !sameState(got, stateOf(refreshed, newer, refreshed.entries, refreshed.owner)) {
		t.Errorf("refreshed server after an older refresh: %+v, want %+v", got, newer)
	}
	if got := readServerState(t, s, again.id); !sameState(got, stateOf(again, recorded, again.entries, again.owner)) {
		t.Errorf("server refreshed again 5 s after a refresh: %+v, want %+v", got, recorded)
	}
}

func sameState(a, b serverState) bool {
	return a.name == b.name && a.policy == b.policy && a.origin == b.origin && a.build == b.build && a.at == b.at &&
		a.owner == b.owner && slices.Equal(a.directory, b.directory)
}

// BenchmarkReplaceDirectory pushes a directory of the largest size a
// server may send: unchanged, which reads it and holds no write lock, and
// changed in one role, which reads it and then rewrites it under the write
// lock.
func BenchmarkReplaceDirectory(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "edge.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // benchmark cleanup
	ctx := context.Background()
	o := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1", Login: "owner"}
	if _, err := s.SignIn(ctx, o, testNow); err != nil {
		b.Fatal(err)
	}
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(o), Enrollment{}, testNow, false); err != nil {
		b.Fatal(err)
	}
	entries := make([]edgeproto.DirectoryEntry, edgeproto.MaxDirectoryEntries)
	for i := range entries {
		entries[i] = edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub,
			Subject: strconv.Itoa(100_000 + i), Login: "member" + strconv.Itoa(i), Email: "member" + strconv.Itoa(i) + "@example.test",
			Role: "collaborator", ExpiresAt: testNow.Add(time.Duration(i) * time.Hour)}
	}
	changed := slices.Clone(entries)
	changed[len(changed)/2].Role = "viewer"
	if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
		b.Fatal(err)
	}
	b.Run("unchanged", func(b *testing.B) {
		for b.Loop() {
			if err := s.ReplaceDirectory(ctx, serverA, entries); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("changed", func(b *testing.B) {
		for i := 0; b.Loop(); i++ {
			push := entries
			if i%2 == 0 {
				push = changed
			}
			if err := s.ReplaceDirectory(ctx, serverA, push); err != nil {
				b.Fatal(err)
			}
		}
	})
}
