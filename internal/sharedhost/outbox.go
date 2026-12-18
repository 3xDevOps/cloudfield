package sharedhost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

// BatchRecords and BatchBytes are the most one batch holds.
const (
	BatchRecords = 1024
	BatchBytes   = 960 << 10
)

// Batch is what one send carries. Its ID and Body are made once and are
// the same bytes at every retry, so whoever receives a batch twice can
// tell, and nothing that arrives during a failed send changes it.
type Batch struct {
	// ID is 32 lowercase hex digits, random.
	ID string
	// Body is a JSON array of records or of events, oldest first, with
	// no space in it.
	Body []byte
	// Count is the number of elements.
	Count int
}

// Sink takes what leaves the machine. An error means the batch was not
// taken, and the Outbox offers the same batch again, unless the error is
// ErrRejected: that batch is dropped and counted as lost. A batch the sink is
// still taking when its context ends is offered again too, so a sink may
// be given a batch twice.
type Sink interface {
	Flows(ctx context.Context, b Batch) error
	Events(ctx context.Context, b Batch) error
}

// OutboxConfig sets an Outbox. Every value must be set.
type OutboxConfig struct {
	Sink Sink
	// Owner names the VM behind a tap.
	Owner func(tap string) (team teamkey.Key, session string, ok bool)
	// MaxRecords and MaxEvents bound what waits to go into a batch. Past
	// them the oldest waiting goes and is counted as lost. A batch that
	// was made is kept until it is taken.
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
	// flows and notices are the batches made and not yet taken.
	flows, notices *Batch
	// lastEvent is when an event of a kind was last raised for a session.
	lastEvent map[eventKey]time.Time
	// seen is when a session last opened a connection to a port of an
	// address, within the window.
	seen                    map[sessionKey]map[portKey]time.Time
	lostRecords, lostEvents uint64
	// sending keeps two Flush calls from sending out of order, and
	// guards flowsCall and noticesCall.
	sending sync.Mutex
	// flowsCall and noticesCall are closed when the sink's last call of
	// each kind has returned.
	flowsCall, noticesCall chan struct{}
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
	// A record leaves in UTC whatever zone its times were made in.
	r.Time, r.End = r.Time.UTC(), r.End.UTC()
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
	o.events = append(o.events, Event{Kind: kind, Team: key.team, Session: key.session, At: now.UTC()})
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

// Lost is how many records and events were pushed out, unsent, while the
// sink took no batch, or were in a batch the sink rejected.
func (o *Outbox) Lost() (records, events uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lostRecords, o.lostEvents
}

// Flush offers the sink batches of records and of events at the same
// time, all within SendTimeout, so a sink slow with one kind does not
// hold the other. A batch not taken is offered again, unchanged, by the
// next Flush, and what came in meanwhile goes in a batch of its own once
// that one is taken.
func (o *Outbox) Flush(ctx context.Context) error {
	o.sending.Lock()
	defer o.sending.Unlock()
	ctx, cancel := context.WithTimeout(ctx, o.cfg.SendTimeout)
	defer cancel()
	for {
		o.mu.Lock()
		var err error
		if o.flows == nil && len(o.records) > 0 {
			var n int
			if o.flows, n, err = newBatch(o.records); err == nil {
				o.records = o.records[n:]
			}
		}
		if err == nil && o.notices == nil && len(o.events) > 0 {
			var n int
			if o.notices, n, err = newBatch(o.events); err == nil {
				o.events = o.events[n:]
			}
		}
		flows, notices := o.flows, o.notices
		o.mu.Unlock()
		if err != nil {
			return fmt.Errorf("shared host: make a batch: %w", err)
		}
		if flows == nil && notices == nil {
			return nil
		}
		// Nothing is offered on a context that is already over, so
		// nothing can be taken there and then offered again.
		if over := ctx.Err(); over != nil {
			return over
		}
		var flowErr, eventErr error
		var wg sync.WaitGroup
		if flows != nil {
			wg.Go(func() {
				flowErr = send(ctx, &o.flowsCall, func() error { return o.cfg.Sink.Flows(ctx, *flows) })
			})
		}
		if notices != nil {
			wg.Go(func() {
				eventErr = send(ctx, &o.noticesCall, func() error { return o.cfg.Sink.Events(ctx, *notices) })
			})
		}
		wg.Wait()
		o.mu.Lock()
		if flows != nil && (flowErr == nil || errors.Is(flowErr, ErrRejected)) {
			o.flows = nil
			if flowErr != nil {
				o.lostRecords += uint64(flows.Count)
			}
		}
		if notices != nil && (eventErr == nil || errors.Is(eventErr, ErrRejected)) {
			o.notices = nil
			if eventErr != nil {
				o.lostEvents += uint64(notices.Count)
			}
		}
		o.mu.Unlock()
		if err := errors.Join(flowErr, eventErr); err != nil {
			return err
		}
	}
}

// newID is 128 random bits as 32 hex digits.
func newID() string {
	var id [16]byte
	// Read fills id and returns no error.
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// newBatch encodes, once, as many of the first items as a batch holds,
// and says how many that is.
func newBatch[T any](items []T) (*Batch, int, error) {
	body := []byte{'['}
	n := 0
	for ; n < len(items) && n < BatchRecords; n++ {
		item, err := json.Marshal(items[n])
		if err != nil {
			return nil, 0, err
		}
		if n > 0 {
			if len(body)+len(item)+2 > BatchBytes {
				break
			}
			body = append(body, ',')
		}
		body = append(body, item...)
	}
	return &Batch{ID: newID(), Body: append(body, ']'), Count: n}, n, nil
}

var errStillSending = errors.New("shared host: the sink has not returned from the batch offered before")

// send runs call and returns when it does or when ctx ends, whichever is
// first: a sink that ignores its context cannot hold a flush. A call that
// ends after ctx counts as refused, so its batch is offered again and the
// sink may see it twice. While a call has not returned no other is made,
// so a sink that never returns holds one call and not one for each flush;
// last is that call, and send waits for it as long as ctx allows.
func send(ctx context.Context, last *chan struct{}, call func() error) error {
	if *last != nil {
		select {
		case <-*last:
		case <-ctx.Done():
			return errStillSending
		}
	}
	done := make(chan error, 1)
	returned := make(chan struct{})
	*last = returned
	go func() {
		done <- call()
		close(returned)
	}()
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

// ErrLost is the error Run gives failed when records or events were
// pushed out unsent since it last said so.
var ErrLost = errors.New("shared host: flow records or events were lost unsent")

// Run flushes every interval until ctx ends, then once more. What comes
// in just after a flush began waits for that flush, which may take
// SendTimeout, then for the next, which starts an interval after the
// first began or when it ends, whichever is later, and may take
// SendTimeout too. That sum must fit DeliverWithin, so nothing waits here
// longer than that while the sink takes batches. A sink's error, and
// ErrLost with the counts, are given to failed; a refused batch is
// offered again at the next interval.
func (o *Outbox) Run(ctx context.Context, interval time.Duration, failed func(error)) error {
	if interval <= 0 || max(interval, o.cfg.SendTimeout)+o.cfg.SendTimeout > DeliverWithin {
		return fmt.Errorf("shared host: a flush every %s that may take %s can hold a record longer than %s", interval, o.cfg.SendTimeout, DeliverWithin)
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
