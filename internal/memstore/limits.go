package memstore

import "fmt"

// The limits of one member's memory.
const (
	MaxBody              = 8192
	MaxActiveEntries     = 1000
	MaxActiveBytes       = 2 << 20
	MaxQuarantined       = 50
	MaxEntries           = 5000
	MaxAssistantPerTurn  = 5
	MaxAssistantPerDay   = 50
	VersionRetentionDays = 365
	MaxReason            = 500
)

// LimitError refuses a write at one of the member's limits.
type LimitError struct {
	Limit string // LimitBody, LimitActive, LimitBytes, LimitQuarantined, LimitEntries
	Count int
}

const (
	LimitBody        = "body"
	LimitActive      = "active"
	LimitBytes       = "bytes"
	LimitQuarantined = "quarantined"
	LimitEntries     = "entries"
)

func (e *LimitError) Error() string {
	switch e.Limit {
	case LimitBody:
		return fmt.Sprintf("the entry is %d bytes; the limit is 8,192", e.Count)
	case LimitActive:
		return "you keep 1,000 active entries, the limit; retire or forget one first (Keep or remove)"
	case LimitBytes:
		return fmt.Sprintf("your active entries hold %d of 2 MiB; retire or forget one first (Keep or remove)", e.Count)
	case LimitQuarantined:
		return "50 entries already wait for you to keep or drop; drop some first"
	}
	return fmt.Sprintf("you keep %d entries, the limit; forget some first", e.Count)
}
