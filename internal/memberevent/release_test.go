package memberevent

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestReleaseAtIsFiveMinutesOrHalfTheTimeToDeadline(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	deadline := func(d time.Duration) *time.Time { x := at.Add(d); return &x }
	for _, c := range []struct {
		name     string
		deadline *time.Time
		want     time.Duration
	}{
		{"no deadline", nil, 5 * time.Minute},
		{"far deadline", deadline(time.Hour), 5 * time.Minute},
		{"near deadline", deadline(4 * time.Minute), 2 * time.Minute},
		{"passed deadline", deadline(-2 * time.Minute), -time.Minute},
	} {
		e := &store.MemberEvent{CreatedAt: at, Payload: store.MemberEventPayload{Deadline: c.deadline}}
		if got := ReleaseAt(e); !got.Equal(at.Add(c.want)) {
			t.Errorf("%s: ReleaseAt = %v; want %v", c.name, got, at.Add(c.want))
		}
	}
}
