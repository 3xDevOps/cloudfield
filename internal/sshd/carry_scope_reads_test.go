package sshd

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// countedCarryStore counts the reads of a run's carried tree and newest
// sandbox.
type countedCarryStore struct {
	store.CarryStore
	reads atomic.Int32
}

func (c *countedCarryStore) CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error) {
	c.reads.Add(1)
	return c.CarryStore.CarriedTreeOf(ctx, member, run)
}

func (c *countedCarryStore) NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error) {
	c.reads.Add(1)
	return c.CarryStore.NewestCarrySandbox(ctx, run)
}

// TestRunCarryReadsNoCarriedTreeOutsideTheCarryScope: the carried state of
// a session outside the carry scope reads neither its carried tree nor its
// sandboxes, before or after its owner set up their Assistant; once its
// tree is carried, it reads both.
func TestRunCarryReadsNoCarriedTreeOutsideTheCarryScope(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	counted := &countedCarryStore{CarryStore: e.db}
	e.srv.cfg.Carry = carry.NewService(counted, e.db, nil)
	ada := e.member.ID
	run := newCarryRun(t, e, ada)
	get := func() *protocol.RunCarryState {
		t.Helper()
		raw, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatalf("run.get: %v", perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Run.Carry
	}
	if got := get(); got != nil || counted.reads.Load() != 0 {
		t.Fatalf("before setup: carry %+v after %d carry reads, want none and none", got, counted.reads.Load())
	}
	setUp(t, e, ada, time.Now().Add(time.Minute))
	if got := get(); got == nil || !got.PreSetup || counted.reads.Load() != 0 {
		t.Fatalf("after setup: carry %+v after %d carry reads, want the strip and none", got, counted.reads.Load())
	}
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: ada, Run: run.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := get(); got == nil || got.Mark != store.CarriedCarried || counted.reads.Load() == 0 {
		t.Fatalf("carried: carry %+v after %d carry reads, want the mark read", got, counted.reads.Load())
	}
}

// TestNeedsYouReadsNoSessionWhileNothingIsCarried: an agent's Needs you
// list reads no session for its carried text while the store carries
// nothing, and reads each once a session is carried.
func TestNeedsYouReadsNoSessionWhileNothingIsCarried(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	agent := context.WithValue(t.Context(), assistantCallKey{}, true)
	items := []protocol.AttentionItem{{RunID: "run-not-stored", Kind: protocol.AttentionKindBlocked}}
	if err := e.srv.attentionReads(agent, ada, nil, items); err != nil {
		t.Fatalf("with nothing carried: %v", err)
	}
	run := newCarryRun(t, e, ada)
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: ada, Run: run.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.attentionReads(agent, ada, nil, items); err == nil {
		t.Fatal("with a session carried, the list did not read the item's session")
	}
}

// holdCounted counts the reads of held pushes.
type holdCounted struct {
	store.Store
	reads atomic.Int32
}

func (h *holdCounted) GetCarryHold(ctx context.Context, member domain.MemberID, needKey string) (*store.CarryHold, error) {
	h.reads.Add(1)
	return h.Store.(heldPushes).GetCarryHold(ctx, member, needKey)
}

// TestNeedsYouReadsHeldPushesOnlyWithTheOptionOn: with
// assistant-carry-answers off, the holds of a Needs you list read nothing;
// with it on, one read per item a push of which can be held.
func TestNeedsYouReadsHeldPushesOnlyWithTheOptionOn(t *testing.T) {
	var on atomic.Bool
	e := newCarrySetEnv(t, func(context.Context) bool { return on.Load() })
	counted := &holdCounted{Store: e.srv.cfg.Store}
	e.srv.cfg.Store = counted
	items := []protocol.AttentionItem{
		{RunID: "run-1", Question: &protocol.AttentionQuestion{ID: "q-1"}},
		{RunID: "run-1", Kind: protocol.AttentionKindBlocked},
	}
	if err := e.srv.withHolds(t.Context(), e.member.ID, items); err != nil || counted.reads.Load() != 0 {
		t.Fatalf("option off: %d hold reads, %v; want none", counted.reads.Load(), err)
	}
	on.Store(true)
	if err := e.srv.withHolds(t.Context(), e.member.ID, items); err != nil || counted.reads.Load() != 1 {
		t.Fatalf("option on: %d hold reads, %v; want one", counted.reads.Load(), err)
	}
}
