package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func TestPeerConcurrentLimitSurvivesRestart(t *testing.T) {
	f := newPeerFixture(t)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			r := f.r
			r.Key = fmt.Sprint(i)
			r.Topic = "topic-" + r.Key
			_, fresh, err := f.Reserve(t.Context(), f.b, r)
			if err != nil && !errors.Is(err, peer.ErrUnavailable) || fresh != (err == nil) {
				t.Errorf("attempt %d: fresh=%v err=%v", i, fresh, err)
			}
		})
	}
	wg.Wait()
	f.count(t, "peer_request", 3)
	var path string
	if err := f.DB.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.DB = db
	f.r.Topic, f.r.Key = "another", "new"
	if _, fresh, err := f.Reserve(t.Context(), f.b, f.r); fresh || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("after restart fresh=%v err=%v", fresh, err)
	}
	f.count(t, "peer_request", 3)
}

func TestPeerCacheHitRowFollowsOriginalPurge(t *testing.T) {
	f := newPeerFixture(t)
	original := f.answer(t)
	f.now = f.now.Add(time.Minute)
	f.r.Key = "reuse"
	hit, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || hit.ID == original || hit.State != "answered" {
		t.Fatalf("hit %+v fresh=%v err=%v", hit, fresh, err)
	}
	retry, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || retry.ID != hit.ID || retry.Answer == nil {
		t.Fatalf("retry %+v fresh=%v err=%v", retry, fresh, err)
	}
	f.count(t, "peer_answer", 1)
	f.count(t, "peer_read", 1)
	f.count(t, "peer_request", 2)
	if _, err = f.DB.db.Exec("UPDATE peer_request SET revoked=1 WHERE id=?", original); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_answer", 0)
	for _, id := range []string{original, hit.ID} {
		got, err := f.Result(t.Context(), f.b, id)
		if err != nil || got.State != "unavailable" || got.Answer != nil {
			t.Fatalf("result %+v %v", got, err)
		}
	}
}

func TestPeerCacheRechecksAllSources(t *testing.T) {
	f := newPeerFixture(t)
	f.answer(t)
	f.r.Key = "second"
	f.Check = func(_ context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
		if len(reads) > 0 {
			return peer.ErrUnavailable
		}
		return nil
	}
	got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("denied %+v fresh=%v %v", got, fresh, err)
	}
	f.count(t, "peer_request", 2)
	f.count(t, "peer_answer", 0)
}

func TestPeerMissesCountTowardQuota(t *testing.T) {
	f := newPeerFixture(t)
	f.r.To = "mem-not-enrolled"
	for i := range 3 {
		f.r.Key = fmt.Sprint(i)
		f.r.Topic = "topic-" + f.r.Key
		got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
		if err != nil || fresh || got.State != "unavailable" {
			t.Fatalf("attempt %d %+v %v %v", i, got, fresh, err)
		}
	}
	f.r.Key, f.r.Topic = "four", "four"
	if _, _, err := f.Reserve(t.Context(), f.b, f.r); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("fourth err=%v", err)
	}
	f.count(t, "peer_request", 3)
}

func TestPeerCacheWindowIncludesPolicyChecks(t *testing.T) {
	for _, tc := range []struct {
		name           string
		start, advance time.Duration
	}{
		{"ten minutes", 10*time.Minute - time.Nanosecond, time.Nanosecond},
		{"request deadline", time.Minute, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPeerFixture(t)
			original := f.answer(t)
			f.now = f.now.Add(tc.start)
			f.r.Key = "reuse"
			f.Check = func(_ context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
				if len(reads) > 0 {
					f.now = f.now.Add(tc.advance)
				}
				return nil
			}
			got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
			if err != nil || fresh || got.State != "unavailable" || got.Answer != nil {
				t.Fatalf("reuse %+v %v %v", got, fresh, err)
			}
			f.r.Key = "ask-1"
			got, fresh, err = f.Reserve(t.Context(), f.b, f.r)
			if err != nil || fresh || got.ID != original || got.Answer == nil {
				t.Fatalf("original %+v %v %v", got, fresh, err)
			}
		})
	}
}

func TestFYITopicUsesStandardCooldownBothWays(t *testing.T) {
	tx := limitsTx(t)
	now := time.Now()
	row := limitRequest()
	row.request.Kind, row.effective, row.state, row.visible = "fyi", "fyi", "pending", true
	row.expires = now.Add(24 * time.Hour)
	row.insert(t, tx, now)
	for range 2 {
		ask := row
		ask.request.Kind, ask.effective, ask.request.Key = "preference", "preference", "next"
		ask.check(t, tx, now.Add(29*time.Minute), "", peer.ErrUnavailable)
		ask.check(t, tx, now.Add(30*time.Minute), "", nil)
		row.request.To, row.binding.Member = row.binding.Member, row.request.To
	}
}
