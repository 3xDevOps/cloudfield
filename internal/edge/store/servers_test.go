package edgestore

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// TestWritesQueueForOneConnection holds the write lock from another
// connection, as an operator command does, while enrollments arrive: they
// wait for the store's one writer connection instead of each opening a
// connection that polls the lock, a read still answers, and every
// enrollment is stored once the lock is released.
func TestWritesQueueForOneConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edge.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const n = 32
	if _, err = s.db.ExecContext(ctx, `WITH RECURSIVE i(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM i WHERE n + 1 < ?)
		INSERT INTO servers (id, name, kind, access_policy, claimed_at) SELECT 's' || n, 'old', 'self-hosted', 'account', 0 FROM i`, n); err != nil {
		t.Fatal(err)
	}
	other, err := openRW(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close() //nolint:errcheck // test cleanup
	lock, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // test cleanup
	if _, err = lock.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, n)
	for i := range n {
		go func() {
			id := fmt.Sprintf("s%d", i)
			claimed, enrollErr := s.EnrollServer(ctx, id, "new", edgeproto.PolicyAccount, Enrollment{})
			if enrollErr == nil && !claimed {
				enrollErr = fmt.Errorf("%s enrolled as unclaimed", id)
			}
			errs <- enrollErr
		}()
	}
	for st := s.db.Stats(); st.WaitCount < n-1; st = s.db.Stats() {
		if st.OpenConnections > 1 {
			t.Errorf("%d writer connections open while the write lock is held, %d enrollments waiting for one; want 1",
				st.OpenConnections, st.WaitCount)
			break
		}
		if ctx.Err() != nil {
			t.Errorf("%d of %d enrollments waiting for the writer: %v", st.WaitCount, n-1, ctx.Err())
			break
		}
		time.Sleep(time.Millisecond)
	}
	readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
	if _, err = s.ServerAccess(readCtx, "s0", owner()); err != nil {
		t.Errorf("read while enrollments wait for the writer: %v", err)
	}
	readCancel()

	if _, err = lock.ExecContext(ctx, `ROLLBACK`); err != nil {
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
