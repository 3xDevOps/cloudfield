package edgestore

import (
	"path/filepath"
	"testing"
	"time"
)

func TestConsentMigrationAndDeletion(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "edge.db")
	old := openSteps(t, path, migrations[:6])
	a := owner()
	id, err := old.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.CreateSession(ctx, "before", "hash", id, testSignin, testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	closeStore(t, old)
	s := openSteps(t, path, migrations)
	defer closeStore(t, s)
	check := func(version string, at time.Time) {
		t.Helper()
		v, err := s.UseSession(ctx, "hash", testSignin, at, at.Add(time.Hour))
		if err != nil || v.AcceptedVersion != version {
			t.Fatalf("accepted %q, %v; want %q", v.AcceptedVersion, err, version)
		}
		if version == "" {
			if countRows(t, s, "edge_consent") != 0 {
				t.Fatal("migration invented acceptance")
			}
			return
		}
		var n int64
		if err := s.db.QueryRow(`SELECT accepted_at FROM edge_consent WHERE account_id = ?`, id).Scan(&n); err != nil || !fromUnix(n).Equal(at) {
			t.Fatalf("acceptance time %v, %v; want %v", fromUnix(n), err, at)
		}
	}
	check("", testNow)
	for i, version := range []string{"first", "second"} {
		at := testNow.Add(time.Duration(i+1) * time.Minute)
		for _, when := range []time.Time{at, at.Add(time.Second)} {
			if err := s.AcceptTerms(ctx, "before", version, when); err != nil {
				t.Fatal(err)
			}
		}
		check(version, at)
	}
	if _, err := s.DeleteAccount(ctx, a.Provider, a.Subject, testClock); err != nil {
		t.Fatal(err)
	}
	if countRows(t, s, "edge_consent") != 0 {
		t.Fatal("acceptance survived account deletion")
	}
}
