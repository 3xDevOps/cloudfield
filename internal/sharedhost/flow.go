package sharedhost

import (
	"net/netip"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// FlowRecord is what a machine keeps of one connection a VM made. It has
// no payload and no name the VM resolved. A connection has two: one when
// it opens, with no End, and one when it is gone, with the same FlowID.
type FlowRecord struct {
	// FlowID is 32 lowercase hex digits that name the connection.
	FlowID  string      `json:"flow_id"`
	Time    time.Time   `json:"time"`
	Team    teamkey.Key `json:"team"`
	Session string      `json:"session"`
	// Protocol is the IP protocol's name, such as "tcp".
	Protocol string `json:"protocol"`
	// SourcePort is the port the connection left the machine from, after
	// address translation: what the far side saw.
	SourcePort uint16     `json:"source_port"`
	Dst        netip.Addr `json:"dst"`
	DstPort    uint16     `json:"dst_port"`
	Bytes      uint64     `json:"bytes"`
	End        time.Time  `json:"end"`
}
