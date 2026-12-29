package memberevent

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ReleaseDelay is how long an event may wait for a wake to claim it before
// it shows as a fault.
const ReleaseDelay = 5 * time.Minute

// ReleaseAt is when e, unclaimed, shows as a fault: ReleaseDelay after it
// was recorded, or half the time to its deadline when that is sooner.
func ReleaseAt(e *store.MemberEvent) time.Time {
	at := e.CreatedAt.Add(ReleaseDelay)
	if d := e.Payload.Deadline; d != nil {
		if half := e.CreatedAt.Add(d.Sub(e.CreatedAt) / 2); half.Before(at) {
			return half
		}
	}
	return at
}
