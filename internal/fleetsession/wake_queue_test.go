package fleetsession

import (
	"errors"
	"slices"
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
	names := []string{"lead", "helper", "cancel", "drop", "retry"}
	for _, name := range names {
		b.census.Sessions = append(b.census.Sessions, accountVM(accountTeamA, name, VMPaused))
	}
	a := b.open()
	queued := time.Unix(95, 0).UTC()
	var holds []wakepool.Hold
	var week wakepool.Week
	begin := func(name string, requested, now time.Time) Answer {
		t.Helper()
		ask := accountAsk(accountTeamA, name, "wake", wakepool.Wake)
		ask.Requested, ask.Now = requested, now
		got, err := a.Begin(ask)
		if err != nil {
			t.Fatal(err)
		}
		if got.Measured {
			week, err = week.Add(got.Wait)
			if err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	for i, name := range names {
		got := begin(name, queued, queued.Add(5*time.Second))
		if got.Admitted != (i < 2) {
			t.Fatal(got)
		}
		holds = append(holds, got.Hold)
	}
	a = b.open()
	later := queued.Add(7 * time.Second)
	if got := begin("cancel", later, later); got.Admitted || got.Hold != holds[2] {
		t.Fatal(got)
	}
	a.parts.Path = t.TempDir()
	if _, ok, err := a.AbandonWake(holds[2], "wake", WakeCancelled, queued.Add(30*time.Second)); err == nil || ok {
		t.Fatal("failed save reported abandonment", ok, err)
	}
	if len(a.pool.Waiting()) != 3 || len(a.WakeReceipts(accountTeamA)) != 0 {
		t.Fatal("failed save changed queue")
	}
	a.parts.Path = b.path
	var want []WakeReceipt
	for _, tc := range []struct {
		i      int
		reason WakeEnd
		wait   time.Duration
	}{
		{0, WakeCancelled, 10 * time.Second},
		{1, WakeDropped, 11 * time.Second},
		{3, WakeDropped, 12 * time.Second},
		{2, WakeCancelled, 30 * time.Second},
	} {
		h, now := holds[tc.i], queued.Add(tc.wait)
		got, ok, err := a.AbandonWake(h, "wake", tc.reason, now)
		if err != nil || ok != (tc.i >= 2) {
			t.Fatal(got, ok, err)
		}
		if ok {
			if got.Order == 0 || got.Hold != h || got.Requested != queued || got.Ended != now || got.Reason != tc.reason || got.Abandoned().Wait != tc.wait {
				t.Fatal(got)
			}
			// Drop completes before cancel, but cancel asked first.
			want = slices.Insert(want, 0, got)
		}
		a = b.open()
		if _, ok, err := a.AbandonWake(h, "wake", WakeCancelled, now.Add(time.Hour)); err != nil || ok {
			t.Fatal(ok, err)
		}
		if pending := a.WakeReceipts(accountTeamA); !slices.Equal(pending, want) || len(a.WakeReceipts(accountTeamB)) != 0 {
			t.Fatal(pending)
		}
	}
	if week != (wakepool.Week{Wakes: 2}) {
		t.Fatal(week)
	}
	wantUse(t, a, 0, 0, 2, 3)
	if err := a.Failed(holds[0]); err != nil {
		t.Fatal(err)
	}
	now := queued.Add(31 * time.Second)
	if got := begin("retry", queued, now); !got.Measured || got.Wait != 26*time.Second {
		t.Fatal(got)
	}
	a = b.open()
	if got := begin("retry", queued, now); !got.Unsettled || got.Measured || week != (wakepool.Week{Wakes: 3, Slow: 1}) {
		t.Fatal(got, week)
	}
	if len(a.pool.Waiting()) != 0 {
		t.Fatal(a.pool.Waiting())
	}
	a.parts.Path = t.TempDir()
	if err := a.AcknowledgeWake(want[0].Hold, want[0].Key, want[0].Order); err == nil || !slices.Equal(a.WakeReceipts(accountTeamA), want) {
		t.Fatal("failed acknowledgement lost receipts", err)
	}
	a = b.open()
	for _, r := range []WakeReceipt{want[0], want[0], want[1]} {
		if err := a.AcknowledgeWake(r.Hold, r.Key, r.Order); err != nil {
			t.Fatal(err)
		}
		a = b.open()
		if r == want[0] && !slices.Equal(a.WakeReceipts(accountTeamA), want[1:]) {
			t.Fatal(a.WakeReceipts(accountTeamA))
		}
	}
	if pending := a.WakeReceipts(accountTeamA); len(pending) != 0 {
		t.Fatal(pending)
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
			ask := accountAsk(accountTeamA, name, "wake", wakepool.Wake)
			ask.Requested = ask.Now
			got, err := a.Begin(ask)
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
	_, cancelled, cancelErr := a.AbandonWake(waiting, "wake", WakeCancelled, now)
	r := <-results
	if cancelErr != nil || cancelled != errors.Is(r.err, wakepool.ErrStale) || cancelled == r.answer.Measured || !cancelled && r.err != nil {
		t.Fatal(cancelled, cancelErr, r)
	}
	a = b.open()
	if pending := a.WakeReceipts(accountTeamA); (len(pending) == 1) != cancelled || len(pending) > 1 {
		t.Fatal(pending, cancelled)
	}
	if _, ok, err := a.AbandonWake(waiting, ask.Key, WakeDropped, now); err != nil || ok {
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
	if _, ok, err := a.AbandonWake(older, ask.Key, WakeCancelled, ask.Now.Add(time.Second)); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := a.Failed(lead.Hold); err != nil {
		t.Fatal(err)
	}
	ask.Now = ask.Now.Add(12 * time.Second)
	got, retryErr := a.Begin(ask)
	if retryErr != nil || got.Hold != pending.Hold || !got.Admitted || !got.Measured || got.Wait != 12*time.Second {
		t.Fatal(got, retryErr)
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

func TestWakeQueueReceiptsSurviveReplacement(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.basis.Settings.HostReserveMilliCores = 500
	busy := accountVM(accountTeamA, "busy", VMAwake)
	b.has(busy, accountVM(accountTeamA, "helper", VMPaused))
	a := b.open()
	ask := accountAsk(accountTeamA, "helper", "first", wakepool.Wake)
	ask.Requested = ask.Now
	var receipts []WakeReceipt
	for _, key := range []string{"first", "second"} {
		ask.Key = key
		got, err := a.Begin(ask)
		if err != nil || got.Admitted {
			t.Fatal(got, err)
		}
		if _, ok, endErr := a.AbandonWake(got.Hold, ask.Key, "", ask.Now); endErr == nil || ok {
			t.Fatal("missing decision", ok, endErr)
		}
		r, ok, err := a.AbandonWake(got.Hold, ask.Key, WakeCancelled, ask.Now.Add(time.Second))
		if err != nil || !ok || r.Key != key {
			t.Fatal(r, ok, err)
		}
		receipts = append(receipts, r)
		ask.Now = ask.Now.Add(2 * time.Second)
		ask.Requested = ask.Now
	}
	ask.Key = "third"
	ask.Requested = time.Time{}
	got, err := a.Begin(ask)
	if err != nil || got.Admitted {
		t.Fatal(got, err)
	}
	if _, ok, err := a.AbandonWake(got.Hold, ask.Key, WakeDropped, ask.Now); err == nil || ok {
		t.Fatal("missing queue time", ok, err)
	}
	b.has(busy)
	a = b.open()
	if retired, err := a.Retire(ask.ID); err != nil || !retired {
		t.Fatal(retired, err)
	}
	a = b.open()
	if pending := a.WakeReceipts(accountTeamA); !slices.Equal(pending, receipts) || receipts[0].Order == receipts[1].Order {
		t.Fatal(pending)
	}
	if err := a.AcknowledgeWake(receipts[0].Hold, receipts[0].Key, receipts[0].Order); err != nil {
		t.Fatal(err)
	}
	if pending := b.open().WakeReceipts(accountTeamA); !slices.Equal(pending, receipts[1:]) {
		t.Fatal(pending)
	}
}
