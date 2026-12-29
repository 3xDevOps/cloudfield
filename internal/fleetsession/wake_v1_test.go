package fleetsession

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// The fixture carries queue data beside the host call. The link supplies
// team and controller. The end record never dispatches the VM call.
type wakeFixture struct {
	Call  *hostpb.CallRequest `json:"call"`
	Queue *struct {
		Version    int       `json:"version"`
		AskedAt    time.Time `json:"asked_at"`
		Unattended bool      `json:"unattended"`
	} `json:"queue"`
	End struct {
		Version int       `json:"version"`
		Attempt uint64    `json:"attempt"`
		Reason  WakeEnd   `json:"reason"`
		EndedAt time.Time `json:"ended_at"`
	} `json:"end"`
}

func (f wakeFixture) ask(link *workercheck.Link, now time.Time) (Ask, bool) {
	ask := Ask{
		ID:         wakepool.ID{Team: link.Team, Session: f.Call.GetRunId()},
		Generation: uint64(f.Call.GetGeneration()), Kind: wakepool.Wake,
		Key: callID(link.Controller, f.Call), Now: now,
	}
	if f.Queue != nil {
		if f.Queue.Version != 1 || f.Queue.AskedAt.IsZero() {
			return Ask{}, false
		}
		ask.Requested, ask.Unattended = f.Queue.AskedAt, f.Queue.Unattended
	}
	return ask, true
}

func (f wakeFixture) end(a *Accounts, link *workercheck.Link) (WakeReceipt, bool, error) {
	ask, ok := f.ask(link, f.End.EndedAt)
	if !ok || f.Queue == nil || f.End.Version != 1 {
		return WakeReceipt{}, false, nil
	}
	h := wakepool.Hold{ID: ask.ID, Generation: ask.Generation, Attempt: f.End.Attempt}
	return a.AbandonWake(h, ask.Key, f.End.Reason, f.End.EndedAt)
}

func TestWakeQueueV1(t *testing.T) {
	data, err := os.ReadFile("testdata/wake-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var f wakeFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	b := newAccountBench(t, 1, 500)
	b.basis.Settings.HostReserveMilliCores = 500
	b.has(accountVM(accountTeamA, "busy", VMAwake), accountVM(accountTeamA, "shared", VMPaused), accountVM(accountTeamB, "shared", VMPaused))
	a := b.open()
	first := &workercheck.Link{Team: accountTeamA, Controller: "first"}
	second := &workercheck.Link{Team: accountTeamB, Controller: "second"}
	now := f.Queue.AskedAt.Add(5 * time.Second)
	for _, link := range []*workercheck.Link{first, second} {
		ask, ok := f.ask(link, now)
		if !ok {
			t.Fatal("missing queue data")
		}
		wait, err := a.Begin(ask)
		if err != nil || wait.Admitted || wait.Hold.Attempt != f.End.Attempt {
			t.Fatal(wait, err)
		}
	}
	a = b.open()
	for _, w := range a.pool.Waiting() {
		if !w.Unattended || !w.Since.Equal(now) {
			t.Fatal(w)
		}
	}
	unchanged := func(link *workercheck.Link, fixture wakeFixture) {
		t.Helper()
		if _, ok, err := fixture.end(a, link); err != nil || ok || len(a.pool.Waiting()) != 2 {
			t.Fatal(ok, err)
		}
	}
	older := f
	older.Queue = nil
	if ask, ok := older.ask(first, now); !ok || !ask.Requested.IsZero() || ask.Unattended {
		t.Fatal(ask, ok)
	}
	unchanged(first, older)
	f.Queue.Version++
	if _, ok := f.ask(first, now); ok {
		t.Fatal("unknown queue version")
	}
	unchanged(first, f)
	f.Queue.Version--
	f.End.Version++
	unchanged(first, f)
	f.End.Version--
	f.Call.Generation++
	unchanged(first, f)
	f.Call.Generation--
	f.End.Attempt++
	unchanged(first, f)
	f.End.Attempt--
	unchanged(&workercheck.Link{Team: accountTeamA, Controller: "other"}, f)

	r, ok, err := f.end(a, first)
	if err != nil || !ok || r.Abandoned().Wait != 30*time.Second || r.Reason != WakeCancelled {
		t.Fatal(r, ok, err)
	}
	a = b.open()
	if _, ok, err := f.end(a, first); err != nil || ok {
		t.Fatal(ok, err)
	}
	if pending := a.WakeReceipts(second.Team); len(pending) != 0 {
		t.Fatal(pending)
	}
	if w := a.pool.Waiting(); len(w) != 1 || w[0].ID.Team != second.Team {
		t.Fatal(w)
	}
	for _, change := range []func(*WakeReceipt){
		func(ack *WakeReceipt) { ack.Hold.ID.Team = second.Team },
		func(ack *WakeReceipt) { ack.Order++ },
		func(ack *WakeReceipt) { ack.Key = callID(second.Controller, f.Call) },
	} {
		wrong := r
		change(&wrong)
		if err := a.AcknowledgeWake(wrong); err != nil {
			t.Fatal(err)
		}
	}
	if pending := a.WakeReceipts(first.Team); !slices.Equal(pending, []WakeReceipt{r}) {
		t.Fatal(pending)
	}
	if err := a.AcknowledgeWake(r); err != nil {
		t.Fatal(err)
	}
	a = b.open()
	if pending := a.WakeReceipts(first.Team); len(pending) != 0 {
		t.Fatal(pending)
	}
	wantUse(t, a, 1, 0, 0, 2)
}
