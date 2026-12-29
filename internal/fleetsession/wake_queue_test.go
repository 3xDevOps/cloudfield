package fleetsession

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

func TestWakeQueueRestoresOriginalTurn(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.has(accountVM(accountTeamA, "lead", VMPaused), accountVM(accountTeamA, "helper", VMPaused), accountVM(accountTeamA, "mail", VMPaused), accountVM(accountTeamA, "person", VMPaused))
	a := b.open()
	asks := map[wakepool.ID]Ask{}
	var held []wakepool.Hold
	for i, name := range []string{"lead", "helper", "mail", "person"} {
		ask := accountAsk(accountTeamA, name, "wake", wakepool.Wake)
		ask.Unattended = name == "mail"
		ask.Now = ask.Now.Add(time.Duration(i) * time.Second)
		asks[ask.ID] = ask
		got, err := a.Begin(ask)
		if err != nil || got.Admitted != (i < 2) {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
		if got.Admitted {
			held = append(held, got.Hold)
		}
	}
	wantUse(t, a, 0, 2, 0, 2)
	a = b.open()
	wantUse(t, a, 0, 0, 2, 2)
	waiting := a.pool.Waiting()
	if len(waiting) != 2 || waiting[0].ID.Session != "person" || waiting[1].ID.Session != "mail" {
		t.Fatal(waiting)
	}
	if err := a.Failed(held[0]); err != nil {
		t.Fatal(err)
	}
	person := asks[waiting[0].ID]
	person.Now = person.Now.Add(30 * time.Second)
	got, err := a.Begin(person)
	if err != nil || !got.Measured || got.Wait != 30*time.Second {
		t.Fatal(got, err)
	}
	if again, err := a.Begin(person); err != nil || !again.Again || again.Measured {
		t.Fatal(again, err)
	}
	if err := a.Failed(waiting[1].Hold); err != nil {
		t.Fatal(err)
	}
	a = b.open()
	if _, err := a.Begin(asks[waiting[1].ID]); !errors.Is(err, wakepool.ErrStale) {
		t.Fatal(err)
	}
	if replay, err := a.Begin(person); err != nil || !replay.Unsettled || replay.Measured {
		t.Fatal(replay, err)
	}
	wantUse(t, a, 0, 0, 2, 2)
}

func TestWakeQueueRetainsPausedMemory(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.basis.Machine.MemoryBytes = 9 << 30
	b.has(accountVM(accountTeamA, "lead", VMPaused), accountVM(accountTeamA, "helper", VMPaused))
	a := b.open()
	ask := accountAsk(accountTeamA, "another", "create", wakepool.Start)
	b.shares[accountTeamA] = Share{Revision: "old", PartMilli: 3000}
	if _, err := a.Begin(ask); !errors.Is(err, ErrShareRevision) {
		t.Fatal(err)
	}
	b.shares[accountTeamA] = Share{Revision: b.basis.Revision, PartMilli: 3000}
	var refused *teamslice.Refused
	if _, err := a.Begin(ask); !errors.As(err, &refused) || refused.Class != teamslice.ClassMemory {
		t.Fatal(err)
	}
	b.basis.Machine.MemoryBytes = 10 << 30
	if got, err := a.Begin(ask); err != nil || !got.Admitted {
		t.Fatal(got, err)
	}
	wantUse(t, a, 0, 1, 0, 2)
}

func TestAbandonWakeAcrossRestart(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.has(accountVM(accountTeamA, "lead", VMPaused), accountVM(accountTeamA, "helper", VMPaused), accountVM(accountTeamA, "cancel", VMPaused), accountVM(accountTeamA, "drop", VMPaused))
	a := b.open()
	var holds []wakepool.Hold
	queued := time.Unix(95, 0)
	for i, name := range []string{"lead", "helper", "cancel", "drop"} {
		got, err := a.Begin(accountAsk(accountTeamA, name, "wake", wakepool.Wake))
		if err != nil || got.Admitted != (i < 2) {
			t.Fatal(got, err)
		}
		holds = append(holds, got.Hold)
	}
	a = b.open()
	a.parts.Path = t.TempDir()
	if _, ok, err := a.AbandonWake(holds[2], queued, queued.Add(30*time.Second)); err == nil || ok {
		t.Fatal("failed save reported abandonment", ok, err)
	}
	if len(a.pool.Waiting()) != 2 {
		t.Fatal("failed save lost a wait")
	}
	a.parts.Path = b.path
	for i, seconds := range []time.Duration{0, 0, 30, 12} {
		h := holds[i]
		now := queued.Add(seconds * time.Second)
		got, ok, err := a.AbandonWake(h, queued, now)
		if err != nil || ok != (i >= 2) || ok && (got.Hold != h || got.Wait != seconds*time.Second) {
			t.Fatal(got, ok, err)
		}
		a = b.open()
		if _, ok, err := a.AbandonWake(h, queued, now); err != nil || ok {
			t.Fatal(ok, err)
		}
	}
	wantUse(t, a, 0, 0, 2, 2)
	if len(a.pool.Waiting()) != 0 {
		t.Fatal(a.pool.Waiting())
	}
}

func TestWakeQueueConcurrentLastFloor(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.has(accountVM(accountTeamA, "lead", VMPaused), accountVM(accountTeamA, "first", VMPaused), accountVM(accountTeamA, "second", VMPaused))
	a := b.open()
	lead, err := a.Begin(accountAsk(accountTeamA, "lead", "wake", wakepool.Wake))
	if err != nil || !lead.Admitted {
		t.Fatal(lead, err)
	}
	type result struct {
		answer Answer
		err    error
	}
	results := make(chan result, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			got, err := a.Begin(accountAsk(accountTeamA, name, "wake", wakepool.Wake))
			results <- result{got, err}
		}()
	}
	var waiting wakepool.Hold
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !r.answer.Admitted {
			waiting = r.answer.Hold
		}
	}
	wantUse(t, a, 0, 2, 0, 1)
	if err := a.Failed(lead.Hold); err != nil {
		t.Fatal(err)
	}
	ask := accountAsk(accountTeamA, waiting.ID.Session, "wake", wakepool.Wake)
	now := ask.Now.Add(time.Second)
	go func() {
		ask.Now = now
		got, err := a.Begin(ask)
		results <- result{got, err}
	}()
	_, cancelled, err := a.AbandonWake(waiting, now.Add(-time.Second), now)
	r := <-results
	if err != nil || cancelled != errors.Is(r.err, wakepool.ErrStale) || cancelled == r.answer.Measured || !cancelled && r.err != nil {
		t.Fatal(cancelled, err, r)
	}
	a = b.open()
	if _, ok, err := a.AbandonWake(waiting, now, now); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestWakeQueueOlderSleeperAcrossRestart(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.basis.Settings.HostReserveMilliCores = 500
	b.has(accountVM(accountTeamA, "lead", VMPaused), accountVM(accountTeamA, "helper", VMPaused))
	a := b.open()
	lead, err := a.Begin(accountAsk(accountTeamA, "lead", "wake", wakepool.Wake))
	if err != nil || !lead.Admitted {
		t.Fatal(lead, err)
	}
	ask := accountAsk(accountTeamA, "helper", "resume", wakepool.Wake)
	ask.Generation = 2
	pending, err := a.Begin(ask)
	if err != nil || pending.Admitted {
		t.Fatal(pending, err)
	}
	a = b.open()
	waits := a.pool.Waiting()
	if len(waits) != 1 || waits[0].Hold != pending.Hold || !waits[0].Since.Equal(ask.Now) {
		t.Fatal(waits)
	}
	older := pending.Hold
	older.Generation = 1
	if _, ok, err := a.AbandonWake(older, ask.Now, ask.Now.Add(time.Second)); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := a.Failed(lead.Hold); err != nil {
		t.Fatal(err)
	}
	ask.Now = ask.Now.Add(12 * time.Second)
	got, err := a.Begin(ask)
	if err != nil || got.Hold != pending.Hold || !got.Admitted || !got.Measured || got.Wait != 12*time.Second {
		t.Fatal(got, err)
	}
	a = b.open()
	if err := a.Failed(got.Hold); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 0, 0, 0, 2)
	if err := a.Removed(ask.ID, 1); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 0, 0, 0, 1)
}
