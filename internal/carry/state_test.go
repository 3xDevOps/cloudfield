package carry

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	got, err := NewService(readable, NoMarks{}, nil).StateOf(ctx, run)
	if err != nil || got != (State{Carried: true, Mode: ModeConfined, Sandbox: ModeConfined, Liftable: true}) {
		t.Fatalf("readable carried tree = %+v, %v", got, err)
	}

	off := State{Mode: ModeOff, Code: reason.NotCarried}
	for name, r := range map[string]*domain.Run{
		"received":              {ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-ada", AdoptionNeeded: true},
		"another member's home": {ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-bob"},
	} {
		got, err := NewService(readable, NoMarks{}, nil).StateOf(ctx, r)
		if err != nil || got != off {
			t.Fatalf("%s session of a carried tree = %+v, %v; want not carried", name, got, err)
		}
	}

	for name, st := range map[string]*stateStoreFake{
		"row":     {rowErr: unreadable},
		"sandbox": {row: carried, sandboxErr: unreadable},
		"lift":    {row: carried, ownerErr: unreadable},
	} {
		got, err := NewService(st, NoMarks{}, nil).StateOf(ctx, run)
		if !errors.Is(err, unreadable) {
			t.Fatalf("unreadable %s: err = %v, want the read error", name, err)
		}
		if got != off {
			t.Fatalf("unreadable %s: state = %+v, want off", name, got)
		}
	}
}

func TestStateOfNamesWhyATreeIsNotCarried(t *testing.T) {
	ctx := context.Background()
	run := &domain.Run{ID: "run-1", MemberID: "m-ada", HomeMemberID: "m-ada"}
	tree := func(state string) *store.CarriedTree {
		return &store.CarriedTree{MemberID: "m-ada", RootRunID: "run-1", State: state, Version: 1}
	}
	for name, c := range map[string]struct {
		row  *store.CarriedTree
		want State
	}{
		"no row":     {nil, State{Mode: ModeOff, Sandbox: ModeConfined, Code: reason.NotCarried}},
		"ask first":  {tree(store.CarriedAskFirst), State{Mode: ModeConfined, Sandbox: ModeConfined, Code: reason.AskFirst, Liftable: true}},
		"taken over": {tree(store.CarriedTakenOver), State{Mode: ModeOff, Sandbox: ModeConfined, Code: reason.TakenOver}},
	} {
		got, err := NewService(&stateStoreFake{row: c.row}, NoMarks{}, nil).StateOf(ctx, run)
		if err != nil || got != c.want {
			t.Fatalf("%s: state = %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}

func TestTreeStateCodesAreTheStoredStates(t *testing.T) {
	for code, stored := range map[reason.Reason]string{reason.AskFirst: store.CarriedAskFirst, reason.TakenOver: store.CarriedTakenOver} {
		if string(code) != stored {
			t.Fatalf("reason %q, stored state %q", code, stored)
		}
	}
}
