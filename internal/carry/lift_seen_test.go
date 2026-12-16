package carry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/store"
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
