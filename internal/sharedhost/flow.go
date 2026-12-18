package sharedhost

import (
	"encoding/json"
	"net/netip"
	"slices"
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

// Fanout is the sessions that opened connections to more than limit
// distinct addresses within window before now, each once, in the order
// they first appear. It is what EventFanout is raised from.
func Fanout(records []FlowRecord, now time.Time, window time.Duration, limit int) []FlowRecord {
	type session struct {
		team teamkey.Key
		id   string
	}
	seen := make(map[session]map[netip.Addr]bool)
	var over []FlowRecord
	for _, r := range records {
		if r.Time.After(now) || now.Sub(r.Time) > window {
			continue
		}
		key := session{r.Team, r.Session}
		if seen[key] == nil {
			seen[key] = make(map[netip.Addr]bool)
		}
		seen[key][r.Dst] = true
		if len(seen[key]) == limit+1 && !slices.ContainsFunc(over, func(o FlowRecord) bool { return o.Team == r.Team && o.Session == r.Session }) {
			over = append(over, FlowRecord{Team: r.Team, Session: r.Session})
		}
	}
	return over
}
