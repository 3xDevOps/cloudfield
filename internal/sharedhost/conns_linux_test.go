package sharedhost

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

func be(size int, v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b[8-size:]
}

func tupleAttr(kind int, src, dst string, srcPort, dstPort uint16) *nl.RtAttr {
	tuple := nl.NewRtAttr(unix.NLA_F_NESTED|kind, nil)
	ip := tuple.AddRtAttr(unix.NLA_F_NESTED|nl.CTA_TUPLE_IP, nil)
	ip.AddRtAttr(nl.CTA_IP_V4_SRC, netip.MustParseAddr(src).AsSlice())
	ip.AddRtAttr(nl.CTA_IP_V4_DST, netip.MustParseAddr(dst).AsSlice())
	proto := tuple.AddRtAttr(unix.NLA_F_NESTED|nl.CTA_TUPLE_PROTO, nil)
	proto.AddRtAttr(nl.CTA_PROTO_NUM, []byte{6})
	proto.AddRtAttr(nl.CTA_PROTO_SRC_PORT, be(2, uint64(srcPort)))
	proto.AddRtAttr(nl.CTA_PROTO_DST_PORT, be(2, uint64(dstPort)))
	return tuple
}

// entry is one entry of the connection table as the kernel sends it:
// the family, then its attributes.
func entry(family uint8, attrs ...*nl.RtAttr) []byte {
	b := []byte{family, nl.NFNETLINK_V0, 0, 0}
	for _, a := range attrs {
		b = append(b, a.Serialize()...)
	}
	return b
}

func counters(kind int, bytes uint64) *nl.RtAttr {
	a := nl.NewRtAttr(unix.NLA_F_NESTED|kind, nil)
	a.AddRtAttr(nl.CTA_COUNTERS_PACKETS, be(8, 3))
	a.AddRtAttr(nl.CTA_COUNTERS_BYTES, be(8, bytes))
	return a
}

func TestParseConn(t *testing.T) {
	start := time.Unix(300000, 500)
	stamp := nl.NewRtAttr(unix.NLA_F_NESTED|nl.CTA_TIMESTAMP, nil)
	stamp.AddRtAttr(nl.CTA_TIMESTAMP_START, be(8, uint64(start.UnixNano())))
	stamp.AddRtAttr(nl.CTA_TIMESTAMP_STOP, be(8, uint64(start.Add(time.Second).UnixNano())))
	orig := tupleAttr(nl.CTA_TUPLE_ORIG, "10.200.0.6", "203.0.113.9", 51000, 443)
	reply := tupleAttr(nl.CTA_TUPLE_REPLY, "203.0.113.9", "198.51.100.4", 443, 40001)
	got, ok := parseConn(entry(unix.AF_INET,
		orig, reply, nl.NewRtAttr(nl.CTA_STATUS, be(4, 0x18e)),
		counters(nl.CTA_COUNTERS_ORIG, 700), counters(nl.CTA_COUNTERS_REPLY, 9000),
		stamp, nl.NewRtAttr(nl.CTA_ID, be(4, 0xdecafbad)),
	))
	want := Conn{
		ID: 0xdecafbad, Protocol: 6, Src: netip.MustParseAddr("10.200.0.6"), SrcPort: 51000, NATPort: 40001,
		Dst: netip.MustParseAddr("203.0.113.9"), DstPort: 443, Bytes: 9700, Start: start,
	}
	if !ok || got != want {
		t.Fatalf("parseConn = %+v, %v\nwant        %+v", got, ok, want)
	}
	// The notice of a new connection has neither counts nor a start.
	got, ok = parseConn(entry(unix.AF_INET, orig, reply, nl.NewRtAttr(nl.CTA_ID, be(4, 7))))
	if !ok || !got.Start.IsZero() || got.Bytes != 0 || got.ID != 7 {
		t.Fatalf("a new connection = %+v, %v", got, ok)
	}
	for name, data := range map[string][]byte{
		"nothing":         nil,
		"another family":  entry(unix.AF_INET6, orig, reply),
		"no first tuple":  entry(unix.AF_INET, reply),
		"a cut attribute": entry(unix.AF_INET, orig)[:20],
	} {
		if c, ok := parseConn(data); ok {
			t.Errorf("%s: read as %+v", name, c)
		}
	}
}

func TestNoticeOpensAndCloses(t *testing.T) {
	tr, _, flush := testTracker(t)
	orig := tupleAttr(nl.CTA_TUPLE_ORIG, "10.200.0.6", "203.0.113.9", 51000, 443)
	reply := tupleAttr(nl.CTA_TUPLE_REPLY, "203.0.113.9", "198.51.100.4", 443, 40001)
	id := nl.NewRtAttr(nl.CTA_ID, be(4, 7))
	tr.notice(connNew, entry(unix.AF_INET, orig, reply, id), trackStart)
	tr.notice(connGet, entry(unix.AF_INET, orig, reply, id), trackStart)
	tr.notice(connNew, []byte{1, 2, 3}, trackStart)
	tr.notice(connDestroy, entry(unix.AF_INET, orig, reply, id, counters(nl.CTA_COUNTERS_ORIG, 50)), trackStart.Add(time.Second))
	got := flush()
	if len(got) != 2 || got[0].FlowID != got[1].FlowID || got[0].Team != teamA || !got[0].End.IsZero() ||
		!got[1].End.Equal(trackStart.Add(time.Second)) || got[1].Bytes != 50 || got[1].SourcePort != 40001 {
		t.Fatalf("records = %+v", got)
	}
}
