package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"math"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
)

// shortWriter accepts two bytes of a write and fails the rest.
type shortWriter struct{ net.Conn }

func (shortWriter) Write(p []byte) (int, error) {
	return min(len(p), 2), errors.New("peer went away")
}

func TestFailedWriteCountsOnlyDeliveredBytes(t *testing.T) {
	e := newEnv(t)
	src, peer := net.Pipe()
	t.Cleanup(func() { _ = src.Close() })
	go func() {
		_, _ = peer.Write([]byte("0123456789"))
		_ = peer.Close()
	}()
	e.r.pipe(nil, shortWriter{}, src)
	if got := e.r.Metrics(); got.BytesRelayed != 2 || got.EgressThisMonth != 2 {
		t.Fatalf("relayed %d, egress %d; want 2 and 2", got.BytesRelayed, got.EgressThisMonth)
	}
	if got := pending(e.r); got != 2 {
		t.Fatalf("pending = %d, want 2", got)
	}
}

// rolloverWriter moves the relay to the next month while a write is in
// flight, then fails it.
type rolloverWriter struct {
	net.Conn
	t *testing.T
	r *Relay
}

func (w rolloverWriter) Write(p []byte) (int, error) {
	if err := w.r.flushEgress(context.Background(), time.Now().AddDate(0, 1, 0)); err != nil {
		w.t.Error(err)
	}
	return 0, errors.New("peer went away")
}

// TestFailedWriteGivesNothingBackToTheNextMonth starts from an empty and
// from the largest count: neither the give-back nor the bytes past the
// largest count carry into the next month.
func TestFailedWriteGivesNothingBackToTheNextMonth(t *testing.T) {
	for _, before := range []int64{0, math.MaxInt64} {
		e := newEnv(t)
		e.r.egress.add(uint64(before))
		relayOnce(t, e.r, rolloverWriter{t: t, r: e.r}, "0123456789")
		if got := e.r.Metrics().EgressThisMonth; got != 0 {
			t.Fatalf("from %d: egress of the new month = %d, want 0", before, got)
		}
		if got := pending(e.r); got != 0 {
			t.Fatalf("from %d: pending = %d, want 0", before, got)
		}
		relayOnce(t, e.r, shortWriter{}, "0123456789")
		if got := e.r.Metrics().EgressThisMonth; got != 2 {
			t.Fatalf("from %d: egress of the new month after 2 delivered = %d, want 2", before, got)
		}
	}
}

// TestFailedWriteAtTheLargestCountGivesBackOnlyCountedBytes relays 10
// bytes of which 2 are delivered, onto a month count already at or near
// its largest: the give-back leaves the count where the delivered bytes
// put it, never below.
func TestFailedWriteAtTheLargestCountGivesBackOnlyCountedBytes(t *testing.T) {
	for _, tc := range []struct {
		before, want int64
	}{
		{math.MaxInt64, math.MaxInt64},
		{math.MaxInt64 - 5, math.MaxInt64 - 3},
	} {
		e := newEnv(t)
		e.r.egress.add(uint64(tc.before))
		relayOnce(t, e.r, shortWriter{}, "0123456789")
		if got := e.r.Metrics().EgressThisMonth; got != tc.want {
			t.Errorf("from %d: egress %d, want %d", tc.before, got, tc.want)
		}
		if got := pending(e.r); got != tc.want {
			t.Errorf("from %d: pending %d, want %d", tc.before, got, tc.want)
		}
	}
}

// relayOnce pipes data from a fresh peer to dst.
func relayOnce(t *testing.T, r *Relay, dst net.Conn, data string) {
	t.Helper()
	src, peer := net.Pipe()
	t.Cleanup(func() { _ = src.Close() })
	go func() {
		_, _ = peer.Write([]byte(data))
		_ = peer.Close()
	}()
	r.pipe(nil, dst, src)
}

// meanwhileWriter runs meanwhile while a write is in flight, then delivers
// the first delivered bytes and fails the rest.
type meanwhileWriter struct {
	net.Conn
	meanwhile func()
	delivered int
}

func (w meanwhileWriter) Write(p []byte) (int, error) {
	w.meanwhile()
	if len(p) <= w.delivered {
		return len(p), nil
	}
	return w.delivered, errors.New("peer went away")
}

// TestFailedWriteKeepsTheLargestCountAnotherCountReached fails a write
// after something else took the month's count to its largest: the give-back
// leaves it there, as everything delivered is still past it.
func TestFailedWriteKeepsTheLargestCountAnotherCountReached(t *testing.T) {
	for _, tc := range []struct {
		name      string
		before    int64
		data      string
		delivered int
		meanwhile func(t *testing.T, r *Relay)
	}{
		{
			name:      "regional report",
			before:    math.MaxInt64 - 100,
			data:      "0123456789",
			delivered: 2,
			meanwhile: func(_ *testing.T, r *Relay) { r.egress.add(100) },
		},
		{
			name:      "regional reports past the largest unsigned count",
			before:    math.MaxInt64,
			data:      "0123456789",
			delivered: 2,
			meanwhile: func(_ *testing.T, r *Relay) {
				r.egress.add(math.MaxUint64)
				r.egress.add(math.MaxUint64 - 5)
			},
		},
		{
			name:   "another connection",
			before: math.MaxInt64 - 5,
			data:   "01234",
			meanwhile: func(t *testing.T, r *Relay) {
				relayOnce(t, r, meanwhileWriter{meanwhile: func() {}, delivered: 5}, "56789")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.r.egress.add(uint64(tc.before))
			relayOnce(t, e.r, meanwhileWriter{meanwhile: func() { tc.meanwhile(t, e.r) }, delivered: tc.delivered}, tc.data)
			if got := e.r.Metrics().EgressThisMonth; got != math.MaxInt64 {
				t.Errorf("egress %d, want %d", got, int64(math.MaxInt64))
			}
			if got := pending(e.r); got != math.MaxInt64 {
				t.Errorf("pending %d, want %d", got, int64(math.MaxInt64))
			}
		})
	}
}

func pending(r *Relay) int64 {
	r.egress.mu.Lock()
	defer r.egress.mu.Unlock()
	return r.egress.pending
}

func TestEveryCountedByteIsSavedAcrossMonthChanges(t *testing.T) {
	store := &fakeEgress{months: map[string]int64{}}
	e := newEnvWith(t, 0, store)
	const writers, each = 8, 2000
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range each {
				e.r.count(1)
			}
		})
	}
	now := time.Now()
	for i := range 24 {
		if err := e.r.flushEgress(t.Context(), now.AddDate(0, i, 0)); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if err := e.r.flushEgress(t.Context(), now.AddDate(0, 23, 0)); err != nil {
		t.Fatal(err)
	}
	var saved int64
	store.mu.Lock()
	for _, n := range store.months {
		saved += n
	}
	store.mu.Unlock()
	if saved != writers*each {
		t.Fatalf("saved %d bytes of %d counted", saved, writers*each)
	}
	if got, want := e.r.Metrics().EgressThisMonth, store.months[monthOf(now.AddDate(0, 23, 0))]; got != want {
		t.Fatalf("usage of the month = %d, saved for it = %d", got, want)
	}
}

func TestEndedMonthIsSavedAfterAFailedWrite(t *testing.T) {
	store := &fakeEgress{months: map[string]int64{}}
	e := newEnvWith(t, 0, store)
	now := time.Now()
	ended, next := monthOf(now), now.AddDate(0, 1, 0)
	e.r.count(100)
	saves := 0
	store.add = func(string, int64) error {
		saves++
		switch saves {
		case 1:
			// Counted after the month's save and before its end.
			e.r.count(40)
			return nil
		case 2:
			return errors.New("disk full")
		}
		return nil
	}
	if err := e.r.flushEgress(t.Context(), next); err == nil {
		t.Fatal("flush with a failed save: no error")
	}
	e.r.count(7)
	if err := e.r.flushEgress(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if got := store.months[ended]; got != 140 {
		t.Fatalf("month that ended saved %d, want 140", got)
	}
	if got := store.months[monthOf(next)]; got != 7 {
		t.Fatalf("new month saved %d, want 7", got)
	}
}

// TestEgressStopsAtTheLargestCount has a regional relay report more bytes
// than the month's count holds, on an edge that then relays bytes itself:
// the count stays at its largest, the edge throttled, and what the store
// saved loads again when the edge next starts.
func TestEgressStopsAtTheLargestCount(t *testing.T) {
	store, err := edgestore.Open(filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.AddEgress(t.Context(), monthOf(time.Now()), 5); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Origin: "https://edge.example", EdgeKey: key, Directory: &fakeDir{}, Egress: store, EgressBudget: 1}
	for range 2 {
		r, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		r.egress.add(math.MaxUint64)
		r.count(1)
		if m := r.Metrics(); m.EgressThisMonth != math.MaxInt64 || !m.Throttled {
			t.Fatalf("egress %d, throttled %v; want the largest count, throttled", m.EgressThisMonth, m.Throttled)
		}
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
