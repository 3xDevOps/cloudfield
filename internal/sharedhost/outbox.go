package sharedhost

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// DeliverWithin is how soon a flow record or an event must have left the
// machine: what is still here when the machine dies is lost.
const DeliverWithin = 10 * time.Second

// Event is one notice about one VM's network use.
type Event struct {
	Kind    string      `json:"kind"`
	Team    teamkey.Key `json:"team"`
	Session string      `json:"session"`
	At      time.Time   `json:"at"`
}

// Sink takes what leaves the machine. An error means none of the batch
// was taken; the Outbox offers it again. A batch the sink is still taking
// when its context ends is offered again too, so a sink may be given a
// record or an event twice and must take that.
type Sink interface {
	Flows(ctx context.Context, records []FlowRecord) error
	Events(ctx context.Context, events []Event) error
}

// OutboxConfig sets an Outbox. Every value must be set.
type OutboxConfig struct {
	Sink Sink
	// Owner names the VM behind a tap.
	Owner func(tap string) (team teamkey.Key, session string, ok bool)
	// MaxRecords and MaxEvents bound what waits for the sink. Past them
	// the oldest goes and is counted as lost.
	MaxRecords int
	MaxEvents  int
	// SendTimeout is how long the sink may take with one batch. A batch
	// not taken by then counts as refused.
	SendTimeout time.Duration
	// EventGap is the least time between two events of one kind about
	// one session, so a VM over a limit for an hour is not an hour of
	// events.
	EventGap time.Duration
	// Window is how far back a session's destinations are counted.
	// Within it, more than DistinctDst addresses raise EventFanout, and
	// more than DistinctPorts ports of one address raise EventScan.
	Window        time.Duration
	DistinctDst   int
	DistinctPorts int
}

type sessionKey struct {
	team    teamkey.Key
	session string
}

type eventKey struct {
	sessionKey
	kind string
}

type portKey struct {
	dst  netip.Addr
	port uint16
}

// Outbox holds a machine's flow records and network events until its sink
// has them. It is safe for use by several goroutines.
type Outbox struct {
	cfg OutboxConfig
	now func() time.Time

	mu      sync.Mutex
	records []FlowRecord
	events  []Event
	// lastEvent is when an event of a kind was last raised for a session.
	lastEvent map[eventKey]time.Time
	// seen is when a session last opened a connection to a port of an
	// address, within the window.
	seen                    map[sessionKey]map[portKey]time.Time
	lostRecords, lostEvents uint64
	// sending keeps two Flush calls from sending out of order.
	sending sync.Mutex
}

func NewOutbox(cfg OutboxConfig) (*Outbox, error) {
	if cfg.Sink == nil || cfg.Owner == nil || cfg.MaxRecords <= 0 || cfg.MaxEvents <= 0 || cfg.SendTimeout <= 0 ||
		cfg.EventGap <= 0 || cfg.Window <= 0 || cfg.DistinctDst <= 0 || cfg.DistinctPorts <= 0 {
		return nil, errors.New("shared host: the outbox has a value that is not set")
	}
	return &Outbox{cfg: cfg, now: time.Now, lastEvent: make(map[eventKey]time.Time), seen: make(map[sessionKey]map[portKey]time.Time)}, nil
}

// Dropped takes the log prefix of a packet a per-VM limit dropped and the
// tap it came in on, and raises the event the prefix names. A prefix that
// names none, or a tap of no VM, raises nothing.
func (o *Outbox) Dropped(prefix, tap string) {
	kind, ok := EventOf(prefix)
	if !ok {
		return
	}
	team, session, ok := o.cfg.Owner(tap)
	if !ok {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.raise(kind, sessionKey{team, session})
}

// Record takes the record of one connection, and raises EventFanout or
// EventScan when its session has gone past a count within the window.
func (o *Outbox) Record(r FlowRecord) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.records) == o.cfg.MaxRecords {
		o.records = o.records[1:]
		o.lostRecords++
	}
	o.records = append(o.records, r)

	key := sessionKey{r.Team, r.Session}
	now := o.now()
	seen := o.seen[key]
	if seen == nil {
		seen = make(map[portKey]time.Time)
		o.seen[key] = seen
	}
	seen[portKey{r.Dst, r.DstPort}] = now
	addrs := make(map[netip.Addr]int)
	for p, at := range seen {
		if now.Sub(at) > o.cfg.Window {
			delete(seen, p)
			continue
		}
		addrs[p.dst]++
	}
	if len(addrs) > o.cfg.DistinctDst {
		o.raise(EventFanout, key)
	}
	if addrs[r.Dst] > o.cfg.DistinctPorts {
		o.raise(EventScan, key)
	}
}

// raise queues an event unless one of its kind was raised for the session
// within the gap. The caller holds mu.
func (o *Outbox) raise(kind string, key sessionKey) {
	now := o.now()
	k := eventKey{key, kind}
	if last, ok := o.lastEvent[k]; ok && now.Sub(last) < o.cfg.EventGap {
		return
	}
	o.lastEvent[k] = now
	if len(o.events) == o.cfg.MaxEvents {
		o.events = o.events[1:]
		o.lostEvents++
	}
	o.events = append(o.events, Event{Kind: kind, Team: key.team, Session: key.session, At: now})
}

// Forget drops what is remembered of a session that has ended. What it
// already queued still goes to the sink.
func (o *Outbox) Forget(team teamkey.Key, session string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := sessionKey{team, session}
	delete(o.seen, key)
	for k := range o.lastEvent {
		if k.sessionKey == key {
			delete(o.lastEvent, k)
		}
	}
}

// Lost is how many records and events went unsent because the sink took
// none for too long.
func (o *Outbox) Lost() (records, events uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lostRecords, o.lostEvents
}

// Flush gives the sink everything queued, in order. Records and events
// go at the same time, each within SendTimeout, so a sink slow with one
// does not hold the other. What the sink does not take stays queued,
// ahead of what came in meanwhile.
func (o *Outbox) Flush(ctx context.Context) error {
	o.sending.Lock()
	defer o.sending.Unlock()
	o.mu.Lock()
	records, events := o.records, o.events
	o.records, o.events = nil, nil
	o.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, o.cfg.SendTimeout)
	defer cancel()
	var flowErr, eventErr error
	var wg sync.WaitGroup
	if err := ctx.Err(); err != nil {
		// Nothing is offered on a context that is already over, so
		// nothing can be taken and then offered again.
		if len(records) > 0 {
			flowErr = err
		}
		if len(events) > 0 {
			eventErr = err
		}
		o.keep(records, events, flowErr, eventErr)
		return errors.Join(flowErr, eventErr)
	}
	if len(records) > 0 {
		wg.Go(func() { flowErr = send(ctx, func() error { return o.cfg.Sink.Flows(ctx, records) }) })
	}
	if len(events) > 0 {
		wg.Go(func() { eventErr = send(ctx, func() error { return o.cfg.Sink.Events(ctx, events) }) })
	}
	wg.Wait()
	o.keep(records, events, flowErr, eventErr)
	return errors.Join(flowErr, eventErr)
}

// keep puts back, ahead of what came in meanwhile, the batches that an
// error says were not taken.
func (o *Outbox) keep(records []FlowRecord, events []Event, flowErr, eventErr error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if flowErr != nil {
		o.records, o.lostRecords = requeue(records, o.records, o.cfg.MaxRecords, o.lostRecords)
	}
	if eventErr != nil {
		o.events, o.lostEvents = requeue(events, o.events, o.cfg.MaxEvents, o.lostEvents)
	}
}

// send runs call and returns when it does or when ctx ends, whichever is
// first: a sink that ignores its context cannot hold a flush. A call that
// ends after ctx counts as refused, so its batch is offered again and the
// sink may see it twice.
func send(ctx context.Context, call func() error) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		select {
		case err := <-done:
			return err
		default:
		}
		return fmt.Errorf("shared host: the sink did not take a batch: %w", ctx.Err())
	}
}

// requeue puts unsent before newer and keeps the newest limit of them.
func requeue[T any](unsent, newer []T, limit int, lost uint64) ([]T, uint64) {
	all := append(unsent, newer...)
	if over := len(all) - limit; over > 0 {
		return all[over:], lost + uint64(over)
	}
	return all, lost
}

// ErrLost is the error Run gives failed when records or events were
// pushed out unsent since it last said so.
var ErrLost = errors.New("shared host: flow records or events were lost unsent")

// Run flushes every interval until ctx ends, then once more. interval and
// SendTimeout together must fit DeliverWithin, so nothing waits here
// longer than that while the sink takes batches. A sink's error, and
// ErrLost with the counts, are given to failed; a refused batch is
// offered again at the next interval.
func (o *Outbox) Run(ctx context.Context, interval time.Duration, failed func(error)) error {
	if interval <= 0 || interval+o.cfg.SendTimeout > DeliverWithin {
		return fmt.Errorf("shared host: a flush every %s that may take %s does not fit %s", interval, o.cfg.SendTimeout, DeliverWithin)
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var saidRecords, saidEvents uint64
	for {
		select {
		case <-ctx.Done():
			return o.Flush(context.WithoutCancel(ctx))
		case <-tick.C:
			if err := o.Flush(ctx); err != nil {
				failed(err)
			}
			if records, events := o.Lost(); records != saidRecords || events != saidEvents {
				saidRecords, saidEvents = records, events
				failed(fmt.Errorf("%w: %d records and %d events so far", ErrLost, records, events))
			}
		}
	}
}
