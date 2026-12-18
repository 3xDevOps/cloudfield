package sharedhost

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ReadDrops reads the kernel's log from r, a line a record, and gives o
// each packet a per-VM limit dropped. It returns when r ends or fails. It
// reads the lines other programs wrote to the same log too, and takes
// from each only the prefix and the tap's name.
func ReadDrops(r io.Reader, o *Outbox) error {
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		if prefix, tap, ok := DroppedLine(lines.Text()); ok {
			o.Dropped(prefix, tap)
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("shared host: read the kernel log: %w", err)
	}
	return nil
}

// Conn is one connection a VM made, as the machine's connection table
// has it.
type Conn struct {
	// ID is the table's number for the entry. Two entries of the same
	// addresses and ports differ in it.
	ID uint32
	// Protocol is the IP protocol number.
	Protocol uint8
	// Src and SrcPort are the VM's side, and NATPort the port the
	// connection leaves the machine from.
	Src     netip.Addr
	SrcPort uint16
	NATPort uint16
	Dst     netip.Addr
	DstPort uint16
	// Bytes counts both directions.
	Bytes uint64
	// Start is zero where the table did not say: in the notice of a new
	// connection, and where the kernel does not stamp connections.
	Start time.Time
}

// flowID names a connection by what the table holds of it for as long as
// it lives, so that a Tracker started anew gives a connection the ID the
// one before it did, and its end finds its start. The start tells two
// connections of the same addresses and ports apart.
func (c Conn) flowID() string {
	b := make([]byte, 0, 45)
	src, dst := c.Src.As16(), c.Dst.As16()
	b = append(b, c.Protocol)
	b = append(b, src[:]...)
	b = append(b, dst[:]...)
	b = binary.BigEndian.AppendUint16(b, c.SrcPort)
	b = binary.BigEndian.AppendUint16(b, c.DstPort)
	b = binary.BigEndian.AppendUint64(b, uint64(c.Start.UnixNano()))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

type connKey struct {
	protocol         uint8
	src, dst         netip.Addr
	srcPort, dstPort uint16
}

func (c Conn) key() connKey { return connKey{c.Protocol, c.Src, c.Dst, c.SrcPort, c.DstPort} }

type openConn struct {
	id uint32
	// stamp is the start the table gave.
	stamp time.Time
	// seen is when the Tracker first had the connection.
	seen   time.Time
	record FlowRecord
}

// is tells whether c is this connection and not a later one of the same
// addresses and ports.
func (o openConn) is(c Conn) bool {
	return o.id == c.ID && (c.Start.IsZero() || o.stamp.Equal(c.Start))
}

type closedConn struct {
	key   connKey
	id    uint32
	start int64
}

func (c Conn) closed() closedConn { return closedConn{c.key(), c.ID, c.Start.UnixNano()} }

// Tracker turns the connection table's notices and readings into flow
// records: one when a connection opens, so it is off the machine while
// the connection is still open, and one with its end and bytes when it
// is gone. Opened and Closed take the table's notices as they come, so a
// connection shorter than the time between two readings is recorded;
// Reconcile takes a whole reading and mends what a lost notice left
// wrong. It keeps nothing on disk: one started anew learns the open
// connections from its first reading and records their start again, under
// the IDs they had. It is safe for use by several goroutines.
type Tracker struct {
	out *Outbox
	// owner names the VM that has an address now and had it at a time.
	owner func(addr netip.Addr, at time.Time) (VMRef, bool)
	// stamp reads a connection's start from the table.
	stamp func(Conn) (Conn, bool)

	mu   sync.Mutex
	open map[connKey]openConn
	// closed is the connections that were recorded as ended, by a
	// notice or without one. A connection ends once: whatever the table
	// says of one of these later, a late notice or an old reading,
	// records nothing. order is the same connections, oldest first from
	// next once it is full, so that the oldest is forgotten for each new
	// one past remember.
	closed    map[closedConn]struct{}
	order     []closedConn
	next      int
	remember  int
	unstamped uint64
}

// RememberEnded is how many ended connections a Tracker remembers, so
// that the late notice of one adds no second end. A notice that comes
// after this many later endings is taken for a connection never seen.
const RememberEnded = 1 << 16

// NewTracker makes a Tracker. owner must say no for an address at a time
// before its VM was given it: the table can still hold a connection of
// the VM that had the address before. stamp reads from the table the
// entry of a connection whose notice had no start, and says no when the
// entry is gone; StampConn is the one for the machine's own table.
func NewTracker(out *Outbox, owner func(addr netip.Addr, at time.Time) (VMRef, bool), stamp func(Conn) (Conn, bool)) *Tracker {
	return &Tracker{out: out, owner: owner, stamp: stamp, open: make(map[connKey]openConn), closed: make(map[closedConn]struct{}), remember: RememberEnded}
}

// Opened takes the notice of a new connection, which came at now. Such
// a notice has no start, so the table is asked for it. A connection that
// is gone by then, or replaced by another, is left to its own notices:
// the one of its end has its start.
func (t *Tracker) Opened(c Conn, now time.Time) {
	if c.Start.IsZero() {
		if _, ok := t.owner(c.Src, now); !ok {
			return
		}
		stamped, ok := t.stamp(c)
		if !ok || stamped.ID != c.ID || stamped.Start.IsZero() {
			return
		}
		c.Start = stamped.Start
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.start(c, now)
}

// start records a connection that is not known yet and has a start. One
// of the same addresses and ports that is known was ended and its notice
// lost. The caller holds mu.
func (t *Tracker) start(c Conn, now time.Time) {
	if _, ended := t.closed[c.closed()]; ended {
		return
	}
	start := c.Start
	key := c.key()
	if was, ok := t.open[key]; ok {
		if was.is(c) {
			return
		}
		t.end(key, was, was.record.Bytes, now)
	}
	vm, ok := t.owner(c.Src, start)
	if !ok {
		return
	}
	r := FlowRecord{
		FlowID: c.flowID(), Time: start, Team: vm.Team, Session: vm.Session, Protocol: protocolName(c.Protocol),
		SourcePort: c.NATPort, Dst: c.Dst, DstPort: c.DstPort, Bytes: c.Bytes,
	}
	t.open[key] = openConn{id: c.ID, stamp: c.Start, seen: now, record: r}
	t.out.Record(r)
}

// ended remembers a connection whose end was recorded. The caller holds
// mu.
func (t *Tracker) ended(c closedConn) {
	if _, known := t.closed[c]; known {
		return
	}
	if len(t.order) < t.remember {
		t.order = append(t.order, c)
	} else {
		delete(t.closed, t.order[t.next])
		t.order[t.next] = c
		t.next = (t.next + 1) % t.remember
	}
	t.closed[c] = struct{}{}
}

// end records the end of a known connection. The caller holds mu.
func (t *Tracker) end(key connKey, o openConn, bytes uint64, at time.Time) {
	delete(t.open, key)
	t.ended(closedConn{key, o.id, o.stamp.UnixNano()})
	o.record.Bytes = max(bytes, o.record.Bytes)
	o.record.End = at
	t.out.Record(o.record)
}

// Closed takes the notice of a connection that is gone, which came at
// now. One the Tracker does not hold open, because its first notice was
// lost or another Tracker took it, is recorded whole, when the table
// stamped its start: its start record may then leave twice. The notice
// of a connection that was already ended, by a reading that lacked it or
// by Ended, records nothing.
func (t *Tracker) Closed(c Conn, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := c.key()
	if _, done := t.closed[c.closed()]; done {
		return
	}
	if o, ok := t.open[key]; ok && o.is(c) {
		t.end(key, o, c.Bytes, now)
		return
	}
	if c.Start.IsZero() {
		t.unstamped++
		return
	}
	vm, ok := t.owner(c.Src, c.Start)
	if !ok {
		return
	}
	r := FlowRecord{
		FlowID: c.flowID(), Time: c.Start, Team: vm.Team, Session: vm.Session, Protocol: protocolName(c.Protocol),
		SourcePort: c.NATPort, Dst: c.Dst, DstPort: c.DstPort,
	}
	t.out.Record(r)
	r.Bytes, r.End = c.Bytes, now
	t.out.Record(r)
	t.ended(c.closed())
}

// Reconcile takes a reading of the whole table that began at taken. A
// known connection the reading lacks has ended; one of the same addresses
// and ports as a known one, and another number or start, replaced it; an
// unknown one starts, unless its end was recorded: the reading is then
// older than that end. What a notice opened since taken is left as the
// notice put it. An unknown connection with no start cannot be
// given to a VM and is counted in Unstamped.
func (t *Tracker) Reconcile(conns []Conn, taken time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	listed := make(map[connKey]bool, len(conns))
	for _, c := range conns {
		key := c.key()
		listed[key] = true
		if o, ok := t.open[key]; ok && o.is(c) {
			o.record.Bytes = max(c.Bytes, o.record.Bytes)
			t.open[key] = o
			continue
		}
		if o, ok := t.open[key]; ok && !o.seen.Before(taken) {
			continue
		}
		if c.Start.IsZero() {
			t.unstamped++
			continue
		}
		t.start(c, taken)
	}
	for key, o := range t.open {
		if !listed[key] && o.seen.Before(taken) {
			t.end(key, o, o.record.Bytes, taken)
		}
	}
}

// Ended ends every connection of a VM that is gone, at now.
func (t *Tracker) Ended(vm VMRef, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, o := range t.open {
		if o.record.Team == vm.Team && o.record.Session == vm.Session {
			t.end(key, o, o.record.Bytes, now)
		}
	}
}

// Unstamped is how many connections went unrecorded because the table
// gave them no start.
func (t *Tracker) Unstamped() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.unstamped
}

// CheckConnStamps tells whether the kernel counts the bytes of
// connections and stamps their start, which flow records need. proc is
// where /proc is.
func CheckConnStamps(proc string) error {
	for _, name := range []string{"nf_conntrack_acct", "nf_conntrack_timestamp"} {
		path := filepath.Join(proc, "sys/net/netfilter", name)
		b, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("shared host: %w", err)
		}
		if strings.TrimSpace(string(b)) != "1" {
			return fmt.Errorf("shared host: %s is not 1", path)
		}
	}
	return nil
}

func protocolName(protocol uint8) string {
	switch protocol {
	case 1:
		return "icmp"
	case 6:
		return "tcp"
	case 17:
		return "udp"
	}
	return fmt.Sprintf("ip-%d", protocol)
}
