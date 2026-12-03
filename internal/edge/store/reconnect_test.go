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

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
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

// commits watches the store's database through PRAGMA data_version on a
// read connection of its own: the value it returns changes after another
// connection committed, and is 0 while none has.
func commits(t *testing.T, s *Store) func() int64 {
	t.Helper()
	c, err := s.rdb.Conn(context.Background())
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
// report what the edge stores, the directory in another order, while
// another connection holds the write lock: none of them needs the lock,
// which would fail them with SQLITE_BUSY after the busy timeout, and
// nothing is committed.
func TestUnchangedReconnectCommitsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	servers := seedReconnecting(t, s, 10)
	committed := commits(t, s)
	defer holdWriteLock(t, path)()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, r := range servers {
		for _, e := range []Enrollment{{}, testEnrollment} {
			if claimed, err := s.EnrollServer(ctx, r.id, r.name, edgeproto.PolicyAccount, e); err != nil || !claimed {
				t.Fatalf("enroll %s with %+v: claimed %v, %v", r.id, e, claimed, err)
			}
		}
		if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(r.owner)); err != nil {
			t.Fatalf("owner of %s again: %v", r.id, err)
		}
		if err := s.ReplaceDirectory(ctx, r.id, r.entries); err != nil {
			t.Fatalf("directory of %s again: %v", r.id, err)
		}
		reordered := slices.Clone(r.entries)
		slices.Reverse(reordered)
		if err := s.ReplaceDirectory(ctx, r.id, reordered); err != nil {
			t.Fatalf("directory of %s again, reordered: %v", r.id, err)
		}
	}
	if claimed, err := s.EnrollServer(ctx, "unclaimed", "new", edgeproto.PolicyAccount, testEnrollment); err != nil || claimed {
		t.Fatalf("enroll an unclaimed server: claimed %v, %v", claimed, err)
	}
	if n := committed(); n != 0 {
		t.Fatalf("unchanged reconnects committed: data_version moved by %d", n)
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
	if err := s.db.QueryRow(`SELECT s.name, s.access_policy, s.relay_origin, s.agent_version, s.enrolled_at, a.provider || ':' || a.subject
		FROM servers s JOIN accounts a ON a.id = s.owner_account_id WHERE s.id = ?`, id).
		Scan(&st.name, &st.policy, &st.origin, &st.build, &st.at, &st.owner); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT kind, provider, subject, login, email, role, expires_at FROM directory_entries WHERE server_id = ?`, id)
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
	slices.SortFunc(st.directory, compareEntryRows)
	return st
}

func stateOf(r reconnecting, e Enrollment, entries []edgeproto.DirectoryEntry, owner edgeproto.Account) serverState {
	origin, build, at := e.columns()
	st := serverState{name: r.name, policy: edgeproto.PolicyAccount, origin: origin, build: build, at: at,
		owner: owner.Provider + ":" + owner.Subject}
	for _, e := range entries {
		st.directory = append(st.directory, storedEntry(e))
	}
	slices.SortFunc(st.directory, compareEntryRows)
	return st
}

// TestRealChangeIsStored changes one thing a reconnecting server reports
// at a time: each change is committed and reads back, and an entry
// removed is gone.
func TestRealChangeIsStored(t *testing.T) {
	s := openStore(t)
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
	}
	enroll := func(r reconnecting, name string, policy edgeproto.AccessPolicy, e Enrollment) (serverState, error) {
		stored := testEnrollment
		if e != (Enrollment{}) {
			stored = e
		}
		want := stateOf(r, stored, r.entries, r.owner)
		want.name, want.policy = name, policy
		claimed, err := s.EnrollServer(ctx, r.id, name, policy, e)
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
		{"name", func(r reconnecting) (serverState, error) {
			return enroll(r, "renamed", edgeproto.PolicyAccount, Enrollment{})
		}},
		{"policy", func(r reconnecting) (serverState, error) {
			return enroll(r, r.name, edgeproto.PolicyApprovedDevices, Enrollment{})
		}},
		{"relay origin", func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.RelayOrigin = "https://relay2.example.test"
			return enroll(r, r.name, edgeproto.PolicyAccount, e)
		}},
		{"build", func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.AgentVersion = "v1.0.1"
			return enroll(r, r.name, edgeproto.PolicyAccount, e)
		}},
		{"enrollment time", func(r reconnecting) (serverState, error) {
			e := testEnrollment
			e.At = e.At.Add(time.Nanosecond)
			return enroll(r, r.name, edgeproto.PolicyAccount, e)
		}},
		{"owner", func(r reconnecting) (serverState, error) {
			return stateOf(r, testEnrollment, r.entries, other), s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(other))
		}},
		{"member added", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				return append(d, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "777", Role: "viewer"})
			})
		}},
		{"member removed", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { return slices.Delete(d, 1, 2) })
		}},
		{"directory emptied", func(r reconnecting) (serverState, error) {
			return push(r, func([]edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { return nil })
		}},
		{"role", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[1].Role = "admin"; return d })
		}},
		{"member subject", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[1].Subject = "778"; return d })
		}},
		{"login", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[3].Login = "renamed"; return d })
		}},
		{"email", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[4].Email = "other@example.test"
				return d
			})
		}},
		{"expiry by 1ns", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry {
				d[3].ExpiresAt = d[3].ExpiresAt.Add(time.Nanosecond)
				return d
			})
		}},
		{"an entry twice in place of another", func(r reconnecting) (serverState, error) {
			return push(r, func(d []edgeproto.DirectoryEntry) []edgeproto.DirectoryEntry { d[2] = d[1]; return d })
		}},
	}
	servers := seedReconnecting(t, s, len(changes))
	committed := commits(t, s)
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
	if err := s.BlockAccount(ctx, r.owner.Provider, r.owner.Subject, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.TransferOwner(ctx, r.id, edgeproto.AccountPrincipal(r.owner)); !errors.Is(err, ErrAccountBlocked) {
		t.Errorf("the same owner, now blocked: %v", err)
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
	if err := s.RecordClaim(ctx, serverA, "alpha", edgeproto.PolicyAccount, edgeproto.AccountPrincipal(o), Enrollment{}, testNow); err != nil {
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
