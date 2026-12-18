package sharedhost

import (
	"encoding/json"
	"net/netip"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// FlowRecord is what a machine keeps of one connection a VM made. It has
// no payload and no name the VM resolved.
type FlowRecord struct {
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

// Line is the record as one line of JSON, as it leaves the machine.
func (r FlowRecord) Line() ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
