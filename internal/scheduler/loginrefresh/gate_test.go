package loginrefresh

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

type fixture struct{ *sql.DB }

func (f fixture) CompareAndSwap(ctx context.Context, g Grant, from, to State, next int64, home string) (bool, error) {
	r, err := f.ExecContext(ctx, `UPDATE logins SET state=?, revision=?, home=?
 WHERE team=? AND member=? AND provider=? AND login=? AND version=? AND revision=? AND state=?`, to, next, home, g.Team, g.Member, g.Provider, g.Login, g.Version, g.Revision, from)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

func TestLoginRevisions(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.db")
	open := func() fixture {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return fixture{db}
	}
	f := open()
	if _, err := f.Exec(`CREATE TABLE logins(team,member,provider,login,version,revision,state,home,PRIMARY KEY(team,member,provider,login));
 INSERT INTO logins VALUES ('team','member','agent','one',1,1,'ready',''),('team','member','agent','two',1,1,'ready','')`); err != nil {
		t.Fatal(err)
	}
	g := Gate{Scope{"team", "member", "agent", "one"}, f}
	grant := Grant{g.Selected, 1, 1}
	denied := func(err error) {
		t.Helper()
		if err != ErrUnavailable {
			t.Fatalf("expected unavailable, got %v", err)
		}
	}
	unexpected := func(context.Context) (string, error) { t.Fatal("unexpected rotation"); return "", nil }
	for _, change := range []func(*Grant){
		func(x *Grant) { x.Member = "other" }, func(x *Grant) { x.Team = "other" }, func(x *Grant) { x.Provider = "other" }, func(x *Grant) { x.Login = "two" }, func(x *Grant) { x.Version++ }, func(x *Grant) { x.Revision++ },
	} {
		x := grant
		change(&x)
		denied(g.Refresh(ctx, x, unexpected))
	}
	fresh := func() string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "login"), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	first := fresh()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- g.Refresh(ctx, grant, func(context.Context) (string, error) {
			close(started)
			select {
			case <-release:
				return first, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("first rotation: %v", err)
	}
	peer := Gate{g.Selected, open()}
	denied(peer.Refresh(ctx, grant, unexpected))
	alias := peer
	alias.Selected.Login = "two"
	other := Grant{alias.Selected, 1, 1}
	if err := alias.Refresh(ctx, other, func(context.Context) (string, error) { return fresh(), nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	denied(peer.Refresh(ctx, grant, unexpected))
	check := func(want string, rev int64, state State) {
		t.Helper()
		var home string
		if err := f.QueryRow("SELECT home FROM logins WHERE login='one' AND revision=? AND state=?", rev, state).Scan(&home); err != nil || home != want {
			t.Fatalf("home selection mismatch: %v", err)
		}
	}
	check(first, 2, Ready)
	grant.Revision++
	denied(g.Refresh(ctx, grant, func(context.Context) (string, error) { return "", errors.New("no reply") }))
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := peer.Store.(fixture).Close(); err != nil {
		t.Fatal(err)
	}
	f = open()
	g.Store = f
	check("", 2, Pending)
	denied(g.Refresh(ctx, grant, unexpected))
	replacement := fresh()
	if err := g.Replace(ctx, grant, Pending, replacement); err != nil {
		t.Fatal(err)
	}
	check(replacement, 3, Ready)
	denied(g.Refresh(ctx, grant, unexpected))
	grant.Revision++
	denied(g.Refresh(ctx, grant, func(context.Context) (string, error) {
		if err := g.Disconnect(ctx, grant, Pending); err != nil {
			t.Fatal(err)
		}
		return fresh(), nil
	}))
	check("", 4, Disconnected)
	denied(g.Refresh(ctx, grant, unexpected))
	grant.Revision++
	denied(g.Refresh(ctx, grant, unexpected))
	alias.Store = f
	other.Revision++
	if err := alias.Refresh(ctx, other, func(context.Context) (string, error) { return fresh(), nil }); err != nil {
		t.Fatal(err)
	}
}
