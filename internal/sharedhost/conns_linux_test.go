package sharedhost

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
)

func TestConnOf(t *testing.T) {
	start := time.Unix(300000, 500)
	flow := &netlink.ConntrackFlow{
		Forward:   netlink.IPTuple{Protocol: 6, SrcIP: net.ParseIP("10.200.0.6"), SrcPort: 51000, DstIP: net.ParseIP("203.0.113.9"), DstPort: 443, Bytes: 700},
		Reverse:   netlink.IPTuple{Protocol: 6, SrcIP: net.ParseIP("203.0.113.9"), SrcPort: 443, DstIP: net.ParseIP("198.51.100.4"), DstPort: 40001, Bytes: 9000},
		TimeStart: uint64(start.UnixNano()),
	}
	got, ok := connOf(flow)
	want := Conn{
		Protocol: 6, Src: netip.MustParseAddr("10.200.0.6"), SrcPort: 51000, NATPort: 40001,
		Dst: netip.MustParseAddr("203.0.113.9"), DstPort: 443, Bytes: 9700, Start: start,
	}
	if !ok || got != want {
		t.Fatalf("connOf = %+v, %v\nwant     %+v", got, ok, want)
	}
	flow.TimeStart = 0
	if got, _ := connOf(flow); !got.Start.IsZero() {
		t.Fatalf("a flow with no start has %s", got.Start)
	}
	if _, ok := connOf(&netlink.ConntrackFlow{}); ok {
		t.Fatal("a flow with no addresses was read")
	}
}
