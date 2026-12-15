package carry

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// Mode is what a carried session's sandbox is.
type Mode string

const (
	ModeOff      Mode = "off"
	ModeFallback Mode = "fallback"
	ModeConfined Mode = "confined"
)

// Service holds the carry facts of sessions: their sandboxes' confinement,
// lifts, requests and refusals.
type Service struct {
	store *store.Store
	marks Marks
	sink  RefusalSink
	now   func() time.Time
}

// NewService returns a Service reading marks from marks. A nil sink records
// refusals as rows only.
func NewService(st *store.Store, marks Marks, sink RefusalSink) *Service {
	return &Service{store: st, marks: marks, sink: sink, now: time.Now}
}
