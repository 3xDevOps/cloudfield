package workerplacement

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// A create whose answer was lost is stored as made on its caller's word,
// which is the worker's own record, and its first boot then goes out as
// the call that was stored, also under a reservation closed since.
// Nothing is stored for a create that never left.
func TestSettleStoresALostAnswerAsMade(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.placer(teamA).Settle("run-1", 1); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Settle of a create that never left: %v", err)
	}
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	for range 2 {
		if r, err := s.placer(teamA).Settle("run-1", 1); err != nil || r.Create.State != hostcall.StatusDone || r.Closed {
			t.Fatalf("Settle = %+v, %v", r, err)
		}
	}
	if reply, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone || s.machine.booted != 1 {
		t.Fatalf("FirstBoot of the settled create = %v, %v", reply, err)
	}

	closed := newSite(t)
	closed.machine.lose = true
	if _, err := closed.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	closed.clock = start.Add(placementv1.Life + time.Second)
	if _, err := closed.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	if _, err := closed.placer(teamA).FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrExpired) {
		t.Fatalf("FirstBoot of a closed create with no answer: %v", err)
	}
	if r, err := closed.placer(teamA).Settle("run-1", 1); err != nil || r.Create.State != hostcall.StatusDone || !r.Closed {
		t.Fatalf("Settle under a closed reservation = %+v, %v", r, err)
	}
	if _, err := closed.placer(teamA).FirstBoot(t.Context(), "run-1", 1); err != nil || closed.machine.booted != 1 {
		t.Fatalf("FirstBoot of the settled create: %v, booted %d", err, closed.machine.booted)
	}
}

// Close closes a reservation only past its create's time to start, once,
// and no create leaves under it afterwards.
func TestCloseStopsACreateThatNeverLeft(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.placer(teamA).Close("run-1", 1); err == nil || s.kept().Closed {
		t.Fatalf("Close within the time to start: %v", err)
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	saves := s.store.saves
	for range 2 {
		if r, err := s.placer(teamA).Close("run-1", 1); err != nil || !r.Closed || r.Create.State != "" {
			t.Fatalf("Close = %+v, %v", r, err)
		}
	}
	s.clock = start
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create under a closed reservation: %v", err)
	}
	if s.store.saves != saves+1 || len(s.machine.calls) != 0 {
		t.Fatalf("%d saves and %d calls after the close; want one save and no call", s.store.saves-saves, len(s.machine.calls))
	}
}
