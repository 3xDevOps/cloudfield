package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler/loginhomes"
	lr "github.com/cloudfield-ai/cloudfield/internal/scheduler/loginrefresh"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestLoginHomes(t *testing.T) {
	ctx := t.Context()
	path := store.LoginTestDBPath(t)
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	m := store.LoginTestMember(t, db)
	root := t.TempDir()
	openHomes := func() *memberhome.Logins {
		homes, err := memberhome.NewLogins(root)
		if err != nil {
			t.Fatal(err)
		}
		return homes
	}
	homes := openHomes()
	c := loginhomes.Controller{DB: db, Homes: homes}
	identity := memberhome.LoginIdentity{Kind: memberhome.LoginSubscription}
	fill := func(context.Context, string) (memberhome.LoginIdentity, error) { return identity, nil }
	prepare := func(string) error { return nil }
	enroll := func(team, name string) lr.Grant {
		l := store.AddTestLogin(t, db, m.ID, name)
		g := lr.Grant{Scope: lr.Scope{Team: team, Member: m.ID, Provider: l.Agent, Login: l.ID}, Version: 1, Revision: 1}
		if err := c.Enroll(ctx, g.Scope, g, fill); err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := enroll("one", "work")
	other := enroll("one", "second")
	secondDB := store.OpenLoginTestDB(t)
	secondMember := store.LoginTestMember(t, secondDB)
	same := store.AddTestLogin(t, secondDB, secondMember.ID, "work")
	second := loginhomes.Controller{DB: secondDB, Homes: homes}
	twin := lr.Grant{Scope: lr.Scope{Team: "two", Member: secondMember.ID, Provider: same.Agent, Login: same.ID}, Version: 1, Revision: 1}
	if err := second.Enroll(ctx, twin.Scope, twin, fill); err != nil {
		t.Fatal(err)
	}
	s := g.Scope
	never := func(context.Context, string) (memberhome.LoginIdentity, error) {
		t.Fatal("unexpected stage")
		return identity, nil
	}
	wrong := s
	wrong.Member = "mem-other"
	if c.Refresh(ctx, wrong, g, never) == nil {
		t.Fatal("member")
	}
	wrong = s
	wrong.Team = "two"
	if _, err := c.Wake(ctx, wrong, prepare); err == nil {
		t.Fatal("team")
	}
	r, err := db.LoginRevision(s, g)
	if err != nil {
		t.Fatal(err)
	}
	old, err := r.Current(ctx)
	if err != nil {
		t.Fatal(err)
	}
	peerDB, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if peerDB != nil {
			if err := peerDB.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	peer := loginhomes.Controller{DB: peerDB, Homes: openHomes()}
	teammate := store.LoginTestMember(t, peerDB)
	named := store.AddTestLogin(t, peerDB, teammate.ID, "work")
	sibling := lr.Grant{Scope: lr.Scope{Team: s.Team, Member: teammate.ID, Provider: named.Agent, Login: named.ID}, Version: 1, Revision: 1}
	var siblingPath string
	if err := peer.Enroll(ctx, sibling.Scope, sibling, func(_ context.Context, p string) (memberhome.LoginIdentity, error) {
		siblingPath = p
		return identity, nil
	}); err != nil {
		t.Fatal(err)
	}
	checkWake := func(controller loginhomes.Controller, want lr.Grant, path string) {
		t.Helper()
		var prepared string
		got, err := controller.Wake(ctx, want.Scope, func(p string) error { prepared = p; return nil })
		if err != nil || got != want || prepared == "" || prepared != path {
			t.Fatalf("wake revision %d, want %d: %v", got.Revision, want.Revision, err)
		}
	}
	noPrepare := func(string) error { t.Fatal("unexpected preparation"); return nil }
	mixed := s
	mixed.Member = teammate.ID
	if got, err := peer.Wake(ctx, mixed, noPrepare); err == nil || got != (lr.Grant{}) {
		t.Fatal("member selection")
	}
	var staged, predecessor string
	fills := 0
	got, err := peer.Wake(ctx, s, func(p string) error {
		predecessor = p
		// Discard the refresh reply and recover the published revision from storage.
		_ = c.Refresh(ctx, s, g, func(ctx context.Context, p string) (memberhome.LoginIdentity, error) {
			fills++
			staged = p
			if got, err := peer.Wake(ctx, s, noPrepare); err == nil || got != (lr.Grant{}) {
				t.Fatal("pending")
			}
			checkWake(peer, sibling, siblingPath)
			if peer.Refresh(ctx, s, g, never) == nil {
				t.Fatal("duplicate")
			}
			return identity, nil
		})
		return nil
	})
	if err == nil || got != (lr.Grant{}) || fills != 1 {
		t.Fatal("overlapping refresh")
	}
	if predecessor == "" || staged == "" || predecessor == staged || siblingPath == staged || siblingPath == predecessor {
		t.Fatal("revision paths")
	}
	teammateScope := other.Scope
	teammateScope.Member = teammate.ID
	attempts := []struct {
		controller loginhomes.Controller
		scope      lr.Scope
	}{
		{c, other.Scope},
		{peer, other.Scope},
		{peer, teammateScope},
	}
	type result struct {
		err    error
		stages int
		path   string
	}
	results := make([]result, len(attempts))
	raceCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(len(attempts))
	for i, attempt := range attempts {
		done.Go(func() {
			ready.Done()
			<-start
			r := &results[i]
			r.err = attempt.controller.Refresh(raceCtx, attempt.scope, other, func(_ context.Context, p string) (memberhome.LoginIdentity, error) {
				r.stages++
				r.path = p
				return identity, nil
			})
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
	if err := raceCtx.Err(); err != nil {
		t.Fatal(err)
	}
	stop()
	var winner string
	for i, r := range results {
		if r.err != nil {
			if r.stages != 0 {
				t.Fatalf("attempt %d staged before returning %v", i, r.err)
			}
			continue
		}
		if attempts[i].scope != other.Scope || winner != "" || r.stages != 1 || r.path == "" || r.path == siblingPath {
			t.Fatalf("unexpected refresh result for attempt %d", i)
		}
		winner = r.path
	}
	if winner == "" {
		t.Fatalf("no refresh succeeded: %v, %v", results[0].err, results[1].err)
	}
	if err := peerDB.Close(); err != nil {
		t.Fatal(err)
	}
	peerDB = nil
	reopen := func() {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err = store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		homes = openHomes()
		c = loginhomes.Controller{DB: db, Homes: homes}
	}
	reopen()
	if c.Refresh(ctx, s, g, never) == nil {
		t.Fatal("replay")
	}
	g.Revision++
	checkWake(c, g, staged)
	checkWake(c, sibling, siblingPath)
	if c.Refresh(ctx, other.Scope, other, never) == nil {
		t.Fatal("second login replay")
	}
	other.Revision++
	checkWake(c, other, winner)
	if got, err := c.Wake(ctx, teammateScope, noPrepare); err == nil || got != (lr.Grant{}) {
		t.Fatal("member selection after reopen")
	}
	if got, err := second.Wake(ctx, twin.Scope, prepare); err != nil || got != twin {
		t.Fatal("same name", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if c.Refresh(cancelCtx, s, g, func(context.Context, string) (memberhome.LoginIdentity, error) { cancel(); return identity, nil }) == nil {
		t.Fatal("cancel")
	}
	reopen()
	if _, err := c.Wake(ctx, s, prepare); err == nil {
		t.Fatal("pending after reopen")
	}
	if got, err := homes.Identity(s.Member, s.Provider, old); err != nil || got != identity {
		t.Fatal("retained", err)
	}
	if err = c.Resolve(ctx, s, g, fill); err != nil {
		t.Fatal(err)
	}
	g.Revision++
	if _, err = c.Wake(ctx, s, func(string) error {
		if err := db.DeleteAgentLogin(ctx, m.ID, s.Provider, s.Login); err != nil {
			t.Fatal(err)
		}
		return nil
	}); err == nil {
		t.Fatal("restore")
	}
	if _, err = c.Wake(ctx, s, prepare); err == nil {
		t.Fatal("disconnect")
	}
	if got, err := c.Wake(ctx, other.Scope, prepare); err != nil || got != other {
		t.Fatal("second", err)
	}
	if c.Refresh(ctx, other.Scope, other, func(context.Context, string) (memberhome.LoginIdentity, error) {
		if err := db.SetLoginTestPending(ctx, m.ID, 1); err != nil {
			t.Fatal(err)
		}
		return identity, nil
	}) == nil {
		t.Fatal("membership")
	}
	if err = db.SetLoginTestPending(ctx, m.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Wake(ctx, other.Scope, prepare); err == nil {
		t.Fatal("membership restored")
	}
}
