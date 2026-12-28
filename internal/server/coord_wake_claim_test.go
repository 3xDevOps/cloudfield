package server

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// claimFixture is a notice fixture whose room claims through a store that
// fails one claim once armed.
func claimFixture(t *testing.T) (*noticeFixture, *claimFailsOnce) {
	t.Helper()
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

	return f, claims
}

// due moves the clock past the notice's delay and delivers what is due.
func (f *noticeFixture) due() error {
	later := f.now.Load().Add(collab.SteeringDelay + time.Second)
	f.now.Store(&later)
	_, err := f.rooms.DeliverDue(context.Background(), 0)
	return err
}

// A wake notice whose line was typed is delivered, even when recording that
// fails once: the next sweep must not type the line again.
func TestAWakeNoticeTypedWhoseClaimFailsOnceIsNotTypedAgain(t *testing.T) {
	f, claims := claimFixture(t)
	f.takeControl(t)
	f.notice(t, 1)
	claims.failing.Store(true)
	first := f.due()
	second := f.due()
	if lines := f.waker.typed(); len(lines) != 1 {
		t.Fatalf("typed %q, want the line once; the claim failed %t, first sweep = %v, second sweep = %v",
			lines, claims.failed.Load(), first, second)
	}
	if rows := f.room(t); len(rows) != 1 || rows[0].State != store.RoomMessageSent {
		t.Fatalf("room = %+v; want the notice sent once its claim went through", rows)
	}
}

// A wake that typed nothing has left nothing to repeat: when its claim
// failed, the next sweep asks again and types for mail that arrived since.
func TestAWakeNoticeThatTypedNothingIsAskedAgainAfterAFailedClaim(t *testing.T) {
	f, claims := claimFixture(t)
	f.takeControl(t)
	f.notice(t, 1)
	f.readMail(t)
	claims.failing.Store(true)
	first := f.due()
	if lines := f.waker.typed(); len(lines) != 0 || !claims.failed.Load() {
		t.Fatalf("typed %q with the mail read, claim failed %t, sweep = %v; want nothing typed and the claim failed", lines, claims.failed.Load(), first)
	}
	f.mail(t, "arrived-since")
	second := f.due()
	if lines := f.waker.typed(); len(lines) != 1 {
		t.Fatalf("typed %q after new mail, sweep = %v; want the line once", lines, second)
	}
	if rows := f.room(t); len(rows) != 1 || rows[0].State != store.RoomMessageSent {
		t.Fatalf("room = %+v; want the one notice sent", rows)
	}
}
