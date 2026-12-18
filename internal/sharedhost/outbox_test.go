package sharedhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

type fakeSink struct {
	mu      sync.Mutex
	down    bool
	flows   []FlowRecord
	events  []Event
	batches int
	// offered is every batch of records the sink was given, taken or not.
	offered []Batch
	// during runs inside Flows, as a record that arrives while a batch is
	// on its way.
	during func()
	// stuck, when set, holds Flows until it is closed, whatever its
	// context says.
	stuck chan struct{}
}

// lines decodes a batch as its receiver would.
func lines[T any](b Batch) ([]T, error) {
	var out []T
	for line := range bytes.Lines(b.Body) {
		var item T
		if err := json.Unmarshal(line, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if len(out) != b.Count || b.ID == "" {
		return nil, fmt.Errorf("batch %q says %d lines and holds %d", b.ID, b.Count, len(out))
	}
	return out, nil
}

func (s *fakeSink) Flows(_ context.Context, b Batch) error {
	if s.stuck != nil {
		<-s.stuck
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offered = append(s.offered, b)
	if s.during != nil {
		s.during()
	}
	if s.down {
		return errors.New("the link is down")
	}
	records, err := lines[FlowRecord](b)
	if err != nil {
		return err
	}
	s.flows = append(s.flows, records...)
	s.batches++
	return nil
}

func (s *fakeSink) Events(_ context.Context, b Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return errors.New("the link is down")
	}
	events, err := lines[Event](b)
	if err != nil {
		return err
	}
	s.events = append(s.events, events...)
	return nil
}

func (s *fakeSink) setDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func testOutbox(t *testing.T, change func(*OutboxConfig)) (*Outbox, *fakeSink, *clock) {
	t.Helper()
	sink := &fakeSink{}
	cfg := OutboxConfig{
		Sink: sink,
		Owner: func(tap string) (teamkey.Key, string, bool) {
			switch tap {
			case "aethervm1":
				return teamA, "s1", true
			case "aethervm2":
				return teamB, "s1", true
			}
			return "", "", false
		},
		MaxRecords: 5, MaxEvents: 3, SendTimeout: 2 * time.Second, EventGap: time.Minute,
		Window: time.Minute, DistinctDst: 3, DistinctPorts: 4,
	}
	if change != nil {
		change(&cfg)
	}
	o, err := NewOutbox(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{at: time.Unix(100000, 0)}
	o.now = c.now
	return o, sink, c
}

func flow(team teamkey.Key, session, dst string, port uint16) FlowRecord {
	return FlowRecord{Team: team, Session: session, Protocol: "tcp", Dst: netip.MustParseAddr(dst), DstPort: port}
}

func kinds(events []Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Kind + " " + e.Team.String() + " " + e.Session
	}
	return out
}

func TestNewOutboxRefusesAnUnsetValue(t *testing.T) {
	sink := &fakeSink{}
	owner := func(string) (teamkey.Key, string, bool) { return "", "", false }
	full := OutboxConfig{Sink: sink, Owner: owner, MaxRecords: 1, MaxEvents: 1, SendTimeout: 1, EventGap: 1, Window: 1, DistinctDst: 1, DistinctPorts: 1}
	if _, err := NewOutbox(full); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*OutboxConfig){
		"no sink":       func(c *OutboxConfig) { c.Sink = nil },
		"no owner":      func(c *OutboxConfig) { c.Owner = nil },
		"no record cap": func(c *OutboxConfig) { c.MaxRecords = 0 },
		"no event cap":  func(c *OutboxConfig) { c.MaxEvents = 0 },
		"no timeout":    func(c *OutboxConfig) { c.SendTimeout = 0 },
		"no gap":        func(c *OutboxConfig) { c.EventGap = 0 },
		"no window":     func(c *OutboxConfig) { c.Window = 0 },
		"no dst count":  func(c *OutboxConfig) { c.DistinctDst = 0 },
		"no port count": func(c *OutboxConfig) { c.DistinctPorts = 0 },
	} {
		cfg := full
		change(&cfg)
		if _, err := NewOutbox(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// A dropped packet becomes an event with the team and session of its tap,
// once per kind and session within the gap.
func TestDroppedRaisesOneEventAGap(t *testing.T) {
	o, sink, c := testOutbox(t, nil)
	for range 1000 {
		o.Dropped("aether-vm net.flood ", "aethervm1")
	}
	o.Dropped("aether-vm net.rate ", "aethervm1")
	o.Dropped("aether-vm net.flood ", "aethervm2")
	o.Dropped("aether-vm net.flood ", "aethervm9")
	o.Dropped("some other line", "aethervm1")
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"net.flood taaaaaaaaaaaa s1", "net.rate taaaaaaaaaaaa s1", "net.flood tbbbbbbbbbbbb s1"}
	if got := kinds(sink.events); !slices.Equal(got, want) {
		t.Fatalf("events = %q\nwant     %q", got, want)
	}
	if !sink.events[0].At.Equal(c.at) {
		t.Fatalf("event at %s", sink.events[0].At)
	}
	c.at = c.at.Add(59 * time.Second)
	o.Dropped("aether-vm net.flood ", "aethervm1")
	c.at = c.at.Add(time.Second)
	o.Dropped("aether-vm net.flood ", "aethervm1")
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 4 {
		t.Fatalf("%d events after the gap, want 4", len(sink.events))
	}
}

func TestRecordRaisesFanoutAndScanForOneSession(t *testing.T) {
	o, sink, c := testOutbox(t, func(cfg *OutboxConfig) { cfg.MaxRecords = 1000 })
	// Team B's session stays at the counts; team A's goes one past each.
	for i := range 3 {
		o.Record(flow(teamB, "s1", netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}).String(), 443))
	}
	for port := range uint16(3) {
		o.Record(flow(teamB, "s1", "203.0.113.0", 1000+port))
	}
	for i := range 4 {
		o.Record(flow(teamA, "s1", netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}).String(), 443))
	}
	for port := range uint16(5) {
		o.Record(flow(teamA, "s2", "198.51.100.7", 2000+port))
	}
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"net.fanout taaaaaaaaaaaa s1", "net.scan taaaaaaaaaaaa s2"}
	if got := kinds(sink.events); !slices.Equal(got, want) {
		t.Fatalf("events = %q\nwant     %q", got, want)
	}
	if len(sink.flows) != 15 {
		t.Fatalf("%d records reached the sink, want 15", len(sink.flows))
	}

	// Destinations older than the window no longer count.
	c.at = c.at.Add(2 * time.Minute)
	for i := range 3 {
		o.Record(flow(teamA, "s1", netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}).String(), 443))
	}
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("events after the window = %q", kinds(sink.events))
	}
	// A session that ended is forgotten: one of its name starts at zero.
	o.Forget(teamA, "s1")
	o.Record(flow(teamA, "s1", "192.0.2.200", 443))
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("events after Forget = %q", kinds(sink.events))
	}
}

// With the sink down the batch it refused is kept whole, what waits behind
// it is dropped oldest first past the bound and counted, and all that is
// left arrives in order when the sink is back.
func TestFlushKeepsWhatTheSinkDidNotTake(t *testing.T) {
	o, sink, _ := testOutbox(t, nil)
	sink.setDown(true)
	for port := range uint16(3) {
		o.Record(flow(teamA, "s1", "203.0.113.1", port))
	}
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("Flush with the sink down: no error")
	}
	for port := uint16(3); port < 10; port++ {
		o.Record(flow(teamB, "s1", "203.0.113.2", port))
	}
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("Flush with the sink down: no error")
	}
	if records, events := o.Lost(); records != 2 || events != 0 {
		t.Fatalf("lost %d records and %d events, want 2 and 0", records, events)
	}
	sink.setDown(false)
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var ports []uint16
	for _, r := range sink.flows {
		ports = append(ports, r.DstPort)
	}
	if !slices.Equal(ports, []uint16{0, 1, 2, 5, 6, 7, 8, 9}) {
		t.Fatalf("ports in the sink = %v", ports)
	}
	if err := o.Flush(context.Background()); err != nil || sink.batches != 2 {
		t.Fatalf("an empty flush: %v, %d batches", err, sink.batches)
	}
}

// A refused batch is offered again with the ID and the bytes it had, and a
// record that arrives while it is refused goes in the batch after it.
func TestFlushOffersARefusedBatchAgainUnchanged(t *testing.T) {
	o, sink, _ := testOutbox(t, nil)
	sink.down = true
	sink.during = func() { o.Record(flow(teamA, "s1", "203.0.113.1", 3)) }
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	o.Record(flow(teamA, "s1", "203.0.113.1", 2))
	for range 2 {
		if err := o.Flush(context.Background()); err == nil {
			t.Fatal("Flush with the sink down: no error")
		}
	}
	sink.down, sink.during = false, nil
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.offered) != 4 {
		t.Fatalf("%d batches offered, want the first three times and the next once", len(sink.offered))
	}
	first := sink.offered[0]
	for _, b := range sink.offered[1:3] {
		if b.ID != first.ID || !bytes.Equal(b.Body, first.Body) || b.Count != 2 {
			t.Fatalf("offered again as %q %q, first was %q %q", b.ID, b.Body, first.ID, first.Body)
		}
	}
	if next := sink.offered[3]; next.ID == first.ID || next.Count != 2 {
		t.Fatalf("the next batch is %q with %d lines, after %q", next.ID, next.Count, first.ID)
	}
	var ports []uint16
	for _, r := range sink.flows {
		ports = append(ports, r.DstPort)
	}
	if !slices.Equal(ports, []uint16{1, 2, 3, 3}) {
		t.Fatalf("ports in the sink = %v", ports)
	}
}

func TestEventsAreBounded(t *testing.T) {
	o, sink, c := testOutbox(t, nil)
	for range 5 {
		o.Dropped("aether-vm net.flood ", "aethervm1")
		c.at = c.at.Add(time.Minute)
	}
	if _, events := o.Lost(); events != 2 {
		t.Fatalf("lost %d events, want 2", events)
	}
	if err := o.Flush(context.Background()); err != nil || len(sink.events) != 3 {
		t.Fatalf("Flush: %v, %d events", err, len(sink.events))
	}
}

// A sink that hangs on records, deaf to its context, holds neither the
// events nor the flush past the send timeout, and its records are offered
// again.
func TestFlushDoesNotWaitForAStuckSink(t *testing.T) {
	o, sink, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.SendTimeout = 300 * time.Millisecond })
	sink.stuck = make(chan struct{})
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	o.Dropped("aether-vm net.flood ", "aethervm1")
	start := time.Now()
	err := o.Flush(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Flush = %v, want the deadline", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("Flush took %s with a stuck sink", took)
	}
	sink.mu.Lock()
	events, flows := len(sink.events), len(sink.flows)
	sink.mu.Unlock()
	if events != 1 || flows != 0 {
		t.Fatalf("%d events and %d records in the sink, want 1 and 0", events, flows)
	}
	close(sink.stuck)
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.events) != 1 {
		t.Fatalf("%d events after the second flush, want 1", len(sink.events))
	}
	if n := len(sink.flows); n < 1 || n > 2 || sink.flows[n-1].DstPort != 1 {
		t.Fatalf("flows = %+v", sink.flows)
	}
}

// A flush whose context is already over sends nothing and loses nothing.
func TestFlushCanceledKeepsEverything(t *testing.T) {
	o, sink, _ := testOutbox(t, nil)
	sink.stuck = make(chan struct{})
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	o.Dropped("aether-vm net.rate ", "aethervm1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := o.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush = %v, want canceled", err)
	}
	close(sink.stuck)
	if records, events := o.Lost(); records != 0 || events != 0 {
		t.Fatalf("lost %d records and %d events", records, events)
	}
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.flows) < 1 || len(sink.events) < 1 {
		t.Fatalf("%d records and %d events in the sink", len(sink.flows), len(sink.events))
	}
}

// What a long outage pushes out is told to the caller, with the counts,
// once for each change.
func TestRunSurfacesLosses(t *testing.T) {
	o, sink, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.MaxRecords = 2 })
	sink.setDown(true)
	for port := range uint16(5) {
		o.Record(flow(teamA, "s1", "203.0.113.1", port))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failures := make(chan error, 1000)
	done := make(chan error, 1)
	go func() { done <- o.Run(ctx, 5*time.Millisecond, func(err error) { failures <- err }) }()
	deadline := time.After(10 * time.Second)
	lost := 0
	for seen := 0; seen < 20; seen++ {
		select {
		case err := <-failures:
			if errors.Is(err, ErrLost) {
				lost++
				if !strings.Contains(err.Error(), "3 records and 0 events") {
					t.Fatalf("loss = %v", err)
				}
			}
		case <-deadline:
			t.Fatal("no failure was reported")
		}
	}
	if lost != 1 {
		t.Fatalf("the same loss was reported %d times", lost)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("Run ended with the sink down and no error")
	}
}

func TestRunFlushesOnTimeAndAtTheEnd(t *testing.T) {
	o, sink, _ := testOutbox(t, nil)
	// A Run that wrongly took one of these would end with this context
	// and no error, not hang the test.
	short, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	// 2 s to send leaves 8 s between flushes.
	if err := o.Run(short, 8*time.Second+time.Millisecond, nil); err == nil {
		t.Fatal("an interval and a send that pass the limit together: no error")
	}
	if err := o.Run(short, 0, nil); err == nil {
		t.Fatal("no interval: no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	failures := make(chan error, 100)
	go func() { done <- o.Run(ctx, 5*time.Millisecond, func(err error) { failures <- err }) }()

	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	deadline := time.After(10 * time.Second)
	for {
		sink.mu.Lock()
		n := len(sink.flows)
		sink.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the record did not reach the sink")
		case <-time.After(time.Millisecond):
		}
	}
	sink.setDown(true)
	o.Record(flow(teamA, "s1", "203.0.113.1", 2))
	select {
	case <-failures:
	case <-deadline:
		t.Fatal("a failed flush was not reported")
	}
	sink.setDown(false)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	// The end of Run can land while the sink takes a batch, which is then
	// offered again: each record arrives, in order, at least once.
	var ports []uint16
	for _, r := range sink.flows {
		ports = append(ports, r.DstPort)
	}
	if got := slices.Compact(ports); !slices.Equal(got, []uint16{1, 2}) {
		t.Fatalf("ports in the sink = %v", ports)
	}
}
