package assistant

import (
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestAOneOffsEndMeasuresTheAssistantFiles(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	var measured atomic.Int32
	w.host.measure = func(domain.MemberID) error {
		measured.Add(1)
		return nil
	}
	w.boot()
	before := measured.Load()
	if res, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); err != nil || res.Ended != OneOffDone {
		t.Fatalf("RunOneOff = %+v, %v", res, err)
	}
	if got := measured.Load() - before; got != 1 {
		t.Fatalf("the one-off's end measured the Assistant's files %d times; want once", got)
	}
}
