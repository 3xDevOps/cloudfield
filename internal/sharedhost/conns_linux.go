package sharedhost

import (
	"fmt"
	"net/netip"
	"time"

	"github.com/vishvananda/netlink"
)

// ListConns reads the machine's IPv4 connection table. It needs the
// right to read it, which the agent has. Byte counts are 0 unless the
// kernel accounts connections (net.netfilter.nf_conntrack_acct), and
// start times unless it stamps them (nf_conntrack_timestamp).
func ListConns() ([]Conn, error) {
	flows, err := netlink.ConntrackTableList(netlink.ConntrackTable, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("shared host: list connections: %w", err)
	}
	conns := make([]Conn, 0, len(flows))
	for _, f := range flows {
		if c, ok := connOf(f); ok {
			conns = append(conns, c)
		}
	}
	return conns, nil
}

// connOf reads one entry: the forward direction is the VM's own, and the
// reply comes back to the port the connection left the machine from.
func connOf(f *netlink.ConntrackFlow) (Conn, bool) {
	src, ok := netip.AddrFromSlice(f.Forward.SrcIP)
	dst, ok2 := netip.AddrFromSlice(f.Forward.DstIP)
	if !ok || !ok2 {
		return Conn{}, false
	}
	c := Conn{
		Protocol: f.Forward.Protocol,
		Src:      src.Unmap(), SrcPort: f.Forward.SrcPort,
		Dst: dst.Unmap(), DstPort: f.Forward.DstPort,
		NATPort: f.Reverse.DstPort,
		Bytes:   f.Forward.Bytes + f.Reverse.Bytes,
	}
	if f.TimeStart != 0 {
		c.Start = time.Unix(0, int64(f.TimeStart))
	}
	return c, true
}
