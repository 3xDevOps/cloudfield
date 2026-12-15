package carry

import (
	"context"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type stateStoreFake struct {
	store.CarryStore
	row        *store.CarriedTree
	rowErr     error
	sandboxErr error
	ownerErr   error
}

func (f *stateStoreFake) CarriedTreeOf(context.Context, domain.MemberID, domain.RunID) (*store.CarriedTree, error) {
	if f.rowErr != nil {
		return nil, f.rowErr
	}
	if f.row == nil {
		return nil, store.ErrNotFound
	}
	return f.row, nil
}

func (f *stateStoreFake) NewestCarrySandbox(_ context.Context, run domain.RunID) (store.CarrySandbox, error) {
	if f.sandboxErr != nil {
		return store.CarrySandbox{}, f.sandboxErr
	}
	return store.CarrySandbox{RunID: run, Sandbox: "sb-1", Confined: true}, nil
}

func (f *stateStoreFake) CarryTreeOwner(_ context.Context, run domain.RunID) (domain.RunID, domain.MemberID, error) {
	if f.ownerErr != nil {
		return "", "", f.ownerErr
	}
	return run, "m-ada", nil
}

func (f *stateStoreFake) CarryLifted(context.Context, domain.MemberID, domain.RunID) (store.CarryLift, bool, error) {
	return store.CarryLift{}, false, nil
}

func TestStateOfUnreadableIsOff(t *testing.T) {
	ctx := context.Background()
	run := &domain.Run{ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-ada"}
	carried := &store.CarriedTree{MemberID: "m-ada", RootRunID: "run-1", State: store.CarriedCarried, Version: 1}
	unreadable := errors.New("disk I/O error")

	readable := &stateStoreFake{row: carried}
	got, err := NewService(readable, NoMarks{}, nil).treeStateOf(ctx, run)
	if err != nil || got != (treeState{Carried: true, Mode: ModeConfined, Liftable: true}) {
		t.Fatalf("readable carried tree = %+v, %v", got, err)
	}

	for name, r := range map[string]*domain.Run{
		"received":              {ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-ada", AdoptionNeeded: true},
		"another member's home": {ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-bob"},
	} {
		got, err := NewService(readable, NoMarks{}, nil).treeStateOf(ctx, r)
		if err != nil || got != (treeState{Mode: ModeOff}) {
			t.Fatalf("%s session of a carried tree = %+v, %v; want not carried", name, got, err)
		}
	}

	for name, st := range map[string]*stateStoreFake{
		"row":     {rowErr: unreadable},
		"sandbox": {row: carried, sandboxErr: unreadable},
		"lift":    {row: carried, ownerErr: unreadable},
	} {
		got, err := NewService(st, NoMarks{}, nil).treeStateOf(ctx, run)
		if !errors.Is(err, unreadable) {
			t.Fatalf("unreadable %s: err = %v, want the read error", name, err)
		}
		if got != (treeState{Mode: ModeOff}) {
			t.Fatalf("unreadable %s: state = %+v, want off", name, got)
		}
	}
}
