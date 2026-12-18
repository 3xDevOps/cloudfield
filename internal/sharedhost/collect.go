package sharedhost

import (
	"bufio"
	"fmt"
	"io"
	"net/netip"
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

// Conn is one connection a VM has open, as the machine's connection
// table lists it.
type Conn struct {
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
	Start time.Time
}

type connKey struct {
	protocol         uint8
	src, dst         netip.Addr
	srcPort, dstPort uint16
}

// Tracker turns successive readings of the connection table into flow
// records: one when a connection is first seen, so it is off the machine
// while the connection is still open, and one with its end and bytes when
// it is gone. A connection that opens and closes between two readings is
// not seen.
type Tracker struct {
	out *Outbox
	// owner names the VM that has an address.
	owner func(netip.Addr) (VMRef, bool)
	open  map[connKey]FlowRecord
}

func NewTracker(out *Outbox, owner func(netip.Addr) (VMRef, bool)) *Tracker {
	return &Tracker{out: out, owner: owner, open: make(map[connKey]FlowRecord)}
}

// Observe takes one reading of the connection table, made at now. A
// connection from an address of no VM is not recorded.
func (t *Tracker) Observe(conns []Conn, now time.Time) {
	listed := make(map[connKey]bool, len(conns))
	for _, c := range conns {
		key := connKey{c.Protocol, c.Src, c.Dst, c.SrcPort, c.DstPort}
		listed[key] = true
		if r, ok := t.open[key]; ok {
			r.Bytes = c.Bytes
			t.open[key] = r
			continue
		}
		vm, ok := t.owner(c.Src)
		if !ok {
			continue
		}
		start := c.Start
		if start.IsZero() {
			start = now
		}
		r := FlowRecord{
			Time: start, Team: vm.Team, Session: vm.Session, Protocol: protocolName(c.Protocol),
			SourcePort: c.NATPort, Dst: c.Dst, DstPort: c.DstPort, Bytes: c.Bytes,
		}
		t.open[key] = r
		t.out.Record(r)
	}
	for key, r := range t.open {
		if !listed[key] {
			delete(t.open, key)
			r.End = now
			t.out.Record(r)
		}
	}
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
