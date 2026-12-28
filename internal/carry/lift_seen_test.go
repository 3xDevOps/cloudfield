package carry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// takeOverFirst is a store whose next lift finds the tree taken over by
// another device after the lift read its mode.
type takeOverFirst struct {
	store.CarryStore
	db   *store.DB
	take store.CarryWrite
}

func (s *takeOverFirst) LiftCarry(ctx context.Context, l store.CarryLift) error {
	if _, err := s.db.SetCarriedTree(ctx, s.take); err != nil {
		return err
	}
	return s.CarryStore.LiftCarry(ctx, l)
}

// TestALiftWithNoVersionDoesNotLandOnATreeTakenOverMeanwhile: a lift
// that names no version of the mark, such as the cloudfield CLI's, is
// refused when another device takes the tree over between its read of
// the mark and its write, and the tree is not lifted.
func TestALiftWithNoVersionDoesNotLandOnATreeTakenOverMeanwhile(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	st := &takeOverFirst{CarryStore: f.db, db: f.db, take: store.CarryWrite{Member: f.owner.ID, Run: r.ID, To: store.CarriedTakenOver,
		Source: store.CarrySourcePerson, Device: "dev-phone", At: f.now}}
	carried := st.take
	carried.To = store.CarriedCarried
	row, err := f.db.SetCarriedTree(ctx, carried)
	if err != nil {
		t.Fatal(err)
	}
	st.take.Version = row.Version
	svc := carry.NewService(st, f.marks, f.sink)
	svc.SetSessions(f.sessions)
	svc.SetNow(func() time.Time { return f.now })
	if err = svc.Lift(ctx, r.ID, person(f.owner), nil); !errors.Is(err, store.ErrCarryChanged) {
		t.Fatalf("lift = %v, want store.ErrCarryChanged", err)
	}
	if _, lifted, err := f.db.CarryLifted(ctx, f.owner.ID, r.ID); err != nil || lifted {
		t.Fatalf("the taken-over tree is lifted %v, %v; want not", lifted, err)
	}
}

// TestALiftRefusedInCIFallbackSaysWhy: the owner's lift of a carried
// session whose sandbox started restricted but whose repository's GitHub
// Actions keep it in fallback is refused with that reason, not as a
// session that is not carried.
func TestALiftRefusedInCIFallbackSaysWhy(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	f.svc.SetCI(ciFake{reason: "ci_write", fallback: true})
	err := f.svc.Lift(ctx, r.ID, person(f.owner), nil)
	want := "lift: session " + string(r.ID) + " runs as a carried session, but GitHub Actions can write to the repository, so it cannot be allowed to merge by itself; " +
		"allow each of its merge requests on Needs you, from the Cloudfield app or the cloudfield CLI on a signed-in device"
	var refusal *carry.RefusedError
	if !errors.As(err, &refusal) || !errors.Is(err, carry.ErrNotConfined) || refusal.Message != want {
		t.Fatalf("lift = %v, want %q", err, want)
	}
}

// TestALiftOfACarriedSessionRunningOrdinarySaysWhy: the owner's lift of a
// carried session whose sandbox started ordinary for a recorded reason,
// such as GitHub Actions that can write, says it runs with their GitHub
// login and why; one whose sandbox started before the mark is told it is
// not a carried session.
func TestALiftOfACarriedSessionRunningOrdinarySaysWhy(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.run(t, f.owner.ID)
	f.marks.Mark(r.ID, true)
	f.start(t, r.ID, "sb-ci", false, reason.CIWrite)
	want := "lift: session " + string(r.ID) + " is carried but runs as an ordinary session, with your GitHub login, because GitHub Actions can write to the repository; " +
		"it merges with that login, so there is nothing to allow"
	var refusal *carry.RefusedError
	if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); !errors.As(err, &refusal) || !errors.Is(err, carry.ErrNotConfined) || refusal.Message != want {
		t.Fatalf("lift = %v, want %q", err, want)
	}
	before := f.run(t, f.owner.ID)
	f.start(t, before.ID, "sb-before", false, "")
	f.marks.Mark(before.ID, true)
	if err := f.svc.Lift(ctx, before.ID, person(f.owner), nil); !errors.As(err, &refusal) || refusal.Message != "lift: session "+string(before.ID)+" is not a carried session" {
		t.Fatalf("lift of a session whose sandbox started before the mark = %v", err)
	}
}
