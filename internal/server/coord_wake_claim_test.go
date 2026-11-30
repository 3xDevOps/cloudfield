package server

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// claimFailsOnce fails the first ClaimRoomMessage once failing is set, as a
// busy database or a stopping server does.
type claimFailsOnce struct {
	*store.DB
	failing atomic.Bool
	failed  atomic.Bool
}

func (s *claimFailsOnce) ClaimRoomMessage(ctx context.Context, id string, now time.Time, force bool, decidedBy string) (bool, error) {
	if s.failing.Load() && s.failed.CompareAndSwap(false, true) {
		return false, errors.New("claimFailsOnce: database is locked")
	}
	return s.DB.ClaimRoomMessage(ctx, id, now, force, decidedBy)
}

// A wake notice whose line was typed is delivered, even when recording that
// fails once: the next sweep must not type the line again.
func TestAWakeNoticeTypedWhoseClaimFailsOnceIsNotTypedAgain(t *testing.T) {
	f := &noticeFixture{wakeServerFixture: newWakeServerFixture(t, false), waker: &noticeWaker{}}
	start := time.Now().UTC()
	f.now.Store(&start)
	claims := &claimFailsOnce{DB: f.db}
	rooms, err := collab.New(collab.Config{
		Store: claims, Runs: f.db, Workspaces: f.db, Bus: f.bus, Control: f.control, WorkerInterval: 10 * time.Millisecond,
		Now: func() time.Time { return *f.now.Load() },
		Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rooms.Close() })
	deps := Deps{Store: f.db, Control: f.control}
	svc, err := coord.New(coord.Config{Dir: filepath.Join(f.dir, "coord"), Store: f.db, Mail: f.db, Bus: f.bus, Peers: wakeNoPeers{},
		Waker: f.waker, WakeAdmission: newCoordWakeAdmission(deps), ReminderAdmission: newCoordReminderAdmission(deps), HoldWake: rooms.HoldWake})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	rooms.SetWaker(svc.TypeHeldWake)
	if _, err = svc.Provision(context.Background(), f.run.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.rooms, f.coord = rooms, svc

	f.takeControl(t)
	f.notice(t, 1)
	claims.failing.Store(true)
	later := f.now.Load().Add(collab.SteeringDelay + time.Second)
	f.now.Store(&later)
	_, first := rooms.DeliverDue(context.Background(), 0)
	_, second := rooms.DeliverDue(context.Background(), 0)
	if lines := f.waker.typed(); len(lines) != 1 {
		t.Fatalf("typed %q, want the line once; the claim failed %t, first sweep = %v, second sweep = %v",
			lines, claims.failed.Load(), first, second)
	}
	if rows := f.room(t); len(rows) != 1 || rows[0].State != store.RoomMessageSent {
		t.Fatalf("room = %+v; want the notice sent once its claim went through", rows)
	}
}
