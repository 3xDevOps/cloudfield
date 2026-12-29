package workercheck

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestTwoTeamGrantAtLimit(t *testing.T) {
	store := &failingStore{}
	d := newDialer(t, store)
	a := d.open(d.assign(dialA, "a.example.test:443", 1, 1))
	b := d.open(d.assign(dialB, "b.example.test:443", 1, 1))
	if err := d.limits(dialA, 1); err != nil {
		t.Fatal(err)
	}
	create := func(l *Link, session, id string, cpu int64) (Created, error) {
		t.Helper()
		r := ask(session)
		r.Shape.CPUMillis = cpu
		grant, err := placementv1.Sign(d.s.placement, placementv1.Grant{
			Version: 1, Cell: "c", Worker: "w", Team: l.Team.String(), Controller: l.Controller, Epoch: l.Epoch,
			Session: session, Kind: r.Kind, Generation: 1, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
			GrantID: id, IssuedAt: signed.At(t0), CreateBy: signed.At(t0.Add(time.Minute)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return d.w.Create(l, grant, r, t0)
	}
	first, err := create(a, "one", "grant00000000001", 2000)
	if err != nil || first.Repeat || len(store.VMs) != 1 {
		t.Fatalf("at limit: %+v, %v, records %d", first, err, len(store.VMs))
	}
	before := slices.Clone(store.VMs)
	if _, err = create(a, "two", "grant00000000002", 2001); !errors.Is(err, ErrOverLimits) {
		t.Fatalf("above limit: %v", err)
	}
	again, err := create(a, "one", "grant00000000001", 2000)
	if err != nil || !again.Repeat || !reflect.DeepEqual(first.Admission, again.Admission) || !reflect.DeepEqual(store.VMs, before) {
		t.Fatalf("retry: %+v, %v, records %+v", again, err, store.VMs)
	}
	other, err := create(b, "one", "grant00000000003", 2001)
	if err != nil || other.Repeat || len(store.VMs) != 2 {
		t.Fatalf("second team: %+v, %v, records %+v", other, err, store.VMs)
	}
}

type teamFreezes struct {
	calls chan teamkey.Key
	thaws []teamkey.Key
}

func (s *teamFreezes) Freeze(_ context.Context, k teamkey.Key) error {
	s.calls <- k
	return nil
}

func (s *teamFreezes) Thaw(k teamkey.Key) error {
	s.thaws = append(s.thaws, k)
	return nil
}

func TestTwoTeamLinkGap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		planned bool
		grace   time.Duration
	}{
		{"disconnect", false, DefaultFenceTimes.LinkGrace},
		{"restart", true, DefaultFenceTimes.PlannedGap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &failingStore{}
			d := newDialer(t, store)
			target := d.assign(dialA, "a.example.test:443", 1, 1)
			a := d.open(target)
			b := d.open(d.assign(dialB, "b.example.test:443", 1, 1))
			d.resident(a)
			d.resident(b)
			before := slices.Clone(store.VMs)
			machine := &teamFreezes{calls: make(chan teamkey.Key, 2)}
			f, err := NewFence(DefaultFenceTimes, machine, &fakeTaps{})
			if err != nil {
				t.Fatal(err)
			}
			f.Guard(d.w)
			f.Watch(a.Team, t0)
			f.Watch(b.Team, t0)
			if err := f.Heartbeat(a.Team, t0, tc.planned); err != nil {
				t.Fatal(err)
			}
			d.w.CloseLink(a)
			for _, elapsed := range []time.Duration{tc.grace - time.Nanosecond, tc.grace} {
				now := t0.Add(elapsed)
				if err := f.Heartbeat(b.Team, now, false); err != nil {
					t.Fatal(err)
				}
				if err := f.Tick(t.Context(), now); err != nil {
					t.Fatal(err)
				}
				if elapsed < tc.grace && (len(machine.calls) != 0 || !f.Forwarding(a.Team)) {
					t.Fatal("held before grace elapsed")
				}
				if f.State(b.Team) != FenceOpen || !d.w.Current(b) {
					t.Fatal("second team interrupted")
				}
			}
			if len(machine.calls) != 1 || <-machine.calls != a.Team || !f.Frozen(a.Team) || f.Forwarding(a.Team) {
				t.Fatal("expected only the disconnected team frozen")
			}
			now := t0.Add(tc.grace)
			if err := f.Thaw(d.w, a, now); !errors.Is(err, ErrLinkClosed) || !f.Frozen(a.Team) || len(machine.thaws) != 0 {
				t.Fatalf("old link thaw: %v, thaws %v", err, machine.thaws)
			}
			if !reflect.DeepEqual(before, store.VMs) {
				t.Fatalf("records changed: %+v", store.VMs)
			}
			done, beginErr := f.Begin(b.Team)
			if beginErr != nil {
				t.Fatal(beginErr)
			}
			defer done()
			if err := d.create(b, "next"); err != nil {
				t.Fatal(err)
			}
			if len(store.VMs) != 3 || !f.Frozen(a.Team) {
				t.Fatalf("after second team create: %+v", store.VMs)
			}
			if err := f.Thaw(d.w, d.open(target), now); err != nil || !f.Forwarding(a.Team) || !slices.Equal(machine.thaws, []teamkey.Key{a.Team}) {
				t.Fatalf("reconnect: %v, thaws %v", err, machine.thaws)
			}
		})
	}
}
