package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	lr "github.com/cloudfield-ai/cloudfield/internal/scheduler/loginrefresh"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type lostLoginReply struct{ lr.Store }

func (s lostLoginReply) CompareAndSwap(ctx context.Context, g lr.Grant, from, to lr.State, next int64, home string) (bool, error) {
	ok, err := s.Store.CompareAndSwap(ctx, g, from, to, next, home)
	if ok && to == lr.Ready {
		return false, context.DeadlineExceeded
	}
	return ok, err
}

func TestLoginRevisionLifecycle(t *testing.T) {
	ctx := context.Background()
	path := store.LoginTestDBPath(t)
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	member := store.LoginTestMember(t, db)
	login := store.AddTestLogin(t, db, member.ID, "work")
	homes, err := memberhome.NewLogins(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scope := lr.Scope{Team: "one", Member: member.ID, Provider: login.Agent, Login: login.ID}
	g := lr.Grant{Scope: scope, Version: 1, Revision: 1}
	operation := func() *store.LoginRevision {
		r, e := db.LoginRevision(scope, g)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	stage := func(r *store.LoginRevision) string {
		if _, e := homes.Add(member.ID, login.Agent, r.StageID()); e != nil {
			t.Fatal(e)
		}
		return string(r.StageID())
	}
	initial := operation()
	stage(initial)
	if err = initial.Enroll(ctx); err != nil {
		t.Fatal(err)
	}
	if err = operation().Enroll(ctx); err == nil {
		t.Fatal("duplicate enrollment")
	}
	other := g
	other.Team = "two"
	if _, err = db.LoginRevision(scope, other); err == nil {
		t.Fatal("team selection")
	}
	other = g
	other.Version++
	if _, err = db.LoginRevision(scope, other); err == nil {
		t.Fatal("version")
	}
	refresh := operation()
	gate := lr.Gate{Selected: scope, Store: refresh}
	err = gate.Refresh(ctx, g, func(context.Context) (string, error) {
		stage(refresh)
		return "", context.Canceled
	})
	if !errors.Is(err, lr.ErrUnavailable) {
		t.Fatal("interrupted stage", err)
	}
	reopen := func() {
		if e := db.Close(); e != nil {
			t.Fatal(e)
		}
		db, err = store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	defer func() {
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, err = operation().Current(ctx); err == nil {
		t.Fatal("pending read")
	}
	replacement := operation()
	gate.Store = lostLoginReply{replacement}
	if err = gate.Refresh(ctx, g, func(context.Context) (string, error) {
		t.Fatal("repeated stage")
		return "", nil
	}); !errors.Is(err, lr.ErrUnavailable) {
		t.Fatal(err)
	}
	if err = gate.Replace(ctx, g, lr.Pending, stage(replacement)); !errors.Is(err, lr.ErrUnavailable) {
		t.Fatal(err)
	}
	reopen()
	if _, err = operation().Current(ctx); err == nil {
		t.Fatal("previous revision")
	}
	g.Revision++
	current := operation()
	if id, e := current.Current(ctx); e != nil || id != replacement.StageID() {
		t.Fatal("published home", e)
	}
	for _, retired := range []*store.LoginRevision{initial, refresh} {
		if err = homes.Remove(member.ID, login.Agent, retired.StageID()); err != nil {
			t.Fatal(err)
		}
	}
	gate.Store = current
	if err = gate.Disconnect(ctx, g, lr.Ready); err != nil {
		t.Fatal(err)
	}
	if err = gate.Disconnect(ctx, g, lr.Ready); err == nil {
		t.Fatal("duplicate disconnect")
	}
	g.Revision++
	reconnect := operation()
	gate.Store = reconnect
	if err = gate.Replace(ctx, g, lr.Disconnected, stage(reconnect)); err != nil {
		t.Fatal(err)
	}
	g.Revision++
	writer := operation()
	gate.Store = writer
	err = gate.Refresh(ctx, g, func(context.Context) (string, error) {
		home := stage(writer)
		if e := db.DeleteAgentLogin(ctx, member.ID, login.Agent, login.ID); e != nil {
			t.Fatal(e)
		}
		if _, e := db.AddAgentLogin(ctx, login, ""); e != nil {
			t.Fatal(e)
		}
		return home, nil
	})
	if !errors.Is(err, lr.ErrUnavailable) {
		t.Fatal("changed selection", err)
	}
	if _, err = writer.Current(ctx); err == nil {
		t.Fatal("previous selection")
	}
	if err = operation().Enroll(ctx); err == nil {
		t.Fatal("repeated enrollment")
	}
	if err = homes.Remove(member.ID, login.Agent, writer.StageID()); err != nil {
		t.Fatal(err)
	}
	g.Revision++
	renewed := operation()
	gate.Store = renewed
	if err = gate.Replace(ctx, g, lr.Disconnected, stage(renewed)); err != nil {
		t.Fatal(err)
	}
	g.Revision++
	active := operation()
	gate.Store = active
	err = gate.Refresh(ctx, g, func(context.Context) (string, error) {
		home := stage(active)
		for _, pending := range []int{1, 0} {
			if e := db.SetLoginTestPending(ctx, member.ID, pending); e != nil {
				t.Fatal(e)
			}
		}
		return home, nil
	})
	if !errors.Is(err, lr.ErrUnavailable) {
		t.Fatal("membership change", err)
	}
	if _, err = active.Current(ctx); err == nil {
		t.Fatal("previous membership")
	}
	if err = homes.Remove(member.ID, login.Agent, active.StageID()); err != nil {
		t.Fatal(err)
	}
}

func TestLoginRevisionWriters(t *testing.T) {
	db := store.OpenLoginTestDB(t)
	ctx := context.Background()
	member := store.LoginTestMember(t, db)
	homes, err := memberhome.NewLogins(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"work", "spare"} {
		login := store.AddTestLogin(t, db, member.ID, name)
		scope := lr.Scope{Team: "one", Member: member.ID, Provider: login.Agent, Login: login.ID}
		g := lr.Grant{Scope: scope, Version: 1, Revision: 1}
		initial, e := db.LoginRevision(scope, g)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = homes.Add(member.ID, login.Agent, initial.StageID()); e != nil {
			t.Fatal(e)
		}
		if e = initial.Enroll(ctx); e != nil {
			t.Fatal(e)
		}
		results := make(chan error, 2)
		stages := make(chan struct{}, 2)
		for range 2 {
			writer, e := db.LoginRevision(scope, g)
			if e != nil {
				t.Fatal(e)
			}
			go func() {
				gate := lr.Gate{Selected: scope, Store: writer}
				results <- gate.Refresh(ctx, g, func(context.Context) (string, error) {
					stages <- struct{}{}
					_, err := homes.Add(member.ID, login.Agent, writer.StageID())
					return string(writer.StageID()), err
				})
			}()
		}
		a, b := <-results, <-results
		if (a == nil) == (b == nil) || len(stages) != 1 {
			t.Fatalf("refresh results %v, %v, stages %d", a, b, len(stages))
		}
		g.Revision++
		reader, e := db.LoginRevision(scope, g)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = reader.Current(ctx); e != nil {
			t.Fatal(e)
		}
	}
}
