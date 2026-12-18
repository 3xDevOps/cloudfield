package sharedhost

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

const (
	connNew     = unix.NFNL_SUBSYS_CTNETLINK<<8 | nl.IPCTNL_MSG_CT_NEW
	connGet     = unix.NFNL_SUBSYS_CTNETLINK<<8 | nl.IPCTNL_MSG_CT_GET
	connDestroy = unix.NFNL_SUBSYS_CTNETLINK<<8 | nl.IPCTNL_MSG_CT_DELETE
)

// ListConns reads the machine's IPv4 connection table. It needs the
// right to read it, which the agent has. Byte counts and starts are
// there only where CheckConnStamps passes.
func ListConns() ([]Conn, error) {
	req := nl.NewNetlinkRequest(connGet, unix.NLM_F_DUMP)
	req.AddData(&nl.Nfgenmsg{NfgenFamily: unix.AF_INET, Version: nl.NFNETLINK_V0})
	entries, err := req.Execute(unix.NETLINK_NETFILTER, 0)
	if err != nil {
		return nil, fmt.Errorf("shared host: list connections: %w", err)
	}
	conns := make([]Conn, 0, len(entries))
	for _, entry := range entries {
		if c, ok := parseConn(entry); ok {
			conns = append(conns, c)
		}
	}
	return conns, nil
}

// StampConn reads from the machine's table the entry of the addresses and
// ports of c, which has its start. It says no when there is none.
func StampConn(c Conn) (Conn, bool) {
	req := nl.NewNetlinkRequest(connGet, 0)
	req.AddData(&nl.Nfgenmsg{NfgenFamily: unix.AF_INET, Version: nl.NFNETLINK_V0})
	req.AddData(tupleAttr(nl.CTA_TUPLE_ORIG, c.Protocol, c.Src, c.Dst, c.SrcPort, c.DstPort))
	entries, err := req.Execute(unix.NETLINK_NETFILTER, 0)
	if err != nil || len(entries) != 1 {
		return Conn{}, false
	}
	return parseConn(entries[0])
}

// tupleAttr is one direction of a connection as the table takes it.
func tupleAttr(kind int, protocol uint8, src, dst netip.Addr, srcPort, dstPort uint16) *nl.RtAttr {
	tuple := nl.NewRtAttr(unix.NLA_F_NESTED|kind, nil)
	ip := tuple.AddRtAttr(unix.NLA_F_NESTED|nl.CTA_TUPLE_IP, nil)
	ip.AddRtAttr(nl.CTA_IP_V4_SRC, src.AsSlice())
	ip.AddRtAttr(nl.CTA_IP_V4_DST, dst.AsSlice())
	proto := tuple.AddRtAttr(unix.NLA_F_NESTED|nl.CTA_TUPLE_PROTO, nil)
	proto.AddRtAttr(nl.CTA_PROTO_NUM, []byte{protocol})
	proto.AddRtAttr(nl.CTA_PROTO_SRC_PORT, binary.BigEndian.AppendUint16(nil, srcPort))
	proto.AddRtAttr(nl.CTA_PROTO_DST_PORT, binary.BigEndian.AppendUint16(nil, dstPort))
	return tuple
}

// WatchConns gives t the notice of each IPv4 connection the machine
// opens or drops, until ctx ends. It needs CAP_NET_ADMIN. The kernel
// drops notices it cannot queue; lost is told, and the next Reconcile
// mends what they would have said.
func WatchConns(ctx context.Context, t *Tracker, lost func(error)) error {
	s, err := nl.Subscribe(unix.NETLINK_NETFILTER, unix.NFNLGRP_CONNTRACK_NEW, unix.NFNLGRP_CONNTRACK_DESTROY)
	if err != nil {
		return fmt.Errorf("shared host: watch connections: %w", err)
	}
	defer context.AfterFunc(ctx, s.Close)()
	defer s.Close()
	for {
		msgs, _, err := s.Receive()
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, unix.ENOBUFS) {
			lost(err)
			continue
		}
		if err != nil {
			return fmt.Errorf("shared host: watch connections: %w", err)
		}
		now := time.Now()
		for _, m := range msgs {
			t.notice(m.Header.Type, m.Data, now)
		}
	}
}

// notice takes one message of the connection table.
func (t *Tracker) notice(kind uint16, data []byte, now time.Time) {
	c, ok := parseConn(data)
	if !ok {
		return
	}
	switch kind {
	case connNew:
		t.Opened(c, now)
	case connDestroy:
		t.Closed(c, now)
	}
}

// parseConn reads one IPv4 entry: the first direction is the VM's own,
// and the reply comes back to the port the connection left the machine
// from.
func parseConn(data []byte) (Conn, bool) {
	if len(data) < nl.SizeofNfgenmsg || data[0] != unix.AF_INET {
		return Conn{}, false
	}
	attrs, err := nl.ParseRouteAttr(data[nl.SizeofNfgenmsg:])
	if err != nil {
		return Conn{}, false
	}
	var c Conn
	var tuple bool
	for _, a := range attrs {
		switch a.Attr.Type & nl.NLA_TYPE_MASK {
		case nl.CTA_TUPLE_ORIG:
			c.Protocol, c.Src, c.Dst, c.SrcPort, c.DstPort, tuple = parseTuple(a.Value)
		case nl.CTA_TUPLE_REPLY:
			_, _, _, _, c.NATPort, _ = parseTuple(a.Value)
		case nl.CTA_COUNTERS_ORIG, nl.CTA_COUNTERS_REPLY:
			c.Bytes += nested(a.Value, nl.CTA_COUNTERS_BYTES, 8)
		case nl.CTA_TIMESTAMP:
			if start := nested(a.Value, nl.CTA_TIMESTAMP_START, 8); start != 0 {
				c.Start = time.Unix(0, int64(start))
			}
		case nl.CTA_ID:
			if len(a.Value) == 4 {
				c.ID = binary.BigEndian.Uint32(a.Value)
			}
		}
	}
	return c, tuple
}

func parseTuple(b []byte) (protocol uint8, src, dst netip.Addr, srcPort, dstPort uint16, ok bool) {
	attrs, err := nl.ParseRouteAttr(b)
	if err != nil {
		return
	}
	for _, a := range attrs {
		switch a.Attr.Type & nl.NLA_TYPE_MASK {
		case nl.CTA_TUPLE_IP:
			src, dst = address(a.Value, nl.CTA_IP_V4_SRC), address(a.Value, nl.CTA_IP_V4_DST)
		case nl.CTA_TUPLE_PROTO:
			protocol = uint8(nested(a.Value, nl.CTA_PROTO_NUM, 1))
			srcPort = uint16(nested(a.Value, nl.CTA_PROTO_SRC_PORT, 2))
			dstPort = uint16(nested(a.Value, nl.CTA_PROTO_DST_PORT, 2))
		}
	}
	return protocol, src, dst, srcPort, dstPort, src.IsValid() && dst.IsValid()
}

// nested reads the big-endian number of size bytes that b holds under
// kind, or 0.
func nested(b []byte, kind uint16, size int) uint64 {
	attrs, err := nl.ParseRouteAttr(b)
	if err != nil {
		return 0
	}
	for _, a := range attrs {
		if a.Attr.Type&nl.NLA_TYPE_MASK != kind || len(a.Value) != size {
			continue
		}
		var n uint64
		for _, v := range a.Value {
			n = n<<8 | uint64(v)
		}
		return n
	}
	return 0
}

func address(b []byte, kind uint16) netip.Addr {
	attrs, err := nl.ParseRouteAttr(b)
	if err != nil {
		return netip.Addr{}
	}
	for _, a := range attrs {
		if a.Attr.Type&nl.NLA_TYPE_MASK == kind {
			addr, _ := netip.AddrFromSlice(a.Value)
			return addr
		}
	}
	return netip.Addr{}
}
