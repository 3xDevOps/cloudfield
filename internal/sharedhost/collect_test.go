package sharedhost

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDroppedLine(t *testing.T) {
	for line, want := range map[string][2]string{
		"aether-vm net.flood IN=aethervm3 OUT=eth0 MAC=02:ae:00 SRC=10.200.0.14 DST=203.0.113.9 LEN=60":     {"aether-vm net.flood", "aethervm3"},
		"4,1873,90211,-;aether-vm net.rate IN=aethervm12 OUT=eth0 SRC=10.200.0.50 DST=203.0.113.9 LEN=1500": {"aether-vm net.rate", "aethervm12"},
		"<4>[ 90.2] aether-vm net.smtp IN=aethervm1 OUT=eth0 SRC=10.200.0.6 DST=203.0.113.25 DPT=587":       {"aether-vm net.smtp", "aethervm1"},
	} {
		prefix, tap, ok := DroppedLine(line)
		if !ok || prefix != want[0] || tap != want[1] {
			t.Errorf("DroppedLine(%q) = %q, %q, %v", line, prefix, tap, ok)
		}
		if _, known := EventOf(prefix); !known {
			t.Errorf("EventOf(%q) knows no event", prefix)
		}
	}
	for _, line := range []string{
		"",
		"usb 1-1: new high-speed USB device",
		"aether-vm net.flood",
		"aether-vm net.flood IN= OUT=eth0",
		"aether-vm net.flood OUT=eth0 SRC=10.200.0.14",
		"IN=aethervm3 OUT=eth0 some other firewall's line",
	} {
		if prefix, tap, ok := DroppedLine(line); ok {
			t.Errorf("DroppedLine(%q) = %q, %q", line, prefix, tap)
		}
	}
}

// The kernel log holds other programs' lines and lines of taps that are
// no VM's: only a limit's drop on a VM's tap becomes an event.
func TestReadDrops(t *testing.T) {
	o, sink, _ := testOutbox(t, nil)
	log := strings.Join([]string{
		"6,100,1,-;usb 1-1: new high-speed USB device",
		"4,101,2,-;aether-vm net.flood IN=aethervm1 OUT=eth0 SRC=10.200.0.6 DST=203.0.113.9",
		"4,102,3,-;aether-vm net.flood IN=aethervm1 OUT=eth0 SRC=10.200.0.6 DST=203.0.113.9",
		"4,103,4,-;aether-vm net.rate IN=aethervm2 OUT=eth0 SRC=10.200.0.10 DST=203.0.113.9",
		"4,104,5,-;aether-vm net.flood IN=eth7 OUT=eth0 SRC=192.0.2.1 DST=203.0.113.9",
		"4,105,6,-;aether-vm net.made-up IN=aethervm1 OUT=eth0",
		"4,106,7,-;IN=aethervm2 OUT=eth0 another table's log",
	}, "\n")
	if err := ReadDrops(strings.NewReader(log), o); err != nil {
		t.Fatal(err)
	}
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"net.flood taaaaaaaaaaaa s1", "net.rate tbbbbbbbbbbbb s1"}
	if got := kinds(sink.events); !slices.Equal(got, want) {
		t.Fatalf("events = %q\nwant     %q", got, want)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("the log went away") }

func TestReadDropsReturnsTheReadError(t *testing.T) {
	o, _, _ := testOutbox(t, nil)
	if err := ReadDrops(failingReader{}, o); err == nil || !strings.Contains(err.Error(), "the log went away") {
		t.Fatalf("ReadDrops = %v", err)
	}
}

type lease struct {
	vm    VMRef
	since time.Time
}

type leases map[netip.Addr]lease

func (l leases) owner(addr netip.Addr, at time.Time) (VMRef, bool) {
	held, ok := l[addr]
	return held.vm, ok && !at.Before(held.since)
}

var (
	trackStart = time.Unix(200000, 0).UTC()
	addrA      = netip.MustParseAddr("10.200.0.6")
	addrB      = netip.MustParseAddr("10.200.0.10")
	farSide    = netip.MustParseAddr("203.0.113.9")
)

// table stands in for the machine's connection table: the start of each
// entry, by its number. An entry that is not there has gone.
type table map[uint32]time.Time

func (tb table) stamp(c Conn) (Conn, bool) {
	start, ok := tb[c.ID]
	c.Start = start
	return c, ok
}

func testTracker(t *testing.T) (*Tracker, leases, func() []FlowRecord) {
	t.Helper()
	tr, held, _, flush := testTrackerOn(t, table{1: trackStart, 2: trackStart, 4: trackStart, 5: trackStart, 7: trackStart})
	return tr, held, flush
}

func testTrackerOn(t *testing.T, entries table) (*Tracker, leases, *Outbox, func() []FlowRecord) {
	t.Helper()
	o, sink, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.MaxRecords, cfg.DistinctDst, cfg.DistinctPorts = 100, 100, 100 })
	held := leases{addrA: {VMRef{teamA, "s1"}, trackStart.Add(-time.Hour)}, addrB: {VMRef{teamB, "s1"}, trackStart.Add(-time.Hour)}}
	return NewTracker(o, held.owner, entries.stamp), held, o, func() []FlowRecord {
		t.Helper()
		if err := o.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		out := sink.flows
		sink.flows = nil
		return out
	}
}

func conn(id uint32, src netip.Addr, srcPort uint16) Conn {
	return Conn{ID: id, Protocol: 6, Src: src, SrcPort: srcPort, NATPort: 40000 + srcPort, Dst: farSide, DstPort: 443}
}

// brief is a record without its random ID.
func brief(r FlowRecord) FlowRecord {
	r.FlowID = ""
	return r
}

func TestTrackerRecordsAStartAndAnEndFromNotices(t *testing.T) {
	tr, _, flush := testTracker(t)
	c := conn(1, addrA, 1)
	tr.Opened(c, trackStart)
	tr.Opened(Conn{ID: 2, Protocol: 6, Src: netip.MustParseAddr("192.0.2.77"), SrcPort: 1, Dst: farSide, DstPort: 22}, trackStart)
	started := flush()
	if len(started) != 1 || len(started[0].FlowID) != 32 {
		t.Fatalf("records at the start = %+v", started)
	}
	want := FlowRecord{Time: trackStart, Team: teamA, Session: "s1", Protocol: "tcp", SourcePort: 40001, Dst: farSide, DstPort: 443}
	if brief(started[0]) != want {
		t.Fatalf("start = %+v\nwant    %+v", started[0], want)
	}
	c.Bytes, c.Start = 9000, trackStart
	tr.Closed(c, trackStart.Add(40*time.Millisecond))
	ended := flush()
	want.Bytes, want.End = 9000, trackStart.Add(40*time.Millisecond)
	if len(ended) != 1 || brief(ended[0]) != want || ended[0].FlowID != started[0].FlowID {
		t.Fatalf("end = %+v\nwant  %+v under %s", ended, want, started[0].FlowID)
	}
	if got := protocolName(47); got != "ip-47" {
		t.Fatalf("protocolName(47) = %q", got)
	}
}

// A connection that was gone before its first notice was read is still
// recorded, as a start and an end of one flow, when its start is known.
func TestTrackerRecordsAConnectionItNeverSawOpen(t *testing.T) {
	tr, _, flush := testTracker(t)
	c := conn(1, addrB, 7)
	c.Bytes, c.Start = 120, trackStart
	tr.Closed(c, trackStart.Add(3*time.Millisecond))
	got := flush()
	if len(got) != 2 || got[0].FlowID != got[1].FlowID || got[0].Team != teamB {
		t.Fatalf("records = %+v", got)
	}
	if !got[0].End.IsZero() || got[0].Bytes != 0 || !got[1].End.Equal(trackStart.Add(3*time.Millisecond)) || got[1].Bytes != 120 || !got[1].Time.Equal(trackStart) {
		t.Fatalf("records = %+v", got)
	}
	c = conn(2, addrB, 8)
	tr.Closed(c, trackStart)
	tr.Reconcile([]Conn{conn(3, addrB, 9)}, trackStart.Add(time.Second))
	if got := flush(); len(got) != 0 || tr.Unstamped() != 2 {
		t.Fatalf("with no start: %+v, %d unstamped", got, tr.Unstamped())
	}
}

// The same addresses and ports come back from the VM of another team
// that was given the address: its connection is its own, and the one
// before it ends.
func TestTrackerGivesAReusedTupleToItsNewTeam(t *testing.T) {
	for name, reopen := range map[string]func(*Tracker, Conn, time.Time){
		"by a notice":  func(tr *Tracker, c Conn, at time.Time) { tr.Opened(c, at) },
		"by a reading": func(tr *Tracker, c Conn, at time.Time) { c.Start = at; tr.Reconcile([]Conn{c}, at.Add(time.Second)) },
	} {
		t.Run(name, func(t *testing.T) {
			tr, held, _, flush := testTrackerOn(t, table{1: trackStart, 2: trackStart.Add(11 * time.Second)})
			tr.Opened(conn(1, addrA, 1), trackStart)
			first := flush()[0]
			held[addrA] = lease{VMRef{teamB, "s9"}, trackStart.Add(10 * time.Second)}
			reopen(tr, conn(2, addrA, 1), trackStart.Add(11*time.Second))
			got := flush()
			if len(got) != 2 {
				t.Fatalf("records = %+v", got)
			}
			if got[0].FlowID != first.FlowID || got[0].Team != teamA || got[0].End.IsZero() {
				t.Fatalf("the first connection's end = %+v", got[0])
			}
			if got[1].FlowID == first.FlowID || got[1].Team != teamB || got[1].Session != "s9" || !got[1].End.IsZero() {
				t.Fatalf("the second connection's start = %+v", got[1])
			}
		})
	}
}

// A connection the table still holds from before an address changed
// hands is not the new VM's.
func TestTrackerKeepsAnOldConnectionFromANewOwner(t *testing.T) {
	tr, held, flush := testTracker(t)
	old := conn(1, addrA, 1)
	tr.Opened(old, trackStart)
	tr.Ended(VMRef{teamA, "s1"}, trackStart.Add(5*time.Second))
	if got := flush(); len(got) != 2 || !got[1].End.Equal(trackStart.Add(5*time.Second)) {
		t.Fatalf("records = %+v", got)
	}
	held[addrA] = lease{VMRef{teamB, "s9"}, trackStart.Add(10 * time.Second)}
	old.Start, old.Bytes = trackStart, 500
	tr.Reconcile([]Conn{old}, trackStart.Add(20*time.Second))
	tr.Closed(old, trackStart.Add(30*time.Second))
	if got := flush(); len(got) != 0 {
		t.Fatalf("the new owner got %+v", got)
	}
}

// The table can give a new connection the number of one that is gone:
// with another start it is another connection.
func TestTrackerTellsAReusedNumberByItsStart(t *testing.T) {
	tr, _, flush := testTracker(t)
	c := conn(1, addrA, 1)
	c.Start = trackStart
	tr.Reconcile([]Conn{c}, trackStart.Add(time.Second))
	tr.Reconcile([]Conn{c}, trackStart.Add(2*time.Second))
	if got := flush(); len(got) != 1 {
		t.Fatalf("one connection read twice = %+v", got)
	}
	c.Start = trackStart.Add(3 * time.Second)
	tr.Reconcile([]Conn{c}, trackStart.Add(4*time.Second))
	got := flush()
	if len(got) != 2 || got[0].End.IsZero() || !got[1].End.IsZero() || got[0].FlowID == got[1].FlowID {
		t.Fatalf("records = %+v", got)
	}
}

// A Tracker started anew gives a connection that is still open the ID it
// had, from a reading or from the notice of its end, and a later
// connection of the same addresses, ports and number another.
func TestFlowIDOutlivesTheTracker(t *testing.T) {
	entries := table{1: trackStart}
	tr, held, o, flush := testTrackerOn(t, entries)
	tr.Opened(conn(1, addrA, 1), trackStart.Add(time.Millisecond))
	tr.Opened(conn(1, addrB, 2), trackStart.Add(time.Millisecond))
	first := flush()
	if len(first) != 2 || first[0].FlowID == first[1].FlowID {
		t.Fatalf("records = %+v", first)
	}

	again := NewTracker(o, held.owner, entries.stamp)
	listed := conn(1, addrA, 1)
	listed.Start = trackStart
	again.Reconcile([]Conn{listed}, trackStart.Add(time.Minute))
	gone := conn(1, addrB, 2)
	gone.Start, gone.Bytes = trackStart, 30
	again.Closed(gone, trackStart.Add(2*time.Minute))
	listed.Bytes = 50
	again.Closed(listed, trackStart.Add(3*time.Minute))
	got := flush()
	var ids []string
	for _, r := range got {
		ids = append(ids, r.FlowID)
	}
	a, b := first[0].FlowID, first[1].FlowID
	if !slices.Equal(ids, []string{a, b, b, a}) || !got[0].End.IsZero() || !got[1].End.IsZero() || got[2].Bytes != 30 || got[3].Bytes != 50 {
		t.Fatalf("after a new start: %+v, want the IDs %s and %s", got, a, b)
	}

	later := conn(1, addrA, 1)
	later.Start = trackStart.Add(4 * time.Minute)
	again.Reconcile([]Conn{later}, trackStart.Add(5*time.Minute))
	if got := flush(); len(got) != 1 || got[0].FlowID == a || len(got[0].FlowID) != 32 {
		t.Fatalf("the later connection = %+v", got)
	}
}

// The notice of a new connection whose entry is gone, or is another
// connection's by now, records nothing: the notice of its end does.
func TestOpenedLeavesAGoneConnectionToItsEnd(t *testing.T) {
	tr, _, _, flush := testTrackerOn(t, table{})
	tr.Opened(conn(1, addrA, 1), trackStart)
	replaced := NewTracker(tr.out, tr.owner, func(c Conn) (Conn, bool) {
		c.ID, c.Start = c.ID+1, trackStart
		return c, true
	})
	replaced.Opened(conn(1, addrA, 1), trackStart)
	if got := flush(); len(got) != 0 {
		t.Fatalf("records = %+v", got)
	}
	c := conn(1, addrA, 1)
	c.Start = trackStart
	tr.Closed(c, trackStart.Add(time.Millisecond))
	if got := flush(); len(got) != 2 || got[0].FlowID != got[1].FlowID {
		t.Fatalf("records = %+v", got)
	}
	// The table is not asked about a connection of no VM.
	asked := 0
	quiet := NewTracker(tr.out, tr.owner, func(c Conn) (Conn, bool) { asked++; return c, false })
	quiet.Opened(conn(9, netip.MustParseAddr("192.0.2.77"), 1), trackStart)
	if asked != 0 {
		t.Fatalf("the table was asked %d times", asked)
	}
}

// The end of one VM ends no connection of another session of its team.
func TestEndedEndsOneVM(t *testing.T) {
	tr, held, flush := testTracker(t)
	held[addrB] = lease{VMRef{teamA, "s2"}, trackStart.Add(-time.Hour)}
	tr.Opened(conn(1, addrA, 1), trackStart)
	tr.Opened(conn(2, addrB, 2), trackStart)
	flush()
	tr.Ended(VMRef{teamA, "s1"}, trackStart.Add(time.Second))
	if got := flush(); len(got) != 1 || got[0].Session != "s1" {
		t.Fatalf("ended = %+v", got)
	}
}

func TestTrackerReconcilesAReading(t *testing.T) {
	tr, _, flush := testTracker(t)
	lostEnd, kept := conn(1, addrA, 1), conn(2, addrA, 2)
	tr.Opened(lostEnd, trackStart)
	tr.Opened(kept, trackStart)
	flush()

	taken := trackStart.Add(10 * time.Second)
	// After the reading began, one connection opened and one closed.
	late, closing := conn(4, addrB, 4), conn(5, addrB, 5)
	tr.Opened(closing, trackStart.Add(time.Second))
	tr.Opened(late, taken.Add(time.Millisecond))
	closing.Start = trackStart
	tr.Closed(closing, taken.Add(2*time.Millisecond))
	flush()

	lostStart := conn(3, addrB, 3)
	lostStart.Start, lostStart.Bytes = trackStart.Add(2*time.Second), 70
	kept.Start, kept.Bytes = trackStart, 800
	tr.Reconcile([]Conn{kept, lostStart, closing}, taken)
	got := flush()
	if len(got) != 2 {
		t.Fatalf("records = %+v", got)
	}
	slices.SortFunc(got, func(a, b FlowRecord) int { return int(a.SourcePort) - int(b.SourcePort) })
	if got[0].SourcePort != 40001 || !got[0].End.Equal(taken) {
		t.Fatalf("the connection the reading lacks = %+v", got[0])
	}
	if got[1].SourcePort != 40003 || !got[1].Time.Equal(lostStart.Start) || got[1].Bytes != 70 || !got[1].End.IsZero() {
		t.Fatalf("the connection only the reading has = %+v", got[1])
	}

	// The next reading has none of them.
	tr.Reconcile(nil, taken.Add(10*time.Second))
	got = flush()
	slices.SortFunc(got, func(a, b FlowRecord) int { return int(a.SourcePort) - int(b.SourcePort) })
	var ports []uint16
	for _, r := range got {
		if r.End.IsZero() {
			t.Fatalf("an end with no time: %+v", r)
		}
		ports = append(ports, r.SourcePort)
	}
	if !slices.Equal(ports, []uint16{40002, 40003, 40004}) || got[0].Bytes != 800 {
		t.Fatalf("ends = %+v", got)
	}
}

// A connection ends once. The notice of its end, coming after a reading
// that lacked it or after its VM was ended, adds no second end, and takes
// nothing from the records of another connection.
func TestALateNoticeAddsNoSecondEnd(t *testing.T) {
	tr, _, flush := testTracker(t)
	byReading, byEnded, other := conn(1, addrA, 1), conn(2, addrA, 2), conn(4, addrB, 4)
	for _, c := range []Conn{byReading, byEnded, other} {
		tr.Opened(c, trackStart)
	}
	flush()
	byReading.Start, byEnded.Start, other.Start = trackStart, trackStart, trackStart

	tr.Reconcile([]Conn{byEnded, other}, trackStart.Add(10*time.Second))
	tr.Ended(VMRef{teamA, "s1"}, trackStart.Add(11*time.Second))
	ends := flush()
	if len(ends) != 2 || !ends[0].End.Equal(trackStart.Add(10*time.Second)) || !ends[1].End.Equal(trackStart.Add(11*time.Second)) {
		t.Fatalf("ends = %+v", ends)
	}

	// Two more readings come before the notices, the second of them made
	// before the ends and so still listing both connections.
	tr.Reconcile([]Conn{other}, trackStart.Add(20*time.Second))
	tr.Reconcile([]Conn{byReading, byEnded, other}, trackStart.Add(30*time.Second))
	if got := flush(); len(got) != 0 {
		t.Fatalf("after two more readings = %+v", got)
	}

	byReading.Bytes, byEnded.Bytes, other.Bytes = 10, 20, 30
	tr.Closed(byReading, trackStart.Add(12*time.Second))
	tr.Closed(byEnded, trackStart.Add(12*time.Second))
	tr.Closed(other, trackStart.Add(12*time.Second))
	tr.Closed(other, trackStart.Add(13*time.Second))
	got := flush()
	if len(got) != 1 || got[0].SourcePort != 40004 || got[0].Bytes != 30 || !got[0].End.Equal(trackStart.Add(12*time.Second)) {
		t.Fatalf("after the late notices = %+v", got)
	}
}

// The notice that a connection opened, coming after its end was recorded,
// starts nothing, whether or not the table still answers for it.
func TestALateOpenAfterTheEndStartsNothing(t *testing.T) {
	tr, _, flush := testTracker(t)
	c := conn(1, addrA, 1)
	c.Start, c.Bytes = trackStart, 40
	tr.Closed(c, trackStart.Add(time.Second))
	if got := flush(); len(got) != 2 {
		t.Fatalf("a connection first seen at its end = %+v", got)
	}
	tr.Opened(conn(1, addrA, 1), trackStart.Add(2*time.Second))
	tr.Opened(c, trackStart.Add(2*time.Second))
	tr.Reconcile([]Conn{c}, trackStart.Add(3*time.Second))
	tr.Closed(c, trackStart.Add(4*time.Second))
	if got := flush(); len(got) != 0 {
		t.Fatalf("after its end = %+v", got)
	}
	// Another connection of the same addresses, ports and number is not
	// that one.
	next := conn(1, addrA, 1)
	next.Start = trackStart.Add(5 * time.Second)
	tr.Opened(next, trackStart.Add(5*time.Second))
	if got := flush(); len(got) != 1 || !got[0].Time.Equal(next.Start) {
		t.Fatalf("the next connection = %+v", got)
	}
}

// The ended connections a Tracker remembers are bounded: the oldest is
// forgotten for each one past the bound, and its late notice is then
// taken for a connection never seen.
func TestTrackerRemembersABoundedNumberOfEnds(t *testing.T) {
	tr, _, flush := testTracker(t)
	tr.remember = 3
	var conns []Conn
	for i := range uint16(5) {
		c := conn(1, addrA, i+1)
		c.Start = trackStart
		tr.Closed(c, trackStart.Add(time.Second))
		tr.Closed(c, trackStart.Add(2*time.Second))
		conns = append(conns, c)
	}
	if got := flush(); len(got) != 10 {
		t.Fatalf("%d records for 5 connections", len(got))
	}
	if len(tr.closed) != 3 || len(tr.order) != 3 {
		t.Fatalf("%d ended connections remembered", len(tr.closed))
	}
	for _, c := range conns[2:] {
		tr.Closed(c, trackStart.Add(3*time.Second))
	}
	if got := flush(); len(got) != 0 {
		t.Fatalf("a remembered end again = %+v", got)
	}
	tr.Closed(conns[0], trackStart.Add(3*time.Second))
	if got := flush(); len(got) != 2 {
		t.Fatalf("a forgotten end again = %+v", got)
	}
}

func TestCheckConnStamps(t *testing.T) {
	proc := t.TempDir()
	dir := filepath.Join(proc, "sys/net/netfilter")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckConnStamps(proc); err == nil {
		t.Fatal("no files: no error")
	}
	write("nf_conntrack_acct", "1\n")
	write("nf_conntrack_timestamp", "0\n")
	if err := CheckConnStamps(proc); err == nil || !strings.Contains(err.Error(), "nf_conntrack_timestamp") {
		t.Fatalf("no stamps: %v", err)
	}
	write("nf_conntrack_timestamp", "1\n")
	if err := CheckConnStamps(proc); err != nil {
		t.Fatal(err)
	}
	write("nf_conntrack_acct", "0\n")
	if err := CheckConnStamps(proc); err == nil || !strings.Contains(err.Error(), "nf_conntrack_acct") {
		t.Fatalf("no byte counts: %v", err)
	}
}

type fakeNft struct {
	fail  bool
	rules []string
}

func (f *fakeNft) run(_ context.Context, stdin, name string, args ...string) error {
	if name != "nft" || !slices.Equal(args, []string{"-f", "-"}) {
		return errors.New("unexpected command " + name)
	}
	if f.fail {
		return errors.New("nft is not there")
	}
	f.rules = append(f.rules, stdin)
	return nil
}

func testHolds(t *testing.T, dataDir string, taps map[VMRef]string) (*NetHolds, *fakeNft) {
	t.Helper()
	h, err := NewNetHolds(dataDir, func(vm VMRef) (string, bool) { tap, ok := taps[vm]; return tap, ok })
	if err != nil {
		t.Fatal(err)
	}
	nft := &fakeNft{}
	h.command = nft.run
	return h, nft
}

const noHolds = "table inet aether_vm_hold\ndelete table inet aether_vm_hold\n"

func TestNetHoldCutsOneVM(t *testing.T) {
	a1, a2, b1 := VMRef{teamA, "s1"}, VMRef{teamA, "s2"}, VMRef{teamB, "s1"}
	taps := map[VMRef]string{a1: "aethervm1", a2: "aethervm2", b1: "aethervm3"}
	h, nft := testHolds(t, t.TempDir(), taps)
	ctx := context.Background()
	if err := h.Hold(ctx, a1); err != nil {
		t.Fatal(err)
	}
	rules := nft.rules[len(nft.rules)-1]
	for _, want := range []string{
		noHolds + "table inet aether_vm_hold {",
		`chain prerouting { type filter hook prerouting priority -400; iifname { "aethervm1" } drop; }`,
		`chain forward { type filter hook forward priority -400; iifname { "aethervm1" } drop; oifname { "aethervm1" } drop; }`,
		`chain output { type filter hook output priority -400; oifname { "aethervm1" } drop; }`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("the rules lack %q:\n%s", want, rules)
		}
	}
	for _, other := range []string{"aethervm2", "aethervm3", "aethervm*"} {
		if strings.Contains(rules, other) {
			t.Fatalf("a hold on one VM names %s:\n%s", other, rules)
		}
	}
	// A second hold of the same VM changes nothing; one of another adds it.
	if err := h.Hold(ctx, a1); err != nil {
		t.Fatal(err)
	}
	if err := h.Hold(ctx, b1); err != nil {
		t.Fatal(err)
	}
	if got := h.Held(); !slices.Equal(got, []VMRef{a1, b1}) {
		t.Fatalf("Held = %+v", got)
	}
	if rules := nft.rules[len(nft.rules)-1]; !strings.Contains(rules, `iifname { "aethervm1", "aethervm3" } drop`) {
		t.Fatalf("rules = %s", rules)
	}
	if err := h.Release(ctx, a1); err != nil {
		t.Fatal(err)
	}
	if rules := nft.rules[len(nft.rules)-1]; strings.Contains(rules, "aethervm1") || !strings.Contains(rules, `"aethervm3"`) {
		t.Fatalf("rules after the release = %s", rules)
	}
	if err := h.Release(ctx, b1); err != nil {
		t.Fatal(err)
	}
	if rules := nft.rules[len(nft.rules)-1]; rules != noHolds {
		t.Fatalf("rules with nothing held = %q", rules)
	}
	if err := h.Release(ctx, a2); err != nil {
		t.Fatalf("a release of a VM that is not held: %v", err)
	}
}

// A hold names a VM, not a tap: when the tap passes to another VM the
// hold does not follow it, and it finds the VM's new tap.
func TestNetHoldFollowsTheVMNotTheTap(t *testing.T) {
	a1, b1 := VMRef{teamA, "s1"}, VMRef{teamB, "s1"}
	taps := map[VMRef]string{a1: "aethervm1"}
	h, nft := testHolds(t, t.TempDir(), taps)
	ctx := context.Background()
	if err := h.Hold(ctx, a1); err != nil {
		t.Fatal(err)
	}
	delete(taps, a1)
	taps[b1] = "aethervm1"
	if err := h.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if rules := nft.rules[len(nft.rules)-1]; rules != noHolds {
		t.Fatalf("the tap's new VM is held: %s", rules)
	}
	taps[a1] = "aethervm8"
	if err := h.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if rules := nft.rules[len(nft.rules)-1]; !strings.Contains(rules, `iifname { "aethervm8" } drop`) || strings.Contains(rules, "aethervm1") {
		t.Fatalf("rules = %s", rules)
	}
}

func TestNetHoldsSurviveARestartAndAFailedWrite(t *testing.T) {
	a1 := VMRef{teamA, "s1"}
	taps := map[VMRef]string{a1: "aethervm1"}
	dataDir := t.TempDir()
	h, nft := testHolds(t, dataDir, taps)
	nft.fail = true
	if err := h.Hold(context.Background(), a1); err == nil {
		t.Fatal("Hold with no nft: no error")
	}
	if got := h.Held(); !slices.Equal(got, []VMRef{a1}) {
		t.Fatalf("Held after a failed write = %+v", got)
	}
	again, nft2 := testHolds(t, dataDir, taps)
	if got := again.Held(); !slices.Equal(got, []VMRef{a1}) {
		t.Fatalf("Held after a restart = %+v", got)
	}
	if len(nft2.rules) != 0 {
		t.Fatal("NewNetHolds wrote rules")
	}
	if err := again.Apply(context.Background()); err != nil || !strings.Contains(nft2.rules[0], `"aethervm1"`) {
		t.Fatalf("Apply after a restart: %v, %q", err, nft2.rules)
	}
}

func TestNetHoldRefusesBadInput(t *testing.T) {
	dataDir := t.TempDir()
	taps := map[VMRef]string{{teamA, "s1"}: `x" accept; iifname "y`}
	h, nft := testHolds(t, dataDir, taps)
	ctx := context.Background()
	for _, vm := range []VMRef{{}, {Team: teamA}, {Team: "team-a", Session: "s1"}} {
		if err := h.Hold(ctx, vm); err == nil {
			t.Errorf("Hold(%+v): no error", vm)
		}
	}
	if len(h.Held()) != 0 || len(nft.rules) != 0 {
		t.Fatalf("held %+v, rules %q", h.Held(), nft.rules)
	}
	if err := h.Hold(ctx, VMRef{teamA, "s1"}); err == nil || len(nft.rules) != 0 {
		t.Fatalf("a tap name with a quote: %v, rules %q", err, nft.rules)
	}
	path := filepath.Join(dataDir, "host", "net-holds.json")
	for _, content := range []string{"not json", `[{"team":"../x","session":"s1"}]`} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewNetHolds(dataDir, nil); err == nil {
			t.Errorf("a holds file of %q: no error", content)
		}
	}
}
