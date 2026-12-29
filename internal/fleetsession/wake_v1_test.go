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

type wakeQueueV1 struct {
	Version    int       `json:"version"`
	FirstOpID  string    `json:"first_op_id"`
	AskedAt    time.Time `json:"asked_at"`
	Unattended bool      `json:"unattended"`
}

type wakeAckV1 struct {
	Version int    `json:"version"`
	Attempt uint64 `json:"attempt"`
	Order   uint64 `json:"order"`
}

// The fixture carries queue data beside the host call. The link supplies
// team and controller. The end record never dispatches the VM call.
type wakeFixture struct {
	Call  *hostpb.CallRequest `json:"call"`
	Queue *wakeQueueV1        `json:"queue"`
	End   struct {
		Version int       `json:"version"`
		Attempt uint64    `json:"attempt"`
		Reason  WakeEnd   `json:"reason"`
		EndedAt time.Time `json:"ended_at"`
	} `json:"end"`
}

func (f wakeFixture) ask(link *workercheck.Link, now time.Time) (Ask, bool) {
	if f.Call.GetOpId() == "" || f.Call.GetRunId() == "" || f.Call.GetGeneration() <= 0 {
		return Ask{}, false
	}
	if op := f.Call.GetOp(); op != "boot" && op != "resume" {
		return Ask{}, false
	}
	ask := Ask{
		ID:         wakepool.ID{Team: link.Team, Session: f.Call.GetRunId()},
		Generation: uint64(f.Call.GetGeneration()), Kind: wakepool.Wake,
		Now: now,
	}
	accounting := f.Call
	if f.Queue != nil {
		if f.Queue.Version != 1 || f.Queue.AskedAt.IsZero() || f.Queue.FirstOpID == "" {
			return Ask{}, false
		}
		// Only the floor follows the first call across capacity retries.
		accounting = &hostpb.CallRequest{RunId: f.Call.GetRunId(), Generation: f.Call.GetGeneration(), OpId: f.Queue.FirstOpID}
		ask.Requested, ask.Unattended = f.Queue.AskedAt, f.Queue.Unattended
	}
	ask.Key = callID(link.Controller, accounting)
	return ask, true
}

func (f wakeFixture) identity(link *workercheck.Link, version int, attempt uint64) (wakepool.Hold, string, bool) {
	ask, ok := f.ask(link, time.Time{})
	if !ok || f.Queue == nil || version != 1 || attempt == 0 {
		return wakepool.Hold{}, "", false
	}
	return wakepool.Hold{ID: ask.ID, Generation: ask.Generation, Attempt: attempt}, ask.Key, true
}

func (f wakeFixture) end(a *Accounts, link *workercheck.Link) (WakeReceipt, bool, error) {
	h, key, ok := f.identity(link, f.End.Version, f.End.Attempt)
	if !ok {
		return WakeReceipt{}, false, nil
	}
	return a.AbandonWake(h, key, f.End.Reason, f.End.EndedAt)
}

func (f wakeFixture) ack(a *Accounts, link *workercheck.Link, ack wakeAckV1) error {
	h, key, ok := f.identity(link, ack.Version, ack.Attempt)
	if !ok {
		return nil
	}
	return a.AcknowledgeWake(h, key, ack.Order)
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
	for _, op := range []string{"", "pause", "stop", "destroy", "other"} {
		f.Call.Op = op
		unchanged(first, f)
	}
	f.Call.Op = "boot"
	if _, ok := f.ask(first, now); !ok {
		t.Fatal("missing boot wake")
	}
	f.Call.Op = "resume"
	for _, gen := range []int64{-1, 0} {
		f.Call.Generation = gen
		if _, ok := f.ask(first, now); ok {
			t.Fatal("unexpected generation", gen)
		}
		unchanged(first, f)
	}
	f.Call.Generation = 1
	opID := f.Call.OpId
	f.Call.OpId = ""
	if _, ok := f.ask(first, now); ok {
		t.Fatal("missing call identity")
	}
	unchanged(first, f)
	f.Call.OpId = opID
	f.Queue.FirstOpID = ""
	if _, ok := f.ask(first, now); ok {
		t.Fatal("missing first wake identity")
	}
	unchanged(first, f)
	f.Queue.FirstOpID = opID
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
	ack := wakeAckV1{Version: 1, Attempt: r.Hold.Attempt, Order: r.Order}
	for _, link := range []*workercheck.Link{
		second,
		{Team: first.Team, Controller: second.Controller},
		{Team: second.Team, Controller: first.Controller},
	} {
		if err := f.ack(a, link, ack); err != nil {
			t.Fatal(err)
		}
	}
	for _, other := range []wakeAckV1{
		{Version: 2, Attempt: ack.Attempt, Order: ack.Order},
		{Version: 1, Attempt: ack.Attempt + 1, Order: ack.Order},
		{Version: 1, Attempt: ack.Attempt, Order: ack.Order + 1},
	} {
		if err := f.ack(a, first, other); err != nil {
			t.Fatal(err)
		}
	}
	a = b.open()
	if pending := a.WakeReceipts(first.Team); !slices.Equal(pending, []WakeReceipt{r}) {
		t.Fatal(pending)
	}
	f.End.Version = 0
	if err := f.ack(a, first, ack); err != nil {
		t.Fatal(err)
	}
	a = b.open()
	if pending := a.WakeReceipts(first.Team); len(pending) != 0 {
		t.Fatal(pending)
	}
	wantUse(t, a, 1, 0, 0, 2)
}
