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

func TestTrackerRecordsAStartAndAnEnd(t *testing.T) {
	o, sink, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.MaxRecords = 100 })
	owners := map[netip.Addr]VMRef{
		netip.MustParseAddr("10.200.0.6"):  {teamA, "s1"},
		netip.MustParseAddr("10.200.0.10"): {teamB, "s1"},
	}
	tr := NewTracker(o, func(a netip.Addr) (VMRef, bool) { vm, ok := owners[a]; return vm, ok })
	at := time.Unix(200000, 0).UTC()
	a := Conn{Protocol: 6, Src: netip.MustParseAddr("10.200.0.6"), SrcPort: 51000, NATPort: 40001, Dst: netip.MustParseAddr("203.0.113.9"), DstPort: 443, Bytes: 100, Start: at.Add(-time.Second)}
	b := Conn{Protocol: 17, Src: netip.MustParseAddr("10.200.0.10"), SrcPort: 52000, NATPort: 40002, Dst: netip.MustParseAddr("203.0.113.53"), DstPort: 53}
	host := Conn{Protocol: 6, Src: netip.MustParseAddr("192.0.2.77"), SrcPort: 1, Dst: netip.MustParseAddr("203.0.113.9"), DstPort: 22}

	tr.Observe([]Conn{a, b, host}, at)
	a.Bytes = 9000
	tr.Observe([]Conn{a, b, host}, at.Add(5*time.Second))
	tr.Observe([]Conn{b, host}, at.Add(10*time.Second))
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []FlowRecord{
		{Time: at.Add(-time.Second), Team: teamA, Session: "s1", Protocol: "tcp", SourcePort: 40001, Dst: a.Dst, DstPort: 443, Bytes: 100},
		{Time: at, Team: teamB, Session: "s1", Protocol: "udp", SourcePort: 40002, Dst: b.Dst, DstPort: 53},
		{Time: at.Add(-time.Second), Team: teamA, Session: "s1", Protocol: "tcp", SourcePort: 40001, Dst: a.Dst, DstPort: 443, Bytes: 9000, End: at.Add(10 * time.Second)},
	}
	if !slices.Equal(sink.flows, want) {
		t.Fatalf("flows = %+v\nwant    %+v", sink.flows, want)
	}
	// The same five values again are a new connection.
	tr.Observe([]Conn{a, b, host}, at.Add(15*time.Second))
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.flows) != 4 || !sink.flows[3].End.IsZero() {
		t.Fatalf("flows = %+v", sink.flows)
	}
	if got := protocolName(47); got != "ip-47" {
		t.Fatalf("protocolName(47) = %q", got)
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
